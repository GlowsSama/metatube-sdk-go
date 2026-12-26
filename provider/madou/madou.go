// Package madou implements the Madou Club (https://madou.club) movie provider.
//
// Madou Club is a Simplified Chinese WordPress video site for domestic adult
// films (different from madouqu.com). It has no standard JAV number system;
// real codes like "MD0329" appear at the start of titles and URL slugs.
// The site ID is the URL slug (percent-encoded Chinese included), while the
// Number is the canonical uppercase code extracted from the title/slug, or
// falls back to the slug for entries without any code.
package madou

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*Madou)(nil)
	_ provider.MovieSearcher = (*Madou)(nil)
)

const (
	Name     = "Madou"
	Priority = 1000 - 30

	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	requestMax = 6 << 20 // 6 MiB
)

// URLs are vars so offline tests can point them at a local fixture server.
var (
	baseURL   = "https://madou.club"
	searchURL = baseURL + "/?s=%s"
)

var (
	entryLinkRe        = regexp.MustCompile(`^/([^/]+)\.html/?$`)
	codePrefixRe       = regexp.MustCompile(`(?i)^([A-Z]{2,6}\d{2,5}(?:-\d{1,3})?)`)
	searchCodePrefixRe = regexp.MustCompile(`(?i)^([A-Z]{2,6})-?(\d{2,5}(?:-\d{1,3})?)`)
	slugCodeRe         = regexp.MustCompile(`(?i)^([a-z]{2,6}\d{2,5}(?:-\d{1,3})?)(?:-|$)`)
	shareImageRe       = regexp.MustCompile(`shareimage\s*:\s*('[^']*'|"[^"]*")`)
	notFoundTitle      = "404 . Not Found"
	thumbnailStub      = "/showcase/img/thumb.png"
	// Site / navigation tags that are not useful genre descriptors.
	skipGenres = map[string]struct{}{
		"麻豆":   {},
		"麻豆社":  {},
		"无码":   {},
		"国产":   {},
		"热门":   {},
		"推荐":   {},
		"原创":   {},
		"中文字幕": {},
	}
)

type Madou struct {
	*scraper.Scraper
	httpClient *http.Client
}

func New() *Madou {
	return &Madou{
		Scraper:    scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Chinese),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (p *Madou) SetRequestTimeout(timeout time.Duration) {
	p.Scraper.SetRequestTimeout(timeout)
	p.httpClient.Timeout = timeout
}

// NormalizeMovieID keeps the raw URL slug (un-escaped) as the canonical ID so
// GetMovieInfoByID and ParseMovieIDFromURL round-trip exactly.
func (p *Madou) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if strings.Contains(id, "://") {
		if parsed, err := p.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
		return ""
	}
	id = strings.TrimPrefix(strings.TrimPrefix(id, baseURL), "/")
	id = strings.TrimSuffix(id, ".html")
	id = strings.Trim(id, "/")
	if unescaped, err := url.PathUnescape(id); err == nil {
		id = unescaped
	}
	return id
}

func (p *Madou) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", provider.ErrInvalidURL
	}
	ss := entryLinkRe.FindStringSubmatch(u.EscapedPath())
	if len(ss) != 2 {
		return "", provider.ErrInvalidURL
	}
	slug, err := url.PathUnescape(ss[1])
	if err != nil || slug == "" {
		return "", provider.ErrInvalidURL
	}
	return slug, nil
}

// canonicalURL rebuilds the detail URL from the raw slug, preserving percent
// encoding for Chinese characters and keeping URL<->ID round-trip consistent.
func canonicalURL(id string) string {
	escaped := (&url.URL{Path: "/" + id + ".html"}).EscapedPath()
	return baseURL + escaped
}

// NormalizeCode turns a code such as "MD0329" into "MD-0329" and uppercases it.
func NormalizeCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if ss := regexp.MustCompile(`^([A-Z]{2,6})(\d{2,5})(?:-(\d{1,3}))?$`).FindStringSubmatch(s); len(ss) >= 3 {
		if ss[3] != "" {
			return ss[1] + "-" + ss[2] + "-" + ss[3]
		}
		return ss[1] + "-" + ss[2]
	}
	return s
}

// codeFromTitle extracts a reliable domestic code prefix from the title.
func codeFromTitle(title string) string {
	if ss := codePrefixRe.FindStringSubmatch(strings.TrimSpace(title)); len(ss) == 2 {
		return NormalizeCode(ss[1])
	}
	return ""
}

// codeFromSlug extracts a code prefix from the URL slug.
func codeFromSlug(slug string) string {
	if ss := slugCodeRe.FindStringSubmatch(strings.TrimSpace(slug)); len(ss) == 2 {
		return NormalizeCode(ss[1])
	}
	return ""
}

func (p *Madou) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = p.NormalizeMovieID(id)
	if id == "" || strings.ContainsAny(id, "/?#") {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(canonicalURL(id))
}

func (p *Madou) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	homepage := canonicalURL(id)
	status, body, err := p.fetch(homepage)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("Madou detail returned HTTP %d for %s", status, id)
	}
	if isErrorPage(body) {
		return nil, fmt.Errorf("Madou detail returned an error page (HTTP %d)", status)
	}
	return p.parseDetail(string(body), id, homepage)
}

func (p *Madou) fetch(target string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.httpClient.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, requestMax))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func isErrorPage(body []byte) bool {
	text := string(body)
	return strings.Contains(text, "error code: 520") ||
		strings.Contains(text, "Just a moment...") ||
		strings.Contains(text, "<title>502 Bad Gateway") ||
		strings.Contains(text, "HTTP 503") ||
		notFoundTitleIn(text) && len(body) < 4*1024
}

func notFoundTitleIn(text string) bool {
	return strings.Contains(text, "<title>404") || strings.Contains(text, notFoundTitle)
}

func absoluteURL(base, href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "javascript:") || strings.Contains(href, "/showcase/img/thumb.png") {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	baseU, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return baseU.ResolveReference(u).String()
}

// extractShareImage reads the JS `shareimage : 'https://...'` variable on
// detail pages; the cover is otherwise absent from detail HTML.
func extractShareImage(pageHTML string) string {
	ss := shareImageRe.FindStringSubmatch(pageHTML)
	if len(ss) != 2 {
		return ""
	}
	unquoted, err := strconv.Unquote(ss[1])
	if err != nil {
		unquoted = strings.Trim(ss[1], `'"`)
	}
	unquoted = strings.TrimSpace(unquoted)
	if unquoted == "" || strings.Contains(unquoted, "/showcase/img/thumb.png") {
		return ""
	}
	return unquoted
}

func (p *Madou) parseDetail(pageHTML, id, homepage string) (*model.MovieInfo, error) {
	if isErrorPage([]byte(pageHTML)) {
		return nil, fmt.Errorf("Madou returned an error page for %s", id)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse Madou detail: %w", err)
	}
	title := strings.TrimSpace(doc.Find(`h1.article-title`).First().Text())
	if title == "" {
		return nil, provider.ErrInfoNotFound
	}

	code := codeFromTitle(title)
	if code == "" {
		code = codeFromSlug(id)
	}
	if code == "" {
		code = strings.ToUpper(id)
	}

	cover := extractShareImage(pageHTML)
	if cover == "" {
		cover = absoluteURL(homepage, doc.Find(`article.article-content img`).First().AttrOr("data-src", ""))
	}

	info := &model.MovieInfo{
		ID:            id,
		Number:        code,
		Title:         title,
		Provider:      Name,
		Homepage:      homepage,
		CoverURL:      cover,
		ThumbURL:      cover,
		Actors:        []string{}, // Actors and genres are mixed in .article-tags; do not guess.
		PreviewImages: []string{},
		Genres:        []string{},
	}

	// Maker from the explicit category on detail pages.
	if cat := strings.TrimSpace(doc.Find(`div.article-meta span.item-3 a`).First().Text()); cat != "" {
		info.Maker = cat
	}

	// Explicit topic tags only; skip site/navigation words.
	seen := make(map[string]struct{})
	doc.Find(`div.article-tags a`).Each(func(_ int, a *goquery.Selection) {
		tag := strings.TrimSpace(a.Text())
		if tag == "" {
			return
		}
		if _, skip := skipGenres[tag]; skip {
			return
		}
		if _, ok := seen[tag]; ok {
			return
		}
		seen[tag] = struct{}{}
		info.Genres = append(info.Genres, tag)
	})

	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func (p *Madou) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if number.IsSpecial(keyword) {
		return ""
	}
	// 站内标题普遍使用无连字符形式（如 MD0329），用紧凑番号查询命中率最高；
	// 结果匹配仍走 MatchKey（忽略连字符与前导零），不影响 MD-0329 输入匹配。
	if ss := searchCodePrefixRe.FindStringSubmatch(keyword); len(ss) == 3 {
		return strings.ToUpper(ss[1] + ss[2])
	}
	return strings.ToUpper(keyword)
}

// SearchMovie searches WordPress `?s=<keyword>` and strictly filters results:
// the site does title substring matching (e.g. "MD" returns all MD films),
// so code-like queries must match a normalized code exactly.
func (p *Madou) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, provider.ErrInvalidKeyword
	}
	target := fmt.Sprintf(searchURL, url.QueryEscape(keyword))
	status, body, err := p.fetch(target)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("Madou search returned HTTP %d", status)
	}
	if isErrorPage(body) {
		return nil, fmt.Errorf("Madou search returned an error page (HTTP %d)", status)
	}

	results := p.parseSearch(string(body), keyword)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func (p *Madou) parseSearch(pageHTML, keyword string) []*model.MovieSearchResult {
	if strings.Contains(pageHTML, notFoundTitle) {
		return nil
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil
	}
	identifier := number.IsIdentifierLike(keyword)
	normalizedCode := ""
	if ss := codePrefixRe.FindStringSubmatch(keyword); len(ss) == 2 {
		normalizedCode = NormalizeCode(ss[1])
	}
	key := number.MatchKey(keyword)
	lowerKw := strings.ToLower(strings.TrimSpace(keyword))

	var results []*model.MovieSearchResult
	seen := make(map[string]struct{})
	doc.Find(`article.excerpt`).Each(func(_ int, article *goquery.Selection) {
		link := article.Find(`a.thumbnail`).First().AttrOr("href", "")
		if link == "" {
			link = article.Find(`h2 > a`).First().AttrOr("href", "")
		}
		id, idErr := p.ParseMovieIDFromURL(absoluteURL(baseURL, link))
		if idErr != nil || id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		title := strings.TrimSpace(article.Find(`h2 > a`).First().Text())
		if title == "" {
			return
		}

		code := codeFromTitle(title)
		if code == "" {
			code = codeFromSlug(id)
		}
		if code == "" {
			code = strings.ToUpper(id)
		}

		// Strict relevance check to avoid popular/latest fallbacks.
		if identifier {
			matched := number.MatchesIdentifier(keyword, code) ||
				number.MatchesIdentifier(keyword, id) ||
				(normalizedCode != "" && normalizedCode == code) ||
				strings.Contains(number.MatchKey(title), key)
			if !matched {
				return
			}
		} else if lowerKw != "" &&
			!strings.Contains(strings.ToLower(title), lowerKw) &&
			!strings.Contains(strings.ToLower(id), lowerKw) &&
			!strings.Contains(strings.ToLower(code), lowerKw) &&
			!strings.Contains(number.MatchKey(title), key) {
			return
		}

		thumb := absoluteURL(baseURL, article.Find(`img.thumb`).First().AttrOr("data-src", ""))
		if thumb == "" {
			thumb = absoluteURL(baseURL, article.Find(`img`).First().AttrOr("data-src", ""))
		}

		seen[id] = struct{}{}
		results = append(results, &model.MovieSearchResult{
			ID:       id,
			Number:   code,
			Title:    title,
			Provider: Name,
			Homepage: canonicalURL(id),
			ThumbURL: thumb,
			CoverURL: thumb,
		})
	})
	return results
}

func init() {
	provider.Register(Name, New)
}
