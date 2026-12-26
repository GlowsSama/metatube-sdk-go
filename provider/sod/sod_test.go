package sod

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return string(data)
}

func TestSODNormalizeMovieID(t *testing.T) {
	s := New()
	cases := map[string]string{
		"START-695":   "START-695",
		"start-695":   "START-695",
		"START 695":   "START-695",
		"start695":    "START-695",
		"SDJS-394V":   "SDJS-394V",
		"3DSVR-0416":  "3DSVR-0416",
		"DLDSS-077":   "DLDSS-077",
		"START-114-V": "START-114-V",
		"https://www.sod.co.jp/newreleases/?release_date=20261222#START-695": "START-695",
		"https://www.sod.co.jp/newreleases/?number=START-695":                "START-695",
		"松本まりな": "",
		"":      "",
	}
	for input, want := range cases {
		assert.Equal(t, want, s.NormalizeMovieID(input), input)
	}
}

func TestSODNormalizeMovieKeyword(t *testing.T) {
	s := New()
	cases := map[string]string{
		"START-695":  "START-695",
		"dldss077":   "DLDSS-077",
		"3DSVR-0416": "3DSVR-0416",
		"神木麗":        "神木麗",
		" 美熟女 ":      "美熟女",
		"":           "",
	}
	for input, want := range cases {
		assert.Equal(t, want, s.NormalizeMovieKeyword(input), input)
	}
}

func TestSODParseMovieIDFromURL(t *testing.T) {
	s := New()
	for _, raw := range []string{
		"https://www.sod.co.jp/newreleases/?release_date=20261222#START-695",
		"https://www.sod.co.jp/newreleases/?number=START-695",
		"https://www.sod.co.jp/newreleases/?id=start695",
	} {
		id, err := s.ParseMovieIDFromURL(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, "START-695", id)
	}
	_, err := s.ParseMovieIDFromURL("https://www.sod.co.jp/newreleases/")
	assert.Error(t, err)
}

func TestSODParseNewReleasesFixture(t *testing.T) {
	page, err := parseSODPageHTML(readFixture(t, "newreleases_20261222.html"), "20261222", 1)
	require.NoError(t, err)
	require.NotEmpty(t, page.Items)
	item := page.ByNumber["START-695"]
	require.NotNil(t, item)
	assert.Equal(t, "START-695", item.Number)
	assert.Equal(t, "神木麗", item.Actors[0])
	assert.Contains(t, item.Title, "ムッツリクールなシゴデキ美女")
	assert.NotContains(t, item.Title, "START-695")
	assert.Equal(t, "https://www.sod.co.jp/django-media/media/images/newrelease/1start00695jp-1.webp", item.ImageURL)
	assert.Equal(t, "20261222", item.ReleaseDate)
	assert.Equal(t, "https://www.sod.co.jp/newreleases/?release_date=20261222#START-695", item.Homepage)

	// Multiple actors are split; non-name h1 must not leak into actors.
	sdmm := page.ByNumber["SDMM-248"]
	require.NotNil(t, sdmm)
	assert.Empty(t, sdmm.Actors)
	sods := page.ByNumber["SODS-110"]
	require.NotNil(t, sods)
	assert.Contains(t, sods.Actors, "神木麗")
	assert.Contains(t, sods.Actors, "MINAMO")
}

func TestSODActorHeuristic(t *testing.T) {
	assert.Empty(t, parseSODActors("続・マジックミラー号", "続・マジックミラー号 新作"))
	actors := parseSODActors("宍戸里帆 羽月乃蒼", "マジックミラー号 ドリーム共演")
	assert.Equal(t, []string{"宍戸里帆", "羽月乃蒼"}, actors)
}

func TestSODMergePrecedence(t *testing.T) {
	official := &sodItem{
		Number:      "START-695",
		Title:       "公式タイトル",
		Actors:      []string{"神木麗"},
		ImageURL:    "https://www.sod.co.jp/image.webp",
		ReleaseDate: "20261222",
		Homepage:    "https://www.sod.co.jp/newreleases/?release_date=20261222#START-695",
	}
	fz := &model.MovieInfo{
		Title:         "FANZAタイトル",
		Summary:       "FANZA概要",
		Actors:        []string{"別の俳優"},
		CoverURL:      "https://pics.dmm.co.jp/cover.jpg",
		ThumbURL:      "https://pics.dmm.co.jp/thumb.jpg",
		Genres:        []string{"巨乳"},
		Runtime:       120,
		ReleaseDate:   parser.ParseDate("2026-12-22"),
		Maker:         "SOD",
		Label:         "SOD STYLE",
		PreviewImages: []string{"https://pics.dmm.co.jp/p1.jpg"},
	}
	info := mergeSODInfo("START-695", official, fz)
	assert.Equal(t, "START-695", info.ID)
	assert.Equal(t, "START-695", info.Number)
	assert.Equal(t, "SOD", info.Provider)
	assert.Equal(t, "公式タイトル", info.Title)
	assert.Equal(t, []string{"神木麗"}, []string(info.Actors))
	assert.Equal(t, "https://www.sod.co.jp/image.webp", info.CoverURL)
	assert.Equal(t, "FANZA概要", info.Summary)
	assert.Equal(t, 120, info.Runtime)
	assert.Equal(t, []string{"巨乳"}, []string(info.Genres))
	assert.Equal(t, "2026-12-22", time.Time(info.ReleaseDate).Format("2006-01-02"))
}

func TestSODLive(t *testing.T) {
	if os.Getenv("SOD_LIVE") == "" {
		t.Skip("set SOD_LIVE=1 to run SOD live tests")
	}
	s := New()
	ids := []string{"START-695", "START-114", "STAR-399", "DLDSS-077"}
	for _, id := range ids {
		t.Run("info_"+id, func(t *testing.T) {
			info, err := s.GetMovieInfoByID(id)
			require.NoError(t, err)
			require.True(t, info.IsValid(), "%+v", info)
			assert.Equal(t, id, info.ID)
			assert.Equal(t, id, info.Number)
			assert.Equal(t, "SOD", info.Provider)
			t.Logf("SOD %s: title=%q actors=%v maker=%q label=%q series=%q date=%s runtime=%d summary=%d genres=%d cover=%s homepage=%s preview=%d",
				id, info.Title, info.Actors, info.Maker, info.Label, info.Series,
				time.Time(info.ReleaseDate).Format("2006-01-02"), info.Runtime, len(info.Summary),
				len(info.Genres), info.CoverURL, info.Homepage, len(info.PreviewImages))
		})
		t.Run("search_"+id, func(t *testing.T) {
			results, err := s.SearchMovie(id)
			require.NoError(t, err)
			require.NotEmpty(t, results)
			found := false
			for _, r := range results {
				require.True(t, r.IsValid(), "%+v", r)
				if r.Number == id && r.ID == id && r.Provider == "SOD" {
					found = true
				}
			}
			assert.True(t, found, "search %s results: %+v", id, results)
		})
	}
	keywordResults, err := s.SearchMovie("神木麗")
	require.NoError(t, err)
	require.NotEmpty(t, keywordResults)
	for _, r := range keywordResults {
		require.True(t, r.IsValid(), "%+v", r)
	}
	t.Logf("SOD search 神木麗: %d results, first=%s %s", len(keywordResults), keywordResults[0].ID, keywordResults[0].Title)

	resp, err := s.Fetch("https://www.sod.co.jp/django-media/media/images/newrelease/1start00695jp-1.webp")
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 200, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
}
