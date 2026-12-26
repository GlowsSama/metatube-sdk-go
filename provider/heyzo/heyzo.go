package heyzo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/flaresolverr"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider      = (*Heyzo)(nil)
	_ provider.MovieSearcher      = (*Heyzo)(nil)
	_ provider.MovieReviewer      = (*Heyzo)(nil)
	_ provider.FlareSolverrSetter = (*Heyzo)(nil)
)

const (
	Name     = "HEYZO"
	Priority = 1000
)

const (
	baseURL      = "https://www.heyzo.com/"
	movieURL     = "https://www.heyzo.com/movie/%s"
	searchURL    = "https://www.heyzo.com/list/search/1?q=%s"
	chromeUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	requestLimit = 4 << 20
)

var (
	idInputRe      = regexp.MustCompile(`(?i)^(?:heyzo[-_]?)?(\d+)$`)
	urlMovieRe     = regexp.MustCompile(`(?i)/(?:movie|moviepages)/(\d+)`)
	dateJPRe       = regexp.MustCompile(`(\d{4})年(\d{1,2})月(\d{1,2})日`)
	nextImageRe    = regexp.MustCompile(`/_next/image\?url=([^&"'\s>]+)`)
	galleryThumbRe = regexp.MustCompile(`/gallery/thumbnail_(\d+)\.jpg$`)
	runtimeAttrRe  = regexp.MustCompile(`(?s)\\?"attribute_id\\?"\s*:\s*19.{0,400}?(\d{1,2}:\d{2}(?::\d{2})?)`)
	runtimeFullRe  = regexp.MustCompile(`(?i)\\?"full\\?"\s*:\s*\\?"(\d{1,2}:\d{2}(?::\d{2})?)\\?"`)
	scoreRe        = regexp.MustCompile(`\\?"rv_score\\?"\s*:\s*([0-9]+(?:\.[0-9]+)?)`)
	scriptTagRe    = regexp.MustCompile(`(?s)<script[^>]*>(.*?)</script>`)
	nextPushRe     = regexp.MustCompile(`(?s)^self\.__next_f\.push\((.*)\)\s*;?\s*$`)
)

type Heyzo struct {
	*scraper.Scraper

	mu          sync.RWMutex
	flareClient *flaresolverr.Client
}

func New() *Heyzo {
	return &Heyzo{
		Scraper: scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese),
	}
}

func (hzo *Heyzo) SetFlareSolverr(endpoint string) error {
	if strings.TrimSpace(endpoint) == "" {
		hzo.mu.Lock()
		hzo.flareClient = nil
		hzo.mu.Unlock()
		return hzo.Scraper.SetFlareSolverr("")
	}
	client, err := flaresolverr.NewClient(endpoint, 120*time.Second)
	if err != nil {
		return err
	}
	if err := hzo.Scraper.SetFlareSolverr(endpoint); err != nil {
		return err
	}
	hzo.mu.Lock()
	hzo.flareClient = client
	hzo.mu.Unlock()
	return nil
}

func (hzo *Heyzo) getFlareClient() *flaresolverr.Client {
	hzo.mu.RLock()
	defer hzo.mu.RUnlock()
	return hzo.flareClient
}

func heyzoHeaders() http.Header {
	h := make(http.Header)
	h.Set("User-Agent", chromeUA)
	h.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	h.Set("Referer", baseURL)
	return h
}

// fetchPage fetches a HEYZO page. FlareSolverr is preferred when configured
// because bare HTTP requests to detail pages are rejected with a fake 404.
func (hzo *Heyzo) fetchPage(ctx context.Context, target string) (int, []byte, error) {
	if client := hzo.getFlareClient(); client != nil {
		sol, err := client.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
			Headers:       heyzoHeaders(),
			WaitInSeconds: 1,
		})
		if err == nil && sol != nil {
			return sol.Status, []byte(sol.Body), nil
		}
		// HEYZO returns a fake 404 to plain HTTP clients, so never fall back to a
		// direct request when FlareSolverr fails (that turns transient solver
		// errors into bogus 404 responses). Retry once via FlareSolverr instead.
		if err == nil {
			err = errors.New("empty FlareSolverr solution")
		}
		if ctx.Err() == nil {
			sol, retryErr := client.Do(ctx, http.MethodGet, target, flaresolverr.RequestOptions{
				Headers:       heyzoHeaders(),
				WaitInSeconds: 2,
			})
			if retryErr == nil && sol != nil {
				return sol.Status, []byte(sol.Body), nil
			}
		}
		return 0, nil, fmt.Errorf("HEYZO FlareSolverr request failed: %w", err)
	}
	return hzo.directFetch(ctx, target)
}

func (hzo *Heyzo) directFetch(ctx context.Context, target string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header = heyzoHeaders()
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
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

func (hzo *Heyzo) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if strings.Contains(id, "://") {
		if parsed, err := hzo.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
		return ""
	}
	if ss := idInputRe.FindStringSubmatch(id); len(ss) == 2 {
		return padID(ss[1])
	}
	if ss := urlMovieRe.FindStringSubmatch(id); len(ss) == 2 {
		return padID(ss[1])
	}
	return ""
}

func padID(digits string) string {
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		digits = "0"
	}
	for len(digits) < 4 {
		digits = "0" + digits
	}
	return digits
}

func (hzo *Heyzo) ParseMovieIDFromURL(rawURL string) (string, error) {
	homepage, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if ss := urlMovieRe.FindStringSubmatch(homepage.Path); len(ss) == 2 {
		return padID(ss[1]), nil
	}
	return "", provider.ErrInvalidURL
}

func (hzo *Heyzo) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	normalized := hzo.NormalizeMovieID(id)
	if normalized == "" {
		return nil, provider.ErrInvalidID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	status, body, err := hzo.fetchPage(ctx, fmt.Sprintf(movieURL, normalized))
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HEYZO returned HTTP %d for %s", status, normalized)
	}
	info, err := hzo.parseMovieInfoHTML(normalized, string(body))
	if err != nil {
		return nil, err
	}
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func (hzo *Heyzo) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := hzo.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	return hzo.GetMovieInfoByID(id)
}

func (hzo *Heyzo) parseMovieInfoHTML(id, pageHTML string) (*model.MovieInfo, error) {
	if len(strings.TrimSpace(pageHTML)) < 5*1024 {
		return nil, provider.ErrInfoNotFound
	}

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse HEYZO page: %w", err)
	}
	if doc.Find(`[id^="NotFound_Not-Found"]`).Length() > 0 {
		return nil, provider.ErrInfoNotFound
	}
	if doc.Find(`main[id^="Movie_MoviePage"]`).Length() == 0 &&
		doc.Find(`p[class*="Movie_memo"]`).Length() == 0 &&
		doc.Find(`div[class*="Movie_item"]`).Length() == 0 {
		return nil, provider.ErrInfoNotFound
	}
	rsc := extractRSC(pageHTML)

	info := &model.MovieInfo{
		ID:            id,
		Number:        "HEYZO-" + id,
		Provider:      Name,
		Homepage:      fmt.Sprintf(movieURL, id),
		Maker:         "HEYZO",
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	// Title (Japanese h1 / og:title / RSC movie.name).
	title := strings.TrimSpace(doc.Find("main h1").First().Text())
	if title == "" {
		title = strings.TrimSpace(doc.Find("h1").First().Text())
	}
	if title == "" || title == "404" {
		title = strings.TrimSpace(doc.Find(`meta[property="og:title"]`).AttrOr("content", ""))
		title = strings.TrimSpace(strings.TrimSuffix(title, "| HEYZO"))
	}
	if title == "" {
		if ss := regexp.MustCompile(`\\?"name\\?"\s*:\s*"([^"]+)"`).FindStringSubmatch(rsc); len(ss) == 2 {
			title = ss[1]
		}
	}
	info.Title = title

	// Summary.
	doc.Find(`p[class*="Movie_memo"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if text := strings.TrimSpace(s.Text()); text != "" {
			info.Summary = text
			return false
		}
		return true
	})
	if info.Summary == "" {
		info.Summary = strings.TrimSpace(doc.Find(`meta[property="og:description"]`).AttrOr("content", ""))
	}
	if info.Summary == "" {
		info.Summary = strings.TrimSpace(doc.Find(`meta[name="description"]`).AttrOr("content", ""))
	}

	// Actors (DOM links, dedup).
	seenActors := map[string]struct{}{}
	doc.Find(`div[class*="Movie_item"] a[href*="/listpages/actor_"]`).Each(func(_ int, s *goquery.Selection) {
		name := strings.TrimSpace(s.Text())
		if name == "" {
			return
		}
		if _, ok := seenActors[name]; ok {
			return
		}
		seenActors[name] = struct{}{}
		info.Actors = append(info.Actors, name)
	})

	// Release date (DOM "配信日" row, fallback RSC monthly_start_date).
	doc.Find(`div[class*="Movie_item"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		spans := s.Find("span")
		if spans.Length() == 0 {
			return true
		}
		label := strings.TrimSpace(spans.First().Text())
		if label != "配信日" {
			return true
		}
		text := strings.TrimSpace(s.Text())
		text = strings.TrimPrefix(text, label)
		if ss := dateJPRe.FindStringSubmatch(text); len(ss) == 4 {
			info.ReleaseDate = parser.ParseDate(fmt.Sprintf("%s-%02s-%02s", ss[1], ss[2], ss[3]))
			return false
		}
		if time.Time(info.ReleaseDate).IsZero() {
			if d := parser.ParseDate(text); !time.Time(d).IsZero() {
				info.ReleaseDate = d
				return false
			}
		}
		return true
	})
	if time.Time(info.ReleaseDate).IsZero() && rsc != "" {
		if ss := regexp.MustCompile(`\\?"monthly_start_date\\?"\s*:\s*"\$D(\d{4}-\d{2}-\d{2})`).FindStringSubmatch(rsc); len(ss) == 2 {
			info.ReleaseDate = parser.ParseDate(ss[1])
		}
	}

	// Genres (category tags only, not search tags).
	seenGenres := map[string]struct{}{}
	doc.Find(`[class*="Movie_tags"] a[href*="/listpages/category_"]`).Each(func(_ int, s *goquery.Selection) {
		name := strings.TrimSpace(s.Text())
		if name == "" {
			return
		}
		if _, ok := seenGenres[name]; ok {
			return
		}
		seenGenres[name] = struct{}{}
		info.Genres = append(info.Genres, name)
	})

	// Cover / thumb.
	cover := strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", ""))
	if cover != "" {
		info.CoverURL = cover
		info.ThumbURL = cover
	}

	// HLS and MP4 preview.
	if hls := strings.TrimSpace(doc.Find(`meta[property="og:video"]`).AttrOr("content", "")); hls != "" {
		info.PreviewVideoHLSURL = hls
	}
	if cover != "" && strings.Contains(cover, "/images/player_thumbnail.jpg") {
		info.PreviewVideoURL = strings.Replace(cover, "/images/player_thumbnail.jpg", "/sample_low.mp4", 1)
	} else {
		info.PreviewVideoURL = fmt.Sprintf("https://www.heyzo.com/contents/3000/%s/sample_low.mp4", id)
	}

	// Runtime + score from RSC data.
	if rsc != "" {
		if ss := runtimeAttrRe.FindStringSubmatch(rsc); len(ss) == 2 {
			info.Runtime = parser.ParseRuntime(ss[1])
		} else if ss := runtimeFullRe.FindStringSubmatch(rsc); len(ss) == 2 {
			info.Runtime = parser.ParseRuntime(ss[1])
		}
		if ss := scoreRe.FindStringSubmatch(rsc); len(ss) == 2 {
			info.Score = parser.ParseScore(ss[1])
		}
	}

	// Preview images from Next.js gallery images (full-size 001.jpg etc.).
	info.PreviewImages = extractPreviewImages(pageHTML)

	return info, nil
}

func extractRSC(pageHTML string) string {
	var b strings.Builder
	for _, sm := range scriptTagRe.FindAllStringSubmatch(pageHTML, -1) {
		content := strings.TrimSpace(sm[1])
		if !strings.Contains(content, "self.__next_f.push") {
			continue
		}
		push := nextPushRe.FindStringSubmatch(content)
		if len(push) != 2 {
			continue
		}
		var arr []any
		if json.Unmarshal([]byte(push[1]), &arr) != nil {
			continue
		}
		for _, item := range arr {
			if s, ok := item.(string); ok {
				b.WriteString(s)
			}
		}
	}
	return b.String()
}

func extractPreviewImages(pageHTML string) []string {
	unescaped := html.UnescapeString(pageHTML)
	seen := map[string]struct{}{}
	var images []string
	for _, sm := range nextImageRe.FindAllStringSubmatch(unescaped, -1) {
		raw, err := url.QueryUnescape(sm[1])
		if err != nil {
			continue
		}
		if !strings.Contains(raw, "/gallery/") {
			continue
		}
		full := raw
		if ss := galleryThumbRe.FindStringSubmatch(raw); len(ss) == 2 {
			full = galleryThumbRe.ReplaceAllString(raw, "/gallery/$1.jpg")
		}
		if _, ok := seen[full]; ok {
			continue
		}
		seen[full] = struct{}{}
		images = append(images, full)
	}
	sort.Strings(images)
	return images
}

func (hzo *Heyzo) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return ""
	}
	if strings.Contains(keyword, "://") {
		if id, err := hzo.ParseMovieIDFromURL(keyword); err == nil {
			return id
		}
	}
	if ss := idInputRe.FindStringSubmatch(keyword); len(ss) == 2 {
		return padID(ss[1])
	}
	return keyword
}

func (hzo *Heyzo) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	keyword = hzo.NormalizeMovieKeyword(keyword)
	if keyword == "" {
		return nil, provider.ErrInvalidKeyword
	}
	// Pure numeric keyword is a HEYZO ID; the site search does not search numbers.
	if regexp.MustCompile(`^\d{4,6}$`).MatchString(keyword) {
		info, err := hzo.GetMovieInfoByID(keyword)
		if err != nil {
			if errors.Is(err, provider.ErrInfoNotFound) {
				return nil, provider.ErrInfoNotFound
			}
			return nil, err
		}
		return []*model.MovieSearchResult{info.ToSearchResult()}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	target := fmt.Sprintf(searchURL, url.QueryEscape(keyword))
	status, body, err := hzo.fetchPage(ctx, target)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HEYZO search returned HTTP %d", status)
	}
	return hzo.parseSearchHTML(string(body))
}

func (hzo *Heyzo) parseSearchHTML(pageHTML string) ([]*model.MovieSearchResult, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse HEYZO search page: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := map[string]struct{}{}
	doc.Find("div.MuiCard-root").Each(func(_ int, card *goquery.Selection) {
		link := card.Find("a.title").First()
		if link.Length() == 0 {
			link = card.Find(`a[href^="/movie/"]`).First()
		}
		href, _ := link.Attr("href")
		ss := urlMovieRe.FindStringSubmatch(href)
		if len(ss) != 2 {
			return
		}
		id := padID(ss[1])
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		title := strings.TrimSpace(link.Text())
		if title == "" {
			title = strings.TrimSpace(card.Find("a.title div").First().Text())
		}
		if title == "" {
			return
		}
		var releaseDateText string
		card.Find("p").EachWithBreak(func(_ int, p *goquery.Selection) bool {
			if ss := dateJPRe.FindStringSubmatch(strings.TrimSpace(p.Text())); len(ss) == 4 {
				releaseDateText = fmt.Sprintf("%s-%02s-%02s", ss[1], ss[2], ss[3])
				return false
			}
			return true
		})
		thumb := extractCardImage(card.Find("img").First())
		results = append(results, &model.MovieSearchResult{
			ID:          id,
			Number:      "HEYZO-" + id,
			Title:       title,
			Provider:    Name,
			Homepage:    fmt.Sprintf(movieURL, id),
			ThumbURL:    thumb,
			CoverURL:    thumb,
			ReleaseDate: parser.ParseDate(releaseDateText),
		})
	})
	return results, nil
}

func extractCardImage(img *goquery.Selection) string {
	for _, attr := range []string{"srcset", "src"} {
		val, ok := img.Attr(attr)
		if !ok || strings.TrimSpace(val) == "" {
			continue
		}
		val = html.UnescapeString(val)
		if ss := nextImageRe.FindStringSubmatch(val); len(ss) == 2 {
			if decoded, err := url.QueryUnescape(ss[1]); err == nil && strings.HasPrefix(decoded, "http") {
				return decoded
			}
		}
		fields := strings.Fields(val)
		for _, field := range fields {
			if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") {
				return strings.TrimSuffix(field, ",")
			}
		}
	}
	return ""
}

// Reviews are no longer exposed by the new HEYZO site. Keep the interface
// compatible by returning an empty list without an error.
func (hzo *Heyzo) GetMovieReviewsByID(id string) ([]*model.MovieReviewDetail, error) {
	if hzo.NormalizeMovieID(id) == "" {
		return nil, provider.ErrInvalidID
	}
	return []*model.MovieReviewDetail{}, nil
}

func (hzo *Heyzo) GetMovieReviewsByURL(rawURL string) ([]*model.MovieReviewDetail, error) {
	id, err := hzo.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	return hzo.GetMovieReviewsByID(id)
}

func init() {
	provider.Register(Name, New)
}
