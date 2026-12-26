package heyzo

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
)

func TestHeyzoNormalizeMovieID(t *testing.T) {
	hzo := New()
	cases := map[string]string{
		"0841":                             "0841",
		"841":                              "0841",
		"HEYZO-0841":                       "0841",
		"heyzo0841":                        "0841",
		"https://www.heyzo.com/movie/0841": "0841",
		"https://www.heyzo.com/moviepages/0841/index.html": "0841",
		"invalid": "",
	}
	for input, want := range cases {
		assert.Equal(t, want, hzo.NormalizeMovieID(input), input)
	}
}

func TestHeyzoParseMovieIDFromURL(t *testing.T) {
	hzo := New()
	for _, raw := range []string{
		"https://www.heyzo.com/movie/0841",
		"https://www.heyzo.com/movie/0841/",
		"https://www.heyzo.com/moviepages/0841/index.html",
	} {
		id, err := hzo.ParseMovieIDFromURL(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, "0841", id)
	}
	_, err := hzo.ParseMovieIDFromURL("https://example.com/foo")
	assert.Error(t, err)
}

func TestHeyzoNormalizeMovieKeyword(t *testing.T) {
	hzo := New()
	cases := map[string]string{
		"HEYZO-0841": "0841",
		"heyzo0841":  "0841",
		"0841":       "0841",
		"841":        "0841",
		"松本まりな":      "松本まりな",
		" 美熟女 ":      "美熟女",
		"":           "",
	}
	for input, want := range cases {
		assert.Equal(t, want, hzo.NormalizeMovieKeyword(input), input)
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return string(data)
}

func TestHeyzoParseMovieFixture(t *testing.T) {
	hzo := New()
	info, err := hzo.parseMovieInfoHTML("0841", readFixture(t, "movie_0841.html"))
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "0841", info.ID)
	assert.Equal(t, "HEYZO-0841", info.Number)
	assert.Equal(t, "HEYZO", info.Provider)
	assert.Equal(t, "美熟女まりなとなりゆき3P", info.Title)
	assert.Equal(t, []string{"松本まりな"}, []string(info.Actors))
	assert.Equal(t, "2015-04-24", timeDateString(info))
	assert.Equal(t, 69, info.Runtime)
	assert.InDelta(t, 3.8276, info.Score, 0.0001)
	assert.NotEmpty(t, info.Summary)
	assert.Contains(t, info.Summary, "松本まりな")
	assert.Contains(t, []string(info.Genres), "69")
	assert.Contains(t, []string(info.Genres), "中出し")
	assert.NotContains(t, []string(info.Genres), "美熟女")
	assert.Equal(t, "https://www.heyzo.com/contents/3000/0841/images/player_thumbnail.jpg", info.CoverURL)
	assert.Equal(t, "https://www.heyzo.com/contents/3000/0841/images/player_thumbnail.jpg", info.ThumbURL)
	assert.Equal(t, "https://hls.heyzo.com/sample/3000/0841/mb.m3u8", info.PreviewVideoHLSURL)
	assert.Equal(t, "https://www.heyzo.com/contents/3000/0841/sample_low.mp4", info.PreviewVideoURL)
	assert.Len(t, info.PreviewImages, 21)
	assert.Equal(t, "https://www.heyzo.com/contents/3000/0841/gallery/001.jpg", info.PreviewImages[0])
	assert.Equal(t, "https://www.heyzo.com/contents/3000/0841/gallery/021.jpg", info.PreviewImages[20])
}

func TestHeyzoNotFoundFixture(t *testing.T) {
	hzo := New()
	_, err := hzo.parseMovieInfoHTML("999999", `<html><body><h1>404</h1></body></html>`)
	assert.ErrorIs(t, err, providerErrInfoNotFound())
}

func TestHeyzoParseSearchFixture(t *testing.T) {
	hzo := New()
	results, err := hzo.parseSearchHTML(readFixture(t, "search_matsumoto.html"))
	require.NoError(t, err)
	require.NotEmpty(t, results)
	byID := map[string]*model.MovieSearchResult{}
	for _, r := range results {
		require.True(t, r.IsValid(), "%+v", r)
		byID[r.ID] = r
	}
	for _, id := range []string{"1706", "0841", "0805", "0304", "0167"} {
		assert.Contains(t, byID, id)
	}
	r := byID["0841"]
	assert.Equal(t, "HEYZO-0841", r.Number)
	assert.Equal(t, "HEYZO", r.Provider)
	assert.Equal(t, "美熟女まりなとなりゆき3P", r.Title)
	assert.Equal(t, "https://www.heyzo.com/movie/0841", r.Homepage)
	assert.Equal(t, "https://www.heyzo.com/contents/3000/0841/images/player_thumbnail.jpg", r.CoverURL)
	assert.Equal(t, "2015-04-24", time.Time(r.ReleaseDate).Format("2006-01-02"))
}

func TestHeyzoReviewsEmpty(t *testing.T) {
	hzo := New()
	reviews, err := hzo.GetMovieReviewsByID("0841")
	require.NoError(t, err)
	assert.Empty(t, reviews)
}

func timeDateString(info *model.MovieInfo) string {
	return time.Time(info.ReleaseDate).Format("2006-01-02")
}

func providerErrInfoNotFound() error { return provider.ErrInfoNotFound }

func TestHeyzoLive(t *testing.T) {
	endpoint := os.Getenv("FLARESOLVERR_ENDPOINT")
	if os.Getenv("HEYZO_LIVE") == "" || endpoint == "" {
		t.Skip("set HEYZO_LIVE=1 and FLARESOLVERR_ENDPOINT to run HEYZO live tests")
	}
	hzo := New()
	require.NoError(t, hzo.SetFlareSolverr(endpoint))

	info, err := hzo.GetMovieInfoByID("0841")
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "美熟女まりなとなりゆき3P", info.Title)
	assert.Equal(t, []string{"松本まりな"}, []string(info.Actors))
	assert.Equal(t, "2015-04-24", timeDateString(info))
	assert.Equal(t, 69, info.Runtime)
	assert.Greater(t, len(info.Summary), 50)
	assert.NotEmpty(t, info.Genres)
	assert.NotEmpty(t, info.CoverURL)
	assert.NotEmpty(t, info.PreviewVideoHLSURL)
	assert.NotEmpty(t, info.PreviewImages)
	t.Logf("HEYZO 0841: title=%q actors=%v genres=%v preview=%d", info.Title, info.Actors, info.Genres, len(info.PreviewImages))

	info2, err := hzo.GetMovieInfoByID("HEYZO-0805")
	require.NoError(t, err)
	require.True(t, info2.IsValid())
	assert.Equal(t, "0805", info2.ID)
	assert.Equal(t, "HEYZO-0805", info2.Number)

	results, err := hzo.SearchMovie("松本まりな")
	require.NoError(t, err)
	require.NotEmpty(t, results)
	for _, r := range results {
		require.True(t, r.IsValid(), "%+v", r)
		assert.NotEmpty(t, r.Title)
		assert.NotEmpty(t, r.CoverURL)
		assert.False(t, time.Time(r.ReleaseDate).IsZero())
	}
	t.Logf("HEYZO search 松本まりな: %d results, first=%+v", len(results), results[0])

	byID, err := hzo.SearchMovie("0841")
	require.NoError(t, err)
	require.Len(t, byID, 1)
	assert.Equal(t, "0841", byID[0].ID)

	_, err = hzo.GetMovieInfoByID("999999")
	assert.ErrorIs(t, err, provider.ErrInfoNotFound)
}
