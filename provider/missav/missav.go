package missav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly/v2"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/fetch"
	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/domainpool"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/flaresolverr"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/javnumber"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*MissAV)(nil)
	_ provider.MovieSearcher = (*MissAV)(nil)
	_ provider.Fetcher       = (*MissAV)(nil)
	_ provider.DomainSetter  = (*MissAV)(nil)
	_ provider.URLMatcher    = (*MissAV)(nil)

	detailSlugRe        = regexp.MustCompile(`(?i)^[a-z][a-z0-9]{0,31}[-_\s]?\d{2,8}$`)
	variantSlugRe       = regexp.MustCompile(`(?i)(?:uncensored(?:-leak)?|leak|english-subtitle|chinese-subtitle|japanese-subtitle|subtitle)$`)
	dmPrefixRe          = regexp.MustCompile(`(?i)^dm\d+$`)
	resultCardLinkRe    = regexp.MustCompile(`(?is)<a\b[^>]*class="[^"]*text-secondary[^"]*"[^>]*\bhref="(?:https?://[^"]+)?/(?:dm\d+/)?(?:ja|en|cn|zh|ko)/[a-z][a-z0-9-]*\d{2,8}[a-z0-9-]*(?:[#?][^"]*)?"`)
	resultCardLinkRevRe = regexp.MustCompile(`(?is)<a\b[^>]*\bhref="(?:https?://[^"]+)?/(?:dm\d+/)?(?:ja|en|cn|zh|ko)/[a-z][a-z0-9-]*\d{2,8}[a-z0-9-]*(?:[#?][^"]*)?"[^>]*class="[^"]*text-secondary[^"]*"`)
	infoLabelRe         = regexp.MustCompile(`(?i)品番\s*[:：]`)
	errAntiBotChallenge = errors.New("MissAV returned an anti-bot challenge")
)

const (
	Name         = "MissAV"
	Priority     = 1000 - 18
	baseURL      = "https://missav.ws/"
	pageCacheTTL = 15 * time.Minute
)

var reservedSegments = map[string]struct{}{
	"search": {}, "ja": {}, "en": {}, "cn": {}, "zh": {}, "ko": {}, "ms": {}, "th": {},
	"de": {}, "fr": {}, "vi": {}, "id": {}, "fil": {}, "pt": {},
	"actresses": {}, "actors": {}, "genres": {}, "makers": {}, "series": {}, "labels": {},
	"directors": {}, "site": {}, "new": {}, "release": {}, "today-hot": {}, "weekly-hot": {},
	"monthly-hot": {}, "uncensored-leak": {}, "english-subtitle": {}, "chinese-subtitle": {},
	"japanese-subtitle": {}, "subtitle": {}, "vip": {}, "saved": {}, "playlists": {},
	"history": {}, "contact": {}, "ads": {}, "terms": {}, "upload": {},
}

type cachedPage struct {
	body      []byte
	finalURL  string
	expiresAt time.Time
}

// MissAV provides metadata from MissAV's Japanese search and detail pages.
type MissAV struct {
	*fetch.Fetcher
	*scraper.Scraper
	domains *domainpool.Pool

	flareMu     sync.RWMutex
	flareClient *flaresolverr.Client

	cacheMu sync.RWMutex
	cache   map[string]cachedPage
}

func New() *MissAV {
	return &MissAV{
		Fetcher: fetch.Default(&fetch.Config{Referer: baseURL}),
		Scraper: scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese,
			scraper.WithHeaders(map[string]string{
				"Referer":         baseURL,
				"Accept-Language": "ja-JP,ja;q=0.9",
			})),
		domains: domainpool.New(),
		cache:   make(map[string]cachedPage),
	}
}

func (m *MissAV) SetBackupDomains(domains []string) error {
	return m.domains.SetBackups(domains)
}

func (m *MissAV) Domains() []string {
	return m.domains.Domains(m.URL())
}

func (m *MissAV) MatchesURL(u *url.URL) bool {
	return u != nil && (m.domains.Matches(m.URL(), u) || m.isSiteHost(u.Hostname()))
}

// SetFlareSolverr enables Cloudflare challenge solving for this provider.
func (m *MissAV) SetFlareSolverr(endpoint string) error {
	if err := m.Scraper.SetFlareSolverr(endpoint); err != nil {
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

	m.flareMu.Lock()
	m.flareClient = client
	m.flareMu.Unlock()
	return nil
}

func (m *MissAV) NormalizeMovieID(id string) string {
	return normalizeDetailID(id)
}

func (m *MissAV) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || !m.MatchesURL(u) {
		return "", provider.ErrInvalidURL
	}
	if id := m.detailIDFromURL(u, true); id != "" {
		return id, nil
	}
	return "", provider.ErrInvalidURL
}

// detailIDFromURL extracts a detail slug from URL path segments. When
// allowVariant is false any variant slug (leak/subtitle) is rejected; when true
// the slug is normalized back to the main release number.
func (m *MissAV) detailIDFromURL(u *url.URL, allowVariant bool) string {
	if u == nil {
		return ""
	}
	segments := splitPath(u.Path)
	hasVariant := false
	for _, segment := range segments {
		if variantSlugRe.MatchString(segment) {
			hasVariant = true
			if !allowVariant {
				return ""
			}
		}
	}
	for i := len(segments) - 1; i >= 0; i-- {
		segment := segments[i]
		if isReservedSegment(segment) {
			continue
		}
		if !allowVariant && variantSlugRe.MatchString(segment) {
			continue
		}
		raw := strings.TrimSuffix(segment, path.Ext(segment))
		if hasVariant && allowVariant {
			if id := javnumber.Normalize(raw); id != "" {
				return id
			}
			continue
		}
		if id := normalizeDetailID(raw); id != "" {
			return id
		}
	}
	return ""
}

func (m *MissAV) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = m.NormalizeMovieID(id)
	if id == "" {
		return nil, provider.ErrInvalidID
	}

	var lastErr error
	for _, base := range m.domains.Candidates(m.URL()) {
		results, err := m.searchMovie(base, id)
		if err != nil {
			if stopDomainFallback(err) {
				return nil, err
			}
			lastErr = err
			continue
		}
		if len(results) == 0 {
			return nil, provider.ErrInfoNotFound
		}

		var match *model.MovieSearchResult
		for _, result := range results {
			if result != nil && strings.EqualFold(result.Number, id) {
				match = result
				break
			}
		}
		if match == nil {
			return nil, provider.ErrInfoNotFound
		}

		info, err := m.getMovieInfoByURL(base, match.Homepage, match.ID)
		if err == nil {
			return info, nil
		}
		if stopDomainFallback(err) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (m *MissAV) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := m.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, provider.ErrInvalidURL
	}
	if isSearchURL(u) {
		return m.GetMovieInfoByID(id)
	}

	base := m.baseForURL(u)
	cleanURL := stripFragment(rawURL)
	body, finalURL, err := m.fetchPage(cleanURL)
	if err != nil {
		if stopDomainFallback(err) {
			return nil, err
		}
		return m.GetMovieInfoByID(id)
	}
	homepage := finalURL
	if homepage == "" {
		homepage = cleanURL
	}
	return m.parseMovieInfo(base, body, id, homepage)
}

func (m *MissAV) NormalizeMovieKeyword(keyword string) string {
	return javnumber.Normalize(number.Trim(cleanText(keyword)))
}

func (m *MissAV) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	keyword = m.NormalizeMovieKeyword(keyword)
	if keyword == "" {
		return nil, provider.ErrInvalidKeyword
	}

	var lastErr error
	for _, base := range m.domains.Candidates(m.URL()) {
		results, err := m.searchMovie(base, keyword)
		if err == nil {
			return results, nil
		}
		if stopDomainFallback(err) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (m *MissAV) searchMovie(base *url.URL, keyword string) ([]*model.MovieSearchResult, error) {
	body, finalURL, err := m.fetchPage(m.searchURL(base, keyword))
	if err != nil {
		return nil, err
	}
	return m.parseSearchResults(base, body, finalURL, keyword)
}

func (m *MissAV) getMovieInfoByURL(base *url.URL, rawURL, id string) (*model.MovieInfo, error) {
	body, finalURL, err := m.fetchPage(rawURL)
	if err != nil {
		return nil, err
	}
	homepage := finalURL
	if homepage == "" {
		homepage = stripFragment(rawURL)
	}
	return m.parseMovieInfo(base, body, id, homepage)
}

func (m *MissAV) searchURL(base *url.URL, keyword string) string {
	return base.ResolveReference(&url.URL{
		Path: "/ja/search/" + keyword,
	}).String()
}

func (m *MissAV) fetchPage(rawURL string) ([]byte, string, error) {
	rawURL = stripFragment(rawURL)
	if body, finalURL, ok := m.getCachedPage(rawURL); ok {
		return body, finalURL, nil
	}

	body, finalURL, statusCode, requestErr := m.directFetch(rawURL)
	if statusCode == http.StatusNotFound || (len(body) > 0 && detectNotFoundPage(body) != nil) {
		return nil, "", provider.ErrInfoNotFound
	}

	needsFallback := requestErr != nil || len(body) == 0 ||
		detectPageError(body) != nil || !looksLikeMissAVPage(body)
	if needsFallback && m.hasFlareClient() {
		body, finalURL, err := m.fetchWithFlareSolverr(rawURL)
		if err != nil {
			return nil, "", err
		}
		m.cachePage(rawURL, body, finalURL)
		return body, finalURL, nil
	}

	if len(body) > 0 {
		if err := detectPageError(body); err != nil {
			return nil, "", err
		}
		if !looksLikeMissAVPage(body) {
			return nil, "", fmt.Errorf("%s: unrecognized page", Name)
		}
	}
	if requestErr != nil {
		return nil, "", requestErr
	}
	if len(body) == 0 {
		return nil, "", fmt.Errorf("%s: empty response", Name)
	}
	m.cachePage(rawURL, body, finalURL)
	return body, finalURL, nil
}

func (m *MissAV) directFetch(rawURL string) ([]byte, string, int, error) {
	c := m.ClonedCollector()

	var (
		body        []byte
		finalURL    = rawURL
		statusCode  int
		responseErr error
	)
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		referer := (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/"}).String()
		c.OnRequest(func(r *colly.Request) {
			r.Headers.Set("Referer", referer)
		})
	}
	c.OnResponse(func(r *colly.Response) {
		body = append([]byte(nil), r.Body...)
		statusCode = r.StatusCode
		if r.Request != nil && r.Request.URL != nil {
			finalURL = r.Request.URL.String()
		}
	})
	c.OnError(func(r *colly.Response, err error) {
		if r == nil {
			responseErr = fmt.Errorf("%s: request failed: %w", Name, err)
			return
		}
		statusCode = r.StatusCode
		if len(r.Body) > 0 {
			body = append([]byte(nil), r.Body...)
		}
		responseErr = fmt.Errorf("%s: request failed with HTTP %d: %w", Name, r.StatusCode, err)
	})

	visitErr := c.Visit(rawURL)
	if responseErr != nil {
		return body, finalURL, statusCode, responseErr
	}
	if visitErr != nil {
		return body, finalURL, statusCode, visitErr
	}
	return body, finalURL, statusCode, nil
}

func (m *MissAV) fetchWithFlareSolverr(rawURL string) ([]byte, string, error) {
	m.flareMu.RLock()
	client := m.flareClient
	m.flareMu.RUnlock()
	if client == nil {
		return nil, "", errAntiBotChallenge
	}

	headers := make(http.Header)
	headers.Set("Accept-Language", "ja-JP,ja;q=0.9")
	headers.Set("Referer", m.URL().String())
	solution, err := client.Do(context.Background(), http.MethodGet, rawURL, flaresolverr.RequestOptions{
		Headers:       headers,
		WaitInSeconds: 3,
	})
	if err != nil {
		return nil, "", fmt.Errorf("%s: FlareSolverr fallback failed: %w", Name, err)
	}
	if solution == nil {
		return nil, "", fmt.Errorf("%s: FlareSolverr returned no solution", Name)
	}
	if solution.Status == http.StatusNotFound {
		return nil, "", provider.ErrInfoNotFound
	}
	if solution.Status < http.StatusOK || solution.Status >= http.StatusMultipleChoices {
		return nil, "", fmt.Errorf("%s: FlareSolverr target returned HTTP %d", Name, solution.Status)
	}
	body := []byte(solution.Body)
	if len(body) == 0 {
		return nil, "", fmt.Errorf("%s: FlareSolverr returned an empty response", Name)
	}
	if err := detectPageError(body); err != nil {
		return nil, "", err
	}
	if detectNotFoundPage(body) != nil {
		return nil, "", provider.ErrInfoNotFound
	}
	if !looksLikeMissAVPage(body) {
		return nil, "", fmt.Errorf("%s: unrecognized page", Name)
	}
	finalURL := stripFragment(strings.TrimSpace(solution.URL))
	if finalURL == "" {
		finalURL = rawURL
	}
	return body, finalURL, nil
}

func (m *MissAV) hasFlareClient() bool {
	m.flareMu.RLock()
	defer m.flareMu.RUnlock()
	return m.flareClient != nil
}

func (m *MissAV) getCachedPage(key string) ([]byte, string, bool) {
	m.cacheMu.RLock()
	entry, ok := m.cache[key]
	m.cacheMu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, "", false
	}
	return append([]byte(nil), entry.body...), entry.finalURL, true
}

func (m *MissAV) cachePage(key string, body []byte, finalURL string) {
	if len(body) == 0 {
		return
	}
	m.cacheMu.Lock()
	m.cache[key] = cachedPage{
		body:      append([]byte(nil), body...),
		finalURL:  finalURL,
		expiresAt: time.Now().Add(pageCacheTTL),
	}
	m.cacheMu.Unlock()
}

func (m *MissAV) parseSearchResults(base *url.URL, body []byte, finalURL, keyword string) ([]*model.MovieSearchResult, error) {
	if err := detectPageError(body); err != nil {
		return nil, err
	}
	if detectNotFoundPage(body) != nil {
		return nil, provider.ErrInfoNotFound
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse search response: %w", Name, err)
	}

	if isDetailPage(doc) {
		id := ""
		if u, parseErr := url.Parse(finalURL); parseErr == nil {
			id = m.detailIDFromURL(u, true)
		}
		if id == "" {
			id = keyword
		}
		homepage := stripFragment(finalURL)
		if homepage == "" || isSearchURLString(homepage) {
			homepage = base.ResolveReference(&url.URL{Path: "/ja/" + strings.ToLower(id)}).String()
		}
		info, parseErr := m.parseMovieInfo(base, body, id, homepage)
		if parseErr != nil {
			return nil, parseErr
		}
		if !strings.EqualFold(info.Number, keyword) && !strings.EqualFold(info.ID, keyword) {
			return []*model.MovieSearchResult{}, nil
		}
		return []*model.MovieSearchResult{info.ToSearchResult()}, nil
	}

	mainResults := make([]*model.MovieSearchResult, 0)
	variantResults := make([]*model.MovieSearchResult, 0)
	seenMain := make(map[string]struct{})
	seenVariant := make(map[string]struct{})
	items := doc.Find(".thumbnail.group")
	items.Each(func(_ int, item *goquery.Selection) {
		link, href := m.findResultLink(item)
		if href == "" {
			return
		}
		homepage := stripFragment(m.absoluteURL(base, href))
		if homepage == "" {
			return
		}
		u, parseErr := url.Parse(homepage)
		if parseErr != nil {
			return
		}
		variant := hasVariantSegment(u)
		id := m.detailIDFromURL(u, variant)
		if id == "" || !strings.EqualFold(id, keyword) {
			return
		}

		seen := seenMain
		target := &mainResults
		if variant {
			seen = seenVariant
			target = &variantResults
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}

		title := firstText(link)
		if title == "" {
			title = firstAttr(link, "title", "alt")
		}
		if title == "" {
			title = firstAttr(item.Find("img").First(), "alt")
		}
		if title == "" {
			title = id
		}
		title = javnumber.CleanTitle(title, id)
		if title == "" {
			title = id
		}
		cover := upgradeCoverURL(m.absoluteURL(base, firstAttr(item.Find("img").First(),
			"data-src", "data-original", "src")))
		result := &model.MovieSearchResult{
			ID:          id,
			Number:      id,
			Title:       title,
			Provider:    m.Name(),
			Homepage:    homepage,
			ThumbURL:    cover,
			CoverURL:    cover,
			ReleaseDate: parser.ParseDate(item.Find("time").First().Text()),
		}
		if result.IsValid() {
			*target = append(*target, result)
		}
	})
	if len(mainResults) > 0 {
		return mainResults, nil
	}
	if len(variantResults) > 0 {
		return variantResults, nil
	}
	if items.Length() > 0 || hasNoSearchResults(doc) {
		return []*model.MovieSearchResult{}, nil
	}
	return nil, fmt.Errorf("%s: unrecognized search response", Name)
}

func (m *MissAV) findResultLink(item *goquery.Selection) (*goquery.Selection, string) {
	candidates := item.Find(".my-2 a[href]")
	if candidates.Length() == 0 {
		candidates = item.Find("a[href]")
	}
	var selected *goquery.Selection
	href := ""
	candidates.EachWithBreak(func(_ int, link *goquery.Selection) bool {
		value, ok := link.Attr("href")
		value = strings.TrimSpace(value)
		if !ok || value == "" || strings.HasPrefix(strings.ToLower(value), "javascript:") {
			return true
		}
		u, err := url.Parse(m.absoluteURL(m.URL(), value))
		if err != nil {
			return true
		}
		if hasVariantSegment(u) || m.detailIDFromURL(u, false) != "" || m.detailIDFromURL(u, true) != "" {
			selected = link
			href = value
			return false
		}
		return true
	})
	return selected, href
}

func (m *MissAV) parseMovieInfo(base *url.URL, body []byte, id, homepage string) (*model.MovieInfo, error) {
	if err := detectPageError(body); err != nil {
		return nil, err
	}
	if detectNotFoundPage(body) != nil {
		return nil, provider.ErrInfoNotFound
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse detail response: %w", Name, err)
	}

	info := &model.MovieInfo{
		ID:            id,
		Provider:      m.Name(),
		Homepage:      homepage,
		Title:         firstText(doc.Find("h1").First()),
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}
	if info.Title == "" {
		info.Title = firstAttr(doc.Find(`meta[property="og:title"]`).First(), "content")
	}

	info.CoverURL = m.absoluteURL(base,
		firstAttr(doc.Find(`meta[property="og:image"]`).First(), "content"))
	video := doc.Find("video.player").First()
	if info.CoverURL == "" {
		info.CoverURL = m.absoluteURL(base, firstAttr(video, "data-poster", "poster"))
	}
	info.ThumbURL = info.CoverURL

	metadataRows := findMetadataRows(doc)
	metadataRows.Each(func(_ int, row *goquery.Selection) {
		labelNode := row.ChildrenFiltered("span").First()
		if labelNode.Length() == 0 {
			labelNode = row.Find("span").First()
		}
		if labelNode.Length() == 0 {
			return
		}
		labelText := cleanText(labelNode.Text())
		label := strings.Trim(labelText, ":：")
		value := cleanText(strings.TrimPrefix(cleanText(row.Text()), labelText))
		value = strings.Trim(value, ":：- ")

		switch label {
		case "品番", "番号", "ID":
			if n := javnumber.Normalize(value); n != "" {
				info.Number = n
			}
		case "配信開始日", "発売日", "発売開始日":
			dateText := firstText(row.Find("time").First())
			if dateText == "" {
				dateText = value
			}
			if date := parser.ParseDate(dateText); time.Time(date).Year() > 1 {
				info.ReleaseDate = date
			}
		case "女優", "出演者":
			row.Find("a").Each(func(_ int, actor *goquery.Selection) {
				info.Actors = appendUnique(info.Actors, actor.Text())
			})
			if len(info.Actors) == 0 {
				info.Actors = appendUnique(info.Actors, value)
			}
		case "ジャンル", "タグ":
			row.Find("a").Each(func(_ int, genre *goquery.Selection) {
				info.Genres = appendUnique(info.Genres, genre.Text())
			})
			if len(info.Genres) == 0 && value != "" {
				for _, item := range strings.FieldsFunc(value, func(r rune) bool {
					return r == ',' || r == '、' || r == '，'
				}) {
					info.Genres = appendUnique(info.Genres, item)
				}
			}
		case "シリーズ":
			info.Series = firstNonEmpty(firstText(row.Find("a").First()), value)
		case "メーカー", "メーカー名":
			info.Maker = firstNonEmpty(firstText(row.Find("a").First()), value)
		case "監督":
			info.Director = firstNonEmpty(firstText(row.Find("a").First()), value)
		case "レーベル":
			info.Label = firstNonEmpty(firstText(row.Find("a").First()), value)
		}
	})

	// Only use the explicit synopsis block from the video details tab. Meta
	// descriptions can be site boilerplate on pages without a synopsis.
	if summary := firstText(doc.Find("div.text-secondary.break-all").First()); summary != "" {
		info.Summary = cleanText(summary)
	}
	if duration := parser.ParseInt(firstAttr(
		doc.Find(`meta[property="og:video:duration"]`).First(), "content")); duration > 0 {
		info.Runtime = duration / 60
	}
	info.PreviewVideoURL = m.absoluteURL(base, firstAttr(doc.Find(
		"video.player source, video.player").First(), "data-src", "src"))
	if !isHTTPURL(info.PreviewVideoURL) {
		info.PreviewVideoURL = previewURLFromCover(info.CoverURL)
	}

	if info.Number == "" {
		info.Number = javnumber.Find(info.Title)
	}
	if info.Number == "" {
		info.Number = id
	}
	info.Title = javnumber.CleanTitle(info.Title, info.Number)

	if info.Title == "" || info.Number == "" {
		if doc.Find("h1").Length() == 0 {
			return nil, provider.ErrInfoNotFound
		}
		return nil, fmt.Errorf("%s: unrecognized detail response", Name)
	}
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func findMetadataRows(doc *goquery.Document) *goquery.Selection {
	var rows *goquery.Selection
	doc.Find("div.space-y-2").EachWithBreak(func(_ int, container *goquery.Selection) bool {
		children := container.ChildrenFiltered("div.text-secondary")
		if children.Length() < 2 {
			return true
		}
		text := children.Text()
		if strings.Contains(text, "品番") || strings.Contains(text, "配信開始日") ||
			strings.Contains(text, "女優") || strings.Contains(text, "ジャンル") {
			rows = children
			return false
		}
		return true
	})
	if rows != nil && rows.Length() > 0 {
		return rows
	}
	return doc.Find("div.text-secondary").FilterFunction(func(_ int, row *goquery.Selection) bool {
		labelNode := row.ChildrenFiltered("span").First()
		if labelNode.Length() == 0 {
			return false
		}
		label := strings.TrimSpace(labelNode.Text())
		return strings.HasSuffix(label, ":") || strings.HasSuffix(label, "：")
	})
}

func isDetailPage(doc *goquery.Document) bool {
	if doc.Find("video.player").Length() > 0 {
		return true
	}
	if doc.Find(`meta[property="og:image"]`).FilterFunction(func(_ int, s *goquery.Selection) bool {
		return strings.Contains(strings.ToLower(s.AttrOr("content", "")), "/cover-n.jpg")
	}).Length() > 0 {
		return true
	}
	rows := findMetadataRows(doc)
	if rows.Length() == 0 {
		return false
	}
	found := false
	rows.EachWithBreak(func(_ int, row *goquery.Selection) bool {
		labelNode := row.ChildrenFiltered("span").First()
		if labelNode.Length() == 0 {
			return true
		}
		label := strings.Trim(cleanText(labelNode.Text()), ":：")
		if label == "品番" || label == "番号" || label == "ID" {
			found = true
			return false
		}
		return true
	})
	return found
}

func (m *MissAV) baseForURL(u *url.URL) *url.URL {
	if u != nil && u.Scheme != "" && u.Host != "" {
		return &url.URL{Scheme: u.Scheme, Host: u.Host}
	}
	return m.URL()
}

func isSearchURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	for _, segment := range splitPath(u.Path) {
		if strings.EqualFold(segment, "search") {
			return true
		}
	}
	return false
}

func isSearchURLString(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && isSearchURL(u)
}

func hasVariantSegment(u *url.URL) bool {
	if u == nil {
		return false
	}
	for _, segment := range splitPath(u.Path) {
		if variantSlugRe.MatchString(segment) {
			return true
		}
	}
	return false
}

func isReservedSegment(segment string) bool {
	segment = strings.ToLower(strings.TrimSpace(segment))
	if segment == "" || dmPrefixRe.MatchString(segment) {
		return true
	}
	_, ok := reservedSegments[segment]
	return ok
}

func (m *MissAV) isSiteHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	hosts := []string{m.URL().Hostname(), "missav.ws", "missav.ai", "missav123.com"}
	for _, raw := range hosts {
		baseHost := strings.TrimPrefix(strings.ToLower(raw), "www.")
		if host == baseHost || host == "www."+baseHost {
			return true
		}
	}
	return false
}

func (m *MissAV) absoluteURL(base *url.URL, rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || strings.HasPrefix(strings.ToLower(rawURL), "data:") {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return base.ResolveReference(u).String()
}

func stopDomainFallback(err error) bool {
	return errors.Is(err, provider.ErrInfoNotFound) ||
		errors.Is(err, provider.ErrInvalidID) ||
		errors.Is(err, provider.ErrInvalidKeyword)
}

func hasNoSearchResults(doc *goquery.Document) bool {
	text := strings.ToLower(cleanText(doc.Text()))
	for _, marker := range []string{
		"no results",
		"not found",
		"見つかりませんでした",
		"該当する作品はありません",
		"検索結果がありません",
		"0件",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func isHTTPURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

func previewURLFromCover(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	segments := splitPath(u.Path)
	if len(segments) < 2 {
		return ""
	}
	preview := *u
	preview.Path = path.Join("/", segments[len(segments)-2], "preview.mp4")
	preview.RawPath = ""
	preview.RawQuery = ""
	preview.Fragment = ""
	return preview.String()
}

func normalizeDetailID(raw string) string {
	raw = cleanText(raw)
	raw = strings.TrimSuffix(raw, path.Ext(raw))
	raw = strings.Trim(raw, "/ ")
	if raw == "" || !detailSlugRe.MatchString(raw) {
		return ""
	}
	return javnumber.Normalize(raw)
}

func splitPath(value string) []string {
	raw := strings.Split(strings.Trim(value, "/"), "/")
	segments := make([]string, 0, len(raw))
	for _, segment := range raw {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	return segments
}

func detectPageError(body []byte) error {
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "<title>just a moment...</title>") ||
		strings.Contains(lower, "just a moment...") ||
		strings.Contains(lower, "<title>attention required! | cloudflare</title>") ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "cf-chl") ||
		strings.Contains(lower, "__cf_chl_") ||
		strings.Contains(lower, "id=\"challenge-form\"") ||
		strings.Contains(lower, "id='challenge-form'") ||
		strings.Contains(lower, "performing security verification") ||
		strings.Contains(lower, "正在執行安全驗證") ||
		strings.Contains(lower, "正在执行安全验证") {
		return errAntiBotChallenge
	}
	return nil
}

func detectNotFoundPage(body []byte) error {
	lower := strings.ToLower(string(body))
	for _, marker := range []string{
		"<title>404",
		"404 not found",
		"page not found",
		"ページが見つかりません",
		"お探しのページ",
		"このページは存在しません",
	} {
		if strings.Contains(lower, marker) {
			return provider.ErrInfoNotFound
		}
	}
	return nil
}

func looksLikeMissAVPage(body []byte) bool {
	lower := strings.ToLower(string(body))
	// Detail page markers that only appear when real metadata is rendered.
	if strings.Contains(lower, "og:video:duration") ||
		strings.Contains(lower, `class="player"`) && strings.Contains(lower, "data-poster=") ||
		infoLabelRe.Match(body) {
		return true
	}
	// Rendered search result cards must contain a real href to a detail slug,
	// not just Alpine :href templates or navigation links.
	if resultCardLinkRe.Match(body) || resultCardLinkRevRe.Match(body) {
		return true
	}
	// Legitimate empty result pages.
	for _, marker := range []string{
		"見つかりませんでした",
		"該当する作品はありません",
		"検索結果がありません",
		"no results",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func upgradeCoverURL(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	return strings.Replace(rawURL, "cover-t.jpg", "cover-n.jpg", 1)
}

func stripFragment(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Fragment == "" {
		return rawURL
	}
	u.Fragment = ""
	return u.String()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func firstText(selection *goquery.Selection) string {
	if selection.Length() == 0 {
		return ""
	}
	return cleanText(selection.First().Text())
}

func firstAttr(selection *goquery.Selection, names ...string) string {
	for _, name := range names {
		if value, ok := selection.Attr(name); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func cleanText(value string) string {
	return javnumber.CleanText(value)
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
