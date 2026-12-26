package javarchive

import (
	"strings"
	"testing"
	"time"

	"github.com/metatube-community/metatube-sdk-go/model"
)

func TestRankAndDedupResults(t *testing.T) {
	items := []*model.MovieSearchResult{
		{ID: "351003", Number: "IPX-001", Title: "IPX-001 Girls' School Student Toilet Machine English Title", Provider: Name},
		{ID: "848607", Number: "IPX-001", Title: "Reducing Mosaic IPX-001 女子校生便所交際", Provider: Name},
		{ID: "351855", Number: "IPX-001", Title: "FHD ipx-001 女子校生便所交際 妃月るい", Provider: Name},
		{ID: "999999", Number: "IPX-002", Title: "IPX-002 別の作品", Provider: Name},
	}
	got := rankAndDedupResults(items)
	if len(got) != 2 {
		t.Fatalf("expected 2 distinct numbers after dedup, got %d (%v)", len(got), got)
	}
	if got[0].Number != "IPX-001" || got[0].ID != "351855" {
		t.Fatalf("expected clean kana IPX-001 entry first, got %+v", got[0])
	}
	for _, r := range got {
		if strings.Contains(r.Homepage, " ") {
			t.Fatalf("unexpected raw space in homepage %q", r.Homepage)
		}
	}
}

func TestSearchResultsParseAndDetailEnglishMeta(t *testing.T) {
	body := []byte(`<div class="news_1n"><h2>Search Results</h2><ul>
<li><a href="/848607-Reducing%20Mosaic%20IPX-001"><img src="https://example.com/c.jpg"></a><h3><a href="/848607-Reducing%20Mosaic%20IPX-001-pn.html">Reducing Mosaic IPX-001</a></h3></li>
<li><a href="/351003-ipx-001-girls-school-student-toilet"><img src="https://example.com/a.jpg"></a><h3><a href="/351003-ipx-001-girls-school-student-toilet-pn.html">IPX-001 English Leftmost Title</a></h3></li>
</ul></div>`)
	items := parseSearchResults(body, "IPX-001")
	if len(items) != 2 {
		t.Fatalf("expected 2 raw items in page order, got %d", len(items))
	}
	for _, r := range items {
		if strings.Contains(r.Homepage, " ") {
			t.Fatalf("Homepage contains raw space: %q", r.Homepage)
		}
	}

	detailHTML := `<html><body><div class="category_news_phai_chinh"><h1><a href="#">IPX-001 English Title</a></h1></div>
<div class="news"><div class="Recipepod"><img itemprop="image" src="http://pics.dmm.co.jp/mono/movie/adult/ipx001/ipx001pl.jpg"></div>
Release Date	2017-08-11 <br class="a5555" />Length	160 min(s) <br class="a5555" />Director	Hashura <br class="a5555" />Maker	IDEA POCKET <br class="a5555" />Label	Tissue <br class="a5555" />File sire: 2.0 GB</div></body></html>`
	info, err := parseDetail([]byte(detailHTML), "351003", "https://javarchive.com/351003-ipx-001-girls-school-student-toilet-pn.html")
	if err != nil {
		t.Fatalf("parseDetail err: %v", err)
	}
	if time.Time(info.ReleaseDate).IsZero() || time.Time(info.ReleaseDate).Format("2006-01-02") != "2017-08-11" {
		t.Fatalf("expected release date 2017-08-11, got %v", info.ReleaseDate)
	}
	if info.Director != "Hashura" || info.Maker != "IDEA POCKET" || info.Label != "Tissue" || info.Runtime != 160 {
		t.Fatalf("unexpected fields: director=%q maker=%q label=%q runtime=%d", info.Director, info.Maker, info.Label, info.Runtime)
	}
}
