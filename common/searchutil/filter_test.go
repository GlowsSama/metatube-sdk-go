package searchutil

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/metatube-community/metatube-sdk-go/model"
)

func result(provider, id, number, title string) *model.MovieSearchResult {
	return &model.MovieSearchResult{
		Provider: provider,
		ID:       id,
		Number:   number,
		Title:    title,
		Homepage: "https://example.com/" + id,
	}
}

func TestFilterResults(t *testing.T) {
	exact := result("AVBASE", "TEAM-050", "TEAM-050", "matching work")
	random := result("DUGA", "prestige-6899", "ABF-164", "unrelated work")
	invalid := result("TOKYO-HOT", "product", "product", "")
	assert.Equal(t, []*model.MovieSearchResult{exact},
		FilterResults("TEAM-050", []*model.MovieSearchResult{random, invalid, exact, nil}))

	// Pure numeric keywords are not exact-filtered here (provider-level checks).
	byID := result("FC2DB", "2812904", "FC2-2812904", "fc2 work")
	assert.Equal(t, []*model.MovieSearchResult{random, byID},
		FilterResults("2812904", []*model.MovieSearchResult{random, byID}))

	// Free-text keyword searches are not exact-filtered (only invalid entries drop).
	keyword := result("MGS", "ABP-177", "ABP-177", "人妻 title")
	assert.Equal(t, []*model.MovieSearchResult{random, keyword},
		FilterResults("人妻", []*model.MovieSearchResult{random, keyword, invalid}))
}
