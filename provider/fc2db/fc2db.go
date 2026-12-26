package fc2db

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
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
	_ provider.MovieProvider      = (*FC2DB)(nil)
	_ provider.MovieSearcher      = (*FC2DB)(nil)
	_ provider.FlareSolverrSetter = (*FC2DB)(nil)
)

const (
	Name     = "FC2DB"
	Priority = 1000 - 3

	baseURL    = "https://fc2db.net"
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	sessionTTL = 10 * time.Minute
)

var (
	workURLRe      = regexp.MustCompile(`/work/(\d+)`)
	h1PrefixRe     = regexp.MustCompile(`(?i)^\s*\[FC2-PPV-\d+\]\s*`)
	h1PrefixBareRe = regexp.MustCompile(`(?i)^\s*FC2[-_\s]?(?:PPV)?[-_\s]*\d+\s*`)
	inputTagRe     = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	inputAttrRe    = regexp.MustCompile(`(?is)([a-z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	datePattern    = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	actressHrefRe  = regexp.MustCompile(`/actress/\d+`)
	jsonDurationRe = regexp.MustCompile(`(?i)PT(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?`)
)

type FC2DB struct {
	*scraper.Scraper

	mu           sync.Mutex
	flareClient  *flaresolverr.Client
	sessionAt    time.Time
	cookieHeader string
	userAgent    string
	httpClient   *http.Client
	ready        bool
}

func New() *FC2DB {
	return &FC2DB{Scraper: scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Japanese)}
}

func (p *FC2DB) SetFlareSolverr(endpoint string) error {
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
	p.ready = false
	p.cookieHeader = ""
	p.mu.Unlock()
	return nil
}

func (p *FC2DB) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if num := fc2util.ParseNumber(id); num != "" {
		return num
	}
	if u, err := url.Parse(id); err == nil {
		if m := workURLRe.FindStringSubmatch(u.Path); len(m) == 2 {
			return m[1]
		}
	}
	if m := workURLRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	return ""
}

func (p *FC2DB) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if num := fc2util.ParseNumber(keyword); num != "" {
		return num
	}
	return keyword
}

func (p *FC2DB) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if m := workURLRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return m[1], nil
	}
	return "", provider.ErrInvalidURL
}

func (p *FC2DB) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = p.NormalizeMovieID(id)
	if id == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(fmt.Sprintf("%s/work/%s/", baseURL, id))
}

func (p *FC2DB) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		id = p.NormalizeMovieID(rawURL)
	}
	if id == "" {
		return nil, provider.ErrInvalidURL
	}
	homepage := fmt.Sprintf("%s/work/%s/", baseURL, id)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, body, status, err := p.fetch(ctx, homepage)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	return p.parseDetail(body, id, homepage)
}

func (p *FC2DB) fetch(ctx context.Context, target string) (finalURL string, body []byte, status int, err error) {
	for attempt := 0; attempt < 2; attempt++ {
		if err := p.ensureClient(ctx); err != nil {
			return "", nil, 0, err
		}
		p.mu.Lock()
		client := p.clientLocked()
		ua := p.userAgent
		cookieHeader := p.cookieHeader
		p.mu.Unlock()
		if ua == "" {
			ua = chromeUA
		}
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if reqErr != nil {
			return "", nil, 0, fmt.Errorf("FC2DB: create request: %w", reqErr)
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9")
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		if cookieHeader != "" {
			req.Header.Set("Cookie", cookieHeader)
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			if attempt == 0 && p.hasFlare() {
				p.resetSession(ctx)
				continue
			}
			return "", nil, 0, fmt.Errorf("FC2DB: request failed: %w", doErr)
		}
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		finalURL = resp.Request.URL.String()
		status = resp.StatusCode
		if isAgeGate(body) || isBlocked(status, body) {
			if p.hasFlare() && attempt == 0 {
				p.resetSession(ctx)
				continue
			}
			if !p.hasFlare() {
				return finalURL, body, status, fmt.Errorf("FC2DB: requires FlareSolverr (age verification/Cloudflare blocked the direct request)")
			}
			return finalURL, body, status, fmt.Errorf("FC2DB: age verification/Cloudflare challenge could not be cleared")
		}
		return finalURL, body, status, nil
	}
	return finalURL, body, status, fmt.Errorf("FC2DB: request failed")
}

// clientLocked returns the current direct HTTP client. Cookies are supplied via
// the Cookie header so a plain client is sufficient.
func (p *FC2DB) clientLocked() *http.Client {
	if p.httpClient == nil {
		p.httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return p.httpClient
}

func (p *FC2DB) hasFlare() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.flareClient != nil
}

func (p *FC2DB) resetSession(ctx context.Context) {
	p.mu.Lock()
	p.ready = false
	p.cookieHeader = ""
	p.mu.Unlock()
}

func (p *FC2DB) ensureClient(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ready && time.Since(p.sessionAt) < sessionTTL {
		return nil
	}
	if p.httpClient == nil {
		p.httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if p.flareClient == nil {
		p.ready = true
		p.sessionAt = time.Now()
		p.cookieHeader = ""
		p.userAgent = chromeUA
		return nil
	}

	// Use stateless request.get (no sessions.create browser instances left open)
	// to clear Cloudflare / Turnstile once, then reuse the returned cookies and UA
	// for direct HTTP page fetches.
	headers := make(http.Header)
	headers.Set("Accept-Language", "ja-JP,ja;q=0.9")
	sol, err := p.flareClient.Do(ctx, http.MethodGet, baseURL+"/", flaresolverr.RequestOptions{
		Headers:       headers,
		WaitInSeconds: 5,
	})
	if err != nil {
		return fmt.Errorf("FC2DB: bootstrap FlareSolverr cookies: %w", err)
	}
	cookies := append([]*http.Cookie(nil), sol.Cookies...)
	ua := sol.UserAgent
	if token, redirect := extractAgeGate(sol.Body); token != "" {
		if redirect == "" {
			redirect = baseURL + "/"
		}
		form := url.Values{
			"redirect":              {redirect},
			"cf-turnstile-response": {token},
		}.Encode()
		postHeaders := make(http.Header)
		postHeaders.Set("Content-Type", "application/x-www-form-urlencoded")
		postHeaders.Set("Accept-Language", "ja-JP,ja;q=0.9")
		if postSol, postErr := p.flareClient.Do(ctx, http.MethodPost, baseURL+"/__verify_age__", flaresolverr.RequestOptions{
			Headers:       postHeaders,
			PostData:      []byte(form),
			WaitInSeconds: 2,
		}); postErr == nil && postSol != nil {
			cookies = append(cookies, postSol.Cookies...)
		}
	}
	// Merge cookies last-wins and ensure the age confirmation cookie is present.
	order := make([]string, 0, len(cookies)+1)
	values := make(map[string]string, len(cookies)+1)
	for _, c := range cookies {
		if c == nil || c.Name == "" {
			continue
		}
		if _, ok := values[c.Name]; !ok {
			order = append(order, c.Name)
		}
		values[c.Name] = c.Value
	}
	if _, ok := values["mdb_age_gate_confirmed"]; !ok {
		order = append(order, "mdb_age_gate_confirmed")
		values["mdb_age_gate_confirmed"] = "1"
	}
	parts := make([]string, 0, len(order))
	for _, name := range order {
		parts = append(parts, name+"="+values[name])
	}
	p.cookieHeader = strings.Join(parts, "; ")
	if ua == "" {
		ua = chromeUA
	}
	p.userAgent = ua
	p.sessionAt = time.Now()
	p.ready = true
	return nil
}

func extractAgeGate(body string) (token, redirect string) {
	for _, tag := range inputTagRe.FindAllString(body, -1) {
		attrs := make(map[string]string)
		for _, m := range inputAttrRe.FindAllStringSubmatch(tag, -1) {
			name := strings.ToLower(m[1])
			value := m[2]
			if value == "" {
				value = m[3]
			}
			if value == "" {
				value = m[4]
			}
			attrs[name] = html.UnescapeString(value)
		}
		switch strings.ToLower(attrs["name"]) {
		case "cf-turnstile-response":
			if token == "" {
				token = attrs["value"]
			}
		case "redirect":
			if redirect == "" {
				redirect = attrs["value"]
			}
		}
	}
	return token, redirect
}

func isAgeGate(body []byte) bool {
	content := string(body)
	if strings.Contains(content, "<title>年齢確認</title>") {
		return true
	}
	return strings.Contains(content, "/__verify_age__") && strings.Contains(content, "年齢確認")
}

func isBlocked(status int, body []byte) bool {
	if status == http.StatusForbidden || status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		return true
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "<title>just a moment") ||
		strings.Contains(lower, "checking your browser") ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "__cf_chl_")
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func (p *FC2DB) parseDetail(body []byte, id, homepage string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("FC2DB: parse detail: %w", err)
	}
	rawTitle := cleanText(doc.Find("h1").First().Text())
	if rawTitle == "" {
		return nil, provider.ErrInfoNotFound
	}
	title := h1PrefixRe.ReplaceAllString(rawTitle, "")
	if title == rawTitle {
		title = h1PrefixBareRe.ReplaceAllString(title, "")
	}
	title = cleanText(title)

	info := &model.MovieInfo{
		ID:            id,
		Number:        "FC2-" + id,
		Title:         title,
		Provider:      p.Name(),
		Homepage:      homepage,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}
	cover := strings.TrimSpace(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	info.CoverURL = cover
	info.ThumbURL = cover

	// JSON-LD VideoObject as fallback source.
	var ld struct {
		Type         string          `json:"@type"`
		Name         string          `json:"name"`
		UploadDate   string          `json:"uploadDate"`
		ThumbnailURL json.RawMessage `json:"thumbnailUrl"`
		Duration     string          `json:"duration"`
		Publisher    struct {
			Name string `json:"name"`
		} `json:"publisher"`
		Actor json.RawMessage `json:"actor"`
	}
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if jsonErr := json.Unmarshal([]byte(s.Text()), &ld); jsonErr == nil && strings.EqualFold(ld.Type, "VideoObject") {
			return false
		}
		return true
	})

	dts := doc.Find("dl dt")
	dds := doc.Find("dl dd")
	for i := 0; i < dts.Length() && i < dds.Length(); i++ {
		key := cleanText(dts.Eq(i).Text())
		value := cleanText(dds.Eq(i).Text())
		switch key {
		case "販売日":
			if m := datePattern.FindString(value); m != "" {
				info.ReleaseDate = parser.ParseDate(m)
			}
		case "収録時間":
			info.Runtime = parser.ParseRuntime(value)
		case "商品ID":
			if m := regexp.MustCompile(`\d+`).FindString(value); m != "" && info.ID == "" {
				info.ID = m
				info.Number = "FC2-" + m
			}
		case "作品販売者":
			info.Maker = value
		}
	}
	if time.Time(info.ReleaseDate).IsZero() && ld.UploadDate != "" {
		info.ReleaseDate = parser.ParseDate(ld.UploadDate)
	}
	if info.Runtime == 0 && ld.Duration != "" {
		if m := jsonDurationRe.FindStringSubmatch(ld.Duration); len(m) == 4 {
			h := parser.ParseInt(m[1])
			min := parser.ParseInt(m[2])
			sec := parser.ParseInt(m[3])
			info.Runtime = h*60 + min + sec/60
		}
	}
	if info.Maker == "" {
		info.Maker = cleanText(ld.Publisher.Name)
	}
	if info.CoverURL == "" {
		info.CoverURL = parseThumbnailURL(ld.ThumbnailURL)
		info.ThumbURL = info.CoverURL
	}

	doc.Find(`a[href*="/actress/"]`).Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		if !actressHrefRe.MatchString(href) {
			return
		}
		name := cleanText(s.Text())
		if name == "" || name == "不明" {
			return
		}
		info.Actors = appendUnique(info.Actors, name)
	})
	if len(info.Actors) == 0 {
		for _, name := range parseLDActors(ld.Actor) {
			if name != "" && name != "不明" {
				info.Actors = appendUnique(info.Actors, name)
			}
		}
	}

	doc.Find(`a[href*="/work-tags/"]`).Each(func(_ int, s *goquery.Selection) {
		name := cleanText(s.Text())
		if name == "" || name == "無" {
			return
		}
		info.Genres = appendUnique(info.Genres, name)
	})

	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func parseThumbnailURL(raw json.RawMessage) string {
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

func parseLDActors(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	type person struct {
		Name string `json:"name"`
	}
	var persons []person
	if json.Unmarshal(raw, &persons) == nil {
		out := make([]string, 0, len(persons))
		for _, a := range persons {
			out = append(out, cleanText(a.Name))
		}
		return out
	}
	var single person
	if json.Unmarshal(raw, &single) == nil && single.Name != "" {
		return []string{cleanText(single.Name)}
	}
	var names []string
	if json.Unmarshal(raw, &names) == nil {
		return names
	}
	return nil
}

func (p *FC2DB) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	numeric := regexp.MustCompile(`^\d+$`).MatchString(kw)
	// Non-numeric code-like queries (e.g. TEAM-050) are not FC2 IDs; a
	// no-hit WordPress search returns the homepage/recommendation list, so
	// short-circuit to 404 instead of scraping unrelated works.
	if number.IsIdentifierLike(kw) {
		return nil, provider.ErrInfoNotFound
	}
	target := fmt.Sprintf("%s/?s=%s", baseURL, url.QueryEscape(kw))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	finalURL, body, status, err := p.fetch(ctx, target)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	if m := workURLRe.FindStringSubmatch(finalURL); len(m) == 2 {
		id := m[1]
		if numeric && id != kw {
			return nil, provider.ErrInfoNotFound
		}
		info, parseErr := p.parseDetail(body, id, fmt.Sprintf("%s/work/%s/", baseURL, id))
		if parseErr != nil {
			return nil, parseErr
		}
		result := info.ToSearchResult()
		if !result.IsValid() {
			return nil, provider.ErrInfoNotFound
		}
		if filtered := searchutil.FilterResults(kw, []*model.MovieSearchResult{result}); len(filtered) == 0 {
			return nil, provider.ErrInfoNotFound
		}
		return []*model.MovieSearchResult{result}, nil
	}
	results, parseErr := p.parseSearchResults(body, numeric, kw)
	if parseErr != nil {
		return nil, parseErr
	}
	return results, nil
}

func (p *FC2DB) parseSearchResults(body []byte, numeric bool, kw string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("FC2DB: parse search: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	processLink := func(a *goquery.Selection) {
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		m := workURLRe.FindStringSubmatch(href)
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
		img := a.Find("img").First()
		cover := strings.TrimSpace(img.AttrOr("src", ""))
		if cover == "" {
			cover = strings.TrimSpace(img.AttrOr("data-src", ""))
		}
		title := cleanText(a.Find("div.font-bold").First().Text())
		if title == "" {
			title = cleanText(img.AttrOr("alt", ""))
		}
		if title == "" {
			return
		}
		cardText := cleanText(a.Text())
		release := ""
		if mDate := datePattern.FindString(cardText); mDate != "" {
			release = mDate
		}
		seen[id] = struct{}{}
		result := &model.MovieSearchResult{
			ID:          id,
			Number:      "FC2-" + id,
			Title:       title,
			Provider:    p.Name(),
			Homepage:    fmt.Sprintf("%s/work/%s/", baseURL, id),
			ThumbURL:    cover,
			CoverURL:    cover,
			ReleaseDate: parser.ParseDate(release),
		}
		if result.IsValid() {
			results = append(results, result)
		}
	}
	// Restrict to the main "作品" result section when present.
	doc.Find("section").Each(func(_ int, sec *goquery.Selection) {
		heading := cleanText(sec.Find("h2").First().Text())
		if !strings.Contains(heading, "作品") ||
			strings.Contains(heading, "おすすめ") ||
			strings.Contains(heading, "関連") ||
			strings.Contains(heading, "人気") {
			return
		}
		sec.Find(`a[href*="/work/"]`).Each(func(_ int, a *goquery.Selection) {
			if a.Find("img").Length() == 0 {
				return
			}
			processLink(a)
		})
	})
	if len(results) == 0 {
		doc.Find(`a[href*="/work/"]`).Each(func(_ int, a *goquery.Selection) {
			if a.Find("img").Length() == 0 {
				return
			}
			if a.Parents().Filter("footer, nav, header").Length() > 0 {
				return
			}
			processLink(a)
		})
	}
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	// Non-numeric searches can also land on the site's recommendation/popular
	// list; keep only results relevant to identifier-like keywords and drop
	// invalid entries.
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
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
