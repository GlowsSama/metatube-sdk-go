package sod

import (
	"context"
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
	"unicode"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"
	"golang.org/x/text/width"

	"github.com/metatube-community/metatube-sdk-go/common/fetch"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/fanza"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/javnumber"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

var (
	_ provider.MovieProvider = (*SOD)(nil)
	_ provider.MovieSearcher = (*SOD)(nil)
	_ provider.Fetcher       = (*SOD)(nil)
)

const (
	Name     = "SOD"
	Priority = 1000 - 1
)

const (
	baseURL        = "https://www.sod.co.jp/"
	newReleasesURL = "https://www.sod.co.jp/newreleases/"
	archiveURL     = "https://www.sod.co.jp/newreleases/archive/"
	chromeUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	cacheTTL       = 20 * time.Minute
)

var (
	archiveLinkRe = regexp.MustCompile(`href="/newreleases/\?page=(\d+)&(?:amp;)?release_date=(\d+)"`)
	pageTitleRe   = regexp.MustCompile(`(\d{4})年(\d{1,2})月(\d{1,2})日`)
	standardIDRe  = regexp.MustCompile(`^[0-9A-Z]+-\d+[A-Z]*(?:-[A-Z0-9]+)?$`)
	compactIDRe   = regexp.MustCompile(`^([0-9A-Z]+?)[-_\s]?(\d+)([A-Z]*)(?:-([A-Z0-9]+))?$`)
	digitsOnlyRe  = regexp.MustCompile(`^\d+$`)
	nonNameWords  = []string{
		"マジックミラー", "作品", "シリーズ", "コレクション", "総集編", "タイトル",
		"スペシャル", "完全版", "新作", "配信", "セックス", "ナンパ", "ドキュメント",
		"バラエティ", "投稿", "映像", "盗撮", "羞恥", "調教", "中出し", "乱交",
	}
	sodLabelPrefixes = []string{
		"START", "STAR", "SDJS", "SDMM", "SDAM", "SDMUA", "SODS", "SDDE", "SDNM",
		"EMOIS", "DLDSS", "3DSVR", "IENF", "SDAB", "SDMF", "SDNM", "SODSTAR",
	}
)

type sodRelease struct {
	Page int
	Date string // YYYYMMDD
}

type sodItem struct {
	Number      string
	Title       string
	Actors      []string
	ImageURL    string
	ReleaseDate string // YYYYMMDD
	Homepage    string
	Page        int
}

type sodPage struct {
	Date      string
	Items     []*sodItem
	ByNumber  map[string]*sodItem
	FetchedAt time.Time
}

type SOD struct {
	*fetch.Fetcher
	*scraper.Scraper

	mu         sync.Mutex
	releases   []sodRelease
	releasesAt time.Time
	pages      map[string]*sodPage

	httpClient *http.Client
}

func New() *SOD {
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !strings.EqualFold(req.URL.Hostname(), "www.sod.co.jp") {
				return fmt.Errorf("unexpected SOD redirect host: %s", req.URL.Hostname())
			}
			return nil
		},
	}
	return &SOD{
		Fetcher: fetch.Default(&fetch.Config{
			Referer:   baseURL,
			UserAgent: chromeUA,
			Timeout:   30 * time.Second,
		}),
		Scraper:    scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese),
		pages:      map[string]*sodPage{},
		httpClient: client,
	}
}

func sodHeaders() http.Header {
	h := make(http.Header)
	h.Set("User-Agent", chromeUA)
	h.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
	h.Set("Referer", baseURL)
	h.Set("Cookie", "age_check=true")
	return h
}

// Fetch preserves the SOD Referer/cookie headers for images.
func (sod *SOD) Fetch(rawURL string) (*http.Response, error) {
	return sod.Fetcher.Get(rawURL, fetch.WithHeaders(map[string]string{
		"Referer":    baseURL,
		"Cookie":     "age_check=true",
		"User-Agent": chromeUA,
	}))
}

func (sod *SOD) sodGet(ctx context.Context, target string) ([]byte, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(u.Hostname(), "www.sod.co.jp") {
		return nil, fmt.Errorf("refusing non-www.sod.co.jp URL: %s", target)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header = sodHeaders()
	resp, err := sod.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SOD returned HTTP %d for %s", resp.StatusCode, target)
	}
	return body, nil
}

func (sod *SOD) getReleaseList(ctx context.Context) ([]sodRelease, error) {
	sod.mu.Lock()
	if len(sod.releases) > 0 && time.Since(sod.releasesAt) < cacheTTL {
		out := append([]sodRelease(nil), sod.releases...)
		sod.mu.Unlock()
		return out, nil
	}
	sod.mu.Unlock()

	body, err := sod.sodGet(ctx, archiveURL)
	if err != nil {
		return nil, err
	}
	text := html.UnescapeString(string(body))
	seen := map[string]struct{}{}
	var releases []sodRelease
	for _, sm := range archiveLinkRe.FindAllStringSubmatch(text, -1) {
		page := parser.ParseInt(sm[1])
		date := sm[2]
		if page <= 0 || len(date) != 8 {
			continue
		}
		if _, ok := seen[date]; ok {
			continue
		}
		seen[date] = struct{}{}
		releases = append(releases, sodRelease{Page: page, Date: date})
	}
	if len(releases) == 0 {
		return nil, fmt.Errorf("SOD archive contained no release links")
	}
	sod.mu.Lock()
	sod.releases = append([]sodRelease(nil), releases...)
	sod.releasesAt = time.Now()
	sod.mu.Unlock()
	return releases, nil
}

func (sod *SOD) getPage(ctx context.Context, rel sodRelease) (*sodPage, error) {
	sod.mu.Lock()
	if p, ok := sod.pages[rel.Date]; ok && time.Since(p.FetchedAt) < cacheTTL {
		sod.mu.Unlock()
		return p, nil
	}
	sod.mu.Unlock()

	target := fmt.Sprintf("%s?page=%d&release_date=%s", newReleasesURL, rel.Page, rel.Date)
	body, err := sod.sodGet(ctx, target)
	if err != nil {
		return nil, err
	}
	page, err := parseSODPageHTML(string(body), rel.Date, rel.Page)
	if err != nil {
		return nil, err
	}
	page.FetchedAt = time.Now()
	sod.mu.Lock()
	sod.pages[rel.Date] = page
	sod.mu.Unlock()
	return page, nil
}

func resolveSODImage(src string) string {
	src = strings.TrimSpace(src)
	if src == "" {
		return ""
	}
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		return src
	}
	if strings.HasPrefix(src, "//") {
		return "https:" + src
	}
	return strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(src, "/")
}

func parseSODPageHTML(pageHTML, expectedDate string, pageNo int) (*sodPage, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, fmt.Errorf("parse SOD page: %w", err)
	}
	releaseDate := expectedDate
	if len(releaseDate) != 8 {
		if ss := pageTitleRe.FindStringSubmatch(doc.Find("h1").First().Text()); len(ss) == 4 {
			releaseDate = fmt.Sprintf("%s%02s%02s", ss[1], ss[2], ss[3])
		}
	}
	page := &sodPage{
		Date:     releaseDate,
		ByNumber: map[string]*sodItem{},
	}
	doc.Find("div.data_list").Each(func(_ int, block *goquery.Selection) {
		number := normalizeNumberString(block.AttrOr("id", ""))
		if number == "" {
			number = normalizeNumberString(block.Find("h2").First().Text())
		}
		if number == "" {
			return
		}
		img := block.Find("img").First()
		src, _ := img.Attr("src")
		imageURL := resolveSODImage(src)
		rawActor := strings.TrimSpace(block.Find("h1").First().Text())
		rawTitle := strings.TrimSpace(block.Find("h3").First().Text())
		if rawTitle == "" {
			rawTitle = strings.TrimSpace(img.AttrOr("alt", ""))
		}
		title := cleanSODTitle(rawTitle, number)
		actors := parseSODActors(rawActor, title)
		for _, actor := range actors {
			if strings.HasPrefix(title, actor) {
				rest := strings.TrimLeft(strings.TrimPrefix(title, actor), " 　-/／・")
				if rest != "" {
					title = rest
				}
			}
		}
		homepage := fmt.Sprintf("%s?release_date=%s#%s", newReleasesURL, releaseDate, number)
		item := &sodItem{
			Number:      number,
			Title:       title,
			Actors:      actors,
			ImageURL:    imageURL,
			ReleaseDate: releaseDate,
			Homepage:    homepage,
			Page:        pageNo,
		}
		page.Items = append(page.Items, item)
		page.ByNumber[number] = item
	})
	return page, nil
}

func normalizeNumberString(raw string) string {
	raw = strings.TrimSpace(width.Fold.String(raw))
	if raw == "" || digitsOnlyRe.MatchString(raw) {
		return ""
	}
	upper := strings.ToUpper(raw)
	if standardIDRe.MatchString(upper) {
		return upper
	}
	if n := javnumber.Normalize(upper); n != "" {
		return n
	}
	if m := compactIDRe.FindStringSubmatch(strings.Join(strings.Fields(upper), "")); len(m) >= 4 {
		// Reject labels that are purely numeric.
		if digitsOnlyRe.MatchString(m[1]) {
			return ""
		}
		return m[1] + "-" + m[2] + m[3]
	}
	return ""
}

func cleanSODTitle(title, number string) string {
	title = strings.Join(strings.Fields(width.Fold.String(title)), " ")
	if title == "" {
		return ""
	}
	title = javnumber.CleanTitle(title, number)
	return strings.TrimSpace(title)
}

func parseSODActors(raw, title string) []string {
	raw = strings.TrimSpace(width.Fold.String(raw))
	if raw == "" {
		return []string{}
	}
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == '、' || r == '/' || r == '／' || r == ',' || r == '，'
	})
	seen := map[string]struct{}{}
	actors := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if !looksLikeSODActor(tok, title) {
			continue
		}
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		actors = append(actors, tok)
	}
	return actors
}

func looksLikeSODActor(tok, title string) bool {
	if tok == "" {
		return false
	}
	if utf8Len := len([]rune(tok)); utf8Len < 2 || utf8Len > 16 {
		return false
	}
	if strings.ContainsAny(tok, "。、「」『』！？!?：:；;（）()[]【】") {
		return false
	}
	for _, r := range tok {
		if unicode.IsDigit(r) {
			return false
		}
	}
	for _, bad := range nonNameWords {
		if strings.Contains(tok, bad) {
			return false
		}
	}
	if title != "" && tok == title {
		return false
	}
	if title != "" && strings.HasPrefix(title, tok) && len([]rune(tok)) > 8 {
		return false
	}
	return true
}

func (sod *SOD) NormalizeMovieID(id string) string {
	raw := strings.TrimSpace(id)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if parsed, err := sod.ParseMovieIDFromURL(raw); err == nil {
			return parsed
		}
		return ""
	}
	raw = strings.TrimPrefix(raw, "#")
	if raw == "" || digitsOnlyRe.MatchString(raw) {
		return ""
	}
	return normalizeNumberString(raw)
}

func (sod *SOD) ParseMovieIDFromURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", provider.ErrInvalidURL
	}
	if frag := strings.TrimPrefix(u.Fragment, "#"); frag != "" {
		if id := sod.NormalizeMovieID(frag); id != "" {
			return id, nil
		}
	}
	for _, key := range []string{"number", "id"} {
		if val := u.Query().Get(key); val != "" {
			if id := sod.NormalizeMovieID(val); id != "" {
				return id, nil
			}
		}
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) > 0 {
		if id := sod.NormalizeMovieID(segments[len(segments)-1]); id != "" {
			return id, nil
		}
	}
	return "", provider.ErrInvalidURL
}

func (sod *SOD) NormalizeMovieKeyword(keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return ""
	}
	if strings.Contains(keyword, "://") {
		if id, err := sod.ParseMovieIDFromURL(keyword); err == nil {
			return id
		}
	}
	if id := sod.NormalizeMovieID(keyword); id != "" {
		return id
	}
	return keyword
}

func (sod *SOD) findCachedItem(number string) *sodItem {
	sod.mu.Lock()
	defer sod.mu.Unlock()
	for _, page := range sod.pages {
		if item := page.ByNumber[number]; item != nil {
			return item
		}
	}
	return nil
}

func (sod *SOD) scanReleases(parent context.Context, releases []sodRelease, number string, workers int, timeout time.Duration) (*sodItem, error) {
	if len(releases) == 0 {
		return nil, nil
	}
	if workers <= 0 {
		workers = 4
	}
	if workers > len(releases) {
		workers = len(releases)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	jobs := make(chan sodRelease)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		hit      *sodItem
		firstErr error
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rel := range jobs {
				if ctx.Err() != nil {
					return
				}
				page, err := sod.getPage(ctx, rel)
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					continue
				}
				if item := page.ByNumber[number]; item != nil {
					mu.Lock()
					if hit == nil {
						hit = item
						cancel()
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, rel := range releases {
			select {
			case <-ctx.Done():
				return
			case jobs <- rel:
			}
		}
	}()
	wg.Wait()
	if hit != nil {
		return hit, nil
	}
	return nil, firstErr
}

func (sod *SOD) findOfficialRecent(ctx context.Context, number string) (*sodItem, error) {
	if item := sod.findCachedItem(number); item != nil {
		return item, nil
	}
	releases, err := sod.getReleaseList(ctx)
	if err != nil {
		return nil, err
	}
	n := len(releases)
	if n > 6 {
		n = 6
	}
	return sod.scanReleases(ctx, releases[:n], number, 4, 15*time.Second)
}

func parseReleaseDateYMD(date string) time.Time {
	if len(date) != 8 {
		return time.Time{}
	}
	t, err := time.Parse("20060102", date)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (sod *SOD) findOfficialByReleaseDate(ctx context.Context, number string, releaseDate time.Time) (*sodItem, error) {
	if releaseDate.IsZero() {
		return nil, nil
	}
	if item := sod.findCachedItem(number); item != nil {
		return item, nil
	}
	releases, err := sod.getReleaseList(ctx)
	if err != nil {
		return nil, err
	}
	target := releaseDate
	var candidates []sodRelease
	for _, rel := range releases {
		if rel.Date == target.Format("20060102") {
			candidates = append(candidates, rel)
		}
	}
	if len(candidates) == 0 {
		type scored struct {
			rel  sodRelease
			diff int
		}
		var all []scored
		for _, rel := range releases {
			d := parseReleaseDateYMD(rel.Date)
			if d.IsZero() {
				continue
			}
			diff := int(d.Sub(target).Hours() / 24)
			if diff < 0 {
				diff = -diff
			}
			if diff <= 45 {
				all = append(all, scored{rel: rel, diff: diff})
			}
		}
		sort.Slice(all, func(i, j int) bool { return all[i].diff < all[j].diff })
		for i := 0; i < len(all) && i < 10; i++ {
			candidates = append(candidates, all[i].rel)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	workers := len(candidates)
	if workers > 6 {
		workers = 6
	}
	return sod.scanReleases(ctx, candidates, number, workers, 15*time.Second)
}

func (sod *SOD) lookupFANZA(number string) (*model.MovieInfo, error) {
	fz := fanza.New()
	fz.SetRequestTimeout(25 * time.Second)
	results, err := fz.SearchMovie(number)
	if err != nil {
		if errors.Is(err, provider.ErrInfoNotFound) {
			return nil, provider.ErrInfoNotFound
		}
		return nil, err
	}
	for _, result := range results {
		if result == nil || !strings.EqualFold(strings.TrimSpace(result.Number), number) {
			continue
		}
		info, err := fz.GetMovieInfoByID(result.ID)
		if err == nil && info != nil && info.IsValid() {
			return info, nil
		}
		if info2, err2 := fz.GetMovieInfoByURL(result.Homepage); err2 == nil && info2 != nil && info2.IsValid() {
			return info2, nil
		}
	}
	return nil, provider.ErrInfoNotFound
}

func (sod *SOD) imageReachable(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Referer", baseURL)
	resp, err := sod.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		return true
	}
	if resp.StatusCode == http.StatusMethodNotAllowed {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return false
		}
		req.Header.Set("User-Agent", chromeUA)
		req.Header.Set("Referer", baseURL)
		req.Header.Set("Range", "bytes=0-0")
		resp2, err := sod.httpClient.Do(req)
		if err != nil {
			return false
		}
		defer resp2.Body.Close()
		return resp2.StatusCode == http.StatusOK || resp2.StatusCode == http.StatusPartialContent
	}
	return false
}

func mergeSODInfo(number string, official *sodItem, fzInfo *model.MovieInfo) *model.MovieInfo {
	info := &model.MovieInfo{
		ID:            number,
		Number:        number,
		Provider:      Name,
		Actors:        []string{},
		PreviewImages: []string{},
		Genres:        []string{},
	}
	if official != nil {
		info.Title = official.Title
		info.Actors = append([]string(nil), official.Actors...)
		info.ThumbURL = official.ImageURL
		info.CoverURL = official.ImageURL
		info.ReleaseDate = parser.ParseDate(official.ReleaseDate)
		info.Homepage = official.Homepage
	}
	if fzInfo != nil {
		if info.Title == "" {
			info.Title = fzInfo.Title
		}
		if info.Summary == "" {
			info.Summary = fzInfo.Summary
		}
		if len(info.Actors) == 0 && len(fzInfo.Actors) > 0 {
			info.Actors = append([]string(nil), fzInfo.Actors...)
		}
		if len(info.Genres) == 0 && len(fzInfo.Genres) > 0 {
			info.Genres = append([]string(nil), fzInfo.Genres...)
		}
		if time.Time(info.ReleaseDate).IsZero() {
			info.ReleaseDate = fzInfo.ReleaseDate
		}
		if info.Runtime == 0 {
			info.Runtime = fzInfo.Runtime
		}
		if info.Director == "" {
			info.Director = fzInfo.Director
		}
		if info.Maker == "" {
			info.Maker = fzInfo.Maker
		}
		if info.Label == "" {
			info.Label = fzInfo.Label
		}
		if info.Series == "" {
			info.Series = fzInfo.Series
		}
		if info.Score == 0 {
			info.Score = fzInfo.Score
		}
		if len(info.PreviewImages) == 0 && len(fzInfo.PreviewImages) > 0 {
			info.PreviewImages = append([]string(nil), fzInfo.PreviewImages...)
		}
		if info.PreviewVideoURL == "" {
			info.PreviewVideoURL = fzInfo.PreviewVideoURL
		}
		if info.PreviewVideoHLSURL == "" {
			info.PreviewVideoHLSURL = fzInfo.PreviewVideoHLSURL
		}
		if info.ThumbURL == "" {
			info.ThumbURL = fzInfo.ThumbURL
		}
		if info.CoverURL == "" {
			info.CoverURL = fzInfo.CoverURL
		}
		if info.CoverURL == "" {
			info.CoverURL = info.ThumbURL
		}
		if info.ThumbURL == "" {
			info.ThumbURL = info.CoverURL
		}
		if info.Homepage == "" {
			if date := time.Time(fzInfo.ReleaseDate); !date.IsZero() {
				info.Homepage = fmt.Sprintf("%s?release_date=%s#%s", newReleasesURL, date.Format("20060102"), number)
			} else {
				info.Homepage = fmt.Sprintf("%s?number=%s", newReleasesURL, number)
			}
		}
	}
	if info.Homepage == "" {
		info.Homepage = fmt.Sprintf("%s?number=%s", newReleasesURL, number)
	}
	if info.CoverURL == "" {
		info.CoverURL = info.ThumbURL
	}
	if info.ThumbURL == "" {
		info.ThumbURL = info.CoverURL
	}
	return info
}

func (sod *SOD) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	number := sod.NormalizeMovieID(id)
	if number == "" {
		return nil, provider.ErrInvalidID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	official, officialErr := sod.findOfficialRecent(ctx, number)
	if official == nil && officialErr != nil {
		// Keep going; FANZA may still resolve the title.
		officialErr = nil
	}

	fzInfo, fzErr := sod.lookupFANZA(number)
	if fzInfo == nil && fzErr != nil && !errors.Is(fzErr, provider.ErrInfoNotFound) {
		if official == nil {
			return nil, fzErr
		}
	}

	if official == nil && fzInfo != nil && !time.Time(fzInfo.ReleaseDate).IsZero() {
		if extra, err := sod.findOfficialByReleaseDate(ctx, number, time.Time(fzInfo.ReleaseDate)); err == nil && extra != nil {
			official = extra
		}
	}

	if official == nil && fzInfo == nil {
		return nil, provider.ErrInfoNotFound
	}
	info := mergeSODInfo(number, official, fzInfo)
	if official != nil && fzInfo != nil && official.ImageURL != "" && info.CoverURL == official.ImageURL && fzInfo.CoverURL != "" {
		if !sod.imageReachable(official.ImageURL) {
			info.CoverURL = fzInfo.CoverURL
			if info.ThumbURL == official.ImageURL {
				if fzInfo.ThumbURL != "" {
					info.ThumbURL = fzInfo.ThumbURL
				} else {
					info.ThumbURL = fzInfo.CoverURL
				}
			}
		}
	}
	if !info.IsValid() {
		if official == nil && fzInfo == nil {
			return nil, provider.ErrInfoNotFound
		}
		return nil, provider.ErrIncompleteMetadata
	}
	return info, nil
}

func (sod *SOD) GetMovieInfoByURL(rawURL string) (*model.MovieInfo, error) {
	id, err := sod.ParseMovieIDFromURL(rawURL)
	if err != nil {
		return nil, err
	}
	return sod.GetMovieInfoByID(id)
}

func (sod *SOD) searchOfficialRecent(ctx context.Context, keyword string) ([]*model.MovieSearchResult, error) {
	releases, err := sod.getReleaseList(ctx)
	if err != nil {
		return nil, err
	}
	n := len(releases)
	if n > 8 {
		n = 8
	}
	releases = releases[:n]
	if len(releases) == 0 {
		return nil, nil
	}
	// Fetch pages concurrently, preserving release order.
	pages := make([]*sodPage, len(releases))
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		lastErr error
	)
	sem := make(chan struct{}, 4)
	for i, rel := range releases {
		wg.Add(1)
		go func(i int, rel sodRelease) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			page, err := sod.getPage(ctx, rel)
			if err != nil {
				mu.Lock()
				if lastErr == nil {
					lastErr = err
				}
				mu.Unlock()
				return
			}
			pages[i] = page
		}(i, rel)
	}
	wg.Wait()

	kw := strings.ToLower(width.Fold.String(keyword))
	seen := map[string]struct{}{}
	results := make([]*model.MovieSearchResult, 0)
	for _, page := range pages {
		if page == nil {
			continue
		}
		for _, item := range page.Items {
			if _, ok := seen[item.Number]; ok {
				continue
			}
			haystack := strings.ToLower(width.Fold.String(item.Title + " " + strings.Join(item.Actors, " ") + " " + item.Number))
			if !strings.Contains(haystack, kw) {
				continue
			}
			seen[item.Number] = struct{}{}
			results = append(results, &model.MovieSearchResult{
				ID:          item.Number,
				Number:      item.Number,
				Title:       item.Title,
				Provider:    Name,
				Homepage:    item.Homepage,
				ThumbURL:    item.ImageURL,
				CoverURL:    item.ImageURL,
				Actors:      append([]string(nil), item.Actors...),
				ReleaseDate: parser.ParseDate(item.ReleaseDate),
			})
		}
	}
	if len(results) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func isSODLabelNumber(number string) bool {
	number = strings.ToUpper(strings.TrimSpace(number))
	for _, prefix := range sodLabelPrefixes {
		if strings.HasPrefix(number, prefix+"-") {
			return true
		}
	}
	return false
}

func (sod *SOD) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, provider.ErrInvalidKeyword
	}
	normalized := sod.NormalizeMovieKeyword(keyword)
	if normalized == "" {
		return nil, provider.ErrInvalidKeyword
	}
	// Number-like keyword: resolve directly to one exact movie.
	if sod.NormalizeMovieID(keyword) != "" {
		info, err := sod.GetMovieInfoByID(normalized)
		if err != nil {
			if errors.Is(err, provider.ErrInfoNotFound) || errors.Is(err, provider.ErrIncompleteMetadata) {
				return []*model.MovieSearchResult{}, nil
			}
			return nil, err
		}
		return []*model.MovieSearchResult{info.ToSearchResult()}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	results, err := sod.searchOfficialRecent(ctx, normalized)
	if err != nil && len(results) == 0 {
		// Fall through to FANZA only if official catalogue failed.
		results = nil
	}

	seen := map[string]struct{}{}
	for _, r := range results {
		seen[strings.ToUpper(r.Number)] = struct{}{}
	}
	if len(results) < 5 {
		fz := fanza.New()
		fz.SetRequestTimeout(20 * time.Second)
		if fzResults, fzErr := fz.SearchMovie(normalized); fzErr == nil {
			added := 0
			for _, r := range fzResults {
				if r == nil || !isSODLabelNumber(r.Number) {
					continue
				}
				key := strings.ToUpper(r.Number)
				if _, ok := seen[key]; ok {
					continue
				}
				info, err := sod.GetMovieInfoByID(r.Number)
				if err != nil || info == nil || !info.IsValid() {
					continue
				}
				seen[key] = struct{}{}
				results = append(results, info.ToSearchResult())
				added++
				if added >= 3 || len(results) >= 8 {
					break
				}
			}
		}
	}
	return results, nil
}

func init() {
	provider.Register(Name, New)
}
