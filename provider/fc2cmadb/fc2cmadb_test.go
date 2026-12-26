package fc2cmadb

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

func TestNormalizeMovieIDAndKeyword(t *testing.T) {
	p := New()
	for input, want := range map[string]string{
		"2812904":                                "2812904",
		"FC2-2812904":                            "2812904",
		"FC2PPV-2812904":                         "2812904",
		"https://fc2cmadb.com/articles/2812904":  "2812904",
		"https://fc2cmadb.com/articles/2812904/": "2812904",
	} {
		assert.Equal(t, want, p.NormalizeMovieID(input), input)
	}
	assert.Equal(t, "2812904", p.NormalizeMovieKeyword("FC2-PPV-2812904"))
	assert.Equal(t, "超大作", p.NormalizeMovieKeyword(" 超大作 "))
	assert.Equal(t, "", p.NormalizeMovieID("not-an-id"))
	id, err := p.ParseMovieIDFromURL("https://fc2cmadb.com/articles/2812904/")
	require.NoError(t, err)
	assert.Equal(t, "2812904", id)
	_, err = p.ParseMovieIDFromURL("https://fc2cmadb.com/")
	assert.Error(t, err)
}

func detailHTML(component, version string, articleJSON string) string {
	return fmt.Sprintf(`<!doctype html><html><head></head><body>
<script data-page="app" type="application/json">{"component":%q,"version":%q,"props":{"article":%s},"deferredProps":{"default":["actresses"]}}</script>
</body></html>`, component, version, articleJSON)
}

func TestParseArticleAndActors(t *testing.T) {
	article := `{"id":1,"title":"テストタイトル","video_id":2812904,"censored":"無","release_date":"2022-04-19","duration":"38:28","image_url":"https://example.test/cover.jpg","writer":{"name":"販売者"},"tags":[{"name":"ハメ撮り"},{"name":"無"},{"name":""},{"name":"中出し"}]}`
	body := detailHTML("Articles/Show", "v1", article)
	p := New()
	info, meta, err := p.parseArticlePage([]byte(body), "https://fc2cmadb.com/articles/2812904")
	require.NoError(t, err)
	require.NotNil(t, meta)
	assert.Equal(t, "2812904", info.ID)
	assert.Equal(t, "FC2-2812904", info.Number)
	assert.Equal(t, "テストタイトル", info.Title)
	assert.Equal(t, "販売者", info.Maker)
	assert.Equal(t, 38, info.Runtime)
	assert.Equal(t, "2022-04-19", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, []string{"ハメ撮り", "中出し"}, []string(info.Genres))
	assert.Equal(t, "https://example.test/cover.jpg", info.CoverURL)
	assert.Empty(t, info.Actors)
	assert.Empty(t, info.Summary)
}

func TestGetMovieInfoWithDeferredActresses(t *testing.T) {
	article := `{"id":1,"title":"テスト","video_id":5012717,"release_date":"2026-11-24","duration":"30:37","image_url":"https://example.test/cover.jpg","writer":{"name":"販売者"},"tags":[{"name":"タグ"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/articles/5012717" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Inertia") == "true" {
			assert.Equal(t, "actresses", r.Header.Get("X-Inertia-Partial-Data"))
			assert.Equal(t, "v1", r.Header.Get("X-Inertia-Version"))
			fmt.Fprint(w, `{"component":"Articles/Show","version":"v1","props":{"actresses":[{"name":"百瀬あすか"}]}}`)
			return
		}
		fmt.Fprint(w, detailHTML("Articles/Show", "v1", article))
	}))
	defer server.Close()
	p := &FC2CMADB{Scraper: scraper.NewDefaultScraper(Name, server.URL+"/", Priority, language.Japanese)}
	info, err := p.GetMovieInfoByID("5012717")
	require.NoError(t, err)
	assert.Equal(t, []string{"百瀬あすか"}, []string(info.Actors))
	assert.Equal(t, 30, info.Runtime)
	assert.True(t, info.IsValid())
}

func TestSearchMovieKeywordPartial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Inertia") == "true" {
			fmt.Fprint(w, `{"component":"Search/Title","version":"v1","props":{"articles":{"current_page":1,"data":[{"video_id":5008474,"title":"超大作タイトル","release_date":"2026-11-14","duration":"08:28","image_url":"https://example.test/a.jpg"},{"video_id":5008474,"title":"重複","image_url":"https://example.test/b.jpg"},{"video_id":0,"title":"","image_url":""}]}}}`)
			return
		}
		fmt.Fprint(w, `<!doctype html><html><body><script data-page="app" type="application/json">{"component":"Search/Title","version":"v1","props":{"keyword":"超大作"},"deferredProps":{"default":["articles"]}}</script></body></html>`)
	}))
	defer server.Close()
	p := &FC2CMADB{Scraper: scraper.NewDefaultScraper(Name, server.URL+"/", Priority, language.Japanese)}
	results, err := p.SearchMovie("超大作")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "5008474", results[0].ID)
	assert.Equal(t, "FC2-5008474", results[0].Number)
	assert.Equal(t, "超大作タイトル", results[0].Title)
	assert.Equal(t, server.URL+"/articles/5008474", results[0].Homepage)
	assert.True(t, strings.HasPrefix(results[0].CoverURL, "https://example.test/"))
}

func TestNotFoundReturnsErrInfoNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()
	p := &FC2CMADB{Scraper: scraper.NewDefaultScraper(Name, server.URL+"/", Priority, language.Japanese)}
	_, err := p.GetMovieInfoByID("999999")
	assert.ErrorIs(t, err, provider.ErrInfoNotFound)
}
