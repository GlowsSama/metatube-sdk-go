package fc2cmadb

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/metatube-community/metatube-sdk-go/provider"
)

func TestSearchMovieRejectsForeignCode(t *testing.T) {
	p := New()
	for _, q := range []string{"TEAM-050", "TEAM050", "ZZZZ-999"} {
		results, err := p.SearchMovie(q)
		assert.ErrorIs(t, err, provider.ErrInfoNotFound, q)
		assert.Empty(t, results, q)
	}
}
