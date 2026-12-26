package airav

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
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
	const detail = "https://airav.io/cn/video?hid=191942"
	for _, hid := range []string{"191942", "QC-BT-4757787", detail} {
		want := hid
		if hid == detail {
			want = "191942"
		}
		if got := p.NormalizeMovieID(hid); got != want {
			t.Errorf("NormalizeMovieID(%q) = %q, want %q", hid, got, want)
		}
	}
	for _, u := range []string{
		detail,
		"https://airav.io/video?hid=QC-BT-4757787",
		"https://airav.io/cn/video?hid=99-21-01571",
	} {
		id, err := p.ParseMovieIDFromURL(u)
		if err != nil {
			t.Errorf("ParseMovieIDFromURL(%q): %v", u, err)
		}
		want := ""
		switch {
		case strings.Contains(u, "QC-BT"):
			want = "QC-BT-4757787"
		case strings.Contains(u, "99-21"):
			want = "99-21-01571"
		default:
			want = "191942"
		}
		if id != want {
			t.Errorf("ParseMovieIDFromURL(%q) = %q, want %q", u, id, want)
		}
	}
	for _, invalid := range []string{"", "ZZZZ-999", "https://example.com/cn/video?hid=191942", "https://airav.io/cn/search_result?kw=ABP-177"} {
		if got := p.NormalizeMovieID(invalid); got != "" {
			t.Errorf("NormalizeMovieID(%q) = %q, want empty", invalid, got)
		}
		if _, err := p.ParseMovieIDFromURL(invalid); !errors.Is(err, provider.ErrInvalidURL) {
			t.Errorf("ParseMovieIDFromURL(%q) = %v, want ErrInvalidURL", invalid, err)
		}
	}
	if _, err := p.GetMovieInfoByID("bad id!"); !errors.Is(err, provider.ErrInvalidID) {
		t.Errorf("GetMovieInfoByID(bad) = %v, want ErrInvalidID", err)
	}
}

func TestParseDetail(t *testing.T) {
	body := loadTestdata(t, "detail_191942.html")
	const homepage = "https://airav.io/cn/video?hid=191942"
	info, err := parseDetail(body, "191942", homepage)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if !info.IsValid() {
		t.Fatalf("IsValid() false: %+v", info)
	}
	if info.ID != "191942" || info.Number != "ABP-177" || info.Provider != Name || info.Homepage != homepage {
		t.Errorf("identity = %q / %q / %q / %q", info.ID, info.Number, info.Provider, info.Homepage)
	}
	if !strings.Contains(info.Title, "ABP-177") || !strings.Contains(info.Title, "一泊二日") {
		t.Errorf("Title = %q", info.Title)
	}
	if !strings.HasPrefix(info.Summary, "大小姐系的美少女") || len(info.Summary) < 100 {
		t.Errorf("Summary = %q", info.Summary)
	}
	if len(info.Actors) != 1 || info.Actors[0] != "水希舞" {
		t.Errorf("Actors = %v", info.Actors)
	}
	if len(info.Genres) != 6 {
		t.Errorf("Genres = %v", info.Genres)
	}
	if info.Maker != "PRESTIGE" {
		t.Errorf("Maker = %q", info.Maker)
	}
	if time.Time(info.ReleaseDate).Format("2006-01-02") != "2014-08-01" {
		t.Errorf("ReleaseDate = %v", info.ReleaseDate)
	}
	if info.CoverURL != "https://airav.io/storage/cover/big/191942.jpg" || info.ThumbURL != info.CoverURL {
		t.Errorf("CoverURL/ThumbURL = %q / %q", info.CoverURL, info.ThumbURL)
	}
	if !strings.HasPrefix(info.PreviewVideoHLSURL, "https://cdn-freemsall.") {
		t.Errorf("PreviewVideoHLSURL = %q", info.PreviewVideoHLSURL)
	}
	if len(info.PreviewImages) != 0 {
		t.Errorf("PreviewImages = %v, want empty (source has no gallery)", info.PreviewImages)
	}
}

func TestParseDetailStringHID(t *testing.T) {
	body := loadTestdata(t, "detail_QCBT.html")
	info, err := parseDetail(body, "QC-BT-4757787", "https://airav.io/cn/video?hid=QC-BT-4757787")
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if !info.IsValid() || info.ID != "QC-BT-4757787" || info.Number != "JIMMY-015" {
		t.Errorf("info = %+v", info)
	}
}

func TestParseSearchResults(t *testing.T) {
	// ABP-177 search returns one exact card, ID=hid, Number=real product number.
	body := loadTestdata(t, "search_ABP_177.html")
	results, err := parseSearchResults(body, "ABP-177", "https://airav.io/cn/search_result?kw=ABP-177&idx=1")
	if err != nil {
		t.Fatalf("parseSearchResults(ABP-177): %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	r := results[0]
	if !r.IsValid() || r.ID != "191942" || r.Number != "ABP-177" || r.Provider != Name {
		t.Errorf("result = %+v", r)
	}
	if r.Homepage != "https://airav.io/cn/video?hid=191942" || !strings.HasPrefix(r.CoverURL, "https://airav.io/storage/cover/big/") {
		t.Errorf("Homepage/CoverURL = %q / %q", r.Homepage, r.CoverURL)
	}
	// Engine's global searchutil.FilterResults must not drop this result.
	if got := searchutil.FilterResults("ABP-177", results); len(got) != 1 {
		t.Errorf("searchutil.FilterResults dropped result: %v", got)
	}

	// Fuzzy IPX-001 search includes SCPX-001/FPX-001; strict filter keeps only IPX-001.
	fuzzy := loadTestdata(t, "search_IPX_001.html")
	filtered, err := parseSearchResults(fuzzy, "IPX-001", "https://airav.io/cn/search_result?kw=IPX-001&idx=1")
	if err != nil {
		t.Fatalf("parseSearchResults(IPX-001): %v", err)
	}
	if len(filtered) != 2 {
		t.Fatalf("filtered = %d, want 2 (both IPX-001 entries)", len(filtered))
	}
	for _, item := range filtered {
		if item.Number != "IPX-001" {
			t.Errorf("unexpected number %q", item.Number)
		}
	}
	if got := searchutil.FilterResults("IPX-001", filtered); len(got) != 2 {
		t.Errorf("searchutil.FilterResults dropped IPX-001 results: %v", got)
	}

	// ZZZZ-999 empty list must yield ErrInfoNotFound.
	empty := loadTestdata(t, "search_ZZZZ_999.html")
	if _, err := parseSearchResults(empty, "ZZZZ-999", "https://airav.io/cn/search_result?kw=ZZZZ-999&idx=1"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("ZZZZ-999 err = %v, want ErrInfoNotFound", err)
	}
	p := New()
	if _, err := p.SearchMovie("ZZZZ-999"); !errors.Is(err, provider.ErrInfoNotFound) {
		t.Errorf("SearchMovie(ZZZZ-999) = %v, want ErrInfoNotFound", err)
	}
}

func TestConstantsAndCache(t *testing.T) {
	p := New()
	if Name != "Airav" || Priority != 985 || p.Language().String() != "zh" {
		t.Fatalf("metadata: %s/%v/%s", Name, Priority, p.Language())
	}
	if err := p.SetFlareSolverr(""); err != nil {
		t.Fatalf("SetFlareSolverr(empty): %v", err)
	}
	p.storeCache("k", "https://airav.io/cn/video?hid=1", []byte("ok"), 200)
	if entry, ok := p.cache["k"]; !ok || entry.finalURL != "https://airav.io/cn/video?hid=1" {
		t.Fatalf("cache entry = %+v", entry)
	}
}
