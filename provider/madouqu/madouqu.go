package madouqu

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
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
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*MadouQu)(nil)
	_ provider.MovieSearcher = (*MadouQu)(nil)
)

const (
	Name     = "MadouQu"
	Priority = 1000 - 30 // Enabled by default; upstream Cloudflare 520 may temporarily block data.
)

const (
	baseURL   = "https://madouqu.com/"
	movieURL  = "https://madouqu.com/video/%s/"
	searchURL = "https://madouqu.com/?s=%s"
)

const (
	detailArticleXPath = `//article[contains(concat(' ', normalize-space(@class), ' '), ' entry ') or starts-with(@id,'post')]`
	searchArticleXPath = `//article[contains(concat(' ', normalize-space(@class), ' '), ' resource-card ') or starts-with(@id,'post')]`
)

var (
	codeTokenRe = regexp.MustCompile(`^(?i)[A-Z0-9_-]+$`)
)

type MadouQu struct {
	*scraper.Scraper
}

func New() *MadouQu {
	return &MadouQu{scraper.NewDefaultScraper(Name, baseURL, Priority, language.Chinese,
		scraper.WithHeaders(map[string]string{
			// Cloudflare returns a 520 error page unless a browser-like
			// Accept-Language header is present.
			"Accept-Language": "zh-CN,zh;q=0.9",
		}),
	)}
}

func (mdq *MadouQu) SetRequestTimeout(_ time.Duration) {
	mdq.Scraper.SetRequestTimeout(10 * time.Second) // force timeout setting.
}

func (mdq *MadouQu) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if strings.Contains(id, "://") {
		if parsed, err := mdq.ParseMovieIDFromURL(id); err == nil {
			return parsed
		}
		return ""
	}
	if i := strings.IndexAny(id, "?#"); i >= 0 {
		id = id[:i]
	}
	return strings.Trim(path.Base("/"+strings.Trim(id, "/")), "/")
}

func (mdq *MadouQu) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = mdq.NormalizeMovieID(id)
	if id == "" || id == "." || id == "/" {
		return nil, provider.ErrInvalidID
	}
	return mdq.GetMovieInfoByURL(fmt.Sprintf(movieURL, id))
}

func (mdq *MadouQu) ParseMovieIDFromURL(rawURL string) (string, error) {
	homepage, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || homepage.Host == "" ||
		(homepage.Scheme != "http" && homepage.Scheme != "https") {
		return "", provider.ErrInvalidURL
	}
	host := strings.ToLower(homepage.Hostname())
	if host != "madouqu.com" && host != "www.madouqu.com" {
		return "", provider.ErrInvalidURL
	}
	id := path.Base(homepage.Path)
	if id == "" || id == "." || id == "/" {
		return "", provider.ErrInvalidURL
	}
	return id, nil
}

// checkResponse classifies upstream HTTP errors without ever letting a
// Cloudflare error page be parsed as a movie.
func checkResponse(status int, body []byte) error {
	switch {
	case status == http.StatusNotFound:
		return fmt.Errorf("MadouQu detail returned HTTP %d: %w", status, provider.ErrInfoNotFound)
	case status < http.StatusOK || status >= http.StatusMultipleChoices:
		return fmt.Errorf("MadouQu returned HTTP %d (site temporarily unavailable)", status)
	case isCloudflareErrorPage(body):
		return fmt.Errorf("MadouQu returned a Cloudflare error page (HTTP %d)", status)
	}
	return nil
}

func isCloudflareErrorPage(body []byte) bool {
	text := string(body)
	return strings.Contains(text, "error code: 520") ||
		strings.Contains(text, "Just a moment...") ||
		strings.Contains(text, "cf-browser-verification") ||
		strings.Contains(text, "<title>Attention Required!")
}

func (mdq *MadouQu) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := mdq.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	return mdq.getMovieInfoByURL(id, rawURL)
}

func (mdq *MadouQu) getMovieInfoByURL(id, rawURL string) (info *model.MovieInfo, err error) {
	info = &model.MovieInfo{
		ID:            id,
		Provider:      mdq.Name(),
		Homepage:      rawURL,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	c := mdq.ClonedCollector()
	c.ParseHTTPErrorResponse = true
	var status int
	var body []byte
	var heading string
	var actorTags []string

	c.OnResponse(func(r *colly.Response) {
		status = r.StatusCode
		body = r.Body
	})

	// Cover image (both legacy and current layouts).
	c.OnXML(detailArticleXPath+`//img`, func(e *colly.XMLElement) {
		if info.CoverURL != "" {
			return
		}
		src := firstNonEmpty(firstSrcsetURL(e.Attr("srcset")), e.Attr("src"), e.Attr("data-src"), e.Attr("data-original"))
		if src != "" {
			info.CoverURL = ExtractImgSrc(src)
		}
	})

	// Metadata fields: 番號/片名/女郎 (legacy: 番號/片名/女郎; current: 麻豆番號/麻豆片名/麻豆女郎).
	c.OnXML(detailArticleXPath+`//p`, func(e *colly.XMLElement) {
		text := strings.TrimSpace(e.Text)
		if text == "" {
			return
		}
		switch {
		case strings.Contains(text, "番號") || strings.Contains(text, "番号"):
			if v, ok := cutFieldValue(text); ok {
				info.Number = v
			}
		case strings.Contains(text, "片名"):
			if v, ok := cutFieldValue(text); ok {
				info.Title = v
			}
		case strings.Contains(text, "女郎"):
			if v, ok := cutFieldValue(text); ok {
				for _, actor := range splitActors(v) {
					info.Actors = append(info.Actors, actor)
				}
			}
		}
	})

	// Heading fallback for current layout.
	c.OnXML(detailArticleXPath+`//h1`, func(e *colly.XMLElement) {
		heading = strings.TrimSpace(e.Text)
	})

	// Legacy actor tags.
	c.OnXML(detailArticleXPath+`//div[contains(@class,'entry-tags')]/a`, func(e *colly.XMLElement) {
		if actor := strings.TrimSpace(e.Text); actor != "" {
			actorTags = append(actorTags, actor)
		}
	})
	// Current layout actor label.
	c.OnXML(detailArticleXPath+`//a[contains(@class,'post-tag-label')]`, func(e *colly.XMLElement) {
		if actor := strings.TrimSpace(e.Text); actor != "" {
			actorTags = append(actorTags, actor)
		}
	})

	// Maker.
	c.OnXML(detailArticleXPath+`//span[contains(@class,'meta-category')]/a`, func(e *colly.XMLElement) {
		if info.Maker == "" {
			info.Maker = strings.TrimSpace(e.Text)
		}
	})
	c.OnXML(detailArticleXPath+`//a[contains(@class,'category-label')]`, func(e *colly.XMLElement) {
		if info.Maker == "" {
			info.Maker = strings.TrimSpace(e.Text)
		}
	})

	// Release date (current layout exposes time[datetime]).
	c.OnXML(detailArticleXPath+`//time`, func(e *colly.XMLElement) {
		if time.Time(info.ReleaseDate).IsZero() {
			if dt := parser.ParseDate(firstNonEmpty(e.Attr("datetime"), e.Text)); !time.Time(dt).IsZero() {
				info.ReleaseDate = dt
			}
		}
	})

	// Fallback
	c.OnScraped(func(_ *colly.Response) {
		// Number = Upper ID
		if info.Number == "" {
			info.Number = parser.ParseIDToNumber(info.ID)
		}
		if info.Title == "" && heading != "" {
			title := heading
			if info.Number != "" {
				title = strings.TrimSpace(strings.TrimPrefix(title, info.Number))
			}
			info.Title = title
		}

		// Thumb Image
		if info.ThumbURL == "" {
			info.ThumbURL = info.CoverURL // same as cover
		}

		// Actors
		if len(info.Actors) == 0 && len(actorTags) > 0 {
			info.Actors = actorTags // fallback
		}
	})

	err = c.Visit(info.Homepage)
	if err != nil {
		if checkResponse(status, body) != nil {
			return nil, checkResponse(status, body)
		}
		if errors.Is(err, provider.ErrInfoNotFound) {
			return nil, provider.ErrInfoNotFound
		}
		return nil, err
	}
	if respErr := checkResponse(status, body); respErr != nil {
		return nil, respErr
	}
	if !info.IsValid() {
		return nil, provider.ErrInfoNotFound
	}
	return info, nil
}

func (mdq *MadouQu) NormalizeMovieKeyword(keyword string) string {
	if number.IsSpecial(keyword) {
		return ""
	}
	return strings.ToUpper(keyword)
}

func (mdq *MadouQu) SearchMovie(keyword string) (results []*model.MovieSearchResult, err error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || mdq.NormalizeMovieKeyword(keyword) == "" {
		return nil, provider.ErrInvalidKeyword
	}

	c := mdq.ClonedCollector()
	c.ParseHTTPErrorResponse = true
	var status int
	var body []byte

	c.OnResponse(func(r *colly.Response) {
		status = r.StatusCode
		body = r.Body
	})

	c.OnXML(searchArticleXPath, func(e *colly.XMLElement) {
		link := firstNonEmpty(
			e.ChildAttr("./a[contains(@class,'cover-link')]", "href"),
			e.ChildAttr(".//h2/a", "href"),
		)
		id, idErr := mdq.ParseMovieIDFromURL(link)
		if idErr != nil || id == "" {
			return
		}

		origTitle := firstNonEmpty(e.ChildText(".//h2/a"), e.ChildAttr(".//h2/a", "title"))
		nb, title, _ := strings.Cut(origTitle, " ")

		if !codeTokenRe.MatchString(nb) {
			nb = parser.ParseIDToNumber(id)
			title = origTitle
		}

		thumb := ExtractImgSrc(firstNonEmpty(
			e.ChildAttr(".//img[contains(@class,'mdqn-cover')]", "src"),
			e.ChildAttr(".//div[@class='entry-media']//a/img", "data-src"),
			e.ChildAttr(".//div[@class='entry-media']//a/img", "src"),
		))

		results = append(results, &model.MovieSearchResult{
			ID:          id,
			Number:      nb,
			Title:       strings.TrimSpace(title),
			Provider:    mdq.Name(),
			Homepage:    link,
			ThumbURL:    thumb,
			CoverURL:    thumb, // same as thumb
			ReleaseDate: parser.ParseDate(e.ChildAttr(".//time", "datetime")),
		})
	})

	if vErr := c.Visit(fmt.Sprintf(searchURL, url.QueryEscape(keyword))); vErr != nil {
		if respErr := checkResponse(status, body); respErr != nil {
			return nil, respErr
		}
		return nil, vErr
	}
	if respErr := checkResponse(status, body); respErr != nil {
		return nil, respErr
	}
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	results = searchutil.FilterResults(keyword, results)
	results = filterByKeyword(keyword, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func firstSrcsetURL(srcset string) string {
	if fields := strings.Fields(srcset); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func cutFieldValue(text string) (string, bool) {
	for _, sep := range []string{"：", ":"} {
		if _, v, ok := strings.Cut(text, sep); ok {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

func splitActors(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '、' || r == ',' || r == '，' || r == '/' || r == ';' || r == '；'
	})
	actors := make([]string, 0, len(parts))
	for _, part := range parts {
		if actor := strings.TrimSpace(part); actor != "" {
			actors = append(actors, actor)
		}
	}
	return actors
}

// filterByKeyword removes code-like or title-mismatched results when the site
// falls back to its latest/popular listing instead of an empty result set.
// Pure-non-ASCII keywords (e.g. Chinese titles) cannot be normalized by
// number.MatchKey, so fall back to case-insensitive substring matching.
func filterByKeyword(keyword string, results []*model.MovieSearchResult) []*model.MovieSearchResult {
	key := number.MatchKey(keyword)
	lower := strings.ToLower(strings.TrimSpace(keyword))
	if lower == "" {
		return results
	}
	out := make([]*model.MovieSearchResult, 0, len(results))
	for _, r := range results {
		if r == nil {
			continue
		}
		if strings.Contains(strings.ToLower(r.Number), lower) ||
			strings.Contains(strings.ToLower(r.ID), lower) ||
			strings.Contains(strings.ToLower(r.Title), lower) {
			out = append(out, r)
			continue
		}
		if key != "" && (strings.Contains(number.MatchKey(r.Number), key) ||
			strings.Contains(number.MatchKey(r.Title), key)) {
			out = append(out, r)
		}
	}
	return out
}

func ExtractImgSrc(src string) string {
	u, err := url.Parse(src)
	if err != nil {
		return src
	}
	if ss := regexp.MustCompile(`(https?://.+$)`).FindStringSubmatch(u.Path); len(ss) > 0 {
		return ss[1]
	}
	return src
}

func init() {
	provider.Register(Name, New)
}
