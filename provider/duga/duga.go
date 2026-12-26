package duga

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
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
	_ provider.MovieProvider      = (*DUGA)(nil)
	_ provider.MovieSearcher      = (*DUGA)(nil)
	_ provider.FlareSolverrSetter = (*DUGA)(nil)
)

const (
	Name     = "DUGA"
	Priority = 1000 - 2
)

const (
	baseURL      = "https://duga.jp/"
	movieURL     = "https://duga.jp/ppv/%s/"
	searchURL    = "https://duga.jp/search/=/q=%s/"
	chromeUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	requestLimit = 6 << 20
)

var (
	checkJSURLRe  = regexp.MustCompile(`ajax\.get\("([^"]*action=checkjs[^"]*)"`)
	checkJSFallRe = regexp.MustCompile(`(/prog/ajaxhelper\?[^"'\s\\]+)`)
	dugaIDRe      = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9-]*$`)
	ppvPathRe     = regexp.MustCompile(`(?i)^/ppv/([^/]+)/?$`)
)

type DUGA struct {
	*scraper.Scraper

	mu          sync.RWMutex
	flareClient *flaresolverr.Client

	jar        http.CookieJar
	httpClient *http.Client
}

func New() *DUGA {
	jar, _ := cookiejar.New(nil)
	return &DUGA{
		Scraper:    scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese),
		jar:        jar,
		httpClient: &http.Client{Jar: jar, Timeout: 30 * time.Second},
	}
}

func (duga *DUGA) SetFlareSolverr(endpoint string) error {
	if strings.TrimSpace(endpoint) == "" {
		duga.mu.Lock()
		duga.flareClient = nil
		duga.mu.Unlock()
		return duga.Scraper.SetFlareSolverr("")
	}
	client, err := flaresolverr.NewClient(endpoint, 120*time.Second)
	if err != nil {
		return err
	}
	if err := duga.Scraper.SetFlareSolverr(endpoint); err != nil {
		return err
	}
	duga.mu.Lock()
	duga.flareClient = client
	duga.mu.Unlock()
	return nil
}

func (duga *DUGA) getFlareClient() *flaresolverr.Client {
	duga.mu.RLock()
	defer duga.mu.RUnlock()
	return duga.flareClient
}

func dugaHeaders() http.Header {
	h := make(http.Header)
	h.Set("User-Agent", chromeUA)
	h.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	h.Set("Referer", baseURL)
	return h
}

func isLoadingPage(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	text := string(body)
	return strings.Contains(text, "loading page...") ||
		strings.Contains(text, "<title>loading |") ||
		strings.Contains(text, "action=checkjs&mode=error503")
}

func extractCheckJSURL(body []byte) string {
	text := html.UnescapeString(string(body))
	if ss := checkJSURLRe.FindStringSubmatch(text); len(ss) == 2 {
		return ss[1]
	}
	if ss := checkJSFallRe.FindStringSubmatch(text); len(ss) == 2 {
		return ss[1]
	}
	return ""
}

func (duga *DUGA) doGet(ctx context.Context, target string, headers http.Header) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := duga.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, requestLimit))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func (duga *DUGA) callCheckJS(ctx context.Context, referer, ajaxPath string) error {
	if !strings.Contains(ajaxPath, "://") {
		ajaxPath = strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(ajaxPath, "/")
	}
	h := dugaHeaders()
	h.Set("Referer", referer)
	h.Set("X-Requested-With", "XMLHttpRequest")
	status, _, err := duga.doGet(ctx, ajaxPath, h)
	if err != nil {
		return err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return fmt.Errorf("DUGA checkjs returned HTTP %d", status)
	}
	return nil
}

func (duga *DUGA) directFetch(ctx context.Context, target string) (int, []byte, error) {
	var (
		lastStatus int
		lastBody   []byte
		lastErr    error
	)
	for attempt := 0; attempt < 4; attempt++ {
		status, body, err := duga.doGet(ctx, target, dugaHeaders())
		if err != nil {
			lastErr = err
			break
		}
		lastStatus, lastBody = status, body
		if status == http.StatusOK && !isLoadingPage(body) {
			return status, body, nil
		}
		if isLoadingPage(body) {
			if ajaxPath := extractCheckJSURL(body); ajaxPath != "" {
				if err := duga.callCheckJS(ctx, target, ajaxPath); err != nil {
					lastErr = err
					break
				}
				continue
			}
		}
		if status == http.StatusServiceUnavailable {
			select {
			case <-ctx.Done():
				return status, body, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		return status, body, nil
	}
	return lastStatus, lastBody, lastErr
}

func (duga *DUGA) storeCookies(target string, cookies []*http.Cookie) {
	if len(cookies) == 0 {
		return
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		u, _ = url.Parse(baseURL)
	}
	if duga.jar != nil && u != nil {
		duga.jar.SetCookies(u, cookies)
	}
}

func (duga *DUGA) fetchPage(ctx context.Context, target string) (int, []byte, error) {
	status, body, err := duga.directFetch(ctx, target)
	if err == nil && status == http.StatusOK && !isLoadingPage(body) {
		return status, body, nil
	}
	if err == nil && status == http.StatusNotFound {
		return status, body, nil
	}

	client := duga.getFlareClient()
	if client == nil {
		return status, body, err
	}
	sol, fsErr := client.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
		Headers:       dugaHeaders(),
		WaitInSeconds: 2,
	})
	if fsErr != nil || sol == nil {
		if err != nil {
			return status, body, err
		}
		if fsErr != nil {
			return status, body, fsErr
		}
		return status, body, fmt.Errorf("empty FlareSolverr solution")
	}
	duga.storeCookies(target, sol.Cookies)
	if sol.Status == http.StatusOK && !isLoadingPage([]byte(sol.Body)) {
		return sol.Status, []byte(sol.Body), nil
	}
	if isLoadingPage([]byte(sol.Body)) && extractCheckJSURL([]byte(sol.Body)) != "" {
		// Use cookies from the browser solution for another direct attempt.
		if st, b, derr := duga.directFetch(ctx, target); derr == nil && st == http.StatusOK && !isLoadingPage(b) {
			return st, b, nil
		}
	}
	return sol.Status, []byte(sol.Body), nil
}

func (duga *DUGA) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.Contains(id, "://") {
		if parsed, err := duga.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
		return ""
	}
	if i := strings.IndexAny(id, "?#"); i >= 0 {
		id = id[:i]
	}
	id = strings.Trim(id, "/")
	if ss := ppvPathRe.FindStringSubmatch("/" + id); len(ss) == 2 {
		id = ss[1]
	}
	return strings.ToLower(id)
}

func (duga *DUGA) ParseMovieIDFromURL(rawURL string) (string, error) {
	homepage, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || homepage.Host == "" {
		return "", provider.ErrInvalidURL
	}
	if ss := ppvPathRe.FindStringSubmatch(homepage.Path); len(ss) == 2 {
		return duga.NormalizeMovieID(ss[1]), nil
	}
	return "", provider.ErrInvalidURL
}

func (duga *DUGA) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	normalized := duga.NormalizeMovieID(id)
	if normalized == "" || !dugaIDRe.MatchString(normalized) {
		return nil, provider.ErrInvalidID
	}
	return duga.GetMovieInfoByURL(fmt.Sprintf(movieURL, normalized))
}

func (duga *DUGA) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := duga.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	if id == "" || !dugaIDRe.MatchString(id) {
		return nil, provider.ErrInvalidID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	homepage := fmt.Sprintf(movieURL, id)
	status, body, err := duga.fetchPage(ctx, homepage)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound || isLoadingPage(body) {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("DUGA returned HTTP %d for %s", status, id)
	}
	info, err := duga.parseMovieInfoHTML(id, homepage, string(body))
	if err != nil {
		return nil, err
	}
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func (duga *DUGA) parseMovieInfoHTML(id, homepage, pageHTML string) (*model.MovieInfo, error) {
	if isLoadingPage([]byte(pageHTML)) || len(strings.TrimSpace(pageHTML)) < 2*1024 {
		return nil, provider.ErrInfoNotFound
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse DUGA page: %w", err)
	}
	if doc.Find(`#contentsname`).Length() == 0 && doc.Find(`meta[property="og:title"]`).Length() == 0 {
		return nil, provider.ErrInfoNotFound
	}

	info := &model.MovieInfo{
		ID:            id,
		Provider:      Name,
		Homepage:      homepage,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	// Title
	info.Title = strings.TrimSpace(doc.Find(`#contentsname`).First().Text())
	if info.Title == "" {
		info.Title = strings.TrimSpace(doc.Find(`meta[property="og:title"]`).AttrOr("content", ""))
	}

	// Summary from JSON-LD only.
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		var data struct {
			Description string `json:"description"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(s.Text())), &data) == nil && strings.TrimSpace(data.Description) != "" {
			info.Summary = strings.TrimSpace(data.Description)
			return false
		}
		return true
	})

	// Thumb / Cover
	info.ThumbURL = strings.TrimSpace(doc.Find(`div.imagebox img#productjpg`).First().AttrOr("src", ""))
	if info.ThumbURL == "" {
		info.ThumbURL = strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", ""))
	}
	info.CoverURL = strings.TrimSpace(doc.Find(`div.imagebox a`).First().AttrOr("href", ""))
	if info.CoverURL == "" {
		info.CoverURL = strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", ""))
	}
	if info.CoverURL == "" {
		info.CoverURL = info.ThumbURL
	}

	// Fields table
	doc.Find(`div.summaryinner table tr`).Each(func(_ int, tr *goquery.Selection) {
		th := strings.TrimSpace(tr.Find("th").First().Text())
		td := tr.Find("td").First()
		text := strings.TrimSpace(td.Text())
		switch th {
		case "配信開始日", "発売日":
			if time.Time(info.ReleaseDate).IsZero() && !strings.Contains(text, "----") {
				info.ReleaseDate = parser.ParseDate(text)
			}
		case "メーカー":
			info.Maker = text
		case "レーベル":
			info.Label = text
		case "メーカー品番":
			info.Number = text
		case "シリーズ":
			info.Series = text
		case "作品ID":
			// Keep ID as the normalized input ID to avoid mismatch on later lookups.
		}
	})
	if info.Number == "" {
		info.Number = strings.ToUpper(info.ID)
	}

	// Director (first only)
	doc.Find(`ul.director li a`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if text := strings.TrimSpace(s.Text()); text != "" {
			info.Director = text
			return false
		}
		return true
	})

	// Actors
	seenActors := map[string]struct{}{}
	doc.Find(`ul.performer li a`).Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())
		if text == "" {
			return
		}
		if _, ok := seenActors[text]; ok {
			return
		}
		seenActors[text] = struct{}{}
		info.Actors = append(info.Actors, text)
	})

	// Genres (skip site-root "アダルト" link)
	seenGenres := map[string]struct{}{}
	doc.Find(`ul.categorylist li a`).Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		text := strings.TrimSpace(s.Text())
		if text == "" || href == "/search/" || text == "アダルト" {
			return
		}
		if _, ok := seenGenres[text]; ok {
			return
		}
		seenGenres[text] = struct{}{}
		info.Genres = append(info.Genres, text)
	})

	// Score
	if alt, ok := doc.Find(`div.ratingstar-total img`).First().Attr("alt"); ok {
		info.Score = parser.ParseScore(alt)
	}

	// Runtime (may not be exposed on current DUGA pages)
	doc.Find(`tr`).EachWithBreak(func(_ int, tr *goquery.Selection) bool {
		if info.Runtime > 0 {
			return false
		}
		if strings.TrimSpace(tr.Find("th").First().Text()) == "再生時間" {
			info.Runtime = parser.ParseRuntime(strings.TrimSpace(tr.Find("td").First().Text()))
			return false
		}
		return true
	})

	// Preview Video
	info.PreviewVideoURL = strings.TrimSpace(doc.Find(`video.play-video`).First().AttrOr("src", ""))
	if info.PreviewVideoURL == "" {
		info.PreviewVideoURL = strings.TrimSpace(doc.Find(`meta[property="og:video:url"]`).AttrOr("content", ""))
	}
	if info.PreviewVideoURL == "" {
		info.PreviewVideoURL = strings.TrimSpace(doc.Find(`meta[property="og:video"]`).AttrOr("content", ""))
	}

	// Preview Images
	seenImages := map[string]struct{}{}
	doc.Find(`#digestthumbbox li a`).Each(func(_ int, s *goquery.Selection) {
		href := strings.TrimSpace(s.AttrOr("href", ""))
		if href == "" {
			return
		}
		if _, ok := seenImages[href]; ok {
			return
		}
		seenImages[href] = struct{}{}
		info.PreviewImages = append(info.PreviewImages, href)
	})

	return info, nil
}

func (duga *DUGA) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return ""
	}
	if number.IsSpecial(keyword) {
		return ""
	}
	return strings.ToUpper(keyword)
}

func (duga *DUGA) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, provider.ErrInvalidKeyword
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	target := fmt.Sprintf(searchURL, url.QueryEscape(keyword))
	status, body, err := duga.fetchPage(ctx, target)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound || isLoadingPage(body) {
		return []*model.MovieSearchResult{}, nil
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("DUGA search returned HTTP %d", status)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("parse DUGA search page: %w", err)
	}
	var ids []string
	seen := map[string]struct{}{}
	doc.Find(`#searchresultarea div.contentslist`).Each(func(_ int, s *goquery.Selection) {
		href, ok := s.Find(`a`).First().Attr("href")
		if !ok {
			return
		}
		abs := href
		if strings.HasPrefix(href, "/") {
			abs = strings.TrimRight(baseURL, "/") + href
		}
		id, err := duga.ParseMovieIDFromURL(abs)
		if err != nil || id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	})

	const limit = 3
	if len(ids) > limit {
		ids = ids[:limit]
	}
	results := make([]*model.MovieSearchResult, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			if info, err := duga.GetMovieInfoByID(id); err == nil && info != nil && info.IsValid() {
				results[i] = info.ToSearchResult()
			}
		}(i, id)
	}
	wg.Wait()
	raw := make([]*model.MovieSearchResult, 0, len(results))
	for _, r := range results {
		if r != nil {
			raw = append(raw, r)
		}
	}
	out := searchutil.FilterResults(keyword, raw)
	if len(out) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return out, nil
}

func init() {
	provider.Register(Name, New)
}
