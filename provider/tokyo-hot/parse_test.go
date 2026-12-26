package tokyohot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokyoHot_ParseMovieIDFromURL(t *testing.T) {
	tht := New()
	for raw, want := range map[string]string{
		"https://my.tokyo-hot.com/product/n1633/?lang=ja": "n1633",
		"https://my.tokyo-hot.com/product/s2mbd-002/":     "s2mbd-002",
		"https://my.tokyo-hot.com/product/5656/?lang=ja":  "5656",
	} {
		id, err := tht.ParseMovieIDFromURL(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, id, raw)
	}
	for _, raw := range []string{
		"https://my.tokyo-hot.com/product/",
		"https://my.tokyo-hot.com/product/?q=team-050&lang=ja",
		"https://my.tokyo-hot.com/product/product/",
		"https://my.tokyo-hot.com/",
	} {
		_, err := tht.ParseMovieIDFromURL(raw)
		assert.Error(t, err, raw)
	}
}
