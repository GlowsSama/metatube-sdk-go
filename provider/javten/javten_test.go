package javten

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
)

func loadTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read testdata/%s: %v", name, err)
	}
	return b
}

func TestNormalizeAndParseURL(t *testing.T) {
	p := New()
	const detail = "https://javten.com/tw/video/1174069/id2812904/%E4%B8%80%E9%B3%B4%E9%A9%9A%E4%BA%BA"
	for _, id := range []string{
		"2812904", "FC2-2812904", "fc2-ppv-2812904", "FC2_PPV_2812904",
		"FC2 PPV 2812904", "1174069-2812904", detail,
	} {
		if got := p.NormalizeMovieID(id); got != "2812904" {
			t.Errorf("NormalizeMovieID(%q) = %q, want 2812904", id, got)
		}
	}
	for _, invalid := range []string{"", "ZZZZ-999", "abc", "FC2-", "https://example.com/video/1/id2812904/x"} {
		if got := p.NormalizeMovieID(invalid); got != "" {
			t.Errorf("NormalizeMovieID(%q) = %q, want empty", invalid, got)
		}
		if _, got := p.ParseMovieIDFromURL(invalid); !errors.Is(got, provider.ErrInvalidURL) {
			t.Errorf("ParseMovieIDFromURL(%q) = %v, want ErrInvalidURL", invalid, got)
		}
	}
	for _, u := range []string{
		detail,
		"https://javten.com/video/1174069/id2812904/slug",
		"https://javten.com/en/video/1174069/id2812904/slug",
		"https://javten.com/ko/video/73/id999/slug",
	} {
		id, err := p.ParseMovieIDFromURL(u)
		if err != nil {
			t.Errorf("ParseMovieIDFromURL(%q) error = %v", u, err)
		}
		want := "2812904"
		if strings.Contains(u, "/id999/") {
			want = "999"
		}
		if id != want {
			t.Errorf("ParseMovieIDFromURL(%q) = %q, want %q", u, id, want)
		}
	}
	if got := p.NormalizeMovieKeyword("FC2-PPV-2812904"); got != "2812904" {
		t.Errorf("NormalizeMovieKeyword = %q", got)
	}
	if got := p.NormalizeMovieKeyword("ZZZZ-999"); got != "" {
		t.Errorf("NormalizeMovieKeyword(ZZZZ-999) = %q, want empty", got)
	}
}

func TestParseDetail(t *testing.T) {
	body := loadTestdata(t, "detail_2812904.html")
	homepage := "https://javten.com/tw/video/1174069/id2812904/%E4%B8%80%E9%B3%B4%E9%A9%9A%E4%BA%BA"
	info, err := parseDetail(body, "2812904", homepage)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if !info.IsValid() {
		t.Fatalf("IsValid() false: %+v", info)
	}
	if info.ID != "2812904" || info.Number != "FC2-2812904" || info.Provider != Name {
		t.Errorf("identity = %q / %q / %q", info.ID, info.Number, info.Provider)
	}
	if info.Homepage != homepage {
		t.Errorf("Homepage = %q", info.Homepage)
	}
	// Japanese original title from JSON-LD Movie.name, not machine-translated h1.
	if !strings.Contains(info.Title, "超大作！田舎清楚美人") {
		t.Errorf("Title = %q, want Japanese original", info.Title)
	}
	if len(info.Summary) < 300 {
		t.Errorf("Summary too short (%d chars): %q", len(info.Summary), info.Summary)
	}
	if strings.Contains(info.Summary, "<") {
		t.Errorf("Summary contains HTML tags: %q", info.Summary)
	}
	if len(info.Genres) != 10 {
		t.Errorf("Genres = %v, want 10", info.Genres)
	}
	if len(info.Actors) != 0 {
		t.Errorf("Actors = %v, want empty (source has none)", info.Actors)
	}
	if info.Director != "☆一番槍☆" {
		t.Errorf("Director = %q", info.Director)
	}
	if time.Time(info.ReleaseDate).Format("2006-01-02") != "2022-04-19" {
		t.Errorf("ReleaseDate = %v", info.ReleaseDate)
	}
	if !strings.HasPrefix(info.CoverURL, "https://storage66000.contents.fc2.com/") {
		t.Errorf("CoverURL = %q", info.CoverURL)
	}
	if info.ThumbURL != info.CoverURL {
		t.Errorf("ThumbURL = %q", info.ThumbURL)
	}
	if len(info.PreviewImages) != 4 {
		t.Errorf("PreviewImages = %v", info.PreviewImages)
	}
	for _, img := range info.PreviewImages {
		if !strings.HasPrefix(img, "https://storage65000.contents.fc2.com/") {
			t.Errorf("PreviewImages contains unexpected URL %q", img)
		}
	}
}

func TestParseSearchResults(t *testing.T) {
	const finalURL = "https://javten.com/tw/video/1174069/id2812904/%E4%B8%80%E9%B3%B4%E9%A9%9A%E4%BA%BA"
	body := loadTestdata(t, "detail_2812904.html")
	results, err := parseSearchResults(body, finalURL, "2812904")
	if err != nil {
		t.Fatalf("parseSearchResults: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	r := results[0]
	if !r.IsValid() || r.ID != "2812904" || r.Number != "FC2-2812904" || r.Provider != Name {
		t.Errorf("result = %+v", r)
	}
	if r.Homepage != finalURL || r.CoverURL == "" {
		t.Errorf("Homepage/CoverURL = %q / %q", r.Homepage, r.CoverURL)
	}

	// Strict equality guard: ZZZZ-999 redirects to /id999/ -> ErrInfoNotFound.
	fpBody := loadTestdata(t, "fp_zzzz999.html")
	const fpURL = "https://javten.com/tw/video/73/id999/%E4%BB%98%E8%B2%BB%E6%96%87%E7%AB%A0%E7%AC%AC4%E5%8D%B7"
	if _, err := parseSearchResults(fpBody, fpURL, "2812904"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("mismatched redirect err = %v, want ErrInfoNotFound", err)
	}
	// Empty search page (99999999) must never yield sidebar noise.
	emptyBody := loadTestdata(t, "empty_search.html")
	if _, err := parseSearchResults(emptyBody, "https://javten.com/search?kw=99999999", "99999999"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("empty search err = %v, want ErrInfoNotFound", err)
	}
	// The strict keyword guard rejects non-FC2 text before issuing a request.
	p := New()
	for _, kw := range []string{"ZZZZ-999", "ABP-177", "IPX-001", "水希舞"} {
		if _, err := p.SearchMovie(kw); !errors.Is(err, provider.ErrInfoNotFound) {
			t.Errorf("SearchMovie(%q) err = %v, want ErrInfoNotFound", kw, err)
		}
	}
	// Detail page with no movie JSON-LD/cover but a valid ID still parses.
	fpInfo, err := parseDetail(fpBody, "999", fpURL)
	if err != nil {
		t.Fatalf("parseDetail(fp) error = %v", err)
	}
	if !fpInfo.IsValid() || fpInfo.Number != "FC2-999" {
		t.Errorf("fpInfo = %+v", fpInfo)
	}
	if len(fpInfo.Actors) != 0 || len(fpInfo.Genres) != 0 {
		t.Errorf("fpInfo actors/genres = %v/%v, want empty", fpInfo.Actors, fpInfo.Genres)
	}
}

func TestConstantsAndCache(t *testing.T) {
	p := New()
	if Name != "JavTen" || Priority != 996 || p.Language().String() != "ja" {
		t.Fatalf("metadata: %s/%v/%s", Name, Priority, p.Language())
	}
	if err := p.SetFlareSolverr(""); err != nil {
		t.Fatalf("SetFlareSolverr(empty): %v", err)
	}
	p.storeCache("k", "https://javten.com/x", []byte("ok"), 200)
	if entry, ok := p.cache["k"]; !ok || entry.finalURL != "https://javten.com/x" {
		t.Fatalf("cache entry = %+v", entry)
	}
	p.cache["stale"] = cacheEntry{at: time.Now().Add(-cacheTTL - time.Minute)}
	if _, ok := p.cache["stale"]; !ok {
		t.Fatal("stale entry missing")
	}
	var _ *model.MovieInfo = &model.MovieInfo{Provider: Name}
}
