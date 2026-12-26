package duga

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metatube-community/metatube-sdk-go/provider"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return string(data)
}

func TestDUGANormalizeMovieID(t *testing.T) {
	d := New()
	cases := map[string]string{
		"glory-4262":                          "glory-4262",
		"GLORY-4262":                          "glory-4262",
		"https://duga.jp/ppv/glory-4262/":     "glory-4262",
		"https://duga.jp/ppv/glory-4262/?x=1": "glory-4262",
		"waap-1294":                           "waap-1294",
	}
	for input, want := range cases {
		assert.Equal(t, want, d.NormalizeMovieID(input), input)
	}
}

func TestDUGAParseMovieIDFromURL(t *testing.T) {
	d := New()
	for _, raw := range []string{
		"https://duga.jp/ppv/glory-4262/",
		"https://duga.jp/ppv/glory-4262",
		"https://duga.jp/ppv/glory-4262/?utm_source=x",
	} {
		id, err := d.ParseMovieIDFromURL(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, "glory-4262", id)
	}
	_, err := d.ParseMovieIDFromURL("https://duga.jp/search/=/q=DINM/")
	assert.Error(t, err)
}

func TestDUGAParseMovieFixture(t *testing.T) {
	d := New()
	info, err := d.parseMovieInfoHTML("glory-4262", "https://duga.jp/ppv/glory-4262/", readFixture(t, "movie_glory_4262.html"))
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "glory-4262", info.ID)
	assert.Equal(t, "GLORY-4262", info.Number)
	assert.Equal(t, "DUGA", info.Provider)
	assert.Equal(t, "Wアナルビッチ9 ジューン・ラブジョイ／望月あやか", info.Title)
	assert.Contains(t, info.Summary, "望月あやか")
	assert.Equal(t, []string{"望月あやか", "ジューン・ラブジョイ"}, []string(info.Actors))
	assert.Equal(t, []string{"フェチ", "アナル"}, []string(info.Genres))
	assert.Equal(t, "2021-11-16", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.InDelta(t, 5.0, info.Score, 0.001)
	assert.Equal(t, "https://pic.duga.jp/unsecure/glory/4262/noauth/jacket_240.jpg", info.ThumbURL)
	assert.Equal(t, "https://pic.duga.jp/unsecure/glory/4262/noauth/jacket.jpg", info.CoverURL)
	assert.Equal(t, "https://affsample.duga.jp/unsecure/glory-4262/noauth/movie.mp4", info.PreviewVideoURL)
	assert.NotEmpty(t, info.PreviewImages)
	assert.Equal(t, "https://pic.duga.jp/unsecure/glory/4262/cap/0001.jpg", info.PreviewImages[0])
	assert.Equal(t, "トリンドル田中", info.Director)
	assert.Equal(t, "GLORY QUEST", info.Maker)
	assert.Equal(t, "Wアナルビッチ", info.Series)
}

func TestDUGALoadingPageDetection(t *testing.T) {
	loading := []byte(`<html><head><title>loading | アダルト動画 DUGA</title></head><body><p>loading page...</p><script>ajax.get("/prog/ajaxhelper?action=checkjs&mode=error503&key=abc&t=1&r=2", function(x){});</script></body></html>`)
	assert.True(t, isLoadingPage(loading))
	assert.Equal(t, "/prog/ajaxhelper?action=checkjs&mode=error503&key=abc&t=1&r=2", extractCheckJSURL(loading))
	realPage := []byte(`<html><head><title>作品 | アダルト動画 DUGA</title></head><body>ok<script>ajax.get("/prog/ajaxhelper?action=checkjs&key=abc");</script></body></html>`)
	assert.False(t, isLoadingPage(realPage))
}

func TestDUGARejectsEmptyPage(t *testing.T) {
	d := New()
	_, err := d.parseMovieInfoHTML("missing-0001", "https://duga.jp/ppv/missing-0001/", `<html><head><title>loading | アダルト動画 DUGA</title></head><body>loading page...</body></html>`)
	assert.Error(t, err)
}

func TestDUGALive(t *testing.T) {
	endpoint := os.Getenv("FLARESOLVERR_ENDPOINT")
	if os.Getenv("DUGA_LIVE") == "" {
		t.Skip("set DUGA_LIVE=1 (and optionally FLARESOLVERR_ENDPOINT) to run DUGA live tests")
	}
	ids := []string{"glory-4262", "waap-1294", "dynamiteep-0006"}
	direct := New()
	fs := New()
	if endpoint != "" {
		require.NoError(t, fs.SetFlareSolverr(endpoint))
	}
	for i, id := range ids {
		p := direct
		if i%2 == 1 && endpoint != "" {
			p = fs
		}
		info, err := p.GetMovieInfoByID(id)
		require.NoError(t, err, id)
		require.True(t, info.IsValid(), id)
		assert.Equal(t, id, info.ID, id)
		assert.NotEmpty(t, info.Title, id)
		assert.NotEmpty(t, info.CoverURL, id)
		assert.NotEmpty(t, info.Number, id)
		t.Logf("DUGA %s: title=%q number=%q actors=%v genres=%v date=%s score=%.1f runtime=%d summary=%d preview=%d",
			id, info.Title, info.Number, info.Actors, info.Genres,
			time.Time(info.ReleaseDate).Format("2006-01-02"), info.Score, info.Runtime,
			len(info.Summary), len(info.PreviewImages))
	}
	for _, keyword := range []string{"DINM", "glory"} {
		results, err := fs.SearchMovie(keyword)
		require.NoError(t, err, keyword)
		require.NotEmpty(t, results, keyword)
		for _, r := range results {
			require.True(t, r.IsValid(), "%+v", r)
		}
		t.Logf("DUGA search %s: %d results, first=%s %s", keyword, len(results), results[0].ID, results[0].Title)
	}
	_, err := direct.GetMovieInfoByID("missing-0000")
	assert.ErrorIs(t, err, provider.ErrInfoNotFound)
}
