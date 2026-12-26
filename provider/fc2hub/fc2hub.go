package fc2hub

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
	"github.com/metatube-community/metatube-sdk-go/provider/fc2/fc2util"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/flaresolverr"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider      = (*FC2HUB)(nil)
	_ provider.MovieSearcher      = (*FC2HUB)(nil)
	_ provider.FlareSolverrSetter = (*FC2HUB)(nil)
)

const (
	Name     = "FC2HUB"
	Priority = 1000 - 1

	baseURL    = "https://fc2hub.net"
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	sessionTTL = 10 * time.Minute
)

var (
	hubPathRe    = regexp.MustCompile(`(?i)/fc2ppv-(\d+)(?:-|/|$)`)
	legacyPathRe = regexp.MustCompile(`(?i)/video/\d+/id(\d+)`)
	legacyIDRe   = regexp.MustCompile(`^\d+-(\d+)$`)
	titlePrefix  = regexp.MustCompile(`(?i)^\s*FC2[-_\s]?PPV[-_\s]?\d+\s*`)
	ldNumberRe   = regexp.MustCompile(`(?i)FC2[-_\s]?PPV[-_\s]?(\d+)`)
	digitsRe     = regexp.MustCompile(`^\d+$`)
)

type hubCacheEntry struct {
	finalURL string
	body     []byte
	status   int
	at       time.Time
}

type FC2HUB struct {
	*scraper.Scraper

	mu          sync.Mutex
	flareClient *flaresolverr.Client
	httpClient  *http.Client
	cache       map[string]hubCacheEntry
}

func New() *FC2HUB {
	return &FC2HUB{
		Scraper:    scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Japanese),
		httpClient: &http.Client{Timeout: 15 * time.Second},
		cache:      make(map[string]hubCacheEntry),
	}
}

func (p *FC2HUB) SetFlareSolverr(endpoint string) error {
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
	p.cache = make(map[string]hubCacheEntry)
	p.mu.Unlock()
	return nil
}

func (p *FC2HUB) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if num := fc2util.ParseNumber(id); num != "" {
		return num
	}
	if u, err := url.Parse(id); err == nil {
		if m := hubPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
			return m[1]
		}
		if m := legacyPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
			return m[1]
		}
	}
	if m := legacyIDRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	if m := ldNumberRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	return ""
}

func (p *FC2HUB) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if num := p.NormalizeMovieID(keyword); num != "" {
		return num
	}
	return keyword
}

func (p *FC2HUB) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if m := hubPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return m[1], nil
	}
	if m := legacyPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return m[1], nil
	}
	if num := p.NormalizeMovieID(rawURL); num != "" {
		return num, nil
	}
	return "", provider.ErrInvalidURL
}

func (p *FC2HUB) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	num := p.NormalizeMovieID(id)
	if num == "" {
		// Last resort: treat the input as a search keyword.
		results, err := p.SearchMovie(id)
		if err != nil {
			if errors.Is(err, provider.ErrInfoNotFound) {
				return nil, provider.ErrInfoNotFound
			}
			return nil, err
		}
		if len(results) == 0 {
			return nil, provider.ErrInfoNotFound
		}
		return p.GetMovieInfoByURL(results[0].Homepage)
	}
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

func (p *FC2HUB) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, body, status, err := p.fetch(ctx, rawURL)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	return p.parseDetail(body, id, rawURL)
}

func (p *FC2HUB) fetch(ctx context.Context, target string) (finalURL string, body []byte, status int, err error) {
	// Serialize browser fetches so concurrent Emby searches cannot spawn a storm
	// of FlareSolverr browser contexts on a small NAS.
	p.mu.Lock()
	defer p.mu.Unlock()

	// Only cache detail pages; search results can vary and must never pin a
	// transient verification page into the cache.
	isSearch := strings.Contains(target, "?s=")
	if !isSearch {
		if entry, ok := p.cache[target]; ok && time.Since(entry.at) < sessionTTL {
			return entry.finalURL, entry.body, entry.status, nil
		}
	}

	if p.flareClient == nil {
		return p.fetchDirect(ctx, target)
	}

	// Cheap direct attempt first; fall back to stateless FlareSolverr request.get
	// (no persistent sessions.create browser instances left open).
	if dFinal, dBody, dStatus, dErr := p.fetchDirect(ctx, target); dErr == nil && dStatus == http.StatusOK {
		if !isSearch {
			p.storeCache(target, dFinal, dBody, dStatus)
		}
		return dFinal, dBody, dStatus, nil
	} else if dErr == nil && dStatus == http.StatusNotFound {
		// Do not burn FlareSolverr attempts on a genuine 404.
		return dFinal, dBody, dStatus, nil
	}

	headers := make(http.Header)
	headers.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	var lastErr error
	// Non-session request.get opens a fresh browser context each time, which
	// often passes FC2HUB's LiteSpeed Bot Verification without interaction.
	// Retry up to 3 times with backoff; never cache verification pages.
	for attempt, wait := range []int{4, 4, 4} {
		sol, serr := p.flareClient.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
			Headers:       headers,
			WaitInSeconds: wait,
		})
		if serr != nil {
			lastErr = serr
		} else if sol.Status == http.StatusNotFound || (!isCheckingPage([]byte(sol.Body)) && len(sol.Body) > 20000) {
			b := []byte(sol.Body)
			if sol.Status == http.StatusOK && !isSearch {
				p.storeCache(target, sol.URL, b, sol.Status)
			}
			return sol.URL, b, sol.Status, nil
		} else {
			lastErr = fmt.Errorf("browser verification page was not cleared (status %d, %d bytes)", sol.Status, len(sol.Body))
		}
		if attempt < 2 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}
	return "", nil, 0, fmt.Errorf("FC2HUB: FlareSolverr fetch failed: %v", lastErr)
}

func (p *FC2HUB) storeCache(target, finalURL string, body []byte, status int) {
	if p.cache == nil {
		p.cache = make(map[string]hubCacheEntry)
	}
	if len(p.cache) > 64 {
		for k := range p.cache {
			delete(p.cache, k)
			if len(p.cache) <= 32 {
				break
			}
		}
	}
	p.cache[target] = hubCacheEntry{finalURL: finalURL, body: body, status: status, at: time.Now()}
}

func (p *FC2HUB) fetchDirect(ctx context.Context, target string) (string, []byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", nil, 0, fmt.Errorf("FC2HUB: create request: %w", err)
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, 0, fmt.Errorf("FC2HUB: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if isCheckingPage(body) || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable {
		return resp.Request.URL.String(), body, resp.StatusCode, fmt.Errorf("FC2HUB: requires FlareSolverr (browser verification blocked the direct request)")
	}
	return resp.Request.URL.String(), body, resp.StatusCode, nil
}

func hubHeaders() http.Header {
	headers := make(http.Header)
	headers.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	headers.Set("User-Agent", chromeUA)
	return headers
}

func isCheckingPage(body []byte) bool {
	if len(body) > 20000 {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "checking your browser") ||
		strings.Contains(lower, "just a moment") ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "__cf_chl_") ||
		strings.Contains(lower, "<title>bot verification</title>") ||
		strings.Contains(lower, "lsrecaptcha-form")
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func cleanTitle(title string) string {
	title = cleanText(title)
	return cleanText(titlePrefix.ReplaceAllString(title, ""))
}

func (p *FC2HUB) parseDetail(body []byte, id, rawURL string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("FC2HUB: parse detail: %w", err)
	}
	title := cleanTitle(doc.Find(`meta[property="og:title"]`).First().AttrOr("content", ""))
	if title == "" {
		title = cleanTitle(doc.Find("h1.post-title, h1.entry-title, article h1, h1").First().Text())
	}
	if title == "" {
		return nil, provider.ErrInfoNotFound
	}
	cover := strings.TrimSpace(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	release := strings.TrimSpace(doc.Find(`meta[property="article:published_time"]`).First().AttrOr("content", ""))
	homepage := strings.TrimSpace(doc.Find(`meta[property="og:url"]`).First().AttrOr("content", ""))
	if homepage == "" {
		homepage = rawURL
	}

	var ld struct {
		Graph []struct {
			Type         string          `json:"@type"`
			Name         string          `json:"name"`
			UploadDate   string          `json:"uploadDate"`
			ThumbnailURL json.RawMessage `json:"thumbnailUrl"`
			Description  string          `json:"description"`
		} `json:"@graph"`
	}
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if json.Unmarshal([]byte(s.Text()), &ld) == nil && len(ld.Graph) > 0 {
			return false
		}
		return true
	})
	for _, item := range ld.Graph {
		if !strings.EqualFold(item.Type, "VideoObject") {
			continue
		}
		if id == "" {
			if m := ldNumberRe.FindStringSubmatch(item.Name); len(m) == 2 {
				id = m[1]
			}
		}
		if cover == "" {
			cover = parseThumb(item.ThumbnailURL)
		}
		if release == "" {
			release = item.UploadDate
		}
		break
	}
	if id == "" {
		return nil, provider.ErrInvalidURL
	}

	info := &model.MovieInfo{
		ID:            id,
		Number:        "FC2-" + id,
		Title:         title,
		Provider:      p.Name(),
		Homepage:      homepage,
		CoverURL:      cover,
		ThumbURL:      cover,
		ReleaseDate:   parser.ParseDate(release),
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}
	// Genres from category links in the main content only (never navigation menus).
	doc.Find("article a[href*='/category/'], #main a[href*='/category/'], main a[href*='/category/']").Each(func(_ int, s *goquery.Selection) {
		if s.Parents().Filter("nav, header, footer, #sidebar, .sidebar, .widget, .menu, .sub-menu, .nav").Length() > 0 {
			return
		}
		name := cleanText(s.Text())
		if name == "" {
			return
		}
		info.Genres = appendUnique(info.Genres, name)
	})
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func parseThumb(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return strings.TrimSpace(one)
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil && len(many) > 0 {
		return strings.TrimSpace(many[0])
	}
	return ""
}

func (p *FC2HUB) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	numeric := digitsRe.MatchString(kw)
	if number.IsIdentifierLike(kw) {
		return nil, provider.ErrInfoNotFound
	}
	target := fmt.Sprintf("%s/?s=%s", baseURL, url.QueryEscape(kw))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, body, status, err := p.fetch(ctx, target)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	return p.parseSearchResults(body, numeric, kw)
}

func (p *FC2HUB) parseSearchResults(body []byte, numeric bool, kw string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("FC2HUB: parse search: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	container := doc.Find("#recent-content")
	if container.Length() == 0 {
		container = doc.Find("main#main, main")
	}
	if container.Length() == 0 {
		container = doc.Selection
	}
	container.Find(".post, article").Each(func(_ int, post *goquery.Selection) {
		link := post.Find(`a[href*="/fc2ppv-"]`).First()
		href, ok := link.Attr("href")
		if !ok {
			return
		}
		abs := resolveURL(href)
		m := hubPathRe.FindStringSubmatch(abs)
		if len(m) != 2 {
			return
		}
		id := m[1]
		if numeric && id != kw {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		title := cleanTitle(post.Find(".entry-title, h2, h1").First().Text())
		if title == "" {
			title = cleanTitle(link.AttrOr("title", ""))
		}
		img := post.Find("img").First()
		cover := strings.TrimSpace(img.AttrOr("src", ""))
		if cover == "" {
			cover = strings.TrimSpace(img.AttrOr("data-src", ""))
		}
		if cover != "" {
			cover = resolveURL(cover)
		}
		if title == "" || cover == "" {
			return
		}
		seen[id] = struct{}{}
		result := &model.MovieSearchResult{
			ID:       id,
			Number:   "FC2-" + id,
			Title:    title,
			Provider: p.Name(),
			Homepage: abs,
			ThumbURL: cover,
			CoverURL: cover,
		}
		if result.IsValid() {
			results = append(results, result)
		}
	})
	if len(results) == 0 {
		// Fallback for themes without .post containers.
		container.Find(`a[href*="/fc2ppv-"]`).Each(func(_ int, a *goquery.Selection) {
			href, ok := a.Attr("href")
			if !ok {
				return
			}
			abs := resolveURL(href)
			m := hubPathRe.FindStringSubmatch(abs)
			if len(m) != 2 {
				return
			}
			id := m[1]
			if numeric && id != kw {
				return
			}
			if _, exists := seen[id]; exists {
				return
			}
			title := cleanTitle(a.AttrOr("title", ""))
			if title == "" {
				title = cleanTitle(a.Text())
			}
			img := a.Find("img").First()
			cover := strings.TrimSpace(img.AttrOr("src", ""))
			if cover != "" {
				cover = resolveURL(cover)
			}
			if title == "" || cover == "" {
				return
			}
			seen[id] = struct{}{}
			result := &model.MovieSearchResult{
				ID:       id,
				Number:   "FC2-" + id,
				Title:    title,
				Provider: p.Name(),
				Homepage: abs,
				ThumbURL: cover,
				CoverURL: cover,
			}
			if result.IsValid() {
				results = append(results, result)
			}
		})
	}
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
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
		return u.String()
	}
	base, _ := url.Parse(baseURL + "/")
	return base.ResolveReference(u).String()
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
