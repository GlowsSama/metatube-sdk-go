// Package airav implements metadata scraping for Airav (https://airav.io/cn),
// a Chinese-language Japanese AV aggregator protected by Cloudflare.
package airav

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
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/flaresolverr"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider      = (*Airav)(nil)
	_ provider.MovieSearcher      = (*Airav)(nil)
	_ provider.FlareSolverrSetter = (*Airav)(nil)
)

const (
	Name     = "Airav"
	Priority = 1000 - 15

	baseURL    = "https://airav.io"
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	cacheTTL   = 12 * time.Minute
	maxEntries = 64
)

var (
	hidRe      = regexp.MustCompile(`(?i)(?:^|[?&])hid=([A-Za-z0-9-]+)`)
	numberRe   = regexp.MustCompile(`(?i)\b(FC2[-_]?PPV[-_]?\d+|[A-Z]{2,}-\d{2,}|[A-Z]{2,}\d{2,})\b`)
	dateOnlyRe = regexp.MustCompile(`\d{4}-\d{1,2}-\d{1,2}`)
)

type cacheEntry struct {
	finalURL string
	body     []byte
	status   int
	at       time.Time
}

// Airav provides Chinese/Japanese AV metadata from airav.io/cn.
type Airav struct {
	*scraper.Scraper

	mu          sync.Mutex
	flareClient *flaresolverr.Client
	cache       map[string]cacheEntry
}

func New() *Airav {
	return &Airav{
		Scraper: scraper.NewDefaultScraper(Name, baseURL+"/cn/", Priority, language.Chinese),
		cache:   make(map[string]cacheEntry),
	}
}

func (p *Airav) SetFlareSolverr(endpoint string) error {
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

// NormalizeMovieID returns the site's hid (numeric or string such as
// QC-BT-4757787); it does not attempt to convert a product number into a hid.
func (p *Airav) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if strings.Contains(id, "://") {
		if u, err := url.Parse(id); err == nil && isSiteHost(u.Hostname()) {
			return hidFromURL(u)
		}
		return ""
	}
	if re := regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`); re.MatchString(id) && !isPlaceholderNumber(id) {
		return id
	}
	return ""
}

func (p *Airav) NormalizeMovieKeyword(keyword string) string {
	return strings.TrimSpace(keyword)
}

func (p *Airav) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if (u.Scheme != "http" && u.Scheme != "https") || !isSiteHost(u.Hostname()) {
		return "", provider.ErrInvalidURL
	}
	if hid := hidFromURL(u); hid != "" {
		return hid, nil
	}
	return "", provider.ErrInvalidURL
}

func hidFromURL(u *url.URL) string {
	if m := hidRe.FindStringSubmatch(u.RawQuery); len(m) == 2 {
		return m[1]
	}
	return ""
}

func isSiteHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return host == "airav.io" || host == "www.airav.io"
}

func detailURL(hid string) string {
	return fmt.Sprintf("%s/cn/video?hid=%s", baseURL, url.QueryEscape(hid))
}

func (p *Airav) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	hid := p.NormalizeMovieID(id)
	if hid == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(detailURL(hid))
}

func (p *Airav) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	hid, err := p.ParseMovieIDFromURL(rawURL)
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
	return parseDetail(body, hid, finalURL)
}

func (p *Airav) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	target := fmt.Sprintf("%s/cn/search_result?kw=%s&idx=1", baseURL, url.QueryEscape(kw))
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
	return parseSearchResults(body, kw, finalURL)
}

// fetch serializes browser fetches and caches successful HTML for cacheTTL.
// Direct requests are a quick probe; Cloudflare blocks them, so a stateless
// FlareSolverr request.get (no sessions.create / no custom UA) is used.
func (p *Airav) fetch(ctx context.Context, target string) (finalURL string, body []byte, status int, err error) {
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
	headers.Set("Accept-Language", "zh-CN,zh;q=0.9,ja;q=0.8")
	sol, serr := p.flareClient.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
		Headers:       headers,
		WaitInSeconds: 2,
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

func (p *Airav) fetchDirect(ctx context.Context, target string) (string, []byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", nil, 0, fmt.Errorf("%s: create request: %w", Name, err)
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	client := &http.Client{Timeout: 12 * time.Second}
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

func (p *Airav) storeCache(target, finalURL string, body []byte, status int) {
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
		strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "checking your browser") ||
		strings.Contains(lower, "__cf_chl_")
}

// parseSearchResults extracts .oneVideo cards. For identifier-like keywords it
// keeps only results whose real number matches via number.MatchesIdentifier,
// since Airav's search is fuzzy (IPX-001 also returns SCPX-001/FPX-001).
func parseSearchResults(body []byte, kw, _ string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse search response: %w", Name, err)
	}
	if isChallengePage(body) {
		return nil, fmt.Errorf("%s: Cloudflare challenge page returned", Name)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	identifier := number.IsIdentifierLike(kw)
	doc.Find("div.oneVideo").Each(func(_ int, card *goquery.Selection) {
		link := card.Find(`a[href*="hid="]`).First()
		href, ok := link.Attr("href")
		if !ok {
			return
		}
		abs := resolveURL(href)
		u, err := url.Parse(abs)
		if err != nil || !isSiteHost(u.Hostname()) {
			return
		}
		hid := hidFromURL(u)
		if hid == "" {
			return
		}
		if _, exists := seen[hid]; exists {
			return
		}
		title := cleanText(card.Find("div.oneVideo-body h5").First().Text())
		if title == "" {
			return
		}
		num := extractNumberFromTitle(title)
		if num == "" {
			num = hid
		}
		if identifier && !number.MatchesIdentifier(kw, num) {
			return
		}
		cover := cleanURL(card.Find("div.oneVideo-top img").First().AttrOr("src", ""))
		if cover == "" {
			return
		}
		seen[hid] = struct{}{}
		result := &model.MovieSearchResult{
			ID:       hid,
			Number:   num,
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

func extractNumberFromTitle(title string) string {
	m := numberRe.FindStringSubmatch(strings.TrimSpace(title))
	if len(m) != 2 {
		return ""
	}
	num := strings.ToUpper(m[1])
	if isPlaceholderNumber(num) {
		return ""
	}
	return normalizeNumber(num)
}

// isPlaceholderNumber rejects fake numbers like ZZZZ-999.
func isPlaceholderNumber(s string) bool {
	s = strings.ToUpper(strings.TrimSpace(s))
	letters := strings.TrimRight(s, "0123456789-")
	if len(letters) < 2 {
		return false
	}
	first := letters[:1]
	for _, r := range letters[1:] {
		if string(r) != first {
			return false
		}
	}
	return true
}

func normalizeNumber(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", "-")
	if m := regexp.MustCompile(`^FC2-?PPV-?(\d+)$`).FindStringSubmatch(s); len(m) == 2 {
		return "FC2-PPV-" + m[1]
	}
	if m := regexp.MustCompile(`^([A-Z]{2,})-?(\d+)$`).FindStringSubmatch(s); len(m) == 3 {
		return m[1] + "-" + m[2]
	}
	return s
}

type ldVideo struct {
	Type        string `json:"@type"`
	ContentURL  string `json:"contentUrl"`
	Description string `json:"description"`
}

func parseDetail(body []byte, hid, homepage string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse detail response: %w", Name, err)
	}
	if isChallengePage(body) {
		return nil, fmt.Errorf("%s: Cloudflare challenge page returned", Name)
	}
	title := cleanText(doc.Find("div.video-title h1").First().Text())
	if title == "" {
		title = strings.TrimSuffix(cleanText(doc.Find(`meta[property="og:title"]`).First().AttrOr("content", "")), " - airav.io")
	}
	if title == "" {
		return nil, provider.ErrInfoNotFound
	}

	info := &model.MovieInfo{
		ID:            hid,
		Title:         title,
		Provider:      Name,
		Homepage:      resolveURL(homepage),
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	info.Summary = cleanText(doc.Find("div.video-info > p.my-3").First().Text())
	if info.Summary == "" {
		info.Summary = cleanText(doc.Find(`meta[name="description"]`).First().AttrOr("content", ""))
	}
	info.CoverURL = cleanURL(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	if info.CoverURL == "" {
		info.CoverURL = cleanURL(doc.Find("video[poster]").First().AttrOr("poster", ""))
	}
	if info.CoverURL == "" {
		info.CoverURL = cleanURL(doc.Find("div.oneVideo-top img").First().AttrOr("src", ""))
	}
	info.ThumbURL = info.CoverURL

	// Release date from the clock icon; JSON-LD uploadDate is the scrape date.
	info.ReleaseDate = parser.ParseDate(dateOnlyRe.FindString(doc.Find("div.video-item i.fa-clock").First().Parent().Text()))

	doc.Find("div.info-list li").Each(func(_ int, li *goquery.Selection) {
		text := cleanText(li.Text())
		switch {
		case strings.HasPrefix(text, "番号"):
			if num := cleanText(li.Find("span").First().Text()); num != "" {
				info.Number = normalizeNumber(num)
			} else if rest := strings.TrimSpace(strings.TrimPrefix(text, "番号：")); rest != "" {
				info.Number = normalizeNumber(rest)
			}
		case strings.HasPrefix(text, "女优"):
			li.Find(`a[href*="/actor"]`).Each(func(_ int, a *goquery.Selection) {
				info.Actors = appendUnique(info.Actors, a.Text())
			})
		case strings.HasPrefix(text, "标籤"), strings.HasPrefix(text, "標籤"), strings.HasPrefix(text, "标签"):
			li.Find(`a[href*="/tag"]`).Each(func(_ int, a *goquery.Selection) {
				info.Genres = appendUnique(info.Genres, a.Text())
			})
		case strings.HasPrefix(text, "厂商"), strings.HasPrefix(text, "廠商"):
			li.Find(`a[href*="/tag"], a[href*="fid="]`).EachWithBreak(func(_ int, a *goquery.Selection) bool {
				info.Maker = cleanText(a.Text())
				return info.Maker == ""
			})
		}
	})

	if info.Number == "" {
		info.Number = extractNumberFromTitle(title)
	}
	if info.Number == "" {
		info.Number = hid
	}
	if info.Homepage == "" || !strings.Contains(info.Homepage, "hid=") {
		info.Homepage = detailURL(hid)
	}

	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		var ld ldVideo
		if json.Unmarshal([]byte(s.Text()), &ld) == nil && strings.EqualFold(ld.Type, "VideoObject") {
			if u := cleanURL(ld.ContentURL); u != "" {
				info.PreviewVideoHLSURL = u
			}
			return false
		}
		return true
	})

	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func cleanURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		base, _ := url.Parse(baseURL + "/")
		u = base.ResolveReference(u)
	}
	return u.String()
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
	base, _ := url.Parse(baseURL + "/cn/")
	return base.ResolveReference(u).String()
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(s), " ")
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
