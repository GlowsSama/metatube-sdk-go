package aventertainments

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"
	"gorm.io/datatypes"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*AVE)(nil)
	_ provider.MovieSearcher = (*AVE)(nil)
)

const (
	Name     = "AVE"
	Priority = 1000 - 2

	baseURL   = "https://www.aventertainments.com/"
	movieURL  = "https://www.aventertainments.com/dvd/detail?pro=%s&lang=2&culture=ja-JP&cat=29"
	searchURL = "https://www.aventertainments.com/dvd/search?lang=2&cat=29&culture=ja-JP&keyword=%s&searchby=keyword"
	warmupURL = "https://www.aventertainments.com/dvd/index?lang=2&cat=29"
	chromeUA  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	warmTTL   = 10 * time.Minute
)

var (
	digitsRe      = regexp.MustCompile(`^\d+$`)
	verifyBotMark = regexp.MustCompile(`(?i)/cart/verifybot|g-recaptcha`)
	dateISORe     = regexp.MustCompile(`(\d{4})[-/年](\d{1,2})[-/月](\d{1,2})`)
	dateUSRe      = regexp.MustCompile(`(\d{1,2})/(\d{1,2})/(\d{4})`)
)

type AVE struct {
	*scraper.Scraper

	mu        sync.Mutex
	client    *http.Client
	warmed    bool
	warmedAt  time.Time
	pageCache map[string]aveCachedPage
}

type aveCachedPage struct {
	body     []byte
	finalURL string
	at       time.Time
}

func New() *AVE {
	return &AVE{Scraper: scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese)}
}

func (ave *AVE) newClientLocked() {
	jar, _ := cookiejar.New(nil)
	ave.client = &http.Client{Jar: jar, Timeout: 30 * time.Second}
	ave.warmed = false
}

func (ave *AVE) warmLocked() error {
	if ave.client == nil {
		ave.newClientLocked()
	}
	req, err := http.NewRequest(http.MethodGet, warmupURL, nil)
	if err != nil {
		return err
	}
	ave.setHeaders(req, "")
	resp, err := ave.client.Do(req)
	if err != nil {
		return fmt.Errorf("AVE: warm up session: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 || isVerifyBot(resp.Request.URL.String(), body) {
		return fmt.Errorf("AVE: warm up session failed (HTTP %d)", resp.StatusCode)
	}
	ave.warmed = true
	ave.warmedAt = time.Now()
	return nil
}

func (ave *AVE) setHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
}

func isVerifyBot(finalURL string, body []byte) bool {
	if strings.Contains(strings.ToLower(finalURL), "/cart/verifybot") {
		return true
	}
	return verifyBotMark.Match(body)
}

func (ave *AVE) fetchPage(rawURL string) (body []byte, finalURL string, status int, err error) {
	ave.mu.Lock()
	defer ave.mu.Unlock()
	if cached, ok := ave.pageCache[rawURL]; ok && time.Since(cached.at) < 10*time.Minute {
		return cached.body, cached.finalURL, http.StatusOK, nil
	}
	if ave.client == nil {
		ave.newClientLocked()
	}
	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if !ave.warmed || time.Since(ave.warmedAt) > warmTTL {
			if err := ave.warmLocked(); err != nil {
				return nil, "", 0, err
			}
		}
		req, reqErr := http.NewRequest(http.MethodGet, rawURL, nil)
		if reqErr != nil {
			return nil, "", 0, fmt.Errorf("AVE: create request: %w", reqErr)
		}
		ave.setHeaders(req, warmupURL)
		resp, doErr := ave.client.Do(req)
		if doErr != nil {
			// A redirect into /cart/verifybot can stall until the client
			// timeout; retry with a fresh session like the 200-page case.
			if attempt < maxAttempts-1 && strings.Contains(doErr.Error(), "/cart/verifybot") {
				ave.newClientLocked()
				time.Sleep(500 * time.Millisecond)
				continue
			}
			return nil, "", 0, fmt.Errorf("AVE: request failed: %w", doErr)
		}
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		finalURL = resp.Request.URL.String()
		status = resp.StatusCode
		if isVerifyBot(finalURL, body) {
			// The site intermittently routes requests to a node that does not
			// recognize the freshly warmed AVECustID session and redirects to
			// /cart/verifybot. Start a fresh session and retry; a few attempts
			// reliably land on a node that accepts the session.
			if attempt < maxAttempts-1 {
				ave.newClientLocked()
				time.Sleep(500 * time.Millisecond)
				continue
			}
			return body, finalURL, status, fmt.Errorf("AVE: anti-bot verification page (verifybot) was not cleared")
		}
		if status >= 400 && status != http.StatusNotFound {
			return body, finalURL, status, fmt.Errorf("AVE: HTTP %d", status)
		}
		if status == http.StatusOK {
			if ave.pageCache == nil {
				ave.pageCache = make(map[string]aveCachedPage)
			}
			if len(ave.pageCache) > 64 {
				now := time.Now()
				for k, v := range ave.pageCache {
					if now.Sub(v.at) > 10*time.Minute {
						delete(ave.pageCache, k)
					}
				}
				for k := range ave.pageCache {
					if len(ave.pageCache) <= 32 {
						break
					}
					delete(ave.pageCache, k)
				}
			}
			ave.pageCache[rawURL] = aveCachedPage{body: body, finalURL: finalURL, at: time.Now()}
		}
		return body, finalURL, status, nil
	}
	return body, finalURL, status, fmt.Errorf("AVE: request failed")
}

func (ave *AVE) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if digitsRe.MatchString(id) {
		return id
	}
	return strings.ToUpper(id)
}

func (ave *AVE) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	raw := strings.TrimSpace(id)
	if raw == "" {
		return nil, provider.ErrInvalidID
	}
	if digitsRe.MatchString(raw) {
		return ave.GetMovieInfoByURL(fmt.Sprintf(movieURL, raw))
	}
	normalized := ave.NormalizeMovieKeyword(raw)
	if normalized == "" {
		return nil, provider.ErrInvalidID
	}
	results, err := ave.SearchMovie(raw)
	if err != nil {
		return nil, err
	}
	for _, result := range results {
		if strings.EqualFold(result.Number, normalized) ||
			strings.EqualFold(ave.NormalizeMovieKeyword(result.Number), normalized) ||
			strings.EqualFold(result.ID, raw) {
			return ave.GetMovieInfoByURL(result.Homepage)
		}
	}
	return nil, provider.ErrInfoNotFound
}

func (ave *AVE) ParseMovieIDFromURL(rawURL string) (string, error) {
	homepage, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	// old url format.
	if productID := homepage.Query().Get("product_id"); productID != "" {
		return productID, nil
	}
	if ss := regexp.MustCompile(`^/(\d+)/\d+/\d+/product_lists`).
		FindStringSubmatch(homepage.Path); len(ss) == 2 {
		return ss[1], nil
	}
	// new url format.
	if productID := homepage.Query().Get("pro"); productID != "" {
		return productID, nil
	}
	return "", provider.ErrInvalidURL
}

func (ave *AVE) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := ave.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	canonical := fmt.Sprintf(movieURL, id)
	homepage := strings.TrimSpace(rawURL)
	if homepage == "" {
		homepage = canonical
	}
	body, _, status, err := ave.fetchPage(canonical)
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	return ave.parseDetail(body, id, homepage)
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func (ave *AVE) parseDetail(body []byte, id, homepage string) (*model.MovieInfo, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("AVE: parse detail: %w", err)
	}
	title := cleanText(doc.Find("#MyBody .section-title h3, .section-title h3").First().Text())
	if title == "" {
		title = cleanText(doc.Find("h3").First().Text())
	}
	if title == "" {
		return nil, provider.ErrInfoNotFound
	}
	info := &model.MovieInfo{
		ID:            id,
		Provider:      ave.Name(),
		Homepage:      homepage,
		Title:         title,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}
	info.Summary = strings.TrimSpace(doc.Find(".product-description").First().Text())

	// Cover/Thumb
	ogImage := strings.TrimSpace(doc.Find(`meta[property="og:image"]`).First().AttrOr("content", ""))
	if ogImage == "" {
		ogImage = strings.TrimSpace(doc.Find(`link[rel="image_src"]`).First().AttrOr("href", ""))
	}
	cover := strings.TrimSpace(doc.Find("span.grid-gallery a.lightbox, .grid-gallery a.lightbox").First().AttrOr("href", ""))
	if cover == "" {
		cover = strings.TrimSpace(doc.Find("#PlayerCover img").First().AttrOr("src", ""))
	}
	if cover == "" {
		cover = ogImage
	}
	cover = resolveAVEURL(cover)
	thumb := resolveAVEURL(ogImage)
	if thumb == "" && cover != "" {
		thumb = strings.ReplaceAll(cover, "bigcover", "jacket_images")
	}
	info.CoverURL = cover
	info.ThumbURL = thumb
	if info.CoverURL == "" {
		info.CoverURL = thumb
	}

	// Preview images (screen shots)
	doc.Find("#sscontainerppv123 img").Each(func(_ int, img *goquery.Selection) {
		if src := resolveAVEURL(img.AttrOr("src", "")); src != "" {
			info.PreviewImages = appendUnique(info.PreviewImages, src)
		}
	})
	// Preview video HLS
	if src := doc.Find("#player1 source, video source").First().AttrOr("src", ""); src != "" {
		info.PreviewVideoHLSURL = resolveAVEURL(src)
	}

	doc.Find(".product-info-block-rev .single-info, .single-info").Each(func(_ int, item *goquery.Selection) {
		label := cleanText(item.Find(".title").First().Text())
		if label == "" {
			label = cleanText(item.Find("span").First().Text())
		}
		value := item.Find(".value, .value-category, .tag-title").First()
		valueText := cleanText(value.Text())
		switch label {
		case "商品番号":
			if valueText == "" {
				valueText = cleanText(item.Find(".tag-title").First().Text())
			}
			info.Number = valueText
		case "主演女優":
			links := item.Find("span.value a, .value a")
			if links.Length() > 0 {
				links.Each(func(_ int, a *goquery.Selection) {
					info.Actors = appendUnique(info.Actors, a.Text())
				})
			} else if valueText != "" {
				for _, name := range strings.Split(valueText, ",") {
					info.Actors = appendUnique(info.Actors, name)
				}
			}
		case "スタジオ":
			if link := item.Find(".value a").First(); link.Length() > 0 {
				valueText = cleanText(link.Text())
			}
			info.Maker = valueText
		case "シリーズ":
			if link := item.Find(".value a").First(); link.Length() > 0 {
				valueText = cleanText(link.Text())
			}
			info.Series = valueText
		case "カテゴリ":
			links := item.Find(".value-category a, .value a")
			if links.Length() > 0 {
				links.Each(func(_ int, a *goquery.Selection) {
					info.Genres = appendUnique(info.Genres, a.Text())
				})
			} else if valueText != "" {
				info.Genres = appendUnique(info.Genres, valueText)
			}
		case "発売日":
			info.ReleaseDate = parseAVEDate(valueText)
		case "収録時間":
			info.Runtime = parser.ParseRuntime(valueText)
		}
	})
	if info.Number == "" {
		info.Number = id
	}
	if !info.IsValid() {
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func parseAVEDate(text string) datatypes.Date {
	text = cleanText(text)
	if m := dateISORe.FindStringSubmatch(text); len(m) == 4 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if y > 0 && mo > 0 && d > 0 {
			return parser.ParseDate(fmt.Sprintf("%04d-%02d-%02d", y, mo, d))
		}
	}
	if m := dateUSRe.FindStringSubmatch(text); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		d, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		if y > 0 && mo > 0 && d > 0 {
			return parser.ParseDate(fmt.Sprintf("%04d-%02d-%02d", y, mo, d))
		}
	}
	return parser.ParseDate(text)
}

func (ave *AVE) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || number.IsSpecial(keyword) {
		return ""
	}
	return strings.ToUpper(keyword)
}

func (ave *AVE) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := ave.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	body, _, status, err := ave.fetchPage(fmt.Sprintf(searchURL, url.QueryEscape(kw)))
	if status == http.StatusNotFound {
		return nil, provider.ErrInfoNotFound
	}
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("AVE: parse search: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	doc.Find(".single-slider-product.grid-view-product").Each(func(_ int, item *goquery.Selection) {
		href := strings.TrimSpace(item.Find(".single-slider-product__image a, a").First().AttrOr("href", ""))
		if href == "" {
			return
		}
		homepage := resolveAVEURL(href)
		id, parseErr := ave.ParseMovieIDFromURL(homepage)
		if parseErr != nil || id == "" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		thumb := resolveAVEURL(item.Find(".single-slider-product__image img, img").First().AttrOr("src", ""))
		title := cleanText(item.Find("p.product-title a, .product-title").First().Text())
		if title == "" {
			return
		}
		code := parserNumber(thumb)
		if code == "" {
			if cart := item.Find(".cart-icon a").First().AttrOr("href", ""); cart != "" {
				if m := regexp.MustCompile(`(?i)item_no=DVD\d*([a-z0-9_-]+)`).FindStringSubmatch(cart); len(m) == 2 {
					code = strings.ToUpper(m[1])
				}
			}
		}
		if code == "" {
			code = id
		}
		cover := strings.ReplaceAll(thumb, "jacket_images", "bigcover")
		if cover == "" {
			cover = thumb
		}
		seen[id] = struct{}{}
		result := &model.MovieSearchResult{
			ID:       id,
			Number:   code,
			Title:    title,
			Provider: ave.Name(),
			Homepage: homepage,
			ThumbURL: thumb,
			CoverURL: cover,
		}
		if result.IsValid() {
			results = append(results, result)
		}
	})
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func parserNumber(s string) string {
	if ss := regexp.MustCompile(`(?i)/(?:dvd\d)?([a-z\d-_]+)\.(?:jpe?g|png|gif|webp)`).FindStringSubmatch(s); len(ss) == 2 {
		return strings.ToUpper(ss[1])
	}
	return ""
}

func resolveAVEURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.IsAbs() {
		return u.String()
	}
	base, _ := url.Parse(baseURL)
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
