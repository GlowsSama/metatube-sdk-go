package javten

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
	info, err := p.GetMovieInfoByID("2812904")
	t.Logf("GetMovieInfoByID(2812904) in %v: err=%v", time.Since(start), err)
	if err != nil {
		t.Fatalf("live detail: %v", err)
	}
	if !info.IsValid() || info.Number != "FC2-2812904" {
		t.Fatalf("invalid detail: %+v", info)
	}
	t.Logf("title=%q genres=%d summary=%d previews=%d release=%v", info.Title, len(info.Genres), len(info.Summary), len(info.PreviewImages), info.ReleaseDate)

	start = time.Now()
	results, err := p.SearchMovie("FC2-PPV-2812904")
	t.Logf("SearchMovie(FC2-PPV-2812904) in %v: err=%v", time.Since(start), err)
	if err != nil || len(results) != 1 || results[0].ID != "2812904" {
		t.Fatalf("live search: %v, %v", results, err)
	}

	start = time.Now()
	_, err = p.SearchMovie("ZZZZ-999")
	t.Logf("SearchMovie(ZZZZ-999) in %v: err=%v", time.Since(start), err)
	if !errors.Is(err, provider.ErrInfoNotFound) {
		t.Fatalf("ZZZZ-999 false positive: %v", err)
	}
}
