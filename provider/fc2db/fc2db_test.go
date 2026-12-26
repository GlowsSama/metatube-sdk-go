package fc2db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeAndParseURL(t *testing.T) {
	p := New()
	for input, want := range map[string]string{
		"2812904":                         "2812904",
		"FC2-2812904":                     "2812904",
		"FC2PPV-2812904":                  "2812904",
		"https://fc2db.net/work/2812904/": "2812904",
		"https://fc2db.net/work/5012717":  "5012717",
	} {
		assert.Equal(t, want, p.NormalizeMovieID(input), input)
	}
	assert.Equal(t, "2812904", p.NormalizeMovieKeyword("FC2-PPV-2812904"))
	assert.Equal(t, "素人", p.NormalizeMovieKeyword(" 素人 "))
	id, err := p.ParseMovieIDFromURL("https://fc2db.net/work/2812904/")
	require.NoError(t, err)
	assert.Equal(t, "2812904", id)
	_, err = p.ParseMovieIDFromURL("https://fc2db.net/")
	assert.Error(t, err)
}

func TestExtractAgeGateAttributeOrder(t *testing.T) {
	html := `<form method="post" action="/__verify_age__">
<input value="token-123" type="hidden" name='cf-turnstile-response'>
<input type='hidden' value='https://fc2db.net/work/2812904/' name='redirect'>
</form>`
	token, redirect := extractAgeGate(html)
	assert.Equal(t, "token-123", token)
	assert.Equal(t, "https://fc2db.net/work/2812904/", redirect)
	assert.True(t, isAgeGate([]byte(`<html><head><title>年齢確認</title></head><body><form action="/__verify_age__"></form></body></html>`)))
	// A normal work page may include WooCommerce's cf-turnstile script; it must
	// not be misdetected as the age gate.
	assert.False(t, isAgeGate([]byte(`<html><head><title>FC2-PPV-2812904</title></head><body>商品ID<script>var s="input[name=cf-turnstile-response]";</script></body></html>`)))
}

func TestParseDetail(t *testing.T) {
	body := []byte(`<!doctype html><html><head>
<meta property="og:image" content="https://img.fc2db.net/cover.webp">
<script type="application/ld+json">{"@context":"https://schema.org","@type":"VideoObject","name":"FC2PPV-2812904","uploadDate":"2022-04-19","thumbnailUrl":"https://img.fc2db.net/cover.webp","duration":"PT38M28S","publisher":{"@type":"Organization","name":"☆一番槍☆"}}</script>
</head><body>
<nav><a href="https://fc2db.net/actress/">女優一覧</a></nav>
<h1>
  [FC2-PPV-2812904] 超大作！タイトル
</h1>
<div>出演女優：<a href="https://fc2db.net/actress/325/">百瀬あすか</a><a href="https://fc2db.net/actress/1/">不明</a></div>
<dl>
<dt>販売日</dt><dd>2022-04-19</dd>
<dt>収録時間</dt><dd>38:28</dd>
<dt>商品ID</dt><dd>2812904</dd>
<dt>作品販売者</dt><dd><a href="/seller/1/"><span>☆一番槍☆</span></a></dd>
</dl>
<div><a href="https://fc2db.net/work-tags/aaa/">ハメ撮り</a><a href="https://fc2db.net/work-tags/bbb/">ハメ撮り</a><a href="https://fc2db.net/work-tags/ccc/">無</a></div>
<div>おすすめ<a href="https://fc2db.net/work/999/"><img src="https://img.fc2db.net/rec.jpg"></a></div>
</body></html>`)
	p := New()
	info, err := p.parseDetail(body, "2812904", "https://fc2db.net/work/2812904/")
	require.NoError(t, err)
	assert.Equal(t, "2812904", info.ID)
	assert.Equal(t, "FC2-2812904", info.Number)
	assert.Equal(t, "超大作！タイトル", info.Title)
	assert.Equal(t, "2022-04-19", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, 38, info.Runtime)
	assert.Equal(t, "☆一番槍☆", info.Maker)
	assert.Equal(t, []string{"百瀬あすか"}, []string(info.Actors))
	assert.Equal(t, []string{"ハメ撮り"}, []string(info.Genres))
	assert.Equal(t, "https://img.fc2db.net/cover.webp", info.CoverURL)
	assert.Empty(t, info.Summary)
	assert.Empty(t, info.PreviewImages)
}

func TestParseSearchResultsExcludesFooterRecommendations(t *testing.T) {
	body := []byte(`<!doctype html><html><body>
<section><h2>作品</h2><div class="grid">
  <div class="rounded-2xl"><a href="https://fc2db.net/work/5015799/">
    <img src="https://img.fc2db.net/a.jpg">
    <div class="text-xs">5015799</div><div class="font-bold">素人タイトル</div>
    <div class="text-xs"><span>2026-12-26</span><span>55:06</span></div>
  </a></div>
  <div class="rounded-2xl"><a href="https://fc2db.net/work/5015799/">
    <img src="https://img.fc2db.net/dup.jpg"><div class="font-bold">重複</div>
  </a></div>
</div></section>
<footer><section><h2>おすすめ作品</h2><a href="https://fc2db.net/work/999999/"><img src="https://img.fc2db.net/rec.jpg"><div class="font-bold">おすすめ</div></a></section></footer>
</body></html>`)
	p := New()
	results, err := p.parseSearchResults(body, false, "素人")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "5015799", results[0].ID)
	assert.Equal(t, "FC2-5015799", results[0].Number)
	assert.Equal(t, "素人タイトル", results[0].Title)
	assert.Equal(t, "2026-12-26", time.Time(results[0].ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, "https://img.fc2db.net/a.jpg", results[0].CoverURL)
	// Numeric search only accepts an exact ID match.
	results, err = p.parseSearchResults(body, true, "2812904")
	assert.Error(t, err)
	assert.Empty(t, results)
}
