package hbox

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/provider"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return string(data)
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie("age_check_ok"); err != nil || cookie.Value != "true" {
			w.Header().Set("Location", "/age_check?redirect=%2F")
			w.WriteHeader(http.StatusFound)
			return
		}
		switch {
		case r.URL.Path == "/search_result" && r.URL.Query().Get("q_array[]") == "ZZZZ-999":
			_, _ = w.Write([]byte(readFixture(t, "search_empty.html")))
		case r.URL.Path == "/search_result" && r.URL.Query().Get("q_array[]") == "ABP-177":
			// Simulates the ignored-`q` full-catalog fallback.
			_, _ = w.Write([]byte(readFixture(t, "search_ignored_q_fallback.html")))
		case r.URL.Path == "/search_result" && r.URL.Query().Get("q_array[]") != "":
			_, _ = w.Write([]byte(readFixture(t, "search_hits.html")))
		case strings.Contains(r.URL.Path, "/=/cid/659821"):
			_, _ = w.Write([]byte(readFixture(t, "detail.html")))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 Not Found"))
		}
	}))
}

func TestHBOX_Metadata(t *testing.T) {
	p := New()
	assert.Equal(t, "HBOX", p.Name())
	assert.Equal(t, float64(970), p.Priority())
	assert.Equal(t, language.Japanese, p.Language())
	assert.Equal(t, "https://hbox.jp/", p.URL().String())
}

func TestHBOX_ParseDetail(t *testing.T) {
	p := New()
	canonical := "https://hbox.jp/category/movie/av/=/cid/659821"
	info, err := p.parseDetail(readFixture(t, "detail.html"), "659821", canonical)
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "659821", info.ID)
	assert.Equal(t, "HBOX-659821", info.Number)
	assert.Equal(t, "HBOX", info.Provider)
	assert.Equal(t, canonical, info.Homepage)
	assert.Contains(t, info.Title, "コンビニで働く巨乳母娘3")
	assert.Equal(t, "https://hbox.jp/image3/content/659821/sp_thumbnail_cover.jpg", info.ThumbURL)
	assert.Equal(t, "https://hbox.jp/image3/content/659821/cover.jpg", info.CoverURL)
	assert.Equal(t, "2025-11-02", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, "パラダイステレビ", info.Maker)
	assert.Contains(t, info.Genres, "熟女")
	assert.NotContains(t, info.Genres, "HD画質あり")
	assert.Empty(t, info.Actors)
	assert.Empty(t, info.Summary)
	assert.NotEmpty(t, info.PreviewImages)
	assert.Equal(t, "https://hbox.jp/image3/content/659821/gallery_1.jpg", info.PreviewImages[0])
}

func TestHBOX_ParseIDFromURL(t *testing.T) {
	p := New()
	id, err := p.ParseMovieIDFromURL("https://hbox.jp/category/movie/av/=/cid/659821")
	require.NoError(t, err)
	assert.Equal(t, "659821", id)
	_, err = p.ParseMovieIDFromURL("https://hbox.jp/search_result?q_array[]=test")
	assert.ErrorIs(t, err, provider.ErrInvalidURL)
	assert.Equal(t, "659821", p.NormalizeMovieID("HBOX-659821"))
	assert.Equal(t, "", p.NormalizeMovieID("ZZZZ-999"))
}

func TestHBOX_ParseSearchFilter(t *testing.T) {
	p := New()
	// "水希舞" is the fixture's real query; its cards are the top popular
	// results for that term and do not contain the keyword in their titles.
	results := p.parseSearch(readFixture(t, "search_hits.html"), "水希舞")
	require.Len(t, results, 14)
	for _, r := range results {
		assert.True(t, r.IsValid())
	}

	// ZZZZ-999 / ABP-177 against the ignored-`q` full-catalog fallback
	// (~298k hits) must yield zero results, never the popular listing.
	results = p.parseSearch(readFixture(t, "search_ignored_q_fallback.html"), "ZZZZ-999")
	assert.Empty(t, results)
	results = p.parseSearch(readFixture(t, "search_ignored_q_fallback.html"), "ABP-177")
	assert.Empty(t, results)
	results = p.parseSearch(readFixture(t, "search_empty.html"), "ZZZZ-999")
	assert.Empty(t, results)

	// A title keyword returns the real q_array[] hits (OR match across
	// title/tags; the first card is the exact title match).
	results = p.parseSearch(readFixture(t, "search_hits.html"), "食い込む縄で濡れた女12人4時間")
	require.NotEmpty(t, results)
	assert.Equal(t, "238575", results[0].ID)
	assert.Equal(t, "HBOX-238575", results[0].Number)
	assert.Equal(t, "HBOX", results[0].Provider)
	assert.Equal(t, "https://hbox.jp/category/movie/av/=/cid/238575", results[0].Homepage)
	assert.True(t, results[0].IsValid())
	assert.Equal(t, "2019-07-14", time.Time(results[0].ReleaseDate).Format("2006-01-02"))
}

func TestHBOX_SearchOffline(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	baseURL = srv.URL
	searchURL = srv.URL + "/search_result"
	movieURL = srv.URL + "/category/movie/av/=/cid/%s"
	defer func() {
		baseURL = "https://hbox.jp"
		searchURL = "https://hbox.jp/search_result"
		movieURL = "https://hbox.jp/category/movie/av/=/cid/%s"
	}()

	p := New()
	_, err := p.SearchMovie("ZZZZ-999")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)

	_, err = p.SearchMovie("ABP-177")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "ignored-q popular fallback must be rejected")

	results, err := p.SearchMovie("食い込む縄で濡れた女12人4時間")
	require.NoError(t, err)
	require.NotEmpty(t, results)
	assert.Equal(t, "238575", results[0].ID)
	assert.Equal(t, "HBOX-238575", results[0].Number)

	// Numeric cid shortcut and URL<->ID round-trip.
	byID, err := p.GetMovieInfoByID("659821")
	require.NoError(t, err)
	assert.Equal(t, "659821", byID.ID)
	assert.Equal(t, "HBOX-659821", byID.Number)
	assert.Equal(t, fmt.Sprintf(movieURL, "659821"), byID.Homepage)
	byURL, err := p.GetMovieInfoByURL(byID.Homepage)
	require.NoError(t, err)
	assert.Equal(t, byID.ID, byURL.ID)
	assert.Equal(t, byID.Title, byURL.Title)
	assert.Equal(t, fmt.Sprintf(movieURL, "659821"), byURL.Homepage)

	_, err = p.GetMovieInfoByID("999999999")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)
	_, err = p.GetMovieInfoByID("ZZZZ-999")
	assert.ErrorIs(t, err, provider.ErrInvalidID)
}

func TestHBOX_Live(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live tests")
	}
	p := New()
	info, err := p.GetMovieInfoByID("659821")
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "HBOX-659821", info.Number)
	assert.NotEmpty(t, info.Title)
	assert.NotEmpty(t, info.CoverURL)

	_, err = p.SearchMovie("ZZZZ-999")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)
}
