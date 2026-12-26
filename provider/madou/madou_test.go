package madou

import (
	"errors"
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
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("s") == "ZZZZ-999":
			_, _ = w.Write([]byte(readFixture(t, "search_empty.html")))
		case r.URL.Path == "/" && r.URL.Query().Get("s") == "MD0329":
			_, _ = w.Write([]byte(readFixture(t, "search_hits.html")))
		case r.URL.Path == "/" && r.URL.Query().Get("s") != "":
			// Simulate the site's broad fuzzy search returning popular items.
			_, _ = w.Write([]byte(readFixture(t, "search_popular_fallback.html")))
		case strings.HasPrefix(r.URL.Path, "/md0329-") && strings.HasSuffix(r.URL.Path, ".html"):
			_, _ = w.Write([]byte(readFixture(t, "detail.html")))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 Not Found"))
		}
	}))
}

func TestMadou_Metadata(t *testing.T) {
	p := New()
	assert.Equal(t, "Madou", p.Name())
	assert.Equal(t, float64(970), p.Priority())
	assert.Equal(t, language.Chinese, p.Language())
	assert.Equal(t, "https://madou.club/", p.URL().String())
}

func TestMadou_ParseDetail(t *testing.T) {
	p := New()
	id := "md0329-淫荡女儿拜别父母-洞房前夕禁断换妻"
	homepage := canonicalURL(id)
	info, err := p.parseDetail(readFixture(t, "detail.html"), id, homepage)
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, id, info.ID)
	assert.Equal(t, "MD-0329", info.Number)
	assert.Equal(t, "Madou", info.Provider)
	assert.Equal(t, homepage, info.Homepage)
	assert.Equal(t, "MD0329 淫荡女儿拜别父母 洞房前夕禁断换妻", info.Title)
	assert.Equal(t, "https://madou.club/covers/2024/11/f4bd5144d65397a.jpg", info.CoverURL)
	assert.Equal(t, info.CoverURL, info.ThumbURL)
	assert.Equal(t, "麻豆传媒", info.Maker)
	assert.Empty(t, info.Actors, "actors are mixed with genre tags; do not guess")
	assert.Empty(t, info.Summary)
	assert.Empty(t, info.PreviewImages)
	assert.True(t, time.Time(info.ReleaseDate).IsZero())
	assert.Contains(t, info.Genres, "乱伦")
	assert.Contains(t, info.Genres, "换妻")
	assert.NotContains(t, info.Genres, "麻豆")
}

func TestMadou_ParseIDFromURL(t *testing.T) {
	p := New()
	raw := "https://madou.club/md0329-%e6%b7%ab%e8%8d%a1%e5%a5%b3%e5%84%bf%e6%8b%9c%e5%88%ab%e7%88%b6%e6%af%8d-%e6%b4%9e%e6%88%bf%e5%89%8d%e5%a4%95%e7%a6%81%e6%96%ad%e6%8d%a2%e5%a6%bb.html"
	id, err := p.ParseMovieIDFromURL(raw)
	require.NoError(t, err)
	assert.Equal(t, "md0329-淫荡女儿拜别父母-洞房前夕禁断换妻", id)
	assert.Equal(t, strings.ToLower(canonicalURL(id)), strings.ToLower(raw))
	assert.Equal(t, id, p.NormalizeMovieID(raw))
	assert.Equal(t, "MD-0329", NormalizeCode("md0329"))
	assert.Equal(t, "MD-0190-1", NormalizeCode("MD0190-1"))

	_, err = p.ParseMovieIDFromURL("https://madou.club/?s=MD0329")
	assert.ErrorIs(t, err, provider.ErrInvalidURL)
}

func TestMadou_ParseSearchFilter(t *testing.T) {
	p := New()
	results := p.parseSearch(readFixture(t, "search_hits.html"), "MD0329")
	require.Len(t, results, 1)
	assert.Equal(t, "MD-0329", results[0].Number)
	assert.True(t, results[0].IsValid())
	assert.Equal(t, "https://madou.club/covers/2024/11/f4bd5144d65397a-240x180.jpg", results[0].CoverURL)

	assert.Empty(t, p.parseSearch(readFixture(t, "search_empty.html"), "ZZZZ-999"))
	assert.Empty(t, p.parseSearch(readFixture(t, "search_popular_fallback.html"), "ZZZZ-999"),
		"fuzzy popular fallback must be rejected for identifier-like queries")
	assert.Empty(t, p.parseSearch(readFixture(t, "search_popular_fallback.html"), "ABP-177"))
}

func TestMadou_SearchOffline(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()
	baseURL = srv.URL
	searchURL = baseURL + "/?s=%s"
	defer func() {
		baseURL = "https://madou.club"
		searchURL = "https://madou.club/?s=%s"
	}()

	p := New()
	_, err := p.SearchMovie("ZZZZ-999")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)

	results, err := p.SearchMovie("MD0329")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "MD-0329", results[0].Number)
	assert.True(t, results[0].IsValid())

	// URL<->ID round-trip via the local fixture server.
	abs := srv.URL + canonicalURL(results[0].ID)[len("https://madou.club"):]
	info, err := p.GetMovieInfoByURL(abs)
	require.NoError(t, err)
	assert.Equal(t, results[0].ID, info.ID)
	assert.Equal(t, results[0].Number, info.Number)
	assert.Equal(t, canonicalURL(results[0].ID), info.Homepage)

	// 404 detail -> ErrInfoNotFound.
	_, err = p.GetMovieInfoByURL(srv.URL + "/nonexistent.html")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)
}

func TestMadou_Live(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live tests")
	}
	p := New()
	results, err := p.SearchMovie("MD0329")
	require.NoError(t, err)
	require.NotEmpty(t, results)
	assert.Equal(t, "MD-0329", results[0].Number)

	_, err = p.SearchMovie("ZZZZ-999")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)
}
