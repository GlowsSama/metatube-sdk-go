package jav321

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/metatube-community/metatube-sdk-go/common/number"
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
	if got := p.NormalizeMovieID("118ABP00177"); got != "118abp00177" {
		t.Errorf("NormalizeMovieID = %q", got)
	}
	for _, kw := range []string{"ABP-177", "abp177", "IPX-001", "IPX001", "START-695"} {
		if got := p.NormalizeMovieKeyword(kw); got != kw {
			t.Errorf("NormalizeMovieKeyword(%q) = %q", kw, got)
		}
	}
	for _, kw := range []string{"ZZZZ-999", "FC2-2812904", "FC2-PPV-2812904", "2812904", "水希舞", "abp"} {
		if got := p.NormalizeMovieKeyword(kw); got != "" {
			t.Errorf("NormalizeMovieKeyword(%q) = %q, want empty", kw, got)
		}
	}
	const detail = "https://www.jav321.com/video/118abp00177"
	for _, u := range []string{detail, "https://www.jav321.com/video/ipx00001/"} {
		id, err := p.ParseMovieIDFromURL(u)
		if err != nil {
			t.Errorf("ParseMovieIDFromURL(%q): %v", u, err)
		}
		want := "118abp00177"
		if strings.Contains(u, "ipx00001") {
			want = "ipx00001"
		}
		if id != want {
			t.Errorf("ParseMovieIDFromURL(%q) = %q, want %q", u, id, want)
		}
	}
	for _, invalid := range []string{
		"", "ZZZZ-999", "https://example.com/video/118abp00177",
		"https://www.jav321.com/search?sn=ABP-177", "https://www.jav321.com/snp/abp/1",
	} {
		if _, err := p.ParseMovieIDFromURL(invalid); !errors.Is(err, provider.ErrInvalidURL) {
			t.Errorf("ParseMovieIDFromURL(%q) = %v, want ErrInvalidURL", invalid, err)
		}
	}
	if _, err := p.GetMovieInfoByID("ZZZZ-999"); !errors.Is(err, provider.ErrInvalidID) {
		t.Errorf("GetMovieInfoByID(ZZZZ-999) = %v, want ErrInvalidID", err)
	}
}

func TestParseDetailAndSearch(t *testing.T) {
	body := loadTestdata(t, "detail_ABP_177.html")
	const finalURL = "https://www.jav321.com/video/118abp00177"
	info, err := parseDetail(body, "118abp00177", finalURL)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if !info.IsValid() {
		t.Fatalf("IsValid() false: %+v", info)
	}
	if info.ID != "118abp00177" || info.Number != "ABP-177" || info.Provider != Name || info.Homepage != finalURL {
		t.Errorf("identity = %q / %q / %q / %q", info.ID, info.Number, info.Provider, info.Homepage)
	}
	if info.Title != "一泊二日、美少女完全予約制。 第二章 ～水希舞の場合～" {
		t.Errorf("Title = %q", info.Title)
	}
	if len(info.Summary) < 100 || !strings.HasPrefix(info.Summary, "プレステージ専属女優") {
		t.Errorf("Summary = %q", info.Summary)
	}
	if len(info.Actors) != 1 || info.Actors[0] != "水希舞" {
		t.Errorf("Actors = %v", info.Actors)
	}
	if len(info.Genres) != 6 {
		t.Errorf("Genres = %v", info.Genres)
	}
	if time.Time(info.ReleaseDate).Format("2006-01-02") != "2014-08-01" {
		t.Errorf("ReleaseDate = %v", info.ReleaseDate)
	}
	if info.Maker != "プレステージ" || info.Series != "一泊二日、美少女完全予約制。" || info.Runtime != 125 {
		t.Errorf("Maker/Series/Runtime = %q / %q / %d", info.Maker, info.Series, info.Runtime)
	}
	if info.CoverURL != "https://pics.dmm.co.jp/digital/video/118abp00177/118abp00177ps.jpg" {
		t.Errorf("CoverURL = %q", info.CoverURL)
	}
	if info.ThumbURL != "https://pics.dmm.co.jp/digital/video/118abp00177/118abp00177pl.jpg" {
		t.Errorf("ThumbURL = %q", info.ThumbURL)
	}
	if len(info.PreviewImages) != 1 || info.PreviewImages[0] != info.ThumbURL {
		t.Errorf("PreviewImages = %v", info.PreviewImages)
	}

	results, err := parseSearchResults(body, finalURL, "ABP-177")
	if err != nil || len(results) != 1 || !results[0].IsValid() || results[0].Number != "ABP-177" {
		t.Fatalf("parseSearchResults(ABP-177) = %v, %v", results, err)
	}
	// Exact number MatchKey guard prevents prefix/substring false positives.
	if _, err := parseSearchResults(body, finalURL, "ABP-1"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("ABP-1 against ABP-177 = %v, want ErrInfoNotFound", err)
	}
	if _, err := parseSearchResults(body, finalURL, "ZZZZ-999"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("ZZZZ-999 against ABP-177 = %v, want ErrInfoNotFound", err)
	}
	if !number.MatchesIdentifier("ABP-177", results[0].Number) {
		t.Error("MatchesIdentifier failed")
	}
}

func TestParseIPX001(t *testing.T) {
	body := loadTestdata(t, "detail_IPX_001.html")
	const finalURL = "https://www.jav321.com/video/ipx00001"
	info, err := parseDetail(body, "ipx00001", finalURL)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if !info.IsValid() || info.Number != "IPX-001" {
		t.Errorf("info = %+v", info)
	}
	if len(info.Genres) != 9 || len(info.Actors) != 1 || len(info.Summary) < 100 {
		t.Errorf("Genres/Actors/Summary = %v/%v/%q", info.Genres, info.Actors, info.Summary)
	}
	if !strings.HasPrefix(info.CoverURL, "https://pics.dmm.co.jp/digital/video/ipx00001/") {
		t.Errorf("CoverURL = %q", info.CoverURL)
	}
	if strings.Contains(info.ThumbURL, "pics.dmm.co.jp//") {
		t.Errorf("ThumbURL has double slash: %q", info.ThumbURL)
	}
	// No-separator keyword "IPX001" must match the detail number.
	results, err := parseSearchResults(body, finalURL, "IPX001")
	if err != nil || len(results) != 1 || results[0].Number != "IPX-001" {
		t.Errorf("parseSearchResults(IPX001) = %v, %v", results, err)
	}
}

func TestNegativeSearchSamples(t *testing.T) {
	body := loadTestdata(t, "search_ZZZZ_999.html")
	if _, err := parseSearchResults(body, "https://www.jav321.com/search", "ZZZZ-999"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("ZZZZ-999 err = %v, want ErrInfoNotFound", err)
	}
	series := loadTestdata(t, "series_abp.html")
	if _, err := parseSearchResults(series, "https://www.jav321.com/snp/abp/1", "abp"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("series page err = %v, want ErrInfoNotFound", err)
	}
	p := New()
	for _, kw := range []string{"ZZZZ-999", "水希舞", "FC2-PPV-2812904"} {
		if _, err := p.SearchMovie(kw); !errors.Is(err, provider.ErrInfoNotFound) {
			t.Errorf("SearchMovie(%q) = %v, want ErrInfoNotFound", kw, err)
		}
	}
}

func TestConstants(t *testing.T) {
	p := New()
	if Name != "Jav321" || Priority != 998 || p.Language().String() != "ja" {
		t.Fatalf("metadata: %s/%v/%s", Name, Priority, p.Language())
	}
}
