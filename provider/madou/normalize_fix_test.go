package madou

import "testing"

func TestNormalizeMovieKeywordCompact(t *testing.T) {
	p := New()
	for in, want := range map[string]string{
		"MD0329":  "MD0329",
		"md0329":  "MD0329",
		"MD-0329": "MD0329",
	} {
		if got := p.NormalizeMovieKeyword(in); got != want {
			t.Fatalf("NormalizeMovieKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}
