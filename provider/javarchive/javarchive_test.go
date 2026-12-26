package javarchive

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
	assert.Equal(t, float64(1000-20), p.Priority())

	info, err := parseDetail(loadFixture(t, "detail_ABP-177.html"), "148084-abp-177", "https://javarchive.com/148084-abp-177-pn.html")
	require.NoError(t, err)
	assert.True(t, info.IsValid())
	assert.Equal(t, "148084-abp-177", info.ID)
	assert.Equal(t, "ABP-177", info.Number)
	assert.Equal(t, "ABP-177 一泊二日、美少女完全予約制。 第二章 ～水希舞の場合～", info.Title)
	assert.Equal(t, Name, info.Provider)
	assert.Equal(t, "https://javarchive.com/148084-abp-177-pn.html", info.Homepage)
	assert.Equal(t, "https://pics.dmm.co.jp/digital/video/118abp00177/118abp00177ps.jpg", info.CoverURL)
	assert.Equal(t, []string{"水希舞"}, []string(info.Actors))
	assert.Contains(t, info.Genres, "美少女")
	assert.Contains(t, info.Genres, "和服・浴衣")
	assert.Contains(t, info.Summary, "プレステージ専属女優")
	assert.True(t, time.Time(info.ReleaseDate).IsZero(), "ABP-177 page has no 発売日; never use article publication date")

	ipx, err := parseDetail(loadFixture(t, "detail_IPX-001.html"), "351855-fhd-ipx-001", "https://javarchive.com/351855-fhd-ipx-001-pn.html")
	require.NoError(t, err)
	assert.True(t, ipx.IsValid())
	assert.Equal(t, "IPX-001", ipx.Number)
	assert.Equal(t, "https://pics.dmm.co.jp/mono/movie/adult/ipx001/ipx001ps.jpg", ipx.CoverURL)
	assert.Equal(t, []string{"妃月るい"}, []string(ipx.Actors))
	assert.Equal(t, "2017-08-13", time.Time(ipx.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, 160, ipx.Runtime)
	assert.Equal(t, "刃修羅", ipx.Director)
	assert.Equal(t, "アイデアポケット", ipx.Maker)
}

func TestParseSearchResultsAndFalsePositives(t *testing.T) {
	// ZZZZ-999 returns 9 unrelated ZZZZ-xxx items; all must be dropped.
	zzzz := parseSearchResults(loadFixture(t, "search_ZZZZ-999.html"), "ZZZZ-999")
	assert.Empty(t, zzzz)
	assert.Empty(t, searchutil.FilterResults("ZZZZ-999", zzzz))

	// IPX-001 search page contains 3 exact items plus IPX-125 / IPX-161 etc.
	ipx := parseSearchResults(loadFixture(t, "search_IPX-001.html"), "IPX-001")
	ipx = searchutil.FilterResults("IPX-001", ipx)
	require.NotEmpty(t, ipx)
	for _, r := range ipx {
		assert.Equal(t, "IPX-001", r.Number)
		assert.Equal(t, Name, r.Provider)
		assert.True(t, r.IsValid())
		u, err := url.Parse(r.Homepage)
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(u.Path, "/"+r.ID+"-"), r.Homepage)
		assert.NotContains(t, r.Homepage, " ")
	}

	// Prefix-superstring regression: exact equality via MatchKey.
	for _, tc := range []struct{ keyword, title, slug string }{
		{"IPX-001", "IPX-0010 女子校生", "123-ipx-0010"},
		{"IPX-001", "IPX-0018 女子校生", "123-ipx-0018"},
		{"ZZZZ-999", "ZZZZ-9999 作品", "123-zzzz-9999"},
		{"ZZZZ-999", "ZZZZ-012 作品", "123-zzzz-012"},
		{"ABP-177", "ABP-1770 作品", "123-abp-1770"},
	} {
		assert.False(t, isRelevant(tc.keyword, tc.title, tc.slug), tc)
	}
	assert.True(t, isRelevant("IPX-001", "[FHD] ipx-001 女子校生便所交際", "351855-fhd-ipx-001"))
	assert.True(t, isRelevant("2812904", "FC2-PPV-2812904 作品", "1182569-FC2-PPV-2812904"))
	assert.True(t, isRelevant("2812904", "FC2PPV 2812904 作品", "1182569-FC2PPV-2812904"))
}

func TestURLAndIDRoundTrip(t *testing.T) {
	p := New()
	for _, tc := range []struct {
		rawURL string
		id     string
	}{
		{"https://javarchive.com/148084-abp-177-pn.html", "148084"},
		{"https://javarchive.com/351855-fhd-ipx-001-pn.html", "351855"},
		{"https://javarchive.com/1183222-[Reducing-Mosaic]-START-689-結婚前に身につけたい痴女SEXマナー講座-純朴な新婦がセクハラ講師を圧倒する騎乗位で中出しをさせるまで-天神羽衣-pn.html", "1183222"},
	} {
		id, err := p.ParseMovieIDFromURL(tc.rawURL)
		require.NoError(t, err, tc.rawURL)
		assert.Equal(t, tc.id, id)
		assert.Equal(t, tc.id, p.NormalizeMovieID(id))
		assert.Equal(t, tc.id, p.NormalizeMovieID(tc.rawURL))
		assert.Equal(t, baseURL+"/"+tc.id+"-x-pn.html", p.detailURL(id))
		assert.Equal(t, tc.id, p.NormalizeMovieID(strings.TrimSuffix(strings.TrimPrefix(tc.rawURL, baseURL+"/"), "-pn.html")))
		parsedFromDetail, err2 := p.ParseMovieIDFromURL(p.detailURL(id))
		require.NoError(t, err2)
		assert.Equal(t, tc.id, parsedFromDetail)
	}
	for _, bad := range []string{
		"https://javarchive.com/search?q=ABP-177",
		"https://javarchive.com/148084-abp-177",
		"https://javarchive.com/4-av-censored-cn.html",
		"https://example.com/148084-abp-177-pn.html",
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
	require.NoError(t, err)
	require.NotEmpty(t, results)
	for _, r := range results {
		assert.Equal(t, "IPX-001", r.Number)
	}
	t.Logf("IPX-001 search: %d results in %v", len(results), time.Since(start))

	start = time.Now()
	info, err := p.GetMovieInfoByID(results[0].ID)
	require.NoError(t, err)
	assert.True(t, info.IsValid())
	assert.Equal(t, results[0].ID, info.ID)
	assert.Equal(t, "IPX-001", info.Number)
	assert.NotEmpty(t, info.CoverURL)
	t.Logf("GetMovieInfoByID(%s): %v", info.ID, time.Since(start))

	_, err = p.SearchMovie("ZZZZ-999")
	require.Error(t, err)
	assert.True(t, errors.Is(err, provider.ErrInfoNotFound), "ZZZZ-999 must yield ErrInfoNotFound, got %v", err)
}
