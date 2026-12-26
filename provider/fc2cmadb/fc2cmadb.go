package fc2cmadb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gocolly/colly/v2"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/fc2/fc2util"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*FC2CMADB)(nil)
	_ provider.MovieSearcher = (*FC2CMADB)(nil)
)

const (
	Name     = "FC2CMADB"
	Priority = 1000 - 2

	chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	dataPageRe   = regexp.MustCompile(`(?s)<script[^>]*\bdata-page=["']app["'][^>]*>(.*?)</script>`)
	articleURLRe = regexp.MustCompile(`/articles/(\d+)`)
	digitsRe     = regexp.MustCompile(`^\d+$`)
)

type FC2CMADB struct {
	*scraper.Scraper
}

func New() *FC2CMADB {
	return &FC2CMADB{scraper.NewDefaultScraper(Name, "https://fc2cmadb.com/", Priority, language.Japanese)}
}

func (p *FC2CMADB) base() string {
	return strings.TrimRight(p.URL().String(), "/")
}

func (p *FC2CMADB) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if num := fc2util.ParseNumber(id); num != "" {
		return num
	}
	if strings.Contains(id, "/") {
		if u, err := url.Parse(id); err == nil {
			if m := articleURLRe.FindStringSubmatch(u.Path); len(m) == 2 {
				return m[1]
			}
			if kw := strings.TrimSpace(u.Query().Get("keyword")); digitsRe.MatchString(kw) {
				return kw
			}
		}
	}
	if m := articleURLRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	return ""
}

func (p *FC2CMADB) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if num := fc2util.ParseNumber(keyword); num != "" {
		return num
	}
	return keyword
}

func (p *FC2CMADB) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if m := articleURLRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return m[1], nil
	}
	if kw := strings.TrimSpace(u.Query().Get("keyword")); digitsRe.MatchString(kw) {
		return kw, nil
	}
	return "", provider.ErrInvalidURL
}

func (p *FC2CMADB) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = p.NormalizeMovieID(id)
	if id == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(fmt.Sprintf("%s/articles/%s", p.base(), id))
}

func (p *FC2CMADB) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		id = p.NormalizeMovieID(rawURL)
	}
	if id == "" {
		return nil, provider.ErrInvalidURL
	}
	homepage := fmt.Sprintf("%s/articles/%s", p.base(), id)
	body, finalURL, status, err := p.get(homepage, nil)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = finalURL
	info, meta, err := p.parseArticlePage(body, homepage)
	if err != nil {
		return nil, err
	}
	// Fetch deferred actresses through Inertia partial reload when available.
	if len(info.Actors) == 0 && meta != nil && meta.Version != "" && meta.Component != "" {
		if actors := p.fetchActresses(finalURLOr(homepage, finalURL), meta); len(actors) > 0 {
			info.Actors = actors
		}
	}
	return info, nil
}

func finalURLOr(fallback, actual string) string {
	if actual != "" {
		return actual
	}
	return fallback
}

type inertiaPage struct {
	Component     string              `json:"component"`
	Version       string              `json:"version"`
	URL           string              `json:"url"`
	Props         json.RawMessage     `json:"props"`
	DeferredProps map[string][]string `json:"deferredProps"`
}

type inertiaProps struct {
	Article   json.RawMessage `json:"article"`
	Articles  json.RawMessage `json:"articles"`
	Actresses []actor         `json:"actresses"`
}

type actor struct {
	Name string `json:"name"`
}

type flexID string

func (f *flexID) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "null" || s == "" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		*f = flexID(v)
		return nil
	}
	*f = flexID(s)
	return nil
}

func (f flexID) String() string { return string(f) }

type article struct {
	ID          int64           `json:"id"`
	Title       string          `json:"title"`
	VideoID     flexID          `json:"video_id"`
	Censored    string          `json:"censored"`
	NotFound    json.RawMessage `json:"not_found"`
	ReleaseDate string          `json:"release_date"`
	Duration    string          `json:"duration"`
	ImageURL    string          `json:"image_url"`
	Writer      struct {
		Name string `json:"name"`
	} `json:"writer"`
	Tags []struct {
		Name string `json:"name"`
	} `json:"tags"`
	Actresses []actor `json:"actresses"`
}

type articlesPayload struct {
	Data []article `json:"data"`
}

type inertiaMeta struct {
	Component string
	Version   string
}

func extractPage(body []byte) (*inertiaPage, error) {
	m := dataPageRe.FindSubmatch(body)
	if len(m) != 2 {
		return nil, fmt.Errorf("FC2CMADB: data-page script not found")
	}
	var page inertiaPage
	if err := json.Unmarshal(m[1], &page); err != nil {
		return nil, fmt.Errorf("FC2CMADB: decode data-page: %w", err)
	}
	return &page, nil
}

func (p *FC2CMADB) parseArticlePage(body []byte, homepage string) (*model.MovieInfo, *inertiaMeta, error) {
	page, err := extractPage(body)
	if err != nil {
		return nil, nil, err
	}
	var props inertiaProps
	if err := json.Unmarshal(page.Props, &props); err != nil {
		return nil, nil, fmt.Errorf("FC2CMADB: decode page props: %w", err)
	}
	if len(props.Article) == 0 || string(props.Article) == "null" {
		return nil, nil, provider.ErrInfoNotFound
	}
	var art article
	if err := json.Unmarshal(props.Article, &art); err != nil {
		return nil, nil, fmt.Errorf("FC2CMADB: decode article: %w", err)
	}
	if isNotFound(art.NotFound) || (art.VideoID.String() == "" && art.Title == "") {
		return nil, nil, provider.ErrInfoNotFound
	}
	info := articleToInfo(art, homepage, p.Name())
	meta := &inertiaMeta{Component: page.Component, Version: page.Version}
	return info, meta, nil
}

func isNotFound(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != "false" && s != "0"
}

func articleToInfo(art article, homepage, providerName string) *model.MovieInfo {
	id := art.VideoID.String()
	if id == "" {
		id = ""
	}
	info := &model.MovieInfo{
		ID:            id,
		Number:        "FC2-" + id,
		Title:         strings.TrimSpace(art.Title),
		Provider:      providerName,
		Homepage:      homepage,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
		Maker:         strings.TrimSpace(art.Writer.Name),
		ReleaseDate:   parser.ParseDate(art.ReleaseDate),
		Runtime:       parser.ParseRuntime(art.Duration),
	}
	if len(art.Actresses) > 0 {
		for _, a := range art.Actresses {
			info.Actors = appendUnique(info.Actors, a.Name)
		}
	}
	for _, tag := range art.Tags {
		name := strings.TrimSpace(tag.Name)
		if name == "" || name == "無" {
			continue
		}
		info.Genres = appendUnique(info.Genres, name)
	}
	image := strings.TrimSpace(art.ImageURL)
	if image != "" && !strings.Contains(strings.ToLower(image), "not_found") {
		info.CoverURL = image
		info.ThumbURL = image
	}
	return info
}

func (p *FC2CMADB) fetchActresses(pageURL string, meta *inertiaMeta) []string {
	headers := map[string]string{
		"X-Inertia":                   "true",
		"X-Inertia-Version":           meta.Version,
		"X-Inertia-Partial-Component": meta.Component,
		"X-Inertia-Partial-Data":      "actresses",
		"X-Requested-With":            "XMLHttpRequest",
		"Accept":                      "text/html, application/xhtml+xml",
	}
	body, _, status, err := p.get(pageURL, headers)
	if err != nil || status != http.StatusOK {
		return nil
	}
	var page inertiaPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil
	}
	var props inertiaProps
	if err := json.Unmarshal(page.Props, &props); err != nil {
		return nil
	}
	actors := make([]string, 0, len(props.Actresses))
	for _, a := range props.Actresses {
		actors = appendUnique(actors, a.Name)
	}
	return actors
}

func (p *FC2CMADB) get(rawURL string, headers map[string]string) (body []byte, finalURL string, status int, err error) {
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 800 * time.Millisecond)
		}
		body, finalURL, status, err = p.getOnce(rawURL, headers)
		if err == nil {
			return body, finalURL, status, nil
		}
		if status == http.StatusNotFound {
			return body, finalURL, status, provider.ErrInfoNotFound
		}
		// Retry transient network errors and rate limiting / server errors.
		if status == http.StatusTooManyRequests || status >= 500 || status == 0 {
			continue
		}
		return body, finalURL, status, err
	}
	return body, finalURL, status, err
}

func (p *FC2CMADB) getOnce(rawURL string, headers map[string]string) (body []byte, finalURL string, status int, err error) {
	c := p.ClonedCollector()
	c.OnRequest(func(r *colly.Request) {
		r.Headers.Set("User-Agent", chromeUA)
		r.Headers.Set("Accept-Language", "ja-JP,ja;q=0.9")
		r.Headers.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		for k, v := range headers {
			r.Headers.Set(k, v)
		}
	})
	c.OnResponse(func(r *colly.Response) {
		body = append([]byte(nil), r.Body...)
		finalURL = r.Request.URL.String()
		status = r.StatusCode
	})
	c.OnError(func(r *colly.Response, e error) {
		if r != nil {
			body = append([]byte(nil), r.Body...)
			if r.Request != nil {
				finalURL = r.Request.URL.String()
			}
			status = r.StatusCode
		}
		err = e
	})
	visitErr := c.Visit(rawURL)
	if len(body) == 0 && visitErr != nil {
		return nil, finalURL, status, fmt.Errorf("FC2CMADB: request failed: %w", visitErr)
	}
	if status == http.StatusNotFound {
		return body, finalURL, status, provider.ErrInfoNotFound
	}
	if err != nil && status == 0 {
		return nil, finalURL, status, fmt.Errorf("FC2CMADB: request failed: %w", err)
	}
	if status >= 400 {
		return body, finalURL, status, fmt.Errorf("FC2CMADB: HTTP %d", status)
	}
	if visitErr != nil && len(body) == 0 {
		return nil, finalURL, status, visitErr
	}
	return body, finalURL, status, nil
}

func (p *FC2CMADB) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	numeric := digitsRe.MatchString(kw)
	if number.IsIdentifierLike(kw) {
		return nil, provider.ErrInfoNotFound
	}
	searchURL := fmt.Sprintf("%s/search?keyword=%s&stype=title", p.base(), url.QueryEscape(kw))
	body, finalURL, status, err := p.get(searchURL, nil)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	// Numeric search usually redirects straight to the detail page.
	if page, perr := extractPage(body); perr == nil && page.Component == "Articles/Show" {
		info, _, perr := p.parseArticlePage(body, canonicalHomepage(p.base(), kw))
		if perr != nil {
			return nil, perr
		}
		if numeric && info.ID != kw {
			return nil, provider.ErrInfoNotFound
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
	page, err := extractPage(body)
	if err != nil {
		return nil, err
	}
	meta := &inertiaMeta{Component: page.Component, Version: page.Version}
	articles, err := p.fetchSearchArticles(finalURLOr(searchURL, finalURL), meta)
	if err != nil {
		return nil, err
	}
	results := make([]*model.MovieSearchResult, 0, len(articles))
	seen := make(map[string]struct{})
	for _, art := range articles {
		id := art.VideoID.String()
		if id == "" {
			continue
		}
		if numeric && id != kw {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		info := articleToInfo(art, canonicalHomepage(p.base(), id), p.Name())
		result := info.ToSearchResult()
		if result.IsValid() {
			results = append(results, result)
		}
	}
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func (p *FC2CMADB) fetchSearchArticles(pageURL string, meta *inertiaMeta) ([]article, error) {
	headers := map[string]string{
		"X-Inertia":                   "true",
		"X-Inertia-Version":           meta.Version,
		"X-Inertia-Partial-Component": meta.Component,
		"X-Inertia-Partial-Data":      "articles",
		"X-Requested-With":            "XMLHttpRequest",
		"Accept":                      "text/html, application/xhtml+xml",
	}
	body, _, status, err := p.get(pageURL, headers)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("FC2CMADB: partial search returned HTTP %d", status)
	}
	// Without X-Inertia handling the site can return a regular HTML page
	// (empty/no-result or challenge) instead of the JSON partial payload.
	if trimmed := bytes.TrimSpace(body); len(trimmed) == 0 || trimmed[0] == '<' {
		return nil, provider.ErrInfoNotFound
	}
	var page inertiaPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("FC2CMADB: decode partial search: %w", err)
	}
	var props inertiaProps
	if err := json.Unmarshal(page.Props, &props); err != nil {
		return nil, fmt.Errorf("FC2CMADB: decode partial search props: %w", err)
	}
	if len(props.Articles) == 0 || string(props.Articles) == "null" {
		return nil, provider.ErrInfoNotFound
	}
	var payload articlesPayload
	if err := json.Unmarshal(props.Articles, &payload); err != nil {
		return nil, fmt.Errorf("FC2CMADB: decode articles: %w", err)
	}
	return payload.Data, nil
}

func canonicalHomepage(base, id string) string {
	return fmt.Sprintf("%s/articles/%s", strings.TrimRight(base, "/"), id)
}

func appendUnique(values []string, value string) []string {
	value = strings.TrimSpace(value)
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
