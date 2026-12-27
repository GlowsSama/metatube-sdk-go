// Package freejavbt implements a movie provider for https://freejavbt.com.
//
// The site's search endpoint is extremely fuzzy: a no-match identifier such as
// ZZZZ-999 returns a generic popular-title list. SearchMovie therefore applies
// a strict relevance filter before returning any result.
package freejavbt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/flaresolverr"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider      = (*FreeJavBT)(nil)
	_ provider.MovieSearcher      = (*FreeJavBT)(nil)
	_ provider.FlareSolverrSetter = (*FreeJavBT)(nil)
)

const (
	Name     = "FreeJavBT"
	Priority = 1000 - 20

	baseURL        = "https://freejavbt.com"
	chromeUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	cacheTTL       = 12 * time.Minute
	cacheLimit     = 128
	maxSearchPages = 5 // bounded pagination for identifier prefix matches
)

var (
	// Detail URLs are https://freejavbt.com/<NUMBER> (e.g. /ABP-177 or
	// /FC2-2812904); localized pages may carry a language prefix such as /ja/ABP-177.
	detailPathRe = regexp.MustCompile(`(?i)^/(?:(?:ja|en|zh|zh_tw|zh_cn|ko|de|es|fr|ru)/)?([a-z0-9]+(?:[-_][a-z0-9]+)*?)(?:\.html)?/?$`)
	// Code token inside titles and card headings: ABP-177, FC2-2812904, IPX001, etc.
	codeTokenRe  = regexp.MustCompile(`(?i)\b([a-z]{1,6}[-_ ]?\d{2,}(?:[-_ ]?\d+)?|fc2[-_ ]?(?:ppv[-_ ]?)?\d{4,})\b`)
	dateRe       = regexp.MustCompile(`\d{4}-\d{1,2}-\d{1,2}`)
	digitsRe     = regexp.MustCompile(`^\d+$`)
	fc2NumericRe = regexp.MustCompile(`^(?:FC2(?:-?PPV)?)?-?(\d+)$`)
)

// FreeJavBT's ID and Number are both the canonical uppercase number in the
// detail URL path (e.g. ABP-177, FC2-2812904). ParseMovieIDFromURL extracts
// that path segment and GetMovieInfoByID fetches baseURL + "/" + ID, so the
// ID <-> URL round trip is exact.
type cacheEntry struct {
	body []byte
	at   time.Time
}

type FreeJavBT struct {
	*scraper.Scraper

	mu          sync.Mutex
	flareClient *flaresolverr.Client
	cache       map[string]cacheEntry
}

func New() *FreeJavBT {
	return &FreeJavBT{
		Scraper: scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Japanese),
		cache:   make(map[string]cacheEntry),
	}
}

func (p *FreeJavBT) SetFlareSolverr(endpoint string) error {
	if err := p.Scraper.SetFlareSolverr(endpoint); err != nil {
		return err
	}
	var client *flaresolverr.Client
	if strings.TrimSpace(endpoint) != "" {
		var err error
		client, err = flaresolverr.NewClient(endpoint, 120*time.Second)
		if err != nil {
			return err
		}
	}
	p.mu.Lock()
	p.flareClient = client
	p.cache = make(map[string]cacheEntry)
	p.mu.Unlock()
	return nil
}

// canonicalCode normalizes a FreeJavBT path/code token to uppercase with a
// single hyphen between the letter prefix and the numeric part.
func canonicalCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.NewReplacer("_", "-", " ", "-").Replace(s)
	s = regexp.MustCompile(`-+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	// FC2-PPV-2812904 and FC22812904 both denote FC2-2812904 on this site.
	if m := regexp.MustCompile(`^FC2-?PPV-?(\d+)$`).FindStringSubmatch(s); len(m) == 2 {
		return "FC2-" + m[1]
	}
	if m := regexp.MustCompile(`^([A-Z]{1,6})-?(\d+)$`).FindStringSubmatch(s); len(m) == 3 {
		return m[1] + "-" + m[2]
	}
	return s
}

func (p *FreeJavBT) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if u, err := url.Parse(id); err == nil && u.Host != "" {
		if parsed, err := p.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
	}
	id = canonicalCode(id)
	if detailPathRe.MatchString("/" + strings.Trim(id, "/")) {
		return id
	}
	return ""
}

func (p *FreeJavBT) NormalizeMovieKeyword(keyword string) string {
	return strings.ToUpper(strings.TrimSpace(keyword))
}

func (p *FreeJavBT) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", provider.ErrInvalidURL
	}
	if !strings.EqualFold(u.Hostname(), "freejavbt.com") {
		return "", provider.ErrInvalidURL
	}
	m := detailPathRe.FindStringSubmatch(u.Path)
	if len(m) != 2 {
		return "", provider.ErrInvalidURL
	}
	for _, reserved := range []string{"search", "actor", "code", "censored", "uncensored", "western", "fc2", "rank", "series", "tag", "genre", "video"} {
		if strings.EqualFold(m[1], reserved) {
			return "", provider.ErrInvalidURL
		}
	}
	id := canonicalCode(m[1])
	if id == "" {
		return "", provider.ErrInvalidURL
	}
	return id, nil
}

func (p *FreeJavBT) detailURL(id string) string {
	return baseURL + "/" + id
}

func (p *FreeJavBT) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	normalized := p.NormalizeMovieID(id)
	if normalized == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(p.detailURL(normalized))
}

func (p *FreeJavBT) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	body, status, err := p.fetch(ctx, p.detailURL(id))
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	info, err := parseDetail(body, id, p.detailURL(id))
	if errors.Is(err, provider.ErrInfoNotFound) {
		// The site answers HTTP 200 with a "猜你喜歡" recommendation page
		// for nonexistent codes; no movie code means no movie.
		return nil, provider.ErrInfoNotFound
	}
	return info, err
}

func (p *FreeJavBT) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	// GET /search?wd=<keyword> works with a direct connection; /search/<kw>
	// is Cloudflare-blocked on direct requests.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	for page := 1; page <= maxSearchPages; page++ {
		target := fmt.Sprintf("%s/search?wd=%s&page=%d", baseURL, url.QueryEscape(kw), page)
		body, status, err := p.fetch(ctx, target)
		if status == http.StatusNotFound {
			break
		}
		if err != nil {
			return nil, err
		}
		pageResults, err := parseSearchResults(body, kw)
		if err != nil {
			return nil, err
		}
		for _, r := range pageResults {
			if _, exists := seen[r.ID]; exists {
				continue
			}
			seen[r.ID] = struct{}{}
			results = append(results, r)
		}
		// No exact hit on page 1 means the identifier is not in the index;
		// do not paginate through popular-list fallbacks (e.g. ZZZZ-999).
		if len(results) > 0 || !hasNextPage(body) {
			break
		}
	}
	// Cheap direct fallback for an identifier that the fuzzy search index
	// missed: the detail URL is deterministic (/<NUMBER>). Verify the returned
	// page's code equals the request before accepting it.
	if len(results) == 0 && (number.IsIdentifierLike(kw) || digitsRe.MatchString(kw)) {
		if info, err := p.GetMovieInfoByID(kw); err == nil && info.IsValid() &&
			matchesNumberKeyword(kw, info.Number) {
			results = append(results, info.ToSearchResult())
		}
	}
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func hasNextPage(body []byte) bool {
	return bytes.Contains(body, []byte(`class="page-link h-100" href="/search?wd=`))
}

func (p *FreeJavBT) fetch(ctx context.Context, target string) ([]byte, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Search results change over time; only cache detail pages.
	isSearch := strings.Contains(target, "/search?wd=")
	if !isSearch {
		if entry, ok := p.cache[target]; ok && time.Since(entry.at) < cacheTTL {
			return entry.body, http.StatusOK, nil
		}
	}

	body, status, err := p.fetchDirect(ctx, target)
	if err == nil && status == http.StatusOK && !isCheckingPage(body) &&
		(!isSearch || strings.Contains(strings.ToLower(string(body)), "video-list-item")) {
		if !isSearch {
			p.storeCache(target, body)
		}
		return body, status, nil
	}
	if status == http.StatusNotFound {
		return body, status, nil
	}
	if p.flareClient == nil {
		if err != nil {
			return nil, 0, fmt.Errorf("FreeJavBT: direct fetch failed: %w", err)
		}
		return nil, status, fmt.Errorf("FreeJavBT: direct fetch blocked (status %d); FlareSolverr is required", status)
	}

	// Stateless FlareSolverr request.get fallback, never opening a session.
	headers := make(http.Header)
	headers.Set("Accept-Language", "ja-JP,ja;q=0.9")
	sol, serr := p.flareClient.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
		Headers:       headers,
		WaitInSeconds: 2,
	})
	if serr != nil {
		return nil, 0, fmt.Errorf("FreeJavBT: FlareSolverr fetch failed: %w", serr)
	}
	resolved := []byte(sol.Body)
	if sol.Status == http.StatusNotFound {
		return resolved, sol.Status, nil
	}
	if sol.Status != http.StatusOK || isCheckingPage(resolved) {
		return nil, sol.Status, fmt.Errorf("FreeJavBT: FlareSolverr returned status %d (challenge not cleared)", sol.Status)
	}
	if !isSearch {
		p.storeCache(target, resolved)
	}
	return resolved, sol.Status, nil
}

func (p *FreeJavBT) storeCache(key string, body []byte) {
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

func (p *FreeJavBT) fetchDirect(ctx context.Context, target string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return body, resp.StatusCode, nil
}

func isCheckingPage(body []byte) bool {
	lower := strings.ToLower(string(body))
	if len(body) > 20000 && !strings.Contains(lower, "<title>attention required! | cloudflare</title>") {
		return false
	}
	return strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "<title>just a moment...</title>") ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "__cf_chl_")
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func resolveURL(raw string) string {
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
	return u.String()
}

func imageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "-" {
		return ""
	}
	resolved := resolveURL(raw)
	// Skip loading GIFs and site placeholders.
	lower := strings.ToLower(resolved)
	for _, bad := range []string{"loading_3_green_dot.gif", "website_building.png", "placeholders/upload.png", "favicon.png"} {
		if strings.Contains(lower, bad) {
			return ""
		}
	}
	return resolved
}

func appendUnique(values []string, value string) []string {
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

// matchesNumberKeyword reports whether candidate denotes exactly the requested
// identifier. The numeric shortcut "2812904" also matches FC2-2812904.
func matchesNumberKeyword(keyword, candidate string) bool {
	key := number.MatchKey(keyword)
	if key == "" || candidate == "" {
		return false
	}
	if number.MatchesIdentifier(keyword, candidate) {
		return true
	}
	if digitsRe.MatchString(keyword) {
		// Numeric FC2 queries: 2812904 <-> FC2-2812904 / FC2-PPV-2812904.
		if m := fc2NumericRe.FindStringSubmatch(strings.ToUpper(candidate)); len(m) == 2 {
			return m[1] == strings.TrimLeft(key, "0")
		}
	}
	return false
}

// extractCodeTokens returns all normalized movie-code candidates in a string.
func extractCodeTokens(s string) []string {
	var out []string
	for _, m := range codeTokenRe.FindAllStringSubmatch(s, -1) {
		code := canonicalCode(m[1])
		if code != "" && !digitsRe.MatchString(code) {
			out = appendUnique(out, code)
		}
	}
	return out
}

// isRelevant implements the provider-side false-positive guard. FreeJavBT falls
// back to a popular list on no-match queries (ZZZZ-999 => 23 unrelated items),
// so every result must be justified by the keyword itself.
func isRelevant(keyword, title, code, urlCode, description string) bool {
	if number.IsIdentifierLike(keyword) || digitsRe.MatchString(keyword) {
		for _, candidate := range []string{code, urlCode} {
			if matchesNumberKeyword(keyword, candidate) {
				return true
			}
		}
		for _, token := range extractCodeTokens(title + " " + description) {
			if matchesNumberKeyword(keyword, token) {
				return true
			}
		}
		return false
	}
	// Free-text keyword (actress name, genre, title fragment): require a core
	// token to appear in the title or description, case-insensitively.
	kw := strings.ToLower(keyword)
	haystack := strings.ToLower(title + " " + description)
	if strings.Contains(haystack, kw) {
		return true
	}
	tokens := strings.FieldsFunc(kw, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == ',' || r == '、'
	})
	for _, token := range tokens {
		if len([]rune(token)) >= 2 && strings.Contains(haystack, token) {
			return true
		}
	}
	return false
}

// parseSearchResults parses the card list from GET /search?wd=... and applies
// strict relevance filtering. The first card is always a t.me advertisement
// and is skipped because its link is not a movie detail path.
func parseSearchResults(body []byte, keyword string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("FreeJavBT: parse search: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	doc.Find("div.category-page.video-list-item div.card").Each(func(_ int, card *goquery.Selection) {
		link := card.Find("div.card-body a[href]").First()
		href, ok := link.Attr("href")
		if !ok {
			return
		}
		abs := resolveURL(href)
		if !strings.Contains(abs, baseURL) {
			return
		}
		u, err := url.Parse(abs)
		if err != nil {
			return
		}
		m := detailPathRe.FindStringSubmatch(u.Path)
		if len(m) != 2 {
			return
		}
		urlCode := canonicalCode(m[1])
		code := cleanText(card.Find("h5.card-title").First().Text())
		title := cleanText(card.Find("p.card-text").First().Text())
		img := card.Find("img.lazyload").First()
		thumb := imageURL(img.AttrOr("data-src", ""))
		if thumb == "" {
			thumb = imageURL(img.AttrOr("src", ""))
		}
		if title == "" {
			title = code
		}
		numberCode := canonicalCode(code)
		if numberCode == "" {
			numberCode = urlCode
		}
		if !isRelevant(keyword, title+" "+code, numberCode, urlCode, "") {
			return
		}
		if _, exists := seen[numberCode]; exists {
			return
		}
		dateText := cleanText(card.Find("span.text-muted").First().Text())
		result := &model.MovieSearchResult{
			ID:       numberCode,
			Number:   numberCode,
			Title:    title,
			Provider: Name,
			Homepage: baseURL + "/" + urlCode,
			ThumbURL: thumb,
			CoverURL: thumb,
		}
		// The card date is the site's release date (matches detail page 日期).
		if dm := dateRe.FindStringSubmatch(dateText); dm != nil {
			result.ReleaseDate = parser.ParseDate(dm[0])
		}
		if !result.IsValid() {
			return
		}
		seen[numberCode] = struct{}{}
		results = append(results, result)
	})
	return results, nil
}

// parseDetail parses a FreeJavBT detail page. Summary is intentionally empty:
// meta[description] is a templated field concatenation rather than a synopsis.
// ReleaseDate is filled from the explicit "日期：" metadata field, which is the
// title's release date (verified against ABP-177 = 2014-08-01).
func parseDetail(body []byte, id, rawURL string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("FreeJavBT: parse detail: %w", err)
	}
	// Prefer the specific og:title over the site-wide fallback "JAV目錄大全".
	ogTitle := cleanText(doc.Find(`meta[property="og:title"]`).First().AttrOr("content", ""))
	h1 := cleanText(doc.Find("h1.text-white").First().Text())
	for _, suffix := range []string{"免費AV在線看", "無料で見る"} {
		if strings.HasSuffix(h1, suffix) {
			h1 = cleanText(strings.TrimSuffix(h1, suffix))
		}
	}
	title := h1
	if title == "" || title == "JAV目錄大全" || title == "JAVメニュー" {
		title = ogTitle
	}
	code := ""
	codePart := ""
	release := ""
	cover := ""
	genres := make([]string, 0)
	actors := make([]string, 0)
	doc.Find("div.single-video-info div.single-video-meta").Each(func(_ int, meta *goquery.Selection) {
		label := cleanText(meta.Find("span").First().Text())
		switch {
		case strings.HasPrefix(label, "番號"), strings.HasPrefix(label, "番号"), strings.HasPrefix(label, "品番"):
			meta.Find("a.text-danger").Each(func(_ int, a *goquery.Selection) {
				codePart = cleanText(a.Text())
			})
			meta.Find("span").EachWithBreak(func(_ int, s *goquery.Selection) bool {
				text := cleanText(s.Text())
				if strings.HasPrefix(text, "番號") || strings.HasPrefix(text, "番号") || strings.HasPrefix(text, "品番") {
					return true
				}
				codePart += text
				return false
			})
			code = canonicalCode(codePart)
		case strings.HasPrefix(label, "日期"), strings.HasPrefix(label, "発売日"), strings.HasPrefix(label, "販売日"), strings.HasPrefix(label, "公開日"):
			if dm := dateRe.FindStringSubmatch(meta.Text()); len(dm) == 1 {
				release = dm[0]
			}
		case strings.HasPrefix(label, "類別"), strings.HasPrefix(label, "ジャンル"):
			meta.Find("a.btn").Each(func(_ int, a *goquery.Selection) {
				genres = appendUnique(genres, cleanText(a.Text()))
			})
		case strings.HasPrefix(label, "女優"), strings.HasPrefix(label, "出演"):
			meta.Find("a.actress").Each(func(_ int, a *goquery.Selection) {
				actors = appendUnique(actors, cleanText(a.Text()))
			})
		}
	})
	ogImage := imageURL(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	if ogImage != "" {
		cover = ogImage
	}
	// Preview images come from the preview gallery only (never related items).
	previews := make([]string, 0)
	doc.Find("div.preview a.tile-item[href]").Each(func(_ int, a *goquery.Selection) {
		if img := imageURL(a.AttrOr("href", "")); img != "" {
			previews = appendUnique(previews, img)
		}
	})
	if cover == "" {
		poster := imageURL(doc.Find("video").First().AttrOr("poster", ""))
		cover = poster
	}
	// FC2 entries often have no og:image and no preview gallery; use a thumbnail
	// from the exact-match listing card or the page's own media thumbnail, never
	// a related-item cover, so MovieInfo.IsValid() still succeeds.
	if cover == "" {
		doc.Find("div.category-page.video-list-item div.card").EachWithBreak(func(_ int, card *goquery.Selection) bool {
			code := canonicalCode(cleanText(card.Find("h5.card-title").First().Text()))
			if !matchesNumberKeyword(id, code) {
				return true
			}
			img := card.Find("img.lazyload").First()
			cover = imageURL(img.AttrOr("data-src", ""))
			return cover == ""
		})
	}
	if cover == "" && strings.HasPrefix(strings.ToUpper(id), "FC2-") {
		doc.Find("img.lazyload[data-src]").EachWithBreak(func(_ int, img *goquery.Selection) bool {
			src := imageURL(img.AttrOr("data-src", ""))
			if strings.Contains(src, "/vod.jpg") {
				cover = src
				return false
			}
			return true
		})
	}
	if code == "" {
		code = id
	}
	if title == "" || title == "JAV目錄大全" || title == "JAVメニュー" || title == "猜你喜歡" {
		return nil, provider.ErrInfoNotFound
	}
	// Strip the leading code and the trailing site tag from the h1 title;
	// otherwise the title duplicates the number.
	title = cleanText(strings.TrimPrefix(title, code))
	if title == "" {
		title = code
	}
	info := &model.MovieInfo{
		ID:            id,
		Number:        code,
		Title:         title,
		Provider:      Name,
		Homepage:      rawURL,
		CoverURL:      cover,
		ThumbURL:      cover,
		Actors:        actors,
		Genres:        genres,
		PreviewImages: previews,
		ReleaseDate:   parser.ParseDate(release),
	}
	if !info.IsValid() {
		return nil, provider.ErrInfoNotFound
	}
	return info, nil
}

func init() {
	provider.Register(Name, New)
}
