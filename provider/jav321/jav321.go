// Package jav321 implements metadata scraping for Jav321 (https://www.jav321.com),
// a Japanese AV catalog with exact-number POST search.
package jav321

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*Jav321)(nil)
	_ provider.MovieSearcher = (*Jav321)(nil)
)

const (
	Name     = "Jav321"
	Priority = 1000 - 2

	baseURL  = "https://www.jav321.com"
	chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	videoPathRe = regexp.MustCompile(`(?i)^/video/([a-z0-9]+)/?$`)
	productRe   = regexp.MustCompile(`(?i)^([a-z]{2,}(?:[a-z0-9]*)?)[-_\s]?(\d+)$`)
	fc2Re       = regexp.MustCompile(`(?i)^FC2(?:[-_\s]?PPV)?[-_\s]?\d+$`)
	dateOnlyRe  = regexp.MustCompile(`\d{4}-\d{1,2}-\d{1,2}`)
	errNotFound = errors.New("AVが見つかりませんでした")
)

// Jav321 provides Japanese AV metadata from jav321.com.
type Jav321 struct {
	*scraper.Scraper
	httpClient *http.Client
}

func New() *Jav321 {
	return &Jav321{
		Scraper:    scraper.NewDefaultScraper(Name, baseURL+"/", Priority, language.Japanese),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (p *Jav321) NormalizeMovieID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func (p *Jav321) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if fc2Re.MatchString(keyword) {
		return ""
	}
	m := productRe.FindStringSubmatch(keyword)
	if len(m) != 3 || isRepeatedLetter(m[1]) {
		return ""
	}
	return keyword
}

// isRepeatedLetter rejects placeholder prefixes like ZZZZ in ZZZZ-999.
func isRepeatedLetter(s string) bool {
	if len(s) < 2 {
		return false
	}
	first := strings.ToLower(s[:1])
	for _, r := range strings.ToLower(s[1:]) {
		if string(r) != first {
			return false
		}
	}
	return true
}

func (p *Jav321) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if (u.Scheme != "http" && u.Scheme != "https") || !isSiteHost(u.Hostname()) {
		return "", provider.ErrInvalidURL
	}
	if m := videoPathRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return strings.ToLower(m[1]), nil
	}
	return "", provider.ErrInvalidURL
}

func isSiteHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, candidate := range []string{"www.jav321.com", "jav321.com"} {
		if host == candidate {
			return true
		}
	}
	return false
}

func (p *Jav321) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = p.NormalizeMovieID(id)
	if !videoPathRe.MatchString("/video/" + id) {
		return nil, provider.ErrInvalidID
	}
	return p.GetMovieInfoByURL(baseURL + "/video/" + id)
}

func (p *Jav321) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	finalURL, body, status, err := p.fetch(ctx, http.MethodGet, rawURL, nil)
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

func (p *Jav321) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	// Jav321 only supports exact product-number POST search (no free text, no FC2).
	kw := p.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInfoNotFound
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	form := url.Values{"sn": {kw}}
	finalURL, body, status, err := p.fetch(ctx, http.MethodPost, baseURL+"/search",
		strings.NewReader(form.Encode()))
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	return parseSearchResults(body, finalURL, kw)
}

// fetch performs one direct HTTP request (with a single retry on transient
// connection resets). It follows POST 302 redirects to the final detail page.
func (p *Jav321) fetch(ctx context.Context, method, target string, body io.Reader) (finalURL string, respBody []byte, status int, err error) {
	for attempt := 0; attempt < 2; attempt++ {
		req, cerr := http.NewRequestWithContext(ctx, method, target, body)
		if cerr != nil {
			return "", nil, 0, fmt.Errorf("%s: create request: %w", Name, cerr)
		}
		req.Header.Set("User-Agent", chromeUA)
		req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", baseURL)
			req.Header.Set("Referer", baseURL+"/")
		}
		resp, derr := p.httpClient.Do(req)
		if derr != nil {
			err = fmt.Errorf("%s: request failed: %w", Name, derr)
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return "", nil, resp.StatusCode, fmt.Errorf("%s: read response: %w", Name, rerr)
		}
		if isChallengePage(data) || resp.StatusCode == http.StatusForbidden ||
			(resp.StatusCode >= 520 && resp.StatusCode <= 527) {
			return "", nil, resp.StatusCode, fmt.Errorf("%s: site returned a browser verification page", Name)
		}
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		return finalURL, data, resp.StatusCode, nil
	}
	return "", nil, 0, err
}

func isChallengePage(body []byte) bool {
	if len(body) > 20000 {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "just a moment") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "__cf_chl_")
}

// parseSearchResults accepts only a final /video/<id> URL whose page number
// matches the requested keyword. Series pages (/snp/...) and "not found"
// pages produce ErrInfoNotFound.
func parseSearchResults(body []byte, finalURL, keyword string) ([]*model.MovieSearchResult, error) {
	if strings.Contains(string(body), "AVが見つかりませんでした") {
		return nil, provider.ErrInfoNotFound
	}
	u, err := url.Parse(strings.TrimSpace(finalURL))
	if err != nil {
		return nil, provider.ErrInfoNotFound
	}
	m := videoPathRe.FindStringSubmatch(u.Path)
	if len(m) != 2 {
		return nil, provider.ErrInfoNotFound
	}
	id := strings.ToLower(m[1])
	info, err := parseDetail(body, id, finalURL)
	if err != nil {
		return nil, err
	}
	if info.Number == "" || !number.MatchesIdentifier(keyword, info.Number) {
		return nil, provider.ErrInfoNotFound
	}
	return []*model.MovieSearchResult{info.ToSearchResult()}, nil
}

func parseDetail(body []byte, id, homepage string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: parse detail response: %w", Name, err)
	}
	if isChallengePage(body) || strings.Contains(string(body), "AVが見つかりませんでした") {
		return nil, provider.ErrInfoNotFound
	}
	panel := doc.Find("div.panel.panel-info").First()
	if panel.Length() == 0 {
		return nil, provider.ErrInfoNotFound
	}
	heading := panel.Find("div.panel-heading h3").First()
	if heading.Length() == 0 {
		return nil, provider.ErrInfoNotFound
	}
	title := cleanText(heading.Clone().Children().Remove().End().Text())
	if title == "" {
		title = cleanText(heading.Text())
	}
	if title == "" {
		return nil, provider.ErrInfoNotFound
	}

	info := &model.MovieInfo{
		ID:            id,
		Title:         title,
		Provider:      Name,
		Homepage:      homepage,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	// Metadata block: <b>label</b>: value<br>...
	meta := panel.Find("div.panel-body div.row").First().Find("div.col-md-9").First()
	if meta.Length() == 0 {
		meta = panel.Find("div.panel-body").First()
	}
	meta.Find("b").Each(func(_ int, label *goquery.Selection) {
		key := cleanText(label.Text())
		// Text nodes up to the next <br> carry plain values such as 品番/配信開始日.
		var parts []string
		for n := label.Nodes[0].NextSibling; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && strings.EqualFold(n.Data, "br") {
				break
			}
			if n.Type == html.TextNode {
				if t := cleanText(n.Data); t != "" {
					parts = append(parts, t)
				}
			}
		}
		plain := strings.TrimSpace(strings.TrimPrefix(strings.Join(parts, " "), ":"))
		switch key {
		case "品番":
			info.Number = strings.ToUpper(plain)
		case "配信開始日":
			if m := dateOnlyRe.FindString(plain); m != "" {
				info.ReleaseDate = parser.ParseDate(m)
			}
		case "メーカー":
			info.Maker = cleanText(firstLinkText(label))
		case "シリーズ":
			info.Series = cleanText(firstLinkText(label))
		case "収録時間":
			info.Runtime = parser.ParseRuntime(plain)
		case "平均評価":
			info.Score = parser.ParseScore(plain)
		case "出演者":
			for _, text := range linkTextsUntilBr(label) {
				info.Actors = appendUnique(info.Actors, text)
			}
		case "ジャンル":
			for _, text := range linkTextsUntilBr(label) {
				info.Genres = appendUnique(info.Genres, text)
			}
		}
	})

	// Summary is the last row of the main panel's body.
	panel.Find("div.panel-body > div.row").Last().Each(func(_ int, row *goquery.Selection) {
		if row.Find("video").Length() > 0 {
			return
		}
		if s := cleanDescription(row.Find("div.col-md-12").First().Text()); s != "" {
			info.Summary = s
		}
	})

	// Cover is the small DMM poster; the video poster is the large one.
	cover := cleanURL(panel.Find("div.panel-body div.row").First().Find("img").First().AttrOr("src", ""))
	if cover == "" {
		cover = cleanURL(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	}
	info.CoverURL = cover
	info.ThumbURL = cover
	if poster := cleanURL(doc.Find("video#vjs_sample_player").First().AttrOr("poster", "")); poster != "" {
		info.ThumbURL = poster
		info.BigCoverURL = poster
		info.PreviewImages = appendUnique(info.PreviewImages, poster)
	}
	if src := cleanURL(doc.Find("video#vjs_sample_player source").First().AttrOr("src", "")); src != "" {
		info.PreviewVideoURL = src
	}
	if info.Number == "" {
		if headingSmall := cleanText(heading.Find("small").First().Text()); headingSmall != "" {
			info.Number = canonicalNumber(headingSmall)
		}
	}
	if info.Number == "" {
		info.Number = strings.ToUpper(id)
	}
	if info.Homepage == "" {
		info.Homepage = fmt.Sprintf("%s/video/%s", baseURL, id)
	}
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

// linkTextsUntilBr returns the text of all <a> links between the <b>label</b>
// and the next <br> element.
func linkTextsUntilBr(label *goquery.Selection) []string {
	var texts []string
	for n := label.Nodes[0].NextSibling; n != nil; n = n.NextSibling {
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "br") {
			break
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") {
			if t := cleanText(goquery.NewDocumentFromNode(n).Text()); t != "" {
				texts = append(texts, t)
			}
		}
	}
	return texts
}

func firstLinkText(label *goquery.Selection) string {
	texts := linkTextsUntilBr(label)
	if len(texts) > 0 {
		return texts[0]
	}
	return ""
}

// canonicalNumber turns "abp-177" or "IPX001" into "ABP-177"/"IPX-001".
func canonicalNumber(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if m := productRe.FindStringSubmatch(s); len(m) == 3 {
		return m[1] + "-" + m[2]
	}
	return s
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
	// DMM poster URLs sometimes contain a double slash after the host.
	u.Path = regexp.MustCompile(`/+`).ReplaceAllString(u.Path, "/")
	return u.String()
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func cleanDescription(s string) string {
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
