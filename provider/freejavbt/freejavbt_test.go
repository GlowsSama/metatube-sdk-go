package freejavbt

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lib/pq"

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
	assert.Equal(t, float64(1000-20), p.Priority())

	info, err := parseDetail(loadFixture(t, "detail_ABP-177.html"), "ABP-177", "https://freejavbt.com/ABP-177")
	require.NoError(t, err)
	assert.True(t, info.IsValid())
	assert.Equal(t, "ABP-177", info.ID)
	assert.Equal(t, "ABP-177", info.Number)
	assert.Equal(t, "一泊二日、美少女完全予約制。 第二章 ～水希舞の場合～", info.Title)
	assert.Equal(t, Name, info.Provider)
	assert.Equal(t, "https://freejavbt.com/ABP-177", info.Homepage)
	assert.Equal(t, "https://c0.jdbstatic.com/covers/pp/pp1Z.jpg", info.CoverURL)
	assert.Equal(t, pq.StringArray{"水希舞"}, info.Actors)
	assert.Equal(t, pq.StringArray{"美少女", "屁股", "乳房", "和服，喪服"}, info.Genres)
	assert.Empty(t, info.Summary, "site has no synopsis; meta description is a templated field list")
	assert.Equal(t, "2014-08-01", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Len(t, info.PreviewImages, 10)
	assert.Equal(t, "https://c0.jdbstatic.com/samples/pp/pp1Z_l_0.jpg", info.PreviewImages[0])

	// FC2 entries often lack cover/actress/genres; the page's own vod.jpg
	// thumbnail is used as CoverURL so MovieInfo.IsValid() still succeeds.
	fc2, err := parseDetail(loadFixture(t, "detail_FC2-2812904.html"), "FC2-2812904", "https://freejavbt.com/FC2-2812904")
	require.NoError(t, err)
	assert.True(t, fc2.IsValid())
	assert.Equal(t, "FC2-2812904", fc2.Number)
	assert.Equal(t, "超大作！田舎清楚美人と鬼畜孕ませおっさんの奇迹の出会い！", fc2.Title)
	assert.NotEmpty(t, fc2.CoverURL)
	assert.Empty(t, fc2.Summary)
}

func TestParseDetailJapanese(t *testing.T) {
	body := []byte(`<html><body>
<h1 class="text-white"> ABP-177 テストタイトル 無料で見る </h1>
<meta property="og:title" content="ABP-177 テストタイトル 水希舞" />
<meta property="og:image" content="https://c0.jdbstatic.com/covers/pp/pp1Z.jpg" />
<div class="single-video-info">
  <div class="single-video-meta"><span>品番:&nbsp;</span><a class="text-danger" href="#">ABP</a><span>-177</span></div>
  <div class="single-video-meta"><span>発売日:&nbsp;</span><span>2014-08-01</span></div>
  <div class="single-video-meta"><span>ジャンル:&nbsp;</span><div><a class="btn" href="#">美少女</a></div></div>
  <div class="single-video-meta"><span>女優:&nbsp;</span><div><a class="actress" href="#">水希舞</a></div></div>
</div>
</body></html>`)
	info, err := parseDetail(body, "ABP-177", "https://freejavbt.com/ABP-177")
	require.NoError(t, err)
	assert.Equal(t, "ABP-177", info.Number)
	assert.Equal(t, "テストタイトル", info.Title)
	assert.Equal(t, "2014-08-01", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, pq.StringArray{"美少女"}, info.Genres)
	assert.Equal(t, pq.StringArray{"水希舞"}, info.Actors)
	assert.Equal(t, "https://c0.jdbstatic.com/covers/pp/pp1Z.jpg", info.CoverURL)
}

func TestParseSearchResultsAndFalsePositives(t *testing.T) {
	p := New()

	// ZZZZ-999 page contains 23 unrelated popular items; strict filtering must drop all.
	zzzz, err := parseSearchResults(loadFixture(t, "search_ZZZZ-999.html"), "ZZZZ-999")
	require.NoError(t, err)
	assert.Empty(t, zzzz)
	zzzz = searchutil.FilterResults("ZZZZ-999", zzzz)
	assert.Empty(t, zzzz)

	// ABP-177 page contains ABP-999 etc.; only the exact match survives.
	abp, err := parseSearchResults(loadFixture(t, "search_ABP-177.html"), "ABP-177")
	require.NoError(t, err)
	abp = searchutil.FilterResults("ABP-177", abp)
	require.Len(t, abp, 1)
	assert.Equal(t, "ABP-177", abp[0].Number)
	assert.Equal(t, "ABP-177", abp[0].ID)
	assert.Equal(t, "https://freejavbt.com/ABP-177", abp[0].Homepage)
	assert.True(t, abp[0].IsValid())
	assert.Equal(t, Name, abp[0].Provider)
	assert.Equal(t, "https://c0.jdbstatic.com/covers/pp/pp1Z.jpg", abp[0].CoverURL)

	// Numeric FC2 query must match FC2-2812904 while dropping FC2-2712904 etc.
	fc2, err := parseSearchResults(loadFixture(t, "search_2812904.html"), "2812904")
	require.NoError(t, err)
	fc2 = searchutil.FilterResults("2812904", fc2)
	require.Len(t, fc2, 1)
	assert.Equal(t, "FC2-2812904", fc2[0].Number)

	// Prefix-superstring regression: IPX-001 must not match IPX-0010 / IPX-0018.
	cases := []struct{ keyword, title, code, urlCode string }{
		{"IPX-001", "IPX-0010 作品名", "IPX-0010", "IPX-0010"},
		{"IPX-001", "IPX-0018 作品名", "IPX-0018", "IPX-0018"},
		{"ZZZZ-999", "ATID-682 制服アナル処女喪失", "ATID-682", "ATID-682"},
		{"ABP-177", "ABP-1770 作品名", "ABP-1770", "ABP-1770"},
	}
	for _, tc := range cases {
		assert.False(t, isRelevant(tc.keyword, tc.title, tc.code, tc.urlCode, ""), tc)
	}
	assert.True(t, isRelevant("IPX-001", "作品名", "IPX001", "IPX-001", ""))
	assert.True(t, isRelevant("2812904", "作品名", "FC2-2812904", "FC2-2812904", ""))
	assert.True(t, isRelevant("水希舞", "一泊二日 水希舞", "ABP-177", "ABP-177", ""))
	assert.False(t, isRelevant("水希舞", "無関係なタイトル", "ATID-682", "ATID-682", ""))

	_ = p
}

func TestURLAndIDRoundTrip(t *testing.T) {
	p := New()
	for _, tc := range []struct {
		rawURL string
		id     string
	}{
		{"https://freejavbt.com/ABP-177", "ABP-177"},
		{"https://freejavbt.com/ja/ABP-177", "ABP-177"},
		{"https://freejavbt.com/FC2-2812904", "FC2-2812904"},
		{"https://freejavbt.com/ipx-001", "IPX-001"},
	} {
		id, err := p.ParseMovieIDFromURL(tc.rawURL)
		require.NoError(t, err)
		assert.Equal(t, tc.id, id)
		assert.Equal(t, tc.id, p.NormalizeMovieID(id))
		assert.Equal(t, baseURL+"/"+id, p.detailURL(id))
	}
	for _, bad := range []string{
		"https://freejavbt.com/search?wd=ABP-177",
		"https://freejavbt.com/actor/akeq",
		"https://javfree.me/ABP-177",
		"not-a-url",
	} {
		_, err := p.ParseMovieIDFromURL(bad)
		assert.ErrorIs(t, err, provider.ErrInvalidURL, bad)
	}
	_, err := p.GetMovieInfoByID("!!!")
	assert.ErrorIs(t, err, provider.ErrInvalidID)
}

func TestLiveSmoke(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live smoke tests")
	}
	p := New()
	start := time.Now()
	results, err := p.SearchMovie("IPX-001")
	require.NoError(t, err, "direct GET /search?wd=IPX-001")
	require.NotEmpty(t, results)
	for _, r := range results {
		assert.Equal(t, "IPX-001", r.Number)
		assert.True(t, r.IsValid())
	}
	t.Logf("IPX-001 search: %d results in %v", len(results), time.Since(start))

	start = time.Now()
	info, err := p.GetMovieInfoByURL(results[0].Homepage)
	require.NoError(t, err)
	assert.True(t, info.IsValid())
	assert.Equal(t, "IPX-001", info.Number)
	assert.NotEmpty(t, info.CoverURL)
	t.Logf("detail %s: %v", info.Homepage, time.Since(start))

	_, err = p.SearchMovie("ZZZZ-999")
	require.Error(t, err)
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "ZZZZ-999 must have zero false positives, got %v", err)
}
