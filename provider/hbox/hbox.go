// Package hbox implements the HBOX.JP (https://hbox.jp) movie provider.
//
// HBOX is a Japanese adult content store using its own incremental "cid"
// instead of standard JAV movie codes. There is no JAV number field on detail
// pages, so both ID and Number use the cid, and Number is prefixed with
// "HBOX-" to avoid polluting the JAV number namespace (matching the approach
// of provider/pcolle and provider/getchu for sites without standard numbers).
package hbox

import (
	"context"
	"errors"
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
	"gorm.io/datatypes"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*HBOX)(nil)
	_ provider.MovieSearcher = (*HBOX)(nil)
)

const (
	Name     = "HBOX"
	Priority = 1000 - 30

	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	requestMax = 6 << 20 // 6 MiB
)

// URLs are vars so offline tests can point them at a local fixture server.
var (
	baseURL   = "https://hbox.jp"
	searchURL = baseURL + "/search_result"
	movieURL  = baseURL + "/category/movie/av/=/cid/%s"
)

var (
	cidPathRe   = regexp.MustCompile(`/=/cid/(\d+)`)
	digitsRe    = regexp.MustCompile(`^\d+$`)
	dateRe      = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	hitCountRe  = regexp.MustCompile(`ヒット件数\s*[:：]\s*(\d+)\s*件`)
	placeholder = "/aff/img/pac/sam.jpg"
	// Genre tags that are technical/site-level rather than content themes.
	skipGenres = map[string]struct{}{
		"HD画質あり": {},
		"4K画質あり": {},
		"アダルト":   {},
	}
)

type HBOX struct {
	*scraper.Scraper
	httpClient *http.Client
}

func New() *HBOX {
	return &HBOX{
		Scraper:    scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Japanese),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// SetRequestTimeout keeps the provider.RequestTimeoutSetter contract in sync
// with the embedded scraper.
func (p *HBOX) SetRequestTimeout(timeout time.Duration) {
	p.Scraper.SetRequestTimeout(timeout)
	p.httpClient.Timeout = timeout
}

// NormalizeMovieID accepts a cid (or an "HBOX-<cid>" number) and returns the
// canonical numeric cid.
func (p *HBOX) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if strings.Contains(id, "://") {
		if parsed, err := p.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
		return ""
	}
	if ss := regexp.MustCompile(`(?i)^(?:HBOX[-_])?(\d+)$`).FindStringSubmatch(id); len(ss) == 2 {
		return ss[1]
	}
	return ""
}

// NumberFromID returns the canonical Number for a cid. HBOX has no JAV movie
// code system, so the site cid is namespaced as HBOX-<cid>.
func NumberFromID(id string) string {
	return "HBOX-" + id
}

func (p *HBOX) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", provider.ErrInvalidURL
	}
	if ss := cidPathRe.FindStringSubmatch(u.Path); len(ss) == 2 {
		return ss[1], nil
	}
	return "", provider.ErrInvalidURL
}

func (p *HBOX) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	cid := p.NormalizeMovieID(id)
	if cid == "" {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(fmt.Sprintf(movieURL, cid))
}

func (p *HBOX) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	// Always rebuild the canonical detail URL so URL<->ID is exact round-trip.
	canonical := fmt.Sprintf(movieURL, id)
	status, body, err := p.fetch(canonical)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HBOX detail returned HTTP %d for cid %s", status, id)
	}
	if isAgeGate(body) {
		return nil, fmt.Errorf("HBOX age gate returned for cid %s", id)
	}
	return p.parseDetail(string(body), id, canonical)
}

// fetch performs a direct GET with the age_check_ok cookie set explicitly on
// each request (no session, no FlareSolverr required).
func (p *HBOX) fetch(target string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.httpClient.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept-Language", "ja,en;q=0.8")
	req.AddCookie(&http.Cookie{Name: "age_check_ok", Value: "true"})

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

func isAgeGate(body []byte) bool {
	return len(body) < 10*1024 && strings.Contains(string(body), "/age_check")
}

func isErrorPage(body []byte) bool {
	text := string(body)
	return strings.Contains(text, "error code: 520") ||
		strings.Contains(text, "Just a moment...") ||
		strings.Contains(text, "cf-browser-verification")
}

func absoluteURL(base, href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "javascript:") {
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

func cleanImage(href string) string {
	if href == placeholder || strings.Contains(href, "/common/img/ico_") {
		return ""
	}
	return href
}

func (p *HBOX) parseDetail(pageHTML string, id, canonical string) (*model.MovieInfo, error) {
	if isErrorPage([]byte(pageHTML)) {
		return nil, fmt.Errorf("HBOX returned an error page for cid %s", id)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse HBOX detail: %w", err)
	}
	ogTitle := strings.TrimSpace(doc.Find(`meta[property="og:title"]`).AttrOr("content", ""))
	if ogTitle == "" {
		return nil, provider.ErrInfoNotFound
	}

	info := &model.MovieInfo{
		ID:            id,
		Number:        NumberFromID(id),
		Title:         ogTitle,
		Provider:      Name,
		Homepage:      canonical,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	// Cover / thumb: og:image is the small thumbnail; derive the full cover
	// from the same /image3/content/<cid>/ path when available.
	if ogImage := strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", "")); ogImage != "" {
		if img := cleanImage(absoluteURL(canonical, ogImage)); img != "" {
			info.ThumbURL = img
			info.CoverURL = strings.Replace(img, "/sp_thumbnail_cover.jpg", "/cover.jpg", 1)
		}
	}
	if info.CoverURL == "" {
		doc.Find(`section.detailsMain img, div.thumb_det img`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
			src := absoluteURL(canonical, s.AttrOr("src", ""))
			if src = cleanImage(src); src != "" && strings.Contains(src, "/image3/content/") {
				info.CoverURL = src
				return false
			}
			return true
		})
	}
	if info.CoverURL == "" {
		info.CoverURL = info.ThumbURL
	}
	if info.ThumbURL == "" {
		info.ThumbURL = info.CoverURL
	}

	// Detail table (発売日 / 配信開始日 / メーカー / シリーズ / 女優 / タグ / 評価).
	doc.Find(`table tr`).Each(func(_ int, tr *goquery.Selection) {
		th := strings.TrimSpace(tr.Find(`th`).First().Text())
		td := tr.Find(`td`).First()
		text := strings.TrimSpace(td.Text())
		switch th {
		case "発売日：", "発売日", "配信開始日：", "配信開始日":
			if time.Time(info.ReleaseDate).IsZero() && dateRe.MatchString(text) {
				info.ReleaseDate = parser.ParseDate(dateRe.FindString(text))
			}
		case "メーカー：", "メーカー":
			if info.Maker == "" && text != "-" {
				info.Maker = text
			}
		case "シリーズ：", "シリーズ":
			if info.Series == "" && text != "-" {
				info.Series = text
			}
		case "女優：", "女優":
			if text != "-" {
				td.Find(`a`).Each(func(_ int, a *goquery.Selection) {
					if name := strings.TrimSpace(a.Text()); name != "" {
						info.Actors = append(info.Actors, name)
					}
				})
			}
		case "タグ：", "タグ":
			if td.Find(`a`).Length() > 0 {
				td.Find(`a`).Each(func(_ int, a *goquery.Selection) {
					tag := strings.TrimSpace(a.Text())
					if tag == "" || tag == "-" {
						return
					}
					if _, skip := skipGenres[tag]; skip {
						return
					}
					info.Genres = append(info.Genres, tag)
				})
			} else if text != "-" && text != "" {
				info.Genres = append(info.Genres, text)
			}
		case "評価：", "評価":
			if info.Score == 0 {
				info.Score = parser.ParseScore(text)
			}
		case "時間：", "時間":
			if info.Runtime == 0 {
				info.Runtime = parser.ParseRuntime(text)
			}
		}
	})

	// Preview images from sample gallery.
	seen := make(map[string]struct{})
	doc.Find(`section.detailsSample a.boxer`).Each(func(_ int, a *goquery.Selection) {
		href := absoluteURL(canonical, a.AttrOr("href", ""))
		if href == "" {
			return
		}
		if _, ok := seen[href]; ok {
			return
		}
		seen[href] = struct{}{}
		info.PreviewImages = append(info.PreviewImages, href)
	})

	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func (p *HBOX) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if number.IsSpecial(keyword) {
		return ""
	}
	return keyword
}

// SearchMovie searches HBOX via /search_result?q_array[]=<keyword>.
// The site ignores `?q=` entirely and returns ~298k popular items, so q_array[]
// is mandatory; results are always checked for relevance and identifier matches.
func (p *HBOX) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, provider.ErrInvalidKeyword
	}

	// Pure numeric cid: fetch the detail directly, returning at most one result.
	if digitsRe.MatchString(keyword) {
		info, err := p.GetMovieInfoByID(keyword)
		if err != nil {
			if errors.Is(err, provider.ErrInfoNotFound) || errors.Is(err, provider.ErrInvalidID) {
				return nil, provider.ErrInfoNotFound
			}
			return nil, err
		}
		return []*model.MovieSearchResult{info.ToSearchResult()}, nil
	}

	q := url.Values{}
	q.Add("q_array[]", keyword)
	target := searchURL + "?" + q.Encode()
	status, body, err := p.fetch(target)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HBOX search returned HTTP %d", status)
	}
	if isAgeGate(body) || isErrorPage(body) {
		return nil, fmt.Errorf("HBOX search returned an error page (HTTP %d)", status)
	}

	results := p.parseSearch(string(body), keyword)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func (p *HBOX) parseSearch(pageHTML, keyword string) []*model.MovieSearchResult {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil
	}
	// Guard against the ignored-`q` fallback returning the full catalog.
	if ss := hitCountRe.FindStringSubmatch(doc.Find(`body`).Text()); len(ss) == 2 {
		if count, convErr := strconv.Atoi(ss[1]); convErr == nil && count > 2000 {
			return nil
		}
	}

	identifier := number.IsIdentifierLike(keyword)

	var results []*model.MovieSearchResult
	seen := make(map[string]struct{})
	doc.Find(`section.catlist div.resultbox article.srDate div.one`).Each(func(_ int, one *goquery.Selection) {
		href := one.Find(`div.pt > a`).First().AttrOr("href", "")
		if href == "" {
			href = one.Find(`h3 > a`).First().AttrOr("href", "")
		}
		id, idErr := p.ParseMovieIDFromURL(absoluteURL(baseURL, href))
		if idErr != nil || id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		title := strings.TrimSpace(one.Find(`h3 > a`).First().AttrOr("title", ""))
		if title == "" {
			title = strings.TrimSpace(one.Find(`h3 > a`).First().Text())
		}
		if title == "" {
			return
		}
		// HBOX keyword search is an OR match over title/tags, so the top
		// results do not necessarily contain the keyword in the title.
		// Identifier-like queries (e.g. ZZZZ-999, ABP-177) have no JAV code
		// mapping and must not yield unrelated items; the >2000-hit
		// ignored-`q` full-catalog fallback is rejected above.
		if identifier {
			return
		}

		thumb := cleanImage(absoluteURL(baseURL, one.Find(`img.grid-thumbnail`).First().AttrOr("src", "")))
		var releaseDate time.Time
		one.Find(`table tr td`).EachWithBreak(func(_ int, td *goquery.Selection) bool {
			text := strings.TrimSpace(td.Text())
			if dateRe.MatchString(text) {
				releaseDate = parser.ParseTime(dateRe.FindString(text))
				return false
			}
			return true
		})

		seen[id] = struct{}{}
		results = append(results, &model.MovieSearchResult{
			ID:          id,
			Number:      NumberFromID(id),
			Title:       title,
			Provider:    Name,
			Homepage:    fmt.Sprintf(movieURL, id),
			ThumbURL:    thumb,
			CoverURL:    strings.Replace(thumb, "/sp_thumbnail_cover.jpg", "/cover.jpg", 1),
			ReleaseDate: datatypes.Date(releaseDate),
		})
	})
	return results
}

func init() {
	provider.Register(Name, New)
}
