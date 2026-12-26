package aventertainments

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMovieIDFromURL(t *testing.T) {
	p := New()
	for input, want := range map[string]string{
		"https://www.aventertainments.com/dvd/detail?pro=161989&lang=2&culture=ja-JP&cat=29": "161989",
		"https://www.aventertainments.com/dvd/detail?pro=161989&lang=2&cat=29":               "161989",
		"https://www.aventertainments.com/dvd/detail?product_id=12345":                       "12345",
	} {
		id, err := p.ParseMovieIDFromURL(input)
		require.NoError(t, err)
		assert.Equal(t, want, id)
	}
	_, err := p.ParseMovieIDFromURL("https://www.aventertainments.com/")
	assert.Error(t, err)
}

func TestNormalizeMovieKeyword(t *testing.T) {
	p := New()
	assert.Equal(t, "NIP-775613", p.NormalizeMovieKeyword("nip-775613"))
	assert.Equal(t, "161989", p.NormalizeMovieKeyword("161989"))
	assert.Equal(t, "", p.NormalizeMovieKeyword(""))
	assert.Equal(t, "", p.NormalizeMovieKeyword("FC2-PPV-2812904"))
}

func TestParseDetail(t *testing.T) {
	body := []byte(`<!doctype html><html><head>
<meta property="og:image" content="https://imgs02.aventertainments.com/new/jacket_images/dvd1nip-775613.webp">
<link rel="image_src" href="https://imgs02.aventertainments.com/new/jacket_images/dvd1nip-775613.webp">
</head><body><div id="MyBody">
<div class="section-title"><h3>ジェイズ オブ ザ オリエント 8</h3></div>
<div class="product-description mt-20">Incredible japanese porn stars...<br></div>
<span class="grid-gallery"><a class="lightbox" href="https://imgs02.aventertainments.com/new/bigcover/dvd1nip-775613.webp">ジャケット画像</a></span>
<div class="product-info-block-rev mt-20">
 <div class="single-info"><span class="title">商品番号</span><span class="tag-title">NIP-775613</span></div>
 <div class="single-info"><span class="title">主演女優</span><span class="value"><a>Yuzuki</a> <a>Asuka Misaki</a></span></div>
 <div class="single-info"><span class="title">スタジオ</span><span class="value"><a>Nippon</a></span></div>
 <div class="single-info"><span class="title">シリーズ</span><span class="value"><a>ジェイズ オブ ザ オリエント</a></span></div>
 <div class="single-info"><span class="title">カテゴリ</span><span class="value-category"><a>アジアンハードコア</a><a>完全無修正</a></span></div>
 <div class="single-info"><span class="title">発売日</span><span class="value">07/10/2026 <span>(発売中)</span></span></div>
</div>
<div class="modal-body" id="sscontainerppv123"><img src="https://imgs02.aventertainments.com/new/screen_shot/dvd1nip-775613.webp"></div>
</div></body></html>`)
	p := New()
	info, err := p.parseDetail(body, "161989", "https://www.aventertainments.com/dvd/detail?pro=161989&lang=2&cat=29")
	require.NoError(t, err)
	assert.Equal(t, "161989", info.ID)
	assert.Equal(t, "NIP-775613", info.Number)
	assert.Equal(t, "ジェイズ オブ ザ オリエント 8", info.Title)
	assert.Contains(t, info.Summary, "Incredible japanese porn stars")
	assert.Equal(t, "https://imgs02.aventertainments.com/new/bigcover/dvd1nip-775613.webp", info.CoverURL)
	assert.Equal(t, "https://imgs02.aventertainments.com/new/jacket_images/dvd1nip-775613.webp", info.ThumbURL)
	assert.Equal(t, []string{"Yuzuki", "Asuka Misaki"}, []string(info.Actors))
	assert.Equal(t, "Nippon", info.Maker)
	assert.Equal(t, "ジェイズ オブ ザ オリエント", info.Series)
	assert.Equal(t, []string{"アジアンハードコア", "完全無修正"}, []string(info.Genres))
	assert.Equal(t, "2026-07-10", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, 0, info.Runtime)
	assert.Equal(t, []string{"https://imgs02.aventertainments.com/new/screen_shot/dvd1nip-775613.webp"}, []string(info.PreviewImages))
	assert.True(t, info.IsValid())
}

func TestParseDetailEmptyDateDoesNotPanic(t *testing.T) {
	body := []byte(`<!doctype html><html><head><meta property="og:image" content="https://example.test/cover.jpg"></head><body><div id="MyBody">
<div class="section-title"><h3>タイトル</h3></div>
<div class="single-info"><span class="title">発売日</span><span class="value"></span></div>
<div class="single-info"><span class="title">商品番号</span><span class="tag-title">ABC-123</span></div>
</div></body></html>`)
	p := New()
	info, err := p.parseDetail(body, "123", "https://www.aventertainments.com/dvd/detail?pro=123")
	require.NoError(t, err)
	assert.True(t, time.Time(info.ReleaseDate).IsZero())
	assert.Equal(t, "ABC-123", info.Number)
}

func TestParserNumberAndDate(t *testing.T) {
	assert.Equal(t, "NIP-775613", parserNumber("https://imgs02.aventertainments.com/new/jacket_images/dvd1nip-775613.webp"))
	assert.Equal(t, "2026-07-10", time.Time(parseAVEDate("07/10/2026 (発売中)")).Format("2006-01-02"))
	assert.Equal(t, "2026-07-10", time.Time(parseAVEDate("2026年7月10日")).Format("2006-01-02"))
}
