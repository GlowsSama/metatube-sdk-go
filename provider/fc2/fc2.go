package fc2

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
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
	_ provider.MovieProvider = (*FC2)(nil)
	_ provider.MovieSearcher = (*FC2)(nil)
)

const (
	Name     = "FC2"
	Priority = 1000
)

const (
	baseURL        = "https://adult.contents.fc2.com/"
	movieURL       = "https://adult.contents.fc2.com/article/%s/"
	sampleURL      = "https://adult.contents.fc2.com/api/v2/videos/%s/sample"
	videoBaseURL   = "https://video.fc2.com/"
	videoSearchURL = "https://video.fc2.com/a/search/video/?keyword=%s"
)

type FC2 struct {
	*scraper.Scraper
}

func New() *FC2 {
	return &FC2{scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese)}
}

func (fc2 *FC2) NormalizeMovieID(id string) string {
	id = strings.TrimSpace(id)
	if num := fc2util.ParseNumber(id); num != "" {
		return num
	}
	if u, err := url.Parse(id); err == nil {
		if ss := regexp.MustCompile(`/article/(\d+)`).FindStringSubmatch(u.Path); len(ss) == 2 {
			return ss[1]
		}
	}
	return ""
}

func (fc2 *FC2) GetMovieInfoByID(id string) (info *model.MovieInfo, err error) {
	raw := strings.TrimSpace(id)
	if raw == "" {
		return nil, provider.ErrInvalidID
	}
	num := fc2util.ParseNumber(raw)
	if num == "" {
		if u, parseErr := url.Parse(raw); parseErr == nil {
			if ss := regexp.MustCompile(`/article/(\d+)`).FindStringSubmatch(u.Path); len(ss) == 2 {
				num = ss[1]
			}
		}
	}
	if num != "" {
		info, err = fc2.GetMovieInfoByURL(fmt.Sprintf(movieURL, num))
		if err == nil {
			return info, nil
		}
		// Deleted/invalid adult.contents entries are not found; try the video
		// search as a fallback but never fabricate metadata.
		if !errors.Is(err, provider.ErrInfoNotFound) {
			return nil, err
		}
		if results, searchErr := fc2.searchVideo(num, num); searchErr == nil && len(results) > 0 {
			for _, result := range results {
				if result.ID == num && result.IsValid() {
					return &model.MovieInfo{
						ID:            result.ID,
						Number:        result.Number,
						Title:         result.Title,
						Provider:      fc2.Name(),
						Homepage:      result.Homepage,
						ThumbURL:      result.ThumbURL,
						CoverURL:      result.CoverURL,
						ReleaseDate:   result.ReleaseDate,
						Actors:        []string{},
						PreviewImages: []string{},
						Genres:        []string{},
					}, nil
				}
			}
		}
		return nil, provider.ErrInfoNotFound
	}
	// Non-numeric id/keyword: try searching and resolve an exact numeric hit.
	results, err := fc2.SearchMovie(raw)
	if err != nil {
		if errors.Is(err, provider.ErrInvalidKeyword) {
			return nil, provider.ErrInvalidID
		}
		return nil, err
	}
	for _, result := range results {
		if fc2util.ParseNumber(result.ID) != "" {
			return fc2.GetMovieInfoByID(result.ID)
		}
	}
	return nil, provider.ErrInfoNotFound
}

func (fc2 *FC2) ParseMovieIDFromURL(rawURL string) (string, error) {
	homepage, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	if ss := regexp.MustCompile(`/article/(\d+)`).FindStringSubmatch(homepage.Path); len(ss) == 2 {
		return ss[1], nil
	}
	base := path.Base(homepage.Path)
	if base == "." || base == "/" || base == "" {
		return "", provider.ErrInvalidURL
	}
	return base, nil
}

func (fc2 *FC2) GetMovieInfoByURL(rawURL string) (info *model.MovieInfo, err error) {
	id, err := fc2.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return
	}

	info = &model.MovieInfo{
		ID:            id,
		Number:        fmt.Sprintf("FC2-%s", id),
		Provider:      fc2.Name(),
		Homepage:      rawURL,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}

	c := fc2.ClonedCollector()
	var statusCode int
	c.OnError(func(r *colly.Response, _ error) {
		if r != nil {
			statusCode = r.StatusCode
		}
	})

	// Headers
	c.OnXML(`//div[@class="items_article_headerInfo"]`, func(e *colly.XMLElement) {
		// Modified title extraction
		rawTitle := e.ChildText(`./h3`) // Get all text content from h3 element

		// Process as HTML
		doc, err := goquery.NewDocumentFromReader(strings.NewReader("<h3>" + rawTitle + "</h3>"))
		if err == nil {
			// Remove spam-like spans
			doc.Find("span").Each(func(i int, s *goquery.Selection) {
				style, exists := s.Attr("style")
				if exists && (strings.Contains(style, "zoom:0.01") ||
					strings.Contains(style, "display:none") ||
					strings.Contains(style, "overflow:hidden")) {
					s.Remove()
				}
			})

			// Get clean text
			info.Title = strings.TrimSpace(doc.Text())
		} else {
			// Fallback: Remove spam patterns using regex
			pattern := regexp.MustCompile(`\*+[a-z0-9*]+\s*`)
			cleanTitle := pattern.ReplaceAllString(rawTitle, "")
			info.Title = strings.TrimSpace(cleanTitle)
		}
		info.Genres = e.ChildTexts(`.//section[@class="items_article_TagArea"]/div/a`)
		info.Maker = e.ChildText(`.//ul/li[last()]/a`)
		{ /* score */
			class := e.ChildAttr(`.//li[@class="items_article_StarA"]/a/p/span`, "class")
			info.Score = parser.ParseScore(regexp.MustCompile(`(\d+)$`).FindString(class))
		}
		{ /* release date */
			ss := strings.Split(e.ChildText(`.//div[@class="items_article_Releasedate"]/p`), ":")
			info.ReleaseDate = parser.ParseDate(ss[len(ss)-1])
		}
	})

	// Extra Info
	c.OnXML(`//div[@class="items_article_headerInfo"]/div[@class="items_article_softDevice"]/p`, func(e *colly.XMLElement) {
		key, value, found := strings.Cut(e.Text, ":")
		if !found {
			return
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "Sale Day", "販売日":
			info.ReleaseDate = parser.ParseDate(value)
		case "Product ID", "商品ID":
			// Fallback only:
			if productID := fc2util.ParseNumber(value); productID != id {
				// info.ID = productID
				// info.Number = fmt.Sprintf("FC2-%s", productID)
				err = fmt.Errorf("ID mismatch: FC2-%s != FC2-%s", id, productID)
			}
		}
	})

	// Summary
	c.OnXML(`//section[@class="items_article_Contents"]/iframe`, func(e *colly.XMLElement) {
		d := c.Clone()
		d.OnXML(`//html/body/div`, func(e *colly.XMLElement) {
			info.Summary = strings.TrimSpace(e.Text)
		})
		d.Visit(e.Request.AbsoluteURL(e.Attr("src")))
	})

	// Thumb
	c.OnXML(`//div[@class="items_article_MainitemThumb"]/span/img`, func(e *colly.XMLElement) {
		info.ThumbURL = e.Request.AbsoluteURL(e.Attr("src"))
	})

	// Runtime
	c.OnXML(`//div[@class="items_article_MainitemThumb"]//p[@class="items_article_info"]`, func(e *colly.XMLElement) {
		info.Runtime = parser.ParseRuntime(e.Text)
	})

	// Preview Images
	c.OnXML(`//section[@class="items_article_SampleImages"]/ul/li`, func(e *colly.XMLElement) {
		info.PreviewImages = append(info.PreviewImages, e.Request.AbsoluteURL(e.ChildAttr(`.//a`, "href")))
	})

	// Cover (fallbacks)
	c.OnScraped(func(_ *colly.Response) {
		if info.ThumbURL != "" {
			info.CoverURL = info.ThumbURL
		} else if len(info.PreviewImages) > 0 {
			// Use the first preview image as cover due to
			// thumb image's poor resolution.
			info.CoverURL = info.PreviewImages[0]
		}
	})

	// Preview Video
	//c.OnScraped(func(r *colly.Response) {
	//	d := c.Clone()
	//	d.OnResponse(func(r *colly.Response) {
	//		data := struct {
	//			Path string `json:"path"`
	//			Code int    `json:"code"`
	//		}{}
	//		if err := json.Unmarshal(r.Body, &data); err == nil && data.Code == http.StatusOK {
	//			info.PreviewVideoURL = data.Path
	//		}
	//	})
	//	d.Visit(fmt.Sprintf(sampleURL, info.ID))
	//})

	if vErr := c.Visit(info.Homepage); vErr != nil {
		if statusCode == 404 {
			return nil, provider.ErrInfoNotFound
		}
		err = vErr
		return
	}
	if !info.IsValid() {
		if statusCode == 404 {
			return nil, provider.ErrInfoNotFound
		}
		return nil, provider.ErrInfoNotFound
	}
	return
}

func (fc2 *FC2) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if num := fc2util.ParseNumber(keyword); num != "" {
		return num
	}
	return keyword
}

func (fc2 *FC2) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	kw := fc2.NormalizeMovieKeyword(keyword)
	if kw == "" {
		return nil, provider.ErrInvalidKeyword
	}
	numeric := regexp.MustCompile(`^\d+$`).MatchString(kw)
	if numeric {
		if info, err := fc2.GetMovieInfoByURL(fmt.Sprintf(movieURL, kw)); err == nil && info.IsValid() {
			result := info.ToSearchResult()
			if result.IsValid() {
				return []*model.MovieSearchResult{result}, nil
			}
		}
		results, err := fc2.searchVideo(kw, kw)
		if err != nil {
			if errors.Is(err, provider.ErrInfoNotFound) {
				return nil, provider.ErrInfoNotFound
			}
			return nil, err
		}
		results = searchutil.FilterResults(kw, results)
		if len(results) == 0 {
			return nil, provider.ErrInfoNotFound
		}
		return results, nil
	}
	// FC2 IDs are numeric; other code-like queries (e.g. TEAM-050) cannot
	// match, and the site's keyword search would otherwise return its
	// unfiltered latest/popular listing.
	if number.IsIdentifierLike(kw) {
		return nil, provider.ErrInfoNotFound
	}
	results, err := fc2.searchVideo(kw, "")
	if err != nil {
		return nil, err
	}
	results = searchutil.FilterResults(kw, results)
	if len(results) == 0 {
		return nil, provider.ErrInfoNotFound
	}
	return results, nil
}

func (fc2 *FC2) searchVideo(keyword, exactID string) ([]*model.MovieSearchResult, error) {
	c := fc2.ClonedCollector()
	var (
		body       []byte
		statusCode int
		visitErr   error
	)
	c.OnRequest(func(r *colly.Request) {
		r.Headers.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		r.Headers.Set("Accept-Language", "ja-JP,ja;q=0.9")
	})
	c.OnResponse(func(r *colly.Response) {
		body = append([]byte(nil), r.Body...)
		statusCode = r.StatusCode
	})
	c.OnError(func(r *colly.Response, e error) {
		if r != nil {
			body = append([]byte(nil), r.Body...)
			statusCode = r.StatusCode
		}
		visitErr = e
	})
	target := fmt.Sprintf(videoSearchURL, url.QueryEscape(keyword))
	visitErr = c.Visit(target)
	if statusCode == 404 {
		return nil, provider.ErrInfoNotFound
	}
	if len(body) == 0 && visitErr != nil {
		return nil, fmt.Errorf("FC2: video search failed: %w", visitErr)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("FC2: parse video search: %w", err)
	}
	results := make([]*model.MovieSearchResult, 0)
	seen := make(map[string]struct{})
	doc.Find("li.c-boxList-111_video").Each(func(_ int, item *goquery.Selection) {
		link := item.Find(`a[href*="/a/content/"]`).First()
		href, ok := link.Attr("href")
		if !ok {
			return
		}
		abs := resolveFC2URL(href)
		hash := path.Base(strings.TrimRight(href, "/"))
		titleSel := item.Find("a.c-boxList-111_video_ttl").First()
		title := strings.TrimSpace(titleSel.Text())
		if title == "" {
			title = strings.TrimSpace(titleSel.AttrOr("title", ""))
		}
		if title == "" {
			return
		}
		cardText := strings.Join(strings.Fields(item.Text()), " ")
		if exactID != "" {
			re := regexp.MustCompile(`(?i)FC2[-_\s]?(?:PPV)?[-_\s]?` + regexp.QuoteMeta(exactID) + `(?:\D|$)`)
			if !re.MatchString(title + " " + cardText + " " + abs) {
				return
			}
		}
		num := ""
		if ss := regexp.MustCompile(`(?i)FC2[-_\s]?(?:PPV)?[-_\s]?(\d{4,})`).FindStringSubmatch(title + " " + cardText); len(ss) == 2 {
			num = ss[1]
		}
		id := num
		number := ""
		if num != "" {
			number = "FC2-" + num
		} else {
			id = hash
			number = strings.ToUpper(hash)
		}
		if id == "" || number == "" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		thumb := ""
		if style, ok := item.Find(".c-image-101_image").First().Attr("style"); ok {
			if m := regexp.MustCompile(`url\(([^)]+)\)`).FindStringSubmatch(style); len(m) == 2 {
				thumb = strings.Trim(strings.TrimSpace(m[1]), `"'`)
			}
		}
		if thumb == "" {
			thumb = item.Find("img").First().AttrOr("src", "")
		}
		if thumb != "" {
			thumb = resolveFC2URL(thumb)
		}
		release := ""
		if len(hash) >= 8 && regexp.MustCompile(`^\d{8}`).MatchString(hash) {
			release = hash[:4] + "-" + hash[4:6] + "-" + hash[6:8]
		}
		result := &model.MovieSearchResult{
			ID:          id,
			Number:      number,
			Title:       title,
			Provider:    fc2.Name(),
			Homepage:    abs,
			ThumbURL:    thumb,
			CoverURL:    thumb,
			ReleaseDate: parser.ParseDate(release),
		}
		if result.IsValid() {
			results = append(results, result)
		}
	})
	return results, nil
}

func resolveFC2URL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	base, _ := url.Parse(videoBaseURL)
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return base.ResolveReference(u).String()
}

func init() {
	provider.Register(Name, New)
}
