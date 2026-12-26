package jav321

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/metatube-community/metatube-sdk-go/provider"
)

func TestLiveSmoke(t *testing.T) {
	if os.Getenv("MT_LIVE_TEST") != "1" {
		t.Skip("set MT_LIVE_TEST=1 to run live smoke tests")
	}
	p := New()
	for _, kw := range []string{"IPX-001", "ABP-177"} {
		start := time.Now()
		results, err := p.SearchMovie(kw)
		t.Logf("SearchMovie(%s) in %v: err=%v", kw, time.Since(start), err)
		if err != nil || len(results) != 1 {
			t.Fatalf("live search %s: %v, %v", kw, results, err)
		}
		start = time.Now()
		info, err := p.GetMovieInfoByURL(results[0].Homepage)
		t.Logf("GetMovieInfoByURL(%s) in %v: err=%v", results[0].Homepage, time.Since(start), err)
		if err != nil || !info.IsValid() {
			t.Fatalf("live detail %s: %+v, %v", kw, info, err)
		}
		t.Logf("number=%q title=%q summary=%d actors=%v genres=%v", info.Number, info.Title, len(info.Summary), info.Actors, info.Genres)
	}
	start := time.Now()
	_, err := p.SearchMovie("ZZZZ-999")
	t.Logf("SearchMovie(ZZZZ-999) in %v: err=%v", time.Since(start), err)
	if !errors.Is(err, provider.ErrInfoNotFound) {
		t.Fatalf("ZZZZ-999 false positive: %v", err)
	}
}
