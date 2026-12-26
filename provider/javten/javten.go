// Package javten implements metadata scraping for JavTen (the original FC2HUB
// domain at https://javten.com), which hosts FC2-PPV videos.
package javten

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/flaresolverr"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider      = (*JavTen)(nil)
	_ provider.MovieSearcher      = (*JavTen)(nil)
	_ provider.FlareSolverrSetter = (*JavTen)(nil)
)

const (
	Name     = "JavTen"
	Priority = 1000 - 4

	baseURL    = "https://javten.com"
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	cacheTTL   = 12 * time.Minute
	maxEntries = 64
)

var (
	// The URL holds two numbers: /video/<article-id>/id<FC2-number>/<slug>.
	// Only the id<FC2-number> part identifies the FC2 video.
	videoPathRe  = regexp.MustCompile(`(?i)/video/\d+/id(\d+)(?:[/?#]|$)`)
	fc2DigitsRe  = regexp.MustCompile(`^(?i)(?:FC2(?:[-_\s]?PPV)?[-_\s]?)?(\d+)$`)
	dualIDRe     = regexp.MustCompile(`^(\d+)-(\d+)$`)
	fc2NumberRe  = regexp.MustCompile(`(?i)FC2[-_\s]?PPV[-_\s]?(\d+)`)
	dateOnlyRe   = regexp.MustCompile(`^\d{4}[-/]\d{1,2}[-/]\d{1,2}`)
	previewHosts = []string{"storage", "contents-thumbnail"}
)

type cacheEntry struct {
	finalURL string
	body     []byte
	status   int
	at       time.Time
}

// JavTen provides FC2-PPV metadata from javten.com.
type JavTen struct {
	*scraper.Scraper

	mu          sync.Mutex
	flareClient *flaresolverr.Client
	cache       map[string]cacheEntry
}

func New() *JavTen {
	return &JavTen{
		Scraper: scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Japanese),
		cache:   make(map[string]cacheEntry),
	}
}

func (p *JavTen) SetFlareSolverr(endpoint string) error {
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

// NormalizeMovieID accepts a pure FC2 number, FC2-2812904, FC2-PPV-2812904,
// a legacy "<article>-<fc2>" dual ID, or a full movie URL, and returns the
// pure FC2 number.
func (p *JavTen) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if m := fc2DigitsRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	if u, err := url.Parse(id); err == nil && (u.Scheme == "http" || u.Scheme == "https") && isSiteHost(u.Hostname()) {
		if m := videoPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
			return m[1]
		}
	}
	if m := dualIDRe.FindStringSubmatch(id); len(m) == 3 {
		return m[2]
	}
	if m := fc2NumberRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	return ""
}

func (p *JavTen) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if num := fc2DigitsRe.FindStringSubmatch(keyword); len(num) == 2 {
		return num[1]
	}
	return ""
}

func (p *JavTen) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if (u.Scheme != "http" && u.Scheme != "https") || !isSiteHost(u.Hostname()) {
		return "", provider.ErrInvalidURL
	}
	if m := videoPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return m[1], nil
	}
	return "", provider.ErrInvalidURL
}

func isSiteHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return host == "javten.com" || host == "www.javten.com"
}

func (p *JavTen) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	num := p.NormalizeMovieID(id)
	if num == "" {
		return nil, provider.ErrInvalidID
	}
	// Search by pure FC2 number redirects to the canonical detail page; the
	// strict equality check in parseSearchResults rejects false positives.
	results, err := p.SearchMovie(num)
	if err != nil {
		return nil, err
	}
	for _, result := range results {
		if result.ID == num {
			return p.GetMovieInfoByURL(result.Homepage)
		}
	}
	return nil, provider.ErrInfoNotFound
}

func (p *JavTen) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	finalURL, body, status, err := p.fetch(ctx, rawURL)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	if finalURL == "" {
		finalURL = rawURL
	}
	return parseDetail(body, id, finalURL)
}

func (p *JavTen) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	// Strict FC2-only guard. The source redirects "ZZZZ-999" to "FC2-PPV-999"
	// (tail-number false positive), so letters must never be sent to search.
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInfoNotFound
	}
	target := fmt.Sprintf("%s/search?kw=%s", baseURL, url.QueryEscape(kw))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	finalURL, body, status, err := p.fetch(ctx, target)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	if finalURL == "" {
		finalURL = target
	}
	return parseSearchResults(body, finalURL, kw)
}

// fetch serializes requests and keeps a small TTL-bounded cache of successful
// HTML responses. Direct requests are tried first as a cheap probe (they are
// always 403 CF on this site), then a stateless FlareSolverr request.get is
// used. No sessions.create / no custom UA is ever sent to FlareSolverr.
func (p *JavTen) fetch(ctx context.Context, target string) (finalURL string, body []byte, status int, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if entry, ok := p.cache[target]; ok && time.Since(entry.at) < cacheTTL {
		return entry.finalURL, entry.body, entry.status, nil
	}

	if dFinal, dBody, dStatus, dErr := p.fetchDirect(ctx, target); dErr == nil && dStatus == http.StatusOK && !isChallengePage(dBody) {
		p.storeCache(target, dFinal, dBody, dStatus)
		return dFinal, dBody, dStatus, nil
	} else if dErr == nil && dStatus == http.StatusNotFound {
		return dFinal, dBody, dStatus, nil
	}
	if p.flareClient == nil {
		return "", nil, 0, fmt.Errorf("%s: Cloudflare blocked the direct request, FlareSolverr is required", Name)
	}

	headers := make(http.Header)
	headers.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	sol, serr := p.flareClient.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
		Headers:       headers,
		WaitInSeconds: 4,
	})
	if serr != nil {
		return "", nil, 0, fmt.Errorf("%s: FlareSolverr request failed: %w", Name, serr)
	}
	b := []byte(sol.Body)
	if sol.Status == http.StatusNotFound {
		return sol.URL, b, sol.Status, nil
	}
	if sol.Status != http.StatusOK || isChallengePage(b) || len(b) < 10000 {
		return "", nil, sol.Status, fmt.Errorf("%s: FlareSolverr did not clear the challenge (status %d, %d bytes)", Name, sol.Status, len(b))
	}
	p.storeCache(target, sol.URL, b, sol.Status)
	return sol.URL, b, sol.Status, nil
}

func (p *JavTen) fetchDirect(ctx context.Context, target string) (string, []byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", nil, 0, fmt.Errorf("%s: create request: %w", Name, err)
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, 0, fmt.Errorf("%s: direct request failed: %w", Name, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable ||
		(resp.StatusCode >= 520 && resp.StatusCode <= 527) || isChallengePage(body) {
		return resp.Request.URL.String(), body, resp.StatusCode,
			fmt.Errorf("%s: Cloudflare verification blocked the direct request", Name)
	}
	return resp.Request.URL.String(), body, resp.StatusCode, nil
}

func (p *JavTen) storeCache(target, finalURL string, body []byte, status int) {
	if p.cache == nil {
		p.cache = make(map[string]cacheEntry)
	}
	if len(p.cache) >= maxEntries {
		for k := range p.cache {
			delete(p.cache, k)
			if len(p.cache) <= maxEntries/2 {
				break
			}
		}
	}
	p.cache[target] = cacheEntry{finalURL: finalURL, body: body, status: status, at: time.Now()}
}

func isChallengePage(body []byte) bool {
	if len(body) > 20000 {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "just a moment") ||
		strings.Contains(lower, "checking your browser") ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "__cf_chl_") ||
		strings.Contains(lower, `<title>attention required! | cloudflare</title>`)
}

// parseSearchResults handles both the direct 302 redirect to a detail page and
// the 200 empty search page. It never trusts the source's tail-number match.
func parseSearchResults(body []byte, finalURL, kw string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse search response: %w", Name, err)
	}
	// Pure numeric query redirects straight to the detail page.
	if u, err := url.Parse(finalURL); err == nil {
		if m := videoPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
			if m[1] != kw {
				return nil, provider.ErrInfoNotFound
			}
			info, err := parseDetail(body, kw, finalURL)
			if err != nil {
				return nil, err
			}
			return []*model.MovieSearchResult{info.ToSearchResult()}, nil
		}
	}
	// Also accept a canonical URL inside the HTML if the caller passed a
	// search URL that did not redirect (e.g. via a proxy).
	if canonical := strings.TrimSpace(doc.Find(`link[rel="canonical"]`).First().AttrOr("href", "")); canonical != "" {
		if u, err := url.Parse(canonical); err == nil {
			if m := videoPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
				if m[1] != kw {
					return nil, provider.ErrInfoNotFound
				}
				info, err := parseDetail(body, kw, resolveURL(canonical))
				if err != nil {
					return nil, err
				}
				return []*model.MovieSearchResult{info.ToSearchResult()}, nil
			}
		}
	}
	// Fallback: explicit FC2-PPV-... result cards (never sidebar noise).
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	doc.Find(`a[href*="/video/"]`).Each(func(_ int, a *goquery.Selection) {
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
		if len(m) != 2 || m[1] != kw {
			return
		}
		if _, exists := seen[kw]; exists {
			return
		}
		title := cleanText(a.Find("h4, h5, .card-title").First().Text())
		if title == "" {
			title = cleanText(a.AttrOr("title", ""))
		}
		if title == "" {
			title = cleanText(a.Text())
		}
		cover := cleanURL(a.Find("img").First().AttrOr("src", ""))
		if cover == "" {
			cover = cleanURL(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
		}
		title = cleanTitle(title)
		if title == "" || cover == "" {
			return
		}
		seen[kw] = struct{}{}
		result := &model.MovieSearchResult{
			ID:       kw,
			Number:   "FC2-" + kw,
			Title:    title,
			Provider: Name,
			Homepage: abs,
			ThumbURL: cover,
			CoverURL: cover,
		}
		if result.IsValid() {
			results = append(results, result)
		}
	})
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

type ldMovie struct {
	raw             []byte
	Type            string          `json:"@type"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Image           json.RawMessage `json:"image"`
	Identifier      json.RawMessage `json:"identifier"`
	DatePublished   string          `json:"datePublished"`
	Duration        string          `json:"duration"`
	Genre           json.RawMessage `json:"genre"`
	Actor           json.RawMessage `json:"actor"`
	Director        json.RawMessage `json:"director"`
	AggregateRating *struct {
		RatingValue float64 `json:"ratingValue"`
	} `json:"aggregateRating"`
}

func parseDetail(body []byte, id, homepage string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse detail response: %w", Name, err)
	}
	if isChallengePage(body) {
		return nil, fmt.Errorf("%s: Cloudflare challenge page returned", Name)
	}

	var movie *ldMovie
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		raw := []byte(s.Text())
		var candidate ldMovie
		if json.Unmarshal(raw, &candidate) == nil {
			candidate.raw = raw
			if strings.EqualFold(candidate.Type, "Movie") || candidate.isMovieGraph() {
				movie = &candidate
				return false
			}
		}
		return true
	})

	// Prefer the original Japanese title from JSON-LD Movie.name over the
	// machine-translated h1.card-text.fc2-title.
	title := ""
	if movie != nil {
		title = cleanTitle(movie.Name)
	}
	if title == "" {
		title = cleanTitle(doc.Find("h1.card-text.fc2-title").First().Text())
	}
	if title == "" {
		title = cleanTitle(doc.Find(`meta[property="og:title"]`).First().AttrOr("content", ""))
	}
	if title == "" {
		title = cleanTitle(doc.Find("title").First().Text())
	}
	title = strings.TrimSuffix(title, " - JAVten.com")
	if title == "" {
		return nil, provider.ErrInfoNotFound
	}

	cover := pickImage(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	if movie != nil {
		if v := pickImage(rawString(movie.Image)); v != "" {
			cover = v
		}
	}
	if cover == "" {
		cover = pickImage(doc.Find(`meta[name="twitter:image"]`).First().AttrOr("content", ""))
	}
	if cover == "" {
		// Some low-numbered paid-article entries use a noimage placeholder in
		// og:image but embed a real cover in the article body.
		doc.Find("div.col.des img[src]").EachWithBreak(func(_ int, img *goquery.Selection) bool {
			if v := pickImage(img.AttrOr("src", "")); v != "" {
				cover = v
				return false
			}
			return true
		})
	}

	// Full author description lives in div.col.des; JSON-LD description is
	// truncated (~66 chars) and og:description is only a metadata line.
	summary := cleanDescription(doc.Find("div.col.des").First().Text())
	if summary == "" && movie != nil {
		summary = cleanDescription(movie.Description)
	}

	genres := make([]string, 0)
	if movie != nil {
		for _, g := range rawStrings(movie.Genre) {
			genres = appendUnique(genres, g)
		}
	}
	if len(genres) == 0 {
		for _, g := range strings.Split(doc.Find(`meta[name="keywords"]`).First().AttrOr("content", ""), ",") {
			genres = appendUnique(genres, g)
		}
	}
	if len(genres) == 0 {
		doc.Find("p.card-text a[href*='/tag/']").Each(func(_ int, a *goquery.Selection) {
			genres = appendUnique(genres, a.Text())
		})
	}

	release := ""
	if movie != nil {
		release = dateOnlyRe.FindString(movie.DatePublished)
	}
	if release == "" {
		release = dateOnlyRe.FindString(doc.Find(`meta[property="videos:published_time"]`).First().AttrOr("content", ""))
	}

	director := ""
	if movie != nil {
		director = cleanText(rawString(movie.Director))
	}
	if director == "" {
		director = cleanText(doc.Find(`meta[name="description"]`).First().AttrOr("content", ""))
		if i := strings.Index(director, "By "); i >= 0 {
			director = strings.TrimSpace(strings.SplitN(director[i+3:], "|", 2)[0])
		} else {
			director = ""
		}
	}

	score := 0.0
	if movie != nil && movie.AggregateRating != nil {
		score = movie.AggregateRating.RatingValue
	}

	previews := make([]string, 0)
	doc.Find(`a[data-fancybox="gallery"][href]`).Each(func(_ int, a *goquery.Selection) {
		href := cleanURL(a.AttrOr("href", ""))
		if href != "" && isPreviewImage(href) {
			previews = appendUnique(previews, href)
		}
	})

	// Validate the detail page's FC2 number against the requested ID.
	if num := extractDetailID(doc, movie); num != "" && id != "" && num != id {
		return nil, provider.ErrInfoNotFound
	}
	if homepage == "" {
		homepage = doc.Find(`link[rel="canonical"]`).First().AttrOr("href", "")
	}

	info := &model.MovieInfo{
		ID:            id,
		Number:        "FC2-" + id,
		Title:         title,
		Summary:       summary,
		Provider:      Name,
		Homepage:      resolveURL(homepage),
		Director:      director,
		CoverURL:      cover,
		ThumbURL:      cover,
		PreviewImages: previews,
		Genres:        genres,
		Score:         score,
		ReleaseDate:   parser.ParseDate(release),
		Actors:        []string{},
	}
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func (m *ldMovie) isMovieGraph() bool {
	var graph struct {
		Graph []struct {
			Type string `json:"@type"`
		} `json:"@graph"`
	}
	if json.Unmarshal([]byte(m.raw), &graph) == nil {
		for _, item := range graph.Graph {
			if strings.EqualFold(item.Type, "Movie") {
				return true
			}
		}
	}
	return false
}

func extractDetailID(doc *goquery.Document, movie *ldMovie) string {
	if text := cleanText(doc.Find("h1.card-title.fc2-id").First().Text()); text != "" {
		if m := fc2NumberRe.FindStringSubmatch(text); len(m) == 2 {
			return m[1]
		}
	}
	if movie != nil {
		for _, s := range rawStrings(movie.Identifier) {
			if m := fc2NumberRe.FindStringSubmatch(s); len(m) == 2 {
				return m[1]
			}
		}
	}
	return ""
}

func rawString(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return strings.TrimSpace(html.UnescapeString(one))
	}
	return ""
}

func rawStrings(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{html.UnescapeString(one)}
	}
	var many []json.RawMessage
	if json.Unmarshal(raw, &many) == nil {
		out := make([]string, 0, len(many))
		for _, item := range many {
			var str string
			if json.Unmarshal(item, &str) == nil {
				if str = strings.TrimSpace(html.UnescapeString(str)); str != "" {
					out = append(out, str)
				}
			} else {
				var obj struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(item, &obj) == nil && strings.TrimSpace(obj.Name) != "" {
					out = append(out, obj.Name)
				}
			}
		}
		return out
	}
	return nil
}

func pickImage(raw string) string {
	raw = cleanURL(raw)
	if raw == "" || strings.Contains(raw, "noimage") || strings.Contains(raw, "no-thumbnail") {
		return ""
	}
	return raw
}

func isPreviewImage(raw string) bool {
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "noimage") || strings.Contains(lower, "no-thumbnail") {
		return false
	}
	for _, host := range previewHosts {
		if strings.Contains(lower, host) {
			return true
		}
	}
	return false
}

func cleanURL(raw string) string {
	raw = strings.TrimSpace(html.UnescapeString(raw))
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	return resolveURL(raw)
}

func resolveURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.IsAbs() {
		// FC2 image og:image is often http://; upgrade to https://.
		if strings.EqualFold(u.Scheme, "http") {
			u.Scheme = "https"
		}
		return u.String()
	}
	base, _ := url.Parse(baseURL + "/")
	return base.ResolveReference(u).String()
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(strings.TrimSpace(s))), " ")
}

func cleanTitle(s string) string {
	return cleanText(fc2NumberRe.ReplaceAllString(cleanText(s), ""))
}

// cleanDescription strips HTML tags (goquery.Text already does this), HTML
// entities, and redundant blank lines while preserving paragraph breaks.
func cleanDescription(s string) string {
	s = html.UnescapeString(strings.TrimSpace(s))
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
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

func init() {
	provider.Register(Name, New)
}
