package madouqu

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/searchutil"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/testkit"
)

// newOfflineMadouQu redirects requests to the local fixture server by
// rewriting the host in the request URL through a custom RoundTripper.
func newOfflineMadouQu(srv *httptest.Server) *MadouQu {
	local, _ := url.Parse(srv.URL)
	return &MadouQu{scraper.NewDefaultScraper(
		Name, baseURL, Priority, language.Chinese,
		scraper.WithTransport(rewritingTransport{local, http.DefaultTransport}),
	)}
}

type rewritingTransport struct {
	local *url.URL
	base  http.RoundTripper
}

func (rt rewritingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme, clone.URL.Host = rt.local.Scheme, rt.local.Host
	clone.Host = clone.URL.Host
	return rt.base.RoundTrip(clone)
}

const detailFixture = `<?xml version="1.0" encoding="UTF-8"?>
<html><body>
<article id="post-12345" class="post">
  <div class="container">
    <p><img src="https://sp-ao.shortpixel.ai/client/to_auto,q_lossless,ret_img,w_717,h_569/https://madouqu.com/wp-content/uploads/2023/03/1678787961-49cc48460b5afc7.jpg"/></p>
    <p>番號：MDX-0267</p>
    <p>片名：麻豆传媒 厨房偷情</p>
    <p>女郎：李蓉蓉、艾悠</p>
  </div>
  <div class="entry-tags"><a href="#">标签</a></div>
  <span class="meta-category"><a href="#">麻豆传媒</a></span>
</article>
</body></html>`

const searchFixture = `<?xml version="1.0" encoding="UTF-8"?>
<html><body>
<article id="post-12345">
  <h2><a title="MDX-0267 麻豆传媒 厨房偷情" href="https://madouqu.com/mdx-0267/">MDX-0267 麻豆传媒 厨房偷情</a></h2>
  <div class="entry-media"><a><img data-src="https://sp-ao.shortpixel.ai/client/to_auto,q_lossless,ret_img,w_717,h_569/https://madouqu.com/wp-content/uploads/2023/03/cover.jpg"/></a></div>
  <li><time datetime="2023-03-15"></time></li>
</article>
<article id="post-12346">
  <h2><a title=" MDX-0268 麻豆传媒 其它" href="https://madouqu.com/mdx-0268/"> MDX-0268 麻豆传媒 其它</a></h2>
</article>
</body></html>`

func newMadouQuTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("s") == "mdx-0267":
			_, _ = w.Write([]byte(searchFixture))
		case r.URL.Path == "/" && r.URL.Query().Get("s") == "ZZZZ-999":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 Not Found"))
		case r.URL.Path == "/" && r.URL.Query().Get("s") != "":
			// Unrelated popular fallback listing.
			_, _ = w.Write([]byte(searchFixture))
		case r.URL.Path == "/video/mdx-0267/" || r.URL.Path == "/mdx-0267/":
			_, _ = w.Write([]byte(detailFixture))
		case r.URL.Path == "/video/520/" || r.URL.Path == "/520/":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("error code: 520"))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 Not Found"))
		}
	}))
}

func TestMadouQu_Metadata(t *testing.T) {
	p := New()
	assert.Equal(t, "MadouQu", p.Name())
	assert.Equal(t, float64(970), p.Priority())
	assert.True(t, p.Priority() > 0)
	assert.Equal(t, language.Chinese, p.Language())
	assert.Equal(t, "https://madouqu.com/", p.URL().String())
}

func TestMadouQu_ParseMovieIDFromURL(t *testing.T) {
	p := New()
	id, err := p.ParseMovieIDFromURL("https://madouqu.com/mdx-0267/")
	require.NoError(t, err)
	assert.Equal(t, "mdx-0267", id)
	assert.Equal(t, "https://madouqu.com/video/mdx-0267/", fmt.Sprintf(movieURL, id))
	_, err = p.ParseMovieIDFromURL("https://madouqu.com/")
	assert.ErrorIs(t, err, provider.ErrInvalidURL)
	_, err = p.ParseMovieIDFromURL("://bad")
	assert.ErrorIs(t, err, provider.ErrInvalidURL)
	assert.Equal(t, "mdx-0267", p.NormalizeMovieID("https://madouqu.com/mdx-0267/"))
}

func TestMadouQu_CheckResponse(t *testing.T) {
	assert.ErrorIs(t, checkResponse(http.StatusNotFound, []byte("404")), provider.ErrInfoNotFound)
	assert.Error(t, checkResponse(http.StatusServiceUnavailable, []byte("error code: 520")))
	assert.Error(t, checkResponse(http.StatusOK, []byte("error code: 520")))
	assert.Error(t, checkResponse(http.StatusOK, []byte("<title>Just a moment...</title>")))
	assert.NoError(t, checkResponse(http.StatusOK, []byte("<html>ok</html>")))
}

func TestMadouQu_Offline(t *testing.T) {
	srv := newMadouQuTestServer(t)
	defer srv.Close()

	// Redirect the colly collector's transport to the local fixture server
	// without modifying the exported base/movie/search URL constants.
	p := newOfflineMadouQu(srv)

	info, err := p.GetMovieInfoByID("mdx-0267")
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "mdx-0267", info.ID)
	assert.Equal(t, "MDX-0267", info.Number)
	assert.Equal(t, "麻豆传媒 厨房偷情", info.Title)
	assert.Equal(t, "MadouQu", info.Provider)
	assert.Equal(t, "https://madouqu.com/video/mdx-0267/", info.Homepage)
	assert.Equal(t, "https://madouqu.com/wp-content/uploads/2023/03/1678787961-49cc48460b5afc7.jpg", info.CoverURL)
	assert.Equal(t, info.CoverURL, info.ThumbURL)
	assert.Equal(t, []string{"李蓉蓉", "艾悠"}, []string(info.Actors))
	assert.Equal(t, "麻豆传媒", info.Maker)
	assert.True(t, time.Time(info.ReleaseDate).IsZero())

	byURL, err := p.GetMovieInfoByURL("https://madouqu.com/mdx-0267/")
	require.NoError(t, err)
	assert.Equal(t, info.ID, byURL.ID)
	assert.Equal(t, "https://madouqu.com/mdx-0267/", byURL.Homepage)

	results, err := p.SearchMovie("mdx-0267")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "mdx-0267", results[0].ID)
	assert.Equal(t, "MDX-0267", results[0].Number)
	assert.True(t, results[0].IsValid())
	assert.Equal(t, "2023-03-15", time.Time(results[0].ReleaseDate).Format("2006-01-02"))

	_, err = p.SearchMovie("ZZZZ-999")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)

	_, err = p.GetMovieInfoByID("not-found")
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "got: %v", err)

	_, err = p.GetMovieInfoByID("520")
	assert.Error(t, err)
	assert.False(t, errors.Is(err, provider.ErrInfoNotFound))
}

func TestExtractImgSrc(t *testing.T) {
	for _, unit := range []struct {
		url, want string
	}{
		{
			"https://sp-ao.shortpixel.ai/client/to_auto,q_lossless,ret_img,w_717,h_569/https://madouqu.com/wp-content/uploads/2023/03/1678787961-49cc48460b5afc7.jpg",
			"https://madouqu.com/wp-content/uploads/2023/03/1678787961-49cc48460b5afc7.jpg",
		},
		{
			"https://sp-ao.shortpixel.ai/client/to_auto,q_lossless,ret_img,w_717,h_569/http://madouqu.com/wp-content/uploads/2023/03/1678787961-49cc48460b5afc7.jpg",
			"http://madouqu.com/wp-content/uploads/2023/03/1678787961-49cc48460b5afc7.jpg",
		},
	} {
		assert.Equal(t, unit.want, ExtractImgSrc(unit.url))
	}
}

func TestMadouQu_FilterResults(t *testing.T) {
	results := []*model.MovieSearchResult{
		{ID: "mdx-0267", Number: "MDX-0267", Title: "MDX-0267 厨房", Provider: Name, Homepage: "https://madouqu.com/mdx-0267/"},
		{ID: "other", Number: "OTHER-1", Title: "热门推荐", Provider: Name, Homepage: "https://madouqu.com/other/"},
	}
	assert.Len(t, filterByKeyword("zzzz-999", results), 0)
	assert.Len(t, filterByKeyword("mdx-0267", results), 1)
	assert.Len(t, filterByKeyword("厨房", results), 1)
	assert.Len(t, searchutil.FilterResults("ZZZZ-999", []*model.MovieSearchResult{
		{ID: "zzzz-999", Number: "ZZZZ-999", Title: "other", Provider: Name, Homepage: "https://madouqu.com/zzzz-999/"},
		{ID: "other", Number: "OTHER-1", Title: "unrelated", Provider: Name, Homepage: "https://madouqu.com/other/"},
		{ID: "other2", Number: "", Title: "invalid", Provider: Name, Homepage: "https://madouqu.com/other2/"},
	}), 1)
}

const currentDetailFixture = `<html><body>
<article class="entry post-29936 post type-post status-publish format-standard hentry category-modelmedia">
  <header class="entry-header">
    <div class="card-meta">
      <a class="category-label" href="https://madouqu.com/modelmedia/">麻豆传媒</a>
      <a class="post-tag-label" href="https://madouqu.com/video/tag/li/">李蓉蓉</a>
      <time datetime="2023-05-17T08:55:52+08:00">2023-05-17</time>
    </div>
    <h1>MDX-0267 痴女人妻性欲无极限</h1>
  </header>
  <p><img src="https://md.hm1225.cyou/wp-content/uploads/2023/05/cover.webp" srcset="https://img.madouqu.com/wp-content/uploads/2023/05/cover.webp 720w, https://img.madouqu.com/wp-content/uploads/2023/05/cover-300x168.webp 300w"/></p>
  <p>麻豆番號：MDX-0267</p>
  <p>麻豆片名：痴女人妻性欲无极限</p>
  <p><a href="https://madouqu.com/tags">麻豆女郎</a>：<a href="https://madouqu.com/video/tag/li/" rel="tag">李蓉蓉</a></p>
</article>
</body></html>`

const currentSearchFixture = `<html><body>
<div class="resource-grid">
<article class="resource-card post-29936 post type-post status-publish format-standard hentry category-modelmedia">
  <a class="cover-link" href="https://madouqu.com/video/mdx-0267/" title="新标签页打开">
    <img class="mdqn-cover skip-lazy" src="https://img.madouqu.com/wp-content/uploads/2023/05/cover-168x112.webp"/>
  </a>
  <div class="card-body">
    <div class="card-meta"><a class="category-label" href="https://madouqu.com/modelmedia/">麻豆传媒</a><time datetime="2023-05-17T08:55:52+08:00">2023-05-17</time></div>
    <h2><a href="https://madouqu.com/video/mdx-0267/" title="新标签页打开">MDX-0267 痴女人妻性欲无极限</a></h2>
  </div>
</article>
</div>
</body></html>`

func TestMadouQu_CurrentLayoutOffline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("s") == "mdx-0267":
			_, _ = w.Write([]byte(currentSearchFixture))
		case r.URL.Path == "/video/mdx-0267/":
			_, _ = w.Write([]byte(currentDetailFixture))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 Not Found"))
		}
	}))
	defer srv.Close()

	p := newOfflineMadouQu(srv)
	info, err := p.GetMovieInfoByID("mdx-0267")
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "mdx-0267", info.ID)
	assert.Equal(t, "MDX-0267", info.Number)
	assert.Equal(t, "痴女人妻性欲无极限", info.Title)
	assert.Equal(t, []string{"李蓉蓉"}, []string(info.Actors))
	assert.Equal(t, "麻豆传媒", info.Maker)
	assert.Equal(t, "https://img.madouqu.com/wp-content/uploads/2023/05/cover.webp", info.CoverURL)
	assert.Equal(t, "2023-05-17", time.Time(info.ReleaseDate).Format("2006-01-02"))

	results, err := p.SearchMovie("mdx-0267")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "mdx-0267", results[0].ID)
	assert.Equal(t, "MDX-0267", results[0].Number)
	assert.Equal(t, "痴女人妻性欲无极限", results[0].Title)
	assert.Equal(t, "https://img.madouqu.com/wp-content/uploads/2023/05/cover-168x112.webp", results[0].ThumbURL)
	assert.Equal(t, "2023-05-17", time.Time(results[0].ReleaseDate).Format("2006-01-02"))
}

func TestMadouQu_GetMovieInfoByID(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live tests")
	}
	testkit.Test(t, New, []string{
		"mdx-0267",
		"91cm109",
		"ras-361",
	})
}

func TestMadouQu_SearchMovie(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live tests")
	}
	testkit.Test(t, New, []string{
		"mdx",
	})
}
