package searchutil

import (
	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/model"
)

// FilterResults drops invalid results and, when the keyword looks like a
// movie number or ID (e.g. "TEAM-050", "fsdss754", "2812904"), keeps only
// results whose Number or ID matches the keyword. Keyword searches (actress
// names, titles, etc.) are left untouched apart from validity checks.
func FilterResults(keyword string, results []*model.MovieSearchResult) []*model.MovieSearchResult {
	identifier := number.IsIdentifierLike(keyword)
	out := make([]*model.MovieSearchResult, 0, len(results))
	for _, result := range results {
		if result == nil || !result.IsValid() {
			continue
		}
		if identifier &&
			!number.MatchesIdentifier(keyword, result.Number) &&
			!number.MatchesIdentifier(keyword, result.ID) {
			continue
		}
		out = append(out, result)
	}
	return out
}
