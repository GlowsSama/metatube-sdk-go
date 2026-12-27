// Package javarchive implements a movie provider for https://javarchive.com.
//
// Site search is a broad full-text LIKE match (ZZZZ-999 returns 9 ZZZZ-xxx
// titles; IPX-001 / ABP-177 return 1000 prefix-similar items). SearchMovie
// therefore only accepts strictly equal normalized identifiers.
package javarchive

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
	"github.com/metatube-community/metatube-sdk-go/genre"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*JavArchive)(nil)
	_ provider.MovieSearcher = (*JavArchive)(nil)
)

const (
	Name     = "JavArchive"
	Priority = 1000 - 20

	baseURL    = "https://javarchive.com"
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	cacheTTL   = 12 * time.Minute
	cacheLimit = 128
	maxPages   = 3 // each search page is ~50 items; bounded to avoid hammering the site
)

var (
	// Detail URLs are /<numeric post ID>-<slug>-pn.html; the server routes by the
	// leading numeric post ID and ignores the slug suffix entirely.
	// Using the pure numeric post ID as ID avoids raw "/[ ]" spaces and percent
	// encoding ambiguity entirely; legacy "<num>-<slug>" IDs are still accepted.
	postPrefixRe = regexp.MustCompile(`^/(\d+)-`)
	leadingIDRe  = regexp.MustCompile(`^(\d+)(?:-|$)`)
	// JAV code token in titles/slugs: ABP-177, ipx-001, FC2-PPV-4978662, etc.
	codeTokenRe = regexp.MustCompile(`(?i)\b(FC2[-_ ]?(?:PPV[-_ ]?)?\d{4,}|[A-Z]{1,6}[-_ ]?\d{2,}(?:[-_ ]?\d+)?)\b`)
	digitsRe    = regexp.MustCompile(`^\d+$`)
	dateRe      = regexp.MustCompile(`\d{4}[/-]\d{1,2}[/-]\d{1,2}`)
)

type cacheEntry struct {
	body []byte
	at   time.Time
}

// JavArchive's ID is the numeric post ID (pure ASCII digits, e.g. "351855").
// ParseMovieIDFromURL extracts it from canonical "-pn.html" URLs or "?p=" URLs,
// and detailURL resolves it via "<ID>-x-pn.html" because the site routes by the
// leading numeric post ID and ignores the slug part.
type JavArchive struct {
	*scraper.Scraper

	mu    sync.Mutex
	cache map[string]cacheEntry
}

func New() *JavArchive {
	return &JavArchive{
		Scraper: scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.English),
		cache:   make(map[string]cacheEntry),
	}
}

func normalizeCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.NewReplacer("_", "-", " ", "-").Replace(s)
	s = regexp.MustCompile(`-+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if m := regexp.MustCompile(`^FC2-?PPV-?(\d+)$`).FindStringSubmatch(s); len(m) == 2 {
		return "FC2-" + m[1]
	}
	if m := regexp.MustCompile(`^([A-Z]{1,6})-?(\d+)$`).FindStringSubmatch(s); len(m) == 3 {
		return m[1] + "-" + m[2]
	}
	return s
}

func (p *JavArchive) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.Contains(id, "://") || strings.HasPrefix(id, "/") || strings.Contains(id, "?p=") {
		if parsed, err := p.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
	}
	cleaned := strings.Trim(id, "/")
	cleaned = strings.TrimSuffix(cleaned, "-pn.html")
	cleaned = strings.TrimSuffix(cleaned, ".html")
	if m := leadingIDRe.FindStringSubmatch(cleaned); len(m) == 2 {
		return m[1]
	}
	return ""
}

func (p *JavArchive) NormalizeMovieKeyword(keyword string) string {
	return strings.ToUpper(strings.TrimSpace(keyword))
}

func (p *JavArchive) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", provider.ErrInvalidURL
	}
	if !strings.EqualFold(u.Hostname(), "javarchive.com") {
		return "", provider.ErrInvalidURL
	}
	if pQuery := u.Query().Get("p"); digitsRe.MatchString(pQuery) {
		return pQuery, nil
	}
	path := u.Path
	trimmed := strings.TrimSuffix(path, "/")
	if !strings.HasSuffix(trimmed, "-pn.html") {
		return "", provider.ErrInvalidURL
	}
	m := postPrefixRe.FindStringSubmatch(path)
	if len(m) != 2 {
		return "", provider.ErrInvalidURL
	}
	return m[1], nil
}

func (p *JavArchive) detailURL(id string) string {
	return baseURL + "/" + url.PathEscape(id) + "-x-pn.html"
}

func (p *JavArchive) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	normalized := p.NormalizeMovieID(id)
	if normalized == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(p.detailURL(normalized))
}

func (p *JavArchive) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	body, status, err := p.fetch(ctx, p.detailURL(id))
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	return parseDetail(body, id, p.detailURL(id))
}

func (p *JavArchive) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	identifier := number.IsIdentifierLike(kw)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	for page := 1; page <= maxPages; page++ {
		target := fmt.Sprintf("%s/search?q=%s&page=%d", baseURL, url.QueryEscape(kw), page)
		body, status, err := p.fetch(ctx, target)
		if status == http.StatusNotFound {
			break
		}
		if err != nil {
			return nil, err
		}
		pageResults := parseSearchResults(body, kw)
		for _, r := range pageResults {
			key := r.ID
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			results = append(results, r)
		}
		// For identifier queries, stop as soon as we have an exact hit.
		if identifier && len(results) > 0 {
			break
		}
		// No next-page link means the result list is exhausted.
		if !hasNextPage(body, page) {
			break
		}
	}
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	results = rankAndDedupResults(results)
	for _, r := range results {
		if r != nil {
			r.Title = cleanJavArchiveTitle(r.Title)
		}
	}
	return results, nil
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

var cleanSlugRe = regexp.MustCompile(`^\d+-[a-z0-9]+(?:-[a-z0-9]+)*$`)

var (
	// JavArchive titles frequently prepend/append release tags such as
	// "[FHD/SD]", "4K FHD", "Reducing Mosaic", "CHINASES SUB" or wrap the code
	// itself in brackets like "[IPZ-001]". These are stripped so the title
	// matches the clean titles returned by other providers.
	titleBracketRe      = regexp.MustCompile(`\[([^\[\]]*)\]|［([^］]*)］|【([^【】]*)】`)
	titleSingleCodeRe   = regexp.MustCompile(`(?i)^(?:FC2[-_ ]?(?:PPV[-_ ]?)?\d{4,}|[A-Z]{1,6}[-_ ]?\d{2,}(?:[-_ ]?\d+)?)$`)
	titleNoisePhraseRe  = regexp.MustCompile(`(?i)\b(?:reducing[\s_-]*mosaic|uncensored[\s_-]*leaked|(?:chinases?|chinese)[\s_-]*sub(?:title)?|english[\s_-]*sub(?:title)?|eng[\s_-]*sub|encode[\s_-]*\d+p|fhd\s*[/／]\s*sd|4k\s+fhd|fhd|uhd|4k|8k|2160p|1080p|720p|\d+(?:\.\d+)?\s*kbps|sd|hd)\b`)
	titleJPNoiseRe      = regexp.MustCompile(`モザイク破壊版?|中文字幕`)
	titleEmptyBracketRe = regexp.MustCompile(`\[\s*\]|［\s*］|【\s*】|\(\s*\)`)
	titleBitrateRe      = regexp.MustCompile(`(?i)^\d+(?:\.\d+)?\s*kbps$`)
	titleNoiseWords     = map[string]struct{}{
		"reducing": {}, "mosaic": {}, "uncensored": {}, "leaked": {},
		"chinases": {}, "chinase": {}, "chinese": {}, "english": {}, "eng": {},
		"sub": {}, "subtitle": {}, "encode720p": {}, "encode1080p": {},
		"fhd": {}, "sd": {}, "hd": {}, "4k": {}, "8k": {}, "uhd": {},
		"720p": {}, "1080p": {}, "2160p": {},
	}
)

func isNoiseBracketContent(content string) bool {
	c := strings.TrimSpace(content)
	if c == "" {
		return true
	}
	if titleJPNoiseRe.MatchString(c) {
		return true
	}
	parts := strings.FieldsFunc(c, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '/', '／', '-', '_', ',', '，', '・', '+', '&', '|', '｜':
			return true
		}
		return false
	})
	if len(parts) == 0 {
		return true
	}
	for _, part := range parts {
		w := strings.ToLower(strings.TrimSpace(part))
		if w == "" {
			continue
		}
		if titleBitrateRe.MatchString(w) {
			continue
		}
		if _, ok := titleNoiseWords[w]; !ok {
			return false
		}
	}
	return true
}

func cleanJavArchiveTitle(raw string) string {
	original := cleanText(raw)
	if original == "" {
		return original
	}
	s := titleBracketRe.ReplaceAllStringFunc(original, func(m string) string {
		content := strings.TrimFunc(m, func(r rune) bool {
			switch r {
			case '[', ']', '［', '］', '【', '】':
				return true
			}
			return false
		})
		content = strings.TrimSpace(content)
		if titleSingleCodeRe.MatchString(content) {
			return content
		}
		if isNoiseBracketContent(content) {
			return " "
		}
		return m
	})
	s = titleNoisePhraseRe.ReplaceAllString(s, " ")
	s = titleJPNoiseRe.ReplaceAllString(s, " ")
	s = titleEmptyBracketRe.ReplaceAllString(s, " ")
	s = cleanText(s)
	// Strip leading code token(s) so the title matches other providers
	// (plugin prepends the number itself when rendering candidates).
	for {
		s = strings.TrimLeft(s, " \t-–—:：|｜・,，")
		loc := codeTokenRe.FindStringIndex(s)
		if loc == nil || loc[0] != 0 {
			break
		}
		s = s[loc[1]:]
	}
	s = strings.TrimLeft(s, " \t-–—:：|｜・,，")
	s = cleanText(s)
	if s == "" {
		return original
	}
	return s
}

func hasKana(s string) bool {
	for _, r := range s {
		if r >= 0x3040 && r <= 0x30ff {
			return true
		}
	}
	return false
}

// resultRank 为搜索列表项打分。结合 15 个番号的真实详情页对比结果调校：
//  1. 标题含日文假名优先（避开纯英文机翻标题）；
//  2. 短而干净的纯 ASCII slug（如 351855-fhd-ipx-001、148084-abp-177）多为结构化资料页；
//  3. 标题/slug 带 FHD、4K 等清晰度标签的日文帖也常带演员/流派/发售日，而纯日文长标题
//     转载帖多只有预览图；
//  4. 破解去码、中字、无码泄露等变体降权；同分保持源站先后顺序。
func resultRank(r *model.MovieSearchResult) int {
	if r == nil {
		return -100
	}
	score := 0
	if hasKana(r.Title) {
		score += 4
	}
	id := strings.ToLower(r.ID)
	if !strings.ContainsAny(r.ID, " \t") {
		score += 2
	}
	if cleanSlugRe.MatchString(id) && len(r.ID) <= 26 {
		score += 6
	}
	// 仅认 slug 开头直接以 FHD / 4K FHD 分辨率标识的条目（如 877031-4K FHD ...），
	// 避免把 6000Kbps FHD 这类码率重编码帖误判为资料更全。
	prefixFHDRe := regexp.MustCompile(`^\d+-(?:[48]k\s+)?fhd\s+`)
	if prefixFHDRe.MatchString(id) {
		score += 3
	}
	if strings.Contains(id, "kbps") {
		score -= 2
	}
	// 变体惩罚按去掉空格/连字符/下划线/括号后的小写串匹配，兼容 ReducingMosaic / [ENGSUB] 等写法。
	compactLower := strings.ToLower(r.Title + " " + r.ID)
	compactLower = strings.NewReplacer(" ", "", "-", "", "_", "", "[", "", "]", "", "(", "", ")", "").Replace(compactLower)
	for _, bad := range []string{"chinases", "engsub", "uncensoredleaked", "reducingmosaic", "モザイク破壊", "中文字幕"} {
		if strings.Contains(compactLower, bad) {
			score -= 4
			break
		}
	}
	return score
}

// rankAndDedupResults 先按资料页质量偏好排序，再按番号去重只保留最优的一条。
func rankAndDedupResults(results []*model.MovieSearchResult) []*model.MovieSearchResult {
	if len(results) == 0 {
		return results
	}
	sort.SliceStable(results, func(i, b int) bool {
		return resultRank(results[i]) > resultRank(results[b])
	})
	seenNum := make(map[string]struct{}, len(results))
	deduped := make([]*model.MovieSearchResult, 0, len(results))
	for _, r := range results {
		nk := number.MatchKey(r.Number)
		if nk == "" {
			nk = number.MatchKey(r.ID)
		}
		if nk != "" {
			if _, ok := seenNum[nk]; ok {
				continue
			}
			seenNum[nk] = struct{}{}
		}
		deduped = append(deduped, r)
	}
	return deduped
}

func hasNextPage(body []byte, page int) bool {
	return bytes.Contains(body, []byte(fmt.Sprintf(`/search?q=`)))
}

func (p *JavArchive) fetch(ctx context.Context, target string) ([]byte, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Search results are volatile; cache only detail pages.
	isSearch := strings.Contains(target, "/search?q=")
	if !isSearch {
		if entry, ok := p.cache[target]; ok && time.Since(entry.at) < cacheTTL {
			return entry.body, http.StatusOK, nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9,ja;q=0.8")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("JavArchive: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusOK && !isSearch {
		p.storeCache(target, body)
	}
	return body, resp.StatusCode, nil
}

func (p *JavArchive) storeCache(key string, body []byte) {
	if len(p.cache) >= cacheLimit {
		for k := range p.cache {
			delete(p.cache, k)
			if len(p.cache) <= cacheLimit/2 {
				break
			}
		}
	}
	p.cache[key] = cacheEntry{body: body, at: time.Now()}
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func parseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "-" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		base, _ := url.Parse(baseURL + "/")
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	// DMM covers are often http:// on the site; https:// works and avoids mixed content.
	if u.Scheme == "http" {
		u.Scheme = "https"
	}
	return u.String()
}

func imageURL(raw string) string {
	resolved := parseURL(raw)
	lower := strings.ToLower(resolved)
	for _, bad := range []string{"favicon.png", "loading", "placeholder", "top-view-3.gif"} {
		if strings.Contains(lower, bad) {
			return ""
		}
	}
	return resolved
}

func appendUnique(values []string, value string) []string {
	value = cleanText(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// extractCodes returns all normalized JAV code tokens found in text.
func extractCodes(s string) []string {
	var out []string
	for _, m := range codeTokenRe.FindAllStringSubmatch(s, -1) {
		code := normalizeCode(m[1])
		if code != "" && !digitsRe.MatchString(code) {
			out = appendUnique(out, code)
		}
	}
	return out
}

// isRelevant enforces exact normalized identifier equality (or numeric FC2
// equivalence). Neither prefix-similar codes such as IPX-0010 for IPX-001 nor
// unrelated ZZZZ-xxx items for ZZZZ-999 are accepted.
func isRelevant(keyword, title, slug string) bool {
	key := number.MatchKey(keyword)
	if key == "" {
		return false
	}
	for _, candidate := range extractCodes(title + " " + slug) {
		if number.MatchesIdentifier(keyword, candidate) {
			return true
		}
		if digitsRe.MatchString(keyword) {
			if m := regexp.MustCompile(`^(?:FC2(?:-?PPV)?)?-?(\d+)$`).FindStringSubmatch(candidate); len(m) == 2 {
				if m[1] == strings.TrimLeft(key, "0") {
					return true
				}
			}
		}
	}
	return false
}

// parseSearchResults extracts items from the "Search Results" list only and
// discards any candidate whose normalized code is not exactly the keyword.
func parseSearchResults(body []byte, keyword string) []*model.MovieSearchResult {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	// The sidebar "Top Views" block also uses .news_1n, so anchor on the
	// section whose <h2> is "Search Results".
	doc.Find("div.news_1n").Each(func(_ int, block *goquery.Selection) {
		h2 := cleanText(block.Find("h2").First().Text())
		if !strings.EqualFold(h2, "Search Results") {
			return
		}
		block.Find("ul > li").Each(func(_ int, li *goquery.Selection) {
			link := li.Find("h3 a[href]").First()
			if link.Length() == 0 {
				link = li.Find(`a[href$="-pn.html"]`).First()
			}
			href, ok := link.Attr("href")
			if !ok {
				return
			}
			abs := parseURL(href)
			u, err := url.Parse(abs)
			if err != nil {
				return
			}
			trimmedPath := strings.TrimSuffix(u.Path, "/")
			if !strings.HasSuffix(trimmedPath, "-pn.html") {
				return
			}
			m := postPrefixRe.FindStringSubmatch(u.Path)
			if len(m) != 2 {
				return
			}
			id := m[1]
			title := cleanText(link.Text())
			if title == "" {
				title = cleanText(link.AttrOr("title", ""))
			}
			slug := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(trimmedPath, "/"), "-pn.html"), "-", " ")
			if !isRelevant(keyword, title, slug) {
				return
			}
			if _, exists := seen[id]; exists {
				return
			}
			codes := extractCodes(title + " " + slug)
			num := codes[0]
			for _, c := range codes {
				if number.MatchesIdentifier(keyword, c) {
					num = c
					break
				}
			}
			cover := imageURL(li.Find("img").First().AttrOr("data-full", ""))
			if cover == "" {
				cover = imageURL(li.Find("img").First().AttrOr("src", ""))
			}
			result := &model.MovieSearchResult{
				ID:       id,
				Number:   num,
				Title:    title,
				Provider: Name,
				Homepage: abs,
				CoverURL: cover,
				ThumbURL: cover,
			}
			if !result.IsValid() {
				return
			}
			seen[id] = struct{}{}
			results = append(results, result)
		})
	})
	return results
}

func canonicalHomepage(doc *goquery.Document, fallback string) string {
	if href, ok := doc.Find("div.category_news_phai_chinh h1 a[href]").First().Attr("href"); ok {
		if u := parseURL(href); u != "" {
			return u
		}
	}
	return fallback
}

// parseDetail parses a JavArchive detail page. The "日期：" / "発売日："
// metadata line is the real Japanese release date (verified: IPX-001 =
// 2017/08/13). The list's news_date is the article publication date and is
// deliberately never used as ReleaseDate.
func parseDetail(body []byte, id, rawURL string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("JavArchive: parse detail: %w", err)
	}
	rawTitle := cleanText(doc.Find("div.category_news_phai_chinh h1 a").First().Text())
	if rawTitle == "" {
		rawTitle = cleanText(doc.Find("h1").First().Text())
	}
	title := cleanJavArchiveTitle(rawTitle)
	cover := imageURL(doc.Find(`img[itemprop="image"]`).First().AttrOr("src", ""))
	if cover == "" {
		cover = imageURL(doc.Find("div.Recipepod img").First().AttrOr("src", ""))
	}

	// 递归遍历 div.news 的 DOM（跳过标题卡片/评分/画廊/关键词等非正文块），
	// 在 <br> 和块级元素处换行并保留原始 Tab 分隔符，避免嵌套 div 把多行粘成一行。
	content := doc.Find("div.news").First()
	var buf strings.Builder
	var walkNode func(n *html.Node)
	walkNode = func(n *html.Node) {
		if n.Type == html.TextNode {
			buf.WriteString(n.Data)
			return
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walkNode(c)
			}
			return
		}
		switch n.Data {
		case "script", "style":
			return
		case "br":
			buf.WriteByte('\n')
			return
		}
		for _, a := range n.Attr {
			if a.Key == "class" {
				for _, cl := range strings.Fields(a.Val) {
					switch cl {
					case "Recipepod", "first_des", "highslide-gallery", "news_newer", "bt_cuoi_pro", "menudd", "tag":
						return
					}
				}
			}
		}
		isBlock := false
		switch n.Data {
		case "div", "p", "li", "tr", "table", "ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6", "section":
			isBlock = true
			buf.WriteByte('\n')
		}
		isLink := n.Data == "a"
		if isLink {
			buf.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkNode(c)
		}
		if isLink {
			buf.WriteByte(' ')
		}
		if isBlock {
			buf.WriteByte('\n')
		}
	}
	for _, n := range content.Nodes {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkNode(c)
		}
	}

	rawLines := make([]string, 0)
	fields := make([]string, 0)
	rawByClean := make(map[string]string)
	seenField := make(map[string]bool)
	for _, part := range strings.Split(buf.String(), "\n") {
		rawPart := strings.TrimSpace(part)
		cp := cleanText(rawPart)
		if cp == "" || strings.HasPrefix(cp, "<br") {
			continue
		}
		rawLines = append(rawLines, rawPart)
		if !seenField[cp] {
			seenField[cp] = true
			fields = append(fields, cp)
			rawByClean[cp] = rawPart
		}
	}

	// 预览图来自画廊 data-src（页面原生完整分辨率链接）
	previews := make([]string, 0)
	doc.Find(`ul.highslide-gallery li[data-src], ul#lightgallery li[data-src]`).Each(func(_ int, li *goquery.Selection) {
		if u := imageURL(li.AttrOr("data-src", "")); u != "" {
			previews = appendUnique(previews, u)
		}
	})

	info := &model.MovieInfo{
		ID:            id,
		Number:        "",
		Title:         title,
		Provider:      Name,
		Homepage:      canonicalHomepage(doc, rawURL),
		CoverURL:      cover,
		ThumbURL:      cover,
		Actors:        []string{},
		Genres:        []string{},
		PreviewImages: previews,
	}

	meta := make(map[string]string)
	isMetaLine := make(map[string]bool)
	tabMetaRe := regexp.MustCompile(`^([^：:\t]{1,15})\t+\s*(.*)$`)
	colonMetaRe := regexp.MustCompile(`^([^：:]{1,15})[：:]\s*(.*)$`)
	spaceMetaRe := regexp.MustCompile(`^(Release Date|Length|Director|Maker|Label|Genre|Genres)\s+(\S.*)$`)
	for _, line := range fields {
		rawLine := rawByClean[line]
		var k, v string
		if m := tabMetaRe.FindStringSubmatch(rawLine); len(m) == 3 {
			k, v = cleanText(m[1]), cleanText(m[2])
		} else if m := colonMetaRe.FindStringSubmatch(line); len(m) == 3 {
			k, v = cleanText(m[1]), cleanText(m[2])
		} else if m := spaceMetaRe.FindStringSubmatch(line); len(m) == 3 {
			k, v = cleanText(m[1]), cleanText(m[2])
		}
		if k != "" && !strings.Contains(k, " ") {
			isMetaLine[line] = true
			if _, ok := meta[k]; !ok {
				meta[k] = v
			}
		}
	}
	// Release Date 这类含空格英文标签单独判定，避免误把正文当标签。
	for _, line := range fields {
		if m := spaceMetaRe.FindStringSubmatch(line); len(m) == 3 {
			k := m[1]
			if _, ok := meta[k]; !ok {
				meta[k] = cleanText(m[2])
			}
			isMetaLine[line] = true
		}
	}

	if v := meta["出演者"]; v != "" && !strings.Contains(v, "—") {
		for _, name := range parser.ParseActorNames(v) {
			info.Actors = appendUnique(info.Actors, name)
		}
	}
	for _, ak := range []string{"Actors", "Cast", "Casts", "Actress"} {
		if v := meta[ak]; v != "" && len(info.Actors) == 0 {
			for _, name := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '、' }) {
				if n := strings.TrimSpace(name); n != "" {
					info.Actors = appendUnique(info.Actors, n)
				}
			}
		}
	}
	if v := meta["ジャンル"]; v != "" {
		for _, tok := range strings.FieldsFunc(v, func(r rune) bool {
			return r == ' ' || r == '　' || r == ',' || r == '、' || r == '，'
		}) {
			tok = strings.TrimSpace(tok)
			if tok == "" || tok == "—" || tok == "-" {
				continue
			}
			// 部分转载页把多个流派无分隔连写成一个词，用流派词表拆回独立原词；
			// 单个词时保留原始大小写。
			parts := genre.SplitConcatenatedGenres(tok)
			if len(parts) == 1 {
				info.Genres = appendUnique(info.Genres, tok)
			} else {
				for _, p := range parts {
					info.Genres = appendUnique(info.Genres, p)
				}
			}
		}
	}
	for _, gk := range []string{"Genre", "Genres"} {
		if v := meta[gk]; v != "" && len(info.Genres) == 0 {
			for _, g := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '、' || r == ' ' }) {
				info.Genres = appendUnique(info.Genres, strings.TrimSpace(g))
			}
		}
	}
	for _, dk := range []string{"監督", "Director"} {
		if v := meta[dk]; v != "" && !strings.Contains(v, "—") {
			info.Director = v
			break
		}
	}
	if v := meta["シリーズ"]; v != "" && !strings.Contains(v, "—") {
		info.Series = v
	}
	for _, mk := range []string{"メーカー", "Maker"} {
		if v := meta[mk]; v != "" && !strings.Contains(v, "—") {
			info.Maker = v
			break
		}
	}
	for _, lk := range []string{"レーベル", "Label"} {
		if v := meta[lk]; v != "" && !strings.Contains(v, "—") {
			info.Label = v
			break
		}
	}
	if v := meta["収録時間"]; v != "" {
		if m := regexp.MustCompile(`(\d+)\s*分`).FindStringSubmatch(v); len(m) == 2 {
			info.Runtime = parser.ParseInt(m[1])
		}
	}
	if info.Runtime == 0 {
		if v := meta["Length"]; v != "" {
			if m := regexp.MustCompile(`(\d+)\s*min`).FindStringSubmatch(v); len(m) == 2 {
				info.Runtime = parser.ParseInt(m[1])
			}
		}
	}
	// Only the explicit release-date metadata field is used for ReleaseDate.
	for _, key := range []string{"発売日", "配信開始日", "販売日", "発売", "日期", "Release Date"} {
		if v := meta[key]; v != "" {
			if dm := dateRe.FindStringSubmatch(v); len(dm) == 1 {
				info.ReleaseDate = parser.ParseDate(dm[0])
				break
			}
		}
	}

	// 简介：跳过已识别的元数据行、标题重复、下载链接/文件块、评分与关键词行，
	// 优先取日文长段落（无日文长段落时再考虑英文叙述句），最多前 3 段。
	synopsis := make([]string, 0)
	engSynopsis := make([]string, 0)
	seenSyn := make(map[string]bool)
	for _, line := range fields {
		if isMetaLine[line] || seenSyn[line] {
			continue
		}
		if strings.HasPrefix(line, "http") || strings.Contains(line, "http") || line == "---" {
			continue
		}
		if strings.HasPrefix(line, "Keywords") || strings.HasPrefix(line, "Watch Online") || strings.HasPrefix(line, "File ") {
			continue
		}
		if regexp.MustCompile(`[a-zA-Z0-9-]+\.(mp4|rar|html)`).MatchString(line) {
			continue
		}
		rl := len([]rune(line))
		if line == title || line == rawTitle || rl < 30 || rl > 1500 {
			continue
		}
		seenSyn[line] = true
		if hasKana(line) || hasHan(line) {
			synopsis = append(synopsis, line)
		} else {
			engSynopsis = append(engSynopsis, line)
		}
		if len(synopsis) >= 3 {
			break
		}
	}
	if len(synopsis) > 0 {
		info.Summary = strings.Join(synopsis, "\n")
	} else if len(engSynopsis) > 0 {
		info.Summary = strings.Join(engSynopsis[:min(2, len(engSynopsis))], "\n")
	}

	// Authoritative number: leading code token in the raw title or in the URL slug.
	codes := extractCodes(rawTitle + " " + strings.ReplaceAll(id, "-", " "))
	if len(codes) > 0 {
		info.Number = codes[0]
	}
	if info.Number == "" {
		return nil, provider.ErrInfoNotFound
	}
	if info.Title == "" || !info.IsValid() {
		return nil, provider.ErrInfoNotFound
	}
	return info, nil
}

func init() {
	provider.Register(Name, New)
}
