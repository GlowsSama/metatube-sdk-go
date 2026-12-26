// Package xchina implements a movie provider for https://xchina.co (小黄书),
// restricted to its JAV video channel (/video-category/jav, /video/<hex>).
//
// The site blocks direct connections with a Cloudflare IP-level 403, so a
// stateless FlareSolverr endpoint is required. All calls use request.get with
// no session and no custom User-Agent.
package xchina

import (
	"bytes"
	"context"
	"encoding/json"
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
	_ provider.MovieProvider      = (*XChina)(nil)
	_ provider.MovieSearcher      = (*XChina)(nil)
	_ provider.FlareSolverrSetter = (*XChina)(nil)
)

const (
	Name     = "XChina"
	Priority = 1000 - 25
)

var (
	baseURL     = "https://xchina.co"
	allowedHost = "xchina.co"
)

const (
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	cacheTTL   = 12 * time.Minute
	cacheLimit = 128
)

var (
	// Detail URLs are https://xchina.co/video/<13 lowercase hex chars>.
	videoPathRe = regexp.MustCompile(`(?i)^/video/([0-9a-f]{13})/?$`)
	hexIDRe     = regexp.MustCompile(`(?i)^[0-9a-f]{13}$`)
	// JAV number token, e.g. FSDSS-408, IPX001, MIDE-636, FC2-PPV-2812904.
	codeTokenRe = regexp.MustCompile(`(?i)\b(FC2[-_ ]?(?:PPV[-_ ]?)?\d{4,}|[A-Z]{1,6}[-_ ]?\d{2,}(?:[-_ ]?\d+)?)\b`)
	digitsRe    = regexp.MustCompile(`^\d+$`)
	dateRe      = regexp.MustCompile(`^\d{4}-\d{1,2}-\d{1,2}`)
)

// XChina's ID is the 12-character lowercase hex ID from /video/<hex>.
// ParseMovieIDFromURL extracts it and GetMovieInfoByID fetches
// baseURL + "/video/" + ID, so ID <-> URL is exact.
type cacheEntry struct {
	body []byte
	at   time.Time
}

type XChina struct {
	*scraper.Scraper

	mu          sync.Mutex
	flareClient *flaresolverr.Client
	cache       map[string]cacheEntry
}

func New() *XChina {
	return &XChina{
		Scraper: scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.SimplifiedChinese),
		cache:   make(map[string]cacheEntry),
	}
}

func (p *XChina) SetFlareSolverr(endpoint string) error {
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

func (p *XChina) NormalizeMovieID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if u, err := url.Parse(id); err == nil && u.Host != "" {
		if parsed, err := p.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
	}
	if hexIDRe.MatchString(id) {
		return id
	}
	return ""
}

func (p *XChina) NormalizeMovieKeyword(keyword string) string {
	return strings.ToUpper(strings.TrimSpace(keyword))
}

func (p *XChina) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", provider.ErrInvalidURL
	}
	if !strings.EqualFold(u.Hostname(), allowedHost) {
		return "", provider.ErrInvalidURL
	}
	m := videoPathRe.FindStringSubmatch(u.Path)
	if len(m) != 2 {
		return "", provider.ErrInvalidURL
	}
	return strings.ToLower(m[1]), nil
}

func (p *XChina) detailURL(id string) string {
	return baseURL + "/video/" + id
}

func (p *XChina) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	normalized := p.NormalizeMovieID(id)
	if normalized == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(p.detailURL(normalized))
}

func (p *XChina) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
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
		return nil, provider.ErrInfoNotFound
	}
	return info, err
}

func (p *XChina) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	// GET /search?q=<keyword>&type=video limits results to the video channel;
	// every candidate must additionally belong to /video/<hex> and carry a
	// strictly matching JAV code (identifier queries) or keyword in its title.
	target := fmt.Sprintf("%s/search?q=%s&type=video", baseURL, url.QueryEscape(kw))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	body, status, err := p.fetch(ctx, target)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	results, err := parseSearchResults(body, kw)
	if err != nil {
		return nil, err
	}
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func (p *XChina) fetch(ctx context.Context, target string) ([]byte, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Search results vary; cache detail pages only.
	isSearch := strings.Contains(target, "/search?")
	if !isSearch {
		if entry, ok := p.cache[target]; ok && time.Since(entry.at) < cacheTTL {
			return entry.body, http.StatusOK, nil
		}
	}

	// Try a cheap direct request first; xchina.co normally returns Cloudflare
	// 403 for server IPs, so fall back to stateless FlareSolverr request.get.
	directBody, directStatus, directErr := p.fetchDirect(ctx, target)
	if directErr == nil && directStatus == http.StatusOK && !isChallengePage(directBody) {
		if !isSearch {
			p.storeCache(target, directBody)
		}
		return directBody, directStatus, nil
	}
	if directStatus == http.StatusNotFound {
		return directBody, directStatus, nil
	}
	if p.flareClient == nil {
		return nil, 0, fmt.Errorf("XChina: direct fetch blocked (status %d); FlareSolverr is required (call SetFlareSolverr)", directStatus)
	}
	headers := make(http.Header)
	headers.Set("Accept-Language", "zh-CN,zh;q=0.9")
	sol, err := p.flareClient.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
		Headers:       headers,
		WaitInSeconds: 2,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("XChina: FlareSolverr fetch failed: %w", err)
	}
	resolved := []byte(sol.Body)
	if sol.Status == http.StatusNotFound {
		return resolved, sol.Status, nil
	}
	if sol.Status != http.StatusOK || isChallengePage(resolved) {
		return nil, sol.Status, fmt.Errorf("XChina: FlareSolverr returned status %d (challenge not cleared)", sol.Status)
	}
	if !isSearch {
		p.storeCache(target, resolved)
	}
	return resolved, sol.Status, nil
}

func (p *XChina) storeCache(key string, body []byte) {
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

func (p *XChina) fetchDirect(ctx context.Context, target string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return body, resp.StatusCode, nil
}

func isChallengePage(body []byte) bool {
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "<title>just a moment...</title>") ||
		strings.Contains(lower, "sorry, you have been blocked") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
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
	resolved := resolveURL(raw)
	lower := strings.ToLower(resolved)
	for _, bad := range []string{"favicon", "placeholder", "loading", "/logo."} {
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

// isRelevant enforces exact normalized code equality for identifier queries
// and core-token presence for free-text queries.
func isRelevant(keyword, title, code string) bool {
	if number.IsIdentifierLike(keyword) || digitsRe.MatchString(keyword) {
		key := number.MatchKey(keyword)
		for _, candidate := range append([]string{code}, extractCodes(title)...) {
			if number.MatchesIdentifier(keyword, candidate) {
				return true
			}
			if digitsRe.MatchString(keyword) {
				if m := regexp.MustCompile(`^(?:FC2(?:-?PPV)?)?-?(\d+)$`).FindStringSubmatch(strings.ToUpper(candidate)); len(m) == 2 {
					if m[1] == strings.TrimLeft(key, "0") {
						return true
					}
				}
			}
		}
		return false
	}
	kw := strings.ToLower(keyword)
	haystack := strings.ToLower(title + " " + code)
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

// parseSearchResults parses video cards from /search?q=...&type=video and
// /video-category/jav. The JAV number is shown in a cover-pill (e.g.
// "FSDSS-408") and is strictly checked against the query.
func parseSearchResults(body []byte, keyword string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("XChina: parse search: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	doc.Find(`a[href^="/video/"]`).Each(func(_ int, a *goquery.Selection) {
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		abs := resolveURL(href)
		u, err := url.Parse(abs)
		if err != nil {
			return
		}
		m := videoPathRe.FindStringSubmatch(u.Path)
		if len(m) != 2 {
			return
		}
		id := strings.ToLower(m[1])
		img := a.Find("img").First()
		cover := imageURL(img.AttrOr("src", ""))
		if cover == "" {
			cover = fmt.Sprintf("https://r2.xchina.download/cover/%s.webp", id)
		}
		// Cover pills carry the JAV code (e.g. FSDSS-408) and "有码"/duration.
		pillCodes := make([]string, 0)
		a.Find("span.cover-pill").Each(func(_ int, pill *goquery.Selection) {
			for _, c := range extractCodes(pill.Text()) {
				pillCodes = appendUnique(pillCodes, c)
			}
		})
		title := cleanText(a.Find("span.line-clamp-2").First().Text())
		if title == "" {
			title = cleanText(img.AttrOr("alt", ""))
		}
		code := ""
		if len(pillCodes) > 0 {
			code = pillCodes[0]
		} else {
			for _, c := range extractCodes(title) {
				code = c
				break
			}
		}
		if !isRelevant(keyword, title, code) {
			return
		}
		if number.IsIdentifierLike(keyword) || digitsRe.MatchString(keyword) {
			// Only JAV videos with a real number are valid candidates.
			if code == "" {
				return
			}
			title = cleanText(title + " " + code)
		}
		if _, exists := seen[id]; exists {
			return
		}
		result := &model.MovieSearchResult{
			ID:       id,
			Number:   code,
			Title:    title,
			Provider: Name,
			Homepage: baseURL + "/video/" + id,
			CoverURL: cover,
			ThumbURL: cover,
		}
		if !result.IsValid() {
			return
		}
		seen[id] = struct{}{}
		results = append(results, result)
	})
	return results, nil
}

type ldVideoObject struct {
	Type          string          `json:"@type"`
	Identifier    string          `json:"identifier"`
	Name          string          `json:"name"`
	ThumbnailURL  string          `json:"thumbnailUrl"`
	UploadDate    string          `json:"uploadDate"`
	DatePublished string          `json:"datePublished"`
	Description   string          `json:"description"`
	Actor         json.RawMessage `json:"actor"`
}

// parseDetail builds a MovieInfo from a /video/<hex> page.
//
// ReleaseDate uses JSON-LD datePublished ONLY when it is corroborated by the
// visible release-date link on a JAV page (e.g. FSDSS-408 -> 2022-05-12, the
// real FALENO release date). uploadDate is the site's upload timestamp and is
// never used as a release date.
func parseDetail(body []byte, id, rawURL string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("XChina: parse detail: %w", err)
	}
	var ld ldVideoObject
	foundLD := false
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if json.Unmarshal([]byte(s.Text()), &ld) == nil && strings.EqualFold(ld.Type, "VideoObject") {
			foundLD = true
			return false
		}
		return true
	})
	if !foundLD {
		return nil, provider.ErrInfoNotFound
	}

	title := cleanText(doc.Find("h1").First().Text())
	// The movie code appears in a dedicated <span> at the end of <h1>.
	codes := extractCodes(title)
	if len(codes) == 0 {
		codes = extractCodes(ld.Name)
	}
	if len(codes) == 0 {
		// Non-JAV / uncoded video: not a JAV movie candidate.
		return nil, provider.ErrInfoNotFound
	}
	code := codes[0]
	title = cleanText(strings.TrimSuffix(title, code))
	if title == "" {
		title = cleanText(ld.Name)
	}

	cover := imageURL(ld.ThumbnailURL)
	if cover == "" {
		cover = imageURL(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	}
	previews := make([]string, 0)
	doc.Find("#xv-screenshot img[src]").Each(func(_ int, img *goquery.Selection) {
		if u := imageURL(img.AttrOr("src", "")); u != "" {
			previews = appendUnique(previews, u)
		}
	})

	actors := make([]string, 0)
	var actorList []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(ld.Actor, &actorList) == nil {
		for _, a := range actorList {
			actors = appendUnique(actors, a.Name)
		}
	}
	if len(actors) == 0 {
		doc.Find(`a[href^="/actor/"]`).Each(func(_ int, a *goquery.Selection) {
			actors = appendUnique(actors, a.Text())
		})
	}

	// Genres: only the explicit "#"-prefixed tag chips inside the detail card;
	// navigation items, breadcrumbs and /video-tag/reduced are excluded.
	genres := make([]string, 0)
	doc.Find("div.card span.chip").Each(func(_ int, chip *goquery.Selection) {
		t := cleanText(chip.Text())
		if strings.HasPrefix(t, "#") && len(t) > 1 {
			genres = appendUnique(genres, strings.TrimPrefix(t, "#"))
		}
	})

	// Summary: JSON-LD description is a templated upload blurb, not a synopsis.
	// The site has no independent plot summary, so leave Summary empty.
	// datePublished is the real JAV release date only when the visible
	// release-date link shows the same YYYY-MM-DD (FSDSS-408: 2022-05-12).
	visibleDate := ""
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
	}
	if dm := dateRe.FindStringSubmatch(ld.DatePublished); len(dm) == 1 {
		doc.Find(`a[href^="/search?q="]`).EachWithBreak(func(_ int, a *goquery.Selection) bool {
			if aDate := dateRe.FindStringSubmatch(cleanText(a.Text())); len(aDate) == 1 {
				visibleDate = aDate[0]
				return false
			}
			return true
		})
		if visibleDate == dm[0] {
			info.ReleaseDate = parser.ParseDate(dm[0])
		}
	}
	if !info.IsValid() {
		return nil, provider.ErrInfoNotFound
	}
	return info, nil
}

func init() {
	provider.Register(Name, New)
}
