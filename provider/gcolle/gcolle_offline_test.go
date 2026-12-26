package gcolle

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeMovieID(t *testing.T) {
	p := New()
	assert.Equal(t, "55720", p.NormalizeMovieID("55720"))
	assert.Equal(t, "55720", p.NormalizeMovieID("GCOLLE-55720"))
	assert.Equal(t, "", p.NormalizeMovieID("abc"))
	id, err := p.ParseMovieIDFromURL("https://gcolle.net/adult/contents/55720")
	require.NoError(t, err)
	assert.Equal(t, "55720", id)
}
