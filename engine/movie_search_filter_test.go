package engine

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

func TestFilterMovieSearchResults(t *testing.T) {
	fc2Random := result("FC2", "20240817N4APmKav", "20240817N4APMKAV", "random fc2 work")
	dugaRandom := result("DUGA", "prestige-6899", "ABF-164", "unrelated work")
	bogus := result("TOKYO-HOT", "product", "product", "")
	exact := result("AVBASE", "TEAM-050", "TEAM-050", "matching work")

	got := filterMovieSearchResults("TEAM-050", []*model.MovieSearchResult{
		fc2Random, dugaRandom, bogus, exact, nil,
	})
	assert.Equal(t, []*model.MovieSearchResult{exact}, got)

	// Case/separator/leading-zero variants should still match.
	got = filterMovieSearchResults("team050", []*model.MovieSearchResult{exact})
	assert.Equal(t, []*model.MovieSearchResult{exact}, got)
	got = filterMovieSearchResults("TEAM-50", []*model.MovieSearchResult{exact})
	assert.Equal(t, []*model.MovieSearchResult{exact}, got)

	// Pure numeric queries are left to provider-level validation (e.g.
	// TOKYO-HOT matches numeric product IDs as substrings).
	fc2DB := result("FC2DB", "2812904", "FC2-2812904", "fc2 work")
	got = filterMovieSearchResults("2812904", []*model.MovieSearchResult{
		dugaRandom, fc2DB,
	})
	assert.Equal(t, []*model.MovieSearchResult{dugaRandom, fc2DB}, got)

	// Code queries match by result.Number even when the provider ID differs.
	avmoo := result("AVMOO", "kjvexeg", "TEAM-050", "matching work")
	got = filterMovieSearchResults("TEAM-050", []*model.MovieSearchResult{avmoo})
	assert.Equal(t, []*model.MovieSearchResult{avmoo}, got)

	// Free-text keywords are not exact-filtered, but invalid results still drop.
	keywordResult := result("MGS", "ABP-177", "ABP-177", "人妻 title")
	got = filterMovieSearchResults("人妻", []*model.MovieSearchResult{
		keywordResult, bogus, nil,
	})
	assert.Equal(t, []*model.MovieSearchResult{keywordResult}, got)

	// Amateur date-style numbers with separators stay keyword-like.
	amateur := result("Caribbeancom", "052121-002", "052121-002", "title")
	got = filterMovieSearchResults("052121-002", []*model.MovieSearchResult{amateur})
	assert.Equal(t, []*model.MovieSearchResult{amateur}, got)
}
