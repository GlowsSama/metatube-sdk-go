package airav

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
	if err := p.SetFlareSolverr("http://192.168.2.3:8191/v1"); err != nil {
		t.Fatalf("SetFlareSolverr: %v", err)
	}
	start := time.Now()
	results, err := p.SearchMovie("ABP-177")
	t.Logf("SearchMovie(ABP-177) in %v: err=%v", time.Since(start), err)
	if err != nil || len(results) != 1 || results[0].Number != "ABP-177" {
		t.Fatalf("live search: %v, %v", results, err)
	}
	start = time.Now()
	info, err := p.GetMovieInfoByURL(results[0].Homepage)
	t.Logf("GetMovieInfoByURL(%s) in %v: err=%v", results[0].Homepage, time.Since(start), err)
	if err != nil || !info.IsValid() || info.Number != "ABP-177" {
		t.Fatalf("live detail: %+v, %v", info, err)
	}
	t.Logf("id=%q title=%q summary=%d actors=%v genres=%v", info.ID, info.Title, len(info.Summary), info.Actors, info.Genres)

	start = time.Now()
	_, err = p.SearchMovie("ZZZZ-999")
	t.Logf("SearchMovie(ZZZZ-999) in %v: err=%v", time.Since(start), err)
	if !errors.Is(err, provider.ErrInfoNotFound) {
		t.Fatalf("ZZZZ-999 false positive: %v", err)
	}
}
