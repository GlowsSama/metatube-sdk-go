package number

import (
	"regexp"
	"strings"
)

var (
	identifierQueryRe = regexp.MustCompile(`^[A-Za-z0-9]+(?:[ _-][A-Za-z0-9]+)*$`)
	matchDigitGroupRe = regexp.MustCompile(`\d+`)
)

// MatchKey normalizes a movie number, ID or search keyword for loose
// equality: ASCII uppercase, separators removed, and leading zeros trimmed
// from each digit group. For example "TEAM-050", "TEAM050" and "team 50"
// all normalize to "TEAM50".
func MatchKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - 'a' + 'A')
		case (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		}
	}
	key := matchDigitGroupRe.ReplaceAllStringFunc(b.String(), func(group string) string {
		trimmed := strings.TrimLeft(group, "0")
		if trimmed == "" {
			return "0"
		}
		return trimmed
	})
	return key
}

// IsIdentifierLike reports whether a keyword looks like an alphanumeric movie
// code rather than a free-text keyword: e.g. "TEAM-050", "fsdss754", "n1633",
// "300MAAN-778" or "FC2-2812904". Pure numeric queries are not treated as
// exact codes because some sites (e.g. TOKYO-HOT) match numeric product IDs
// as substrings, and numeric IDs are validated by the individual providers.
func IsIdentifierLike(keyword string) bool {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || !identifierQueryRe.MatchString(keyword) {
		return false
	}
	digits, letters := 0, 0
	for _, r := range keyword {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letters++
		}
	}
	return letters > 0 && digits >= 2
}

// MatchesIdentifier reports whether candidate matches keyword after MatchKey
// normalization. It is meant for guarding exact searches against unrelated
// site search results.
func MatchesIdentifier(keyword, candidate string) bool {
	key := MatchKey(keyword)
	return key != "" && key == MatchKey(candidate)
}
