package mywife

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeMovieID(t *testing.T) {
	p := New()
	assert.Equal(t, "1871", p.NormalizeMovieID("1871"))
	assert.Equal(t, "1871", p.NormalizeMovieID("MYWIFE-1871"))
	id, err := p.ParseMovieIDFromURL("https://mywife.cc/teigaku/model/no/1871")
	require.NoError(t, err)
	assert.Equal(t, "1871", id)
}
