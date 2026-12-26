package fc2hub

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeMovieIDAndURL(t *testing.T) {
	p := New()
	for input, want := range map[string]string{
		"4979341":         "4979341",
		"FC2-4979341":     "4979341",
		"FC2PPV-4979341":  "4979341",
		"1152468-2725031": "2725031",
		"https://fc2hub.net/fc2ppv-4979341-some-slug/": "4979341",
		"https://javten.com/video/123/id456/slug":      "456",
	} {
		assert.Equal(t, want, p.NormalizeMovieID(input), input)
	}
	assert.Equal(t, "4979341", p.NormalizeMovieKeyword("FC2PPV-4979341"))
	assert.Equal(t, "some keyword", p.NormalizeMovieKeyword(" some keyword "))
	id, err := p.ParseMovieIDFromURL("https://fc2hub.net/fc2ppv-4979341-some-slug/")
	require.NoError(t, err)
	assert.Equal(t, "4979341", id)
	_, err = p.ParseMovieIDFromURL("https://fc2hub.net/")
	assert.Error(t, err)
}

func TestParseDetail(t *testing.T) {
	body := []byte(`<!doctype html><html><head>
<meta property="og:title" content="FC2PPV-4979341 English Title">
<meta property="og:image" content="https://fc2hub.net/cover.jpg">
<meta property="article:published_time" content="2026-10-08T00:47:00+00:00">
<meta property="og:url" content="https://fc2hub.net/fc2ppv-4979341-english-title/">
<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"VideoObject","name":"FC2PPV-4979341 English Title","uploadDate":"2026-10-08T00:47:00+00:00","thumbnailUrl":["https://fc2hub.net/cover.jpg"],"description":"FC2PPV-4979341 English Title"}]}</script>
</head><body>
<nav><a href="https://fc2hub.net/category/anal/">Anal</a></nav>
<article class="post"><header><h1 class="post-title">FC2PPV-4979341 English Title</h1></header>
<div class="post-content"><p>FC2PPV-4979341 English Title</p></div>
</article>
<footer><a href="https://fc2hub.net/category/blowjob/">Blowjob</a></footer>
</body></html>`)
	p := New()
	info, err := p.parseDetail(body, "4979341", "https://fc2hub.net/fc2ppv-4979341-english-title/")
	require.NoError(t, err)
	assert.Equal(t, "4979341", info.ID)
	assert.Equal(t, "FC2-4979341", info.Number)
	assert.Equal(t, "English Title", info.Title)
	assert.Equal(t, "https://fc2hub.net/cover.jpg", info.CoverURL)
	assert.Equal(t, "https://fc2hub.net/cover.jpg", info.ThumbURL)
	assert.Equal(t, "2026-10-08", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Empty(t, info.Genres)
	assert.Empty(t, info.Actors)
	assert.Empty(t, info.Summary)
	assert.Empty(t, info.PreviewImages)
}

func TestParseSearchResultsMainOnly(t *testing.T) {
	body := []byte(`<!doctype html><html><body>
<aside id="sidebar"><a href="https://fc2hub.net/fc2ppv-1111111-recent/">Recent Post</a></aside>
<div id="recent-content" class="content-loop">
  <div id="post-1" class="post">
    <a class="thumbnail-link" href="https://fc2hub.net/fc2ppv-4979341-slug/"><div class="thumbnail-wrap"><img src="https://fc2hub.net/thumb.jpg"></div></a>
    <h2 class="entry-title"><a href="https://fc2hub.net/fc2ppv-4979341-slug/">FC2PPV-4979341 Title</a></h2>
  </div>
</div>
<footer><a href="https://fc2hub.net/fc2ppv-4979341-footer/">Footer Duplicate</a></footer>
</body></html>`)
	p := New()
	results, err := p.parseSearchResults(body, true, "4979341")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "4979341", results[0].ID)
	assert.Equal(t, "FC2-4979341", results[0].Number)
	assert.Equal(t, "Title", results[0].Title)
	assert.Equal(t, "https://fc2hub.net/fc2ppv-4979341-slug/", results[0].Homepage)
	// Numeric search must not accept a different ID.
	results, err = p.parseSearchResults(body, true, "2812904")
	assert.Error(t, err)
	assert.Empty(t, results)
}
