package fc2

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeMovieIDAndKeyword(t *testing.T) {
	p := New()
	for input, want := range map[string]string{
		"2812904":        "2812904",
		"FC2-2812904":    "2812904",
		"FC2PPV-2812904": "2812904",
		"https://adult.contents.fc2.com/article/2812904/": "2812904",
	} {
		assert.Equal(t, want, p.NormalizeMovieID(input), input)
	}
	assert.Equal(t, "2812904", p.NormalizeMovieKeyword("FC2-PPV-2812904"))
	assert.Equal(t, "素人", p.NormalizeMovieKeyword(" 素人 "))
}

func TestParseMovieIDFromURL(t *testing.T) {
	p := New()
	id, err := p.ParseMovieIDFromURL("https://adult.contents.fc2.com/article/2812904/")
	require.NoError(t, err)
	assert.Equal(t, "2812904", id)
}
