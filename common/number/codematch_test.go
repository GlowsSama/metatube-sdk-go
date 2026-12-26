package number

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMatchKey(t *testing.T) {
	cases := map[string]string{
		"TEAM-050":      "TEAM50",
		"TEAM050":       "TEAM50",
		"team 50":       "TEAM50",
		"TEAM-50":       "TEAM50",
		"SSIS-001":      "SSIS1",
		"FSDSS-754":     "FSDSS754",
		"FC2-2812904":   "FC22812904",
		"HEYZO-0841":    "HEYZO841",
		"h0930-ori1643": "H930ORI1643",
		"300MAAN-778":   "300MAAN778",
		"n1633":         "N1633",
		"":              "",
	}
	for input, want := range cases {
		assert.Equal(t, want, MatchKey(input), input)
	}
}

func TestIsIdentifierLike(t *testing.T) {
	yes := []string{
		"TEAM-050", "TEAM050", "team 50", "fsdss754", "n1633",
		"300MAAN-778", "FC2-2812904", "20240817N4APmKav",
		"SSIS-001", "s2mbd-002",
	}
	for _, input := range yes {
		assert.True(t, IsIdentifierLike(input), input)
	}
	no := []string{
		"", "人妻", "SSIS", "1Pondo", "052121-002", "032622_623",
		"人妻 123", "ABP-119 女優", "FC2", "2812904", "4057", "1624",
	}
	for _, input := range no {
		assert.False(t, IsIdentifierLike(input), input)
	}
}

func TestMatchesIdentifier(t *testing.T) {
	assert.True(t, MatchesIdentifier("TEAM-050", "TEAM050"))
	assert.True(t, MatchesIdentifier("TEAM050", "TEAM-050"))
	assert.True(t, MatchesIdentifier("HEYZO-0841", "HEYZO-841"))
	assert.True(t, MatchesIdentifier("fsdss754", "FSDSS-754"))
	assert.False(t, MatchesIdentifier("TEAM-050", "ABF-164"))
	assert.False(t, MatchesIdentifier("TEAM-050", "product"))
	assert.False(t, MatchesIdentifier("", ""))
}
