package xchina

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
	"github.com/metatube-community/metatube-sdk-go/provider"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return body
}

func TestParseDetail(t *testing.T) {
	p := New()
	assert.Equal(t, Name, p.Name())
	assert.Equal(t, float64(1000-25), p.Priority())

	// FSDSS-408 is a known FALENO release dated 2022-05-12. JSON-LD
	// datePublished ("2022-05-12") agrees with the visible date link,
	// confirming it is the real release date (not uploadDate 2026-12-27).
	info, err := parseDetail(loadFixture(t, "detail_FSDSS-408.html"), "6b2ff629d6c03", "https://xchina.co/video/6b2ff629d6c03")
	require.NoError(t, err)
	assert.True(t, info.IsValid())
	assert.Equal(t, "6b2ff629d6c03", info.ID)
	assert.Equal(t, "FSDSS-408", info.Number)
	assert.Equal(t, "家教老师有奈在学习时，一边在我耳边低语淫言，一边揉捏我的乳头，我感觉自己都要变笨了…… 桥本有奈", info.Title)
	assert.Equal(t, Name, info.Provider)
	assert.Equal(t, "https://xchina.co/video/6b2ff629d6c03", info.Homepage)
	assert.Equal(t, "https://r2.xchina.download/cover/6b2ff629d6c03.webp", info.CoverURL)
	assert.Equal(t, []string{"新有菜"}, []string(info.Actors))
	assert.Equal(t, []string{"家教", "荡妇", "单人", "骑乘位", "绿帽", "手淫"}, []string(info.Genres))
	assert.Equal(t, []string{"https://r2.xchina.download/screenshot/6b2ff629d6c03.webp"}, []string(info.PreviewImages))
	assert.Equal(t, "2022-05-12", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Empty(t, info.Summary, "JSON-LD description is a templated upload blurb, not a synopsis")
}

func TestParseSearchResultsAndFalsePositives(t *testing.T) {
	results, err := parseSearchResults(loadFixture(t, "search_FSDSS-408.html"), "FSDSS-408")
	require.NoError(t, err)
	results = searchutil.FilterResults("FSDSS-408", results)
	require.Len(t, results, 1)
	assert.True(t, results[0].IsValid())
	assert.Equal(t, "6b2ff629d6c03", results[0].ID)
	assert.Equal(t, "FSDSS-408", results[0].Number)
	assert.Equal(t, "https://xchina.co/video/6b2ff629d6c03", results[0].Homepage)
	assert.Equal(t, "https://r2.xchina.download/cover/6b2ff629d6c03.webp", results[0].CoverURL)

	// Prefix-superstring regression: FSDSS-408 must not accept FSDSS-4080 etc.
	for _, tc := range []struct{ keyword, title, code string }{
		{"FSDSS-408", "作品名", "FSDSS-4080"},
		{"IPX-001", "作品名", "IPX-0010"},
		{"IPX-001", "作品名", "IPX-0018"},
		{"ZZZZ-999", "某国产视频", ""},
	} {
		assert.False(t, isRelevant(tc.keyword, tc.title, tc.code), tc)
	}
	assert.True(t, isRelevant("FSDSS-408", "家教老师有奈", "FSDSS-408"))
	assert.True(t, isRelevant("有奈", "家教老师有奈在学习时", "FSDSS-408"))
	assert.False(t, isRelevant("有奈", "完全无关的视频", "MIDE-636"))

	// JAV category cards carry the code in cover pills; ZZZZ-999 matches none.
	zz, err := parseSearchResults(loadFixture(t, "javcat.html"), "ZZZZ-999")
	require.NoError(t, err)
	assert.Empty(t, searchutil.FilterResults("ZZZZ-999", zz))
	mide, err := parseSearchResults(loadFixture(t, "javcat.html"), "MIDE-636")
	require.NoError(t, err)
	mide = searchutil.FilterResults("MIDE-636", mide)
	require.Len(t, mide, 1)
	assert.Equal(t, "6b2ff632e84d3", mide[0].ID)
	assert.Equal(t, "MIDE-636", mide[0].Number)
}

func TestURLAndIDRoundTrip(t *testing.T) {
	p := New()
	for _, tc := range []struct {
		rawURL string
		id     string
	}{
		{"https://xchina.co/video/6b2ff629d6c03", "6b2ff629d6c03"},
		{"https://xchina.co/video/63F9650282AF8/", "63f9650282af8"},
	} {
		id, err := p.ParseMovieIDFromURL(tc.rawURL)
		require.NoError(t, err)
		assert.Equal(t, tc.id, id)
		assert.Equal(t, tc.id, p.NormalizeMovieID(id))
		assert.Equal(t, baseURL+"/video/"+id, p.detailURL(id))
	}
	for _, bad := range []string{
		"https://xchina.co/search?q=FSDSS-408",
		"https://xchina.co/video/nothex",
		"https://xchina.co/photo/6b2ff629d6c03",
		"https://example.com/video/6b2ff629d6c03",
		"not-a-url",
	} {
		_, err := p.ParseMovieIDFromURL(bad)
		assert.ErrorIs(t, err, provider.ErrInvalidURL, bad)
	}
	_, err := p.GetMovieInfoByID("!!!")
	assert.ErrorIs(t, err, provider.ErrInvalidID)
}

func TestFlareSolverrFallbackIsStateless(t *testing.T) {
	var cmds []string
	var directCalls int
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCalls++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<title>Sorry, you have been blocked</title>"))
	}))
	defer direct.Close()
	directURL, err := url.Parse(direct.URL)
	require.NoError(t, err)
	originalBaseURL, originalHost := baseURL, allowedHost
	baseURL, allowedHost = direct.URL, directURL.Hostname()
	defer func() { baseURL, allowedHost = originalBaseURL, originalHost }()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		cmds = append(cmds, fmt.Sprint(payload["cmd"]))
		assert.Equal(t, "request.get", payload["cmd"])
		assert.Empty(t, payload["session"], "must never create a FlareSolverr session")
		headers, _ := payload["headers"].(map[string]any)
		assert.NotContains(t, headers, "User-Agent", "must not pass a custom User-Agent")
		assert.Equal(t, direct.URL+"/video/6b2ff629d6c03", payload["url"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","solution":{"url":"` + direct.URL + `/video/6b2ff629d6c03","status":200,"response":` +
			jsonString(string(loadFixture(t, "detail_FSDSS-408.html"))) + `}}`))
	}))
	defer fs.Close()

	p := New()
	require.NoError(t, p.SetFlareSolverr(fs.URL))
	info, err := p.GetMovieInfoByID("6b2ff629d6c03")
	require.NoError(t, err)
	assert.Equal(t, "FSDSS-408", info.Number)
	assert.Equal(t, 1, directCalls)
	assert.Equal(t, []string{"request.get"}, cmds)
	// Second call is served from the bounded cache without another FS request.
	_, err = p.GetMovieInfoByID("6b2ff629d6c03")
	require.NoError(t, err)
	assert.Equal(t, []string{"request.get"}, cmds)

	require.NoError(t, p.SetFlareSolverr(""))
	assert.Empty(t, p.cache)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestLiveSmoke(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live smoke tests")
	}
	p := New()
	require.NoError(t, p.SetFlareSolverr("http://192.168.2.3:8191/v1"))

	start := time.Now()
	results, err := p.SearchMovie("FSDSS-408")
	require.NoError(t, err)
	require.NotEmpty(t, results)
	for _, r := range results {
		assert.Equal(t, "FSDSS-408", r.Number)
		assert.Equal(t, Name, r.Provider)
	}
	t.Logf("FSDSS-408 search: %d results in %v", len(results), time.Since(start))

	start = time.Now()
	info, err := p.GetMovieInfoByID(results[0].ID)
	require.NoError(t, err)
	assert.True(t, info.IsValid())
	assert.Equal(t, "FSDSS-408", info.Number)
	assert.Equal(t, "6b2ff629d6c03", info.ID)
	assert.NotEmpty(t, info.Actors)
	assert.NotEmpty(t, info.Genres)
	t.Logf("GetMovieInfoByID(%s): %v", info.ID, time.Since(start))

	_, err = p.SearchMovie("ZZZZ-999")
	require.Error(t, err)
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "ZZZZ-999 must yield ErrInfoNotFound, got %v", err)
}
