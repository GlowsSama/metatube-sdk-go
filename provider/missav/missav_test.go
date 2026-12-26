package missav

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

func newTestMissAV(t *testing.T, handler http.HandlerFunc) *MissAV {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	m := New()
	m.Scraper = scraper.NewDefaultScraper(Name, server.URL+"/", Priority, language.Japanese)
	return m
}

func missAVCard(href, title, cover string) string {
	return fmt.Sprintf(`<div class="thumbnail group">
<a class="thumbnail" href="%s"><img data-src="%s"></a>
<div class="my-2 text-sm text-nord4 truncate"><a class="text-secondary group-hover:text-primary" href="%s">%s</a></div>
</div>`, href, cover, href, title)
}

func missAVDetailPage() string {
	return `<!doctype html><html><head>
<meta name="description" content="Truncated description">
<meta property="og:description" content="MissAV detail summary">
<meta property="og:image" content="https://fourhoi.com/ipz-950/cover-n.jpg">
<meta property="og:video:duration" content="7080">
</head><body>
<nav><a href="/ja/actresses/ranking">女優ランキング</a> <a href="/ja/genres/VR">VR</a> <a href="/ja/genres/uncensored-leak">無修正リーク</a></nav>
<h1>IPZ-950 アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな</h1>
<div x-show="currentTab === 'video_details'">
<div class="mb-1 text-secondary break-all line-clamp-2">愛理は俊之と結婚し主婦として充実した毎日を送っていた。</div>
<div class="space-y-2">
<div class="text-secondary"><span>配信開始日:</span> <time datetime="2017-05-20T12:00:52+08:00">2017-05-20</time></div>
<div class="text-secondary"><span>品番:</span> <span>IPZ-950</span></div>
<div class="text-secondary"><span>女優:</span> <a href="/dm194/ja/actresses/momonogi">桃乃木かな</a></div>
<div class="text-secondary"><span>男優:</span> <a href="/dm53/ja/actors/tabuchi">田淵正浩</a></div>
<div class="text-secondary"><span>ジャンル:</span> <a href="/dm81/ja/genres/wife">人妻・主婦</a>, <a href="/dm122/ja/genres/solo">単体作品</a>, <a href="/dm106/ja/genres/drama">ドラマ</a>, <a href="/dm77/ja/genres/digimo">デジモ</a>, <a href="/dm96/ja/genres/hd">ハイビジョン</a>, <a href="/dm142/ja/genres/exclusive">独占配信</a></div>
<div class="text-secondary"><span>シリーズ:</span> <a href="/dm2/ja/series/series">夫の目の前で犯●れて</a></div>
<div class="text-secondary"><span>メーカー:</span> <a href="/dm573/ja/makers/idea">アイデアポケット</a></div>
<div class="text-secondary"><span>監督:</span> <a href="/ja/directors/hankyu">はんきゅう太郎</a></div>
<div class="text-secondary"><span>レーベル:</span> <a href="/dm83/ja/labels/tissue">ティッシュ</a></div>
</div>
</div>
<video class="player" src="blob:https://missav.ws/example"></video>
<div class="thumbnail group"><a href="/dm999/ja/other-123"><img data-src="https://d.surrit.com/other-123/cover-t.jpg"></a><div class="my-2"><a href="/dm999/ja/other-123">OTHER-123 関連作品</a></div></div>
</body></html>`
}

func TestMissAV_ParseMovieIDFromURL(t *testing.T) {
	m := New()
	for input, want := range map[string]string{
		"https://missav.ws/dm102/ja/ipz-950":                "IPZ-950",
		"https://missav.ws/ja/ipz-950":                      "IPZ-950",
		"https://missav.ws/dm102/ja/ipz-950?foo=1#bar":      "IPZ-950",
		"https://missav.ws/ja/search/SNOS-377":              "SNOS-377",
		"https://missav.ws/ja/search/SSIS-001#abc_search":   "SSIS-001",
		"https://missav.ws/dm44/ja/ssis-001#abc_search":     "SSIS-001",
		"https://missav.ai/dm102/ja/ipz-950":                "IPZ-950",
		"https://missav.ws/dm25/ja/ipz-950-uncensored-leak": "IPZ-950",
		"https://missav.ws/ja/ipz-950-english-subtitle":     "IPZ-950",
	} {
		id, err := m.ParseMovieIDFromURL(input)
		require.NoError(t, err)
		assert.Equal(t, want, id)
	}
	for _, input := range []string{
		"https://missav.ws/ja/actresses/ranking",
		"https://missav.ws/dm102/ja/actresses/momonogi",
		"https://missav.ws/ja/genres/vr",
		"https://example.com/ja/ipz-950",
	} {
		_, err := m.ParseMovieIDFromURL(input)
		assert.ErrorIs(t, err, provider.ErrInvalidURL)
	}
}

func TestMissAV_SearchFiltersVariantsAndDuplicates(t *testing.T) {
	m := newTestMissAV(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ja/search/IPZ-950", r.URL.Path)
		fmt.Fprint(w,
			missAVCard("/dm25/ja/ipz-950-uncensored-leak", "IPZ-950 Uncensored Leak", "/leak.jpg")+
				missAVCard("/dm102/ja/ipz-950", "IPZ-950 Exact title", "/exact.jpg")+
				missAVCard("/ja/ipz-950-english-subtitle", "IPZ-950 English subtitle", "/sub.jpg")+
				missAVCard("/dm102/ja/ipz-950", "IPZ-950 Duplicate title", "/duplicate.jpg")+
				missAVCard("/dm99/ja/ipzz-950", "IPZZ-950 Related title", "/related.jpg"))
	})

	results, err := m.SearchMovie("ipz-950.mkv")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "IPZ-950", results[0].ID)
	assert.Equal(t, "IPZ-950", results[0].Number)
	assert.Equal(t, "Exact title", results[0].Title)
}

func TestMissAV_FallsBackToConfiguredDomain(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<html><body>maintenance</body></html>`)
	}))
	t.Cleanup(primary.Close)

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "http://"+r.Host+"/", r.Referer())
		switch r.URL.Path {
		case "/ja/search/IPZ-950":
			fmt.Fprint(w, missAVCard("/dm102/ja/ipz-950", "IPZ-950 Backup title", "/backup-thumb.jpg"))
		case "/dm102/ja/ipz-950":
			fmt.Fprint(w, missAVDetailPage())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backup.Close)

	m := New()
	m.Scraper = scraper.NewDefaultScraper(Name, primary.URL+"/", Priority, language.Japanese)
	require.NoError(t, m.SetBackupDomains([]string{backup.URL + "/ignored-path"}))

	info, err := m.GetMovieInfoByID("IPZ-950")
	require.NoError(t, err)
	assert.Equal(t, backup.URL+"/dm102/ja/ipz-950", info.Homepage)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", info.Title)

	id, err := m.ParseMovieIDFromURL(backup.URL + "/dm102/ja/ipz-950")
	require.NoError(t, err)
	assert.Equal(t, "IPZ-950", id)
}

func TestMissAV_DoesNotFallbackAfterNormalEmptySearch(t *testing.T) {
	var backupHits int
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<html><body>No results found</body></html>`)
	}))
	t.Cleanup(primary.Close)

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupHits++
		fmt.Fprint(w, missAVCard("/dm102/ja/ipz-950", "Unexpected fallback", "/cover.jpg"))
	}))
	t.Cleanup(backup.Close)

	m := New()
	m.Scraper = scraper.NewDefaultScraper(Name, primary.URL+"/", Priority, language.Japanese)
	require.NoError(t, m.SetBackupDomains([]string{backup.URL}))

	results, err := m.SearchMovie("IPZ-950")
	require.NoError(t, err)
	assert.Empty(t, results)
	assert.Zero(t, backupHits)
}

func TestMissAV_DomainFallbackIsBounded(t *testing.T) {
	var mu sync.Mutex
	hits := make([]int, 5)
	servers := make([]*httptest.Server, 0, 5)
	for i := range 5 {
		index := i
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits[index]++
			mu.Unlock()
			fmt.Fprint(w, `<html><body>maintenance</body></html>`)
		}))
		servers = append(servers, server)
		t.Cleanup(server.Close)
	}

	m := New()
	m.Scraper = scraper.NewDefaultScraper(Name, servers[0].URL+"/", Priority, language.Japanese)
	backups := make([]string, 0, len(servers)-1)
	for _, server := range servers[1:] {
		backups = append(backups, server.URL)
	}
	require.NoError(t, m.SetBackupDomains(backups))

	results, err := m.SearchMovie("IPZ-950")
	require.Error(t, err)
	assert.Empty(t, results)
	assert.Equal(t, []int{1, 1, 1, 1, 1}, hits)
}

func TestMissAV_GetMovieInfoByID(t *testing.T) {
	m := newTestMissAV(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ja/search/IPZ-950":
			fmt.Fprint(w, missAVCard("/dm102/ja/ipz-950", "IPZ-950 Search title", "/thumb.jpg"))
		case "/dm102/ja/ipz-950":
			fmt.Fprint(w, missAVDetailPage())
		default:
			http.NotFound(w, r)
		}
	})

	info, err := m.GetMovieInfoByID("IPZ950")
	require.NoError(t, err)
	require.True(t, info.IsValid())
	assert.Equal(t, "IPZ-950", info.ID)
	assert.Equal(t, "IPZ-950", info.Number)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", info.Title)
	assert.Equal(t, "2017-05-20", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, []string{"桃乃木かな"}, []string(info.Actors))
	assert.Equal(t,
		[]string{"人妻・主婦", "単体作品", "ドラマ", "デジモ", "ハイビジョン", "独占配信"},
		[]string(info.Genres))
	assert.Equal(t, "夫の目の前で犯●れて", info.Series)
	assert.Equal(t, "アイデアポケット", info.Maker)
	assert.Equal(t, "はんきゅう太郎", info.Director)
	assert.Equal(t, "ティッシュ", info.Label)
	assert.Equal(t, 118, info.Runtime)
	assert.Equal(t, "https://fourhoi.com/ipz-950/cover-n.jpg", info.CoverURL)
	assert.Equal(t, "https://fourhoi.com/ipz-950/preview.mp4", info.PreviewVideoURL)
	assert.Equal(t, "愛理は俊之と結婚し主婦として充実した毎日を送っていた。", info.Summary)
}

func TestMissAV_UsesFlareSolverrForCloudflareChallenge(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cf-Mitigated", "challenge")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(target.Close)

	flare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			URL string `json:"url"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		response := ""
		switch {
		case strings.Contains(payload.URL, "/ja/search/IPZ-950"):
			response = missAVCard("/dm102/ja/ipz-950", "IPZ-950 Solved search", "/solved-thumb.jpg")
		case strings.Contains(payload.URL, "/dm102/ja/ipz-950"):
			response = missAVDetailPage()
		default:
			t.Errorf("unexpected FlareSolverr URL: %s", payload.URL)
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"solution": map[string]any{
				"status":   http.StatusOK,
				"response": response,
			},
		}))
	}))
	t.Cleanup(flare.Close)

	m := New()
	m.Scraper = scraper.NewDefaultScraper(Name, target.URL+"/", Priority, language.Japanese)
	require.NoError(t, m.SetFlareSolverr(flare.URL+"/v1"))

	info, err := m.GetMovieInfoByID("IPZ-950")
	require.NoError(t, err)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", info.Title)
	assert.Equal(t, "https://fourhoi.com/ipz-950/cover-n.jpg", info.CoverURL)
}

func TestMissAV_DetailScopingAvoidsNavAndRelatedCards(t *testing.T) {
	m := newTestMissAV(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, missAVDetailPage())
	})
	base, _ := url.Parse(m.URL().String())
	info, err := m.parseMovieInfo(base, []byte(missAVDetailPage()), "IPZ-950", "https://missav.ws/dm102/ja/ipz-950")
	require.NoError(t, err)
	assert.Equal(t, []string{"桃乃木かな"}, []string(info.Actors))
	assert.Equal(t,
		[]string{"人妻・主婦", "単体作品", "ドラマ", "デジモ", "ハイビジョン", "独占配信"},
		[]string(info.Genres))
	assert.NotContains(t, []string(info.Genres), "VR")
	assert.NotContains(t, []string(info.Genres), "無修正リーク")
	assert.Equal(t, "愛理は俊之と結婚し主婦として充実した毎日を送っていた。", info.Summary)
	assert.Empty(t, info.PreviewImages)
	assert.Equal(t, "https://fourhoi.com/ipz-950/preview.mp4", info.PreviewVideoURL)
}

func TestMissAV_SearchRedirectsToDetailPage(t *testing.T) {
	m := newTestMissAV(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ja/search/IPZ-950", "/ja/ipz-950":
			fmt.Fprint(w, missAVDetailPage())
		default:
			http.NotFound(w, r)
		}
	})

	results, err := m.SearchMovie("IPZ-950")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "IPZ-950", results[0].ID)
	assert.Equal(t, "IPZ-950", results[0].Number)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", results[0].Title)

	info, err := m.GetMovieInfoByID("IPZ-950")
	require.NoError(t, err)
	assert.Equal(t, "IPZ-950", info.Number)
}

func TestMissAV_SearchFallsBackToVariantWhenMainMissing(t *testing.T) {
	m := newTestMissAV(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ja/search/IPZ-950":
			fmt.Fprint(w, missAVCard("/dm25/ja/ipz-950-uncensored-leak", "IPZ-950 Uncensored Leak", "https://d.surrit.com/leak/cover-t.jpg"))
		default:
			http.NotFound(w, r)
		}
	})

	results, err := m.SearchMovie("IPZ-950")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "IPZ-950", results[0].ID)
	assert.Equal(t, "Uncensored Leak", results[0].Title)
	assert.Equal(t, "https://d.surrit.com/leak/cover-n.jpg", results[0].CoverURL)
}

func TestMissAV_NotFoundAndInvalidInputs(t *testing.T) {
	m := newTestMissAV(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ja/search/NOPE-999":
			http.NotFound(w, r)
		default:
			fmt.Fprint(w, `<html><body>No results found</body></html>`)
		}
	})

	_, err := m.GetMovieInfoByID("NOPE-999")
	assert.ErrorIs(t, err, provider.ErrInfoNotFound)
	_, err = m.GetMovieInfoByURL("https://example.com/ja/ipz-950")
	assert.ErrorIs(t, err, provider.ErrInvalidURL)
	_, err = m.SearchMovie("not a valid keyword!!")
	assert.ErrorIs(t, err, provider.ErrInvalidKeyword)
	_, err = m.GetMovieInfoByID("invalid id")
	assert.ErrorIs(t, err, provider.ErrInvalidID)

	base, _ := url.Parse(m.URL().String())
	_, err = m.parseSearchResults(base, []byte(`<html><head><title>404 Not Found</title></head></html>`), m.URL().String(), "IPZ-950")
	assert.ErrorIs(t, err, provider.ErrInfoNotFound)
}

func TestMissAV_ExplicitFlareSolverrFallbackAndCache(t *testing.T) {
	var targetHits, flareHits int
	var mu sync.Mutex
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		targetHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `<html><body>正在執行安全驗證</body></html>`)
	}))
	t.Cleanup(target.Close)

	flare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Cmd           string `json:"cmd"`
			URL           string `json:"url"`
			WaitInSeconds int    `json:"waitInSeconds"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		assert.Equal(t, "request.get", payload.Cmd)
		assert.GreaterOrEqual(t, payload.WaitInSeconds, 1)
		mu.Lock()
		flareHits++
		mu.Unlock()
		response := ""
		switch {
		case strings.Contains(payload.URL, "/ja/search/IPZ-950"):
			response = missAVCard("/dm102/ja/ipz-950", "IPZ-950 Solved search", "/solved-t.jpg")
		case strings.Contains(payload.URL, "/dm102/ja/ipz-950"):
			response = missAVDetailPage()
		default:
			t.Errorf("unexpected FlareSolverr URL: %s", payload.URL)
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"solution": map[string]any{
				"url":      payload.URL,
				"status":   http.StatusOK,
				"response": response,
			},
		}))
	}))
	t.Cleanup(flare.Close)

	m := New()
	m.Scraper = scraper.NewDefaultScraper(Name, target.URL+"/", Priority, language.Japanese)
	require.NoError(t, m.SetFlareSolverr(flare.URL+"/v1"))

	info, err := m.GetMovieInfoByID("IPZ-950")
	require.NoError(t, err)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", info.Title)
	assert.Equal(t, "https://fourhoi.com/ipz-950/cover-n.jpg", info.CoverURL)

	mu.Lock()
	firstTargetHits, firstFlareHits := targetHits, flareHits
	mu.Unlock()
	require.Equal(t, 2, firstFlareHits)

	info2, err := m.GetMovieInfoByID("IPZ-950")
	require.NoError(t, err)
	assert.Equal(t, info.Title, info2.Title)
	results, err := m.SearchMovie("IPZ-950")
	require.NoError(t, err)
	require.Len(t, results, 1)
	info3, err := m.GetMovieInfoByURL(target.URL + "/dm102/ja/ipz-950")
	require.NoError(t, err)
	assert.Equal(t, info.Title, info3.Title)

	mu.Lock()
	assert.Equal(t, firstFlareHits, flareHits, "cached responses must not hit FlareSolverr again")
	assert.Equal(t, firstTargetHits, targetHits, "cached responses must not hit the target again")
	mu.Unlock()
}

func TestMissAV_GetMovieInfoByURLDirectDetail(t *testing.T) {
	var searchHits int
	m := newTestMissAV(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ja/ipz-950":
			fmt.Fprint(w, missAVDetailPage())
		case "/ja/search/IPZ-950":
			searchHits++
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	info, err := m.GetMovieInfoByURL(m.URL().String() + "ja/ipz-950")
	require.NoError(t, err)
	assert.Equal(t, "IPZ-950", info.Number)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", info.Title)
	assert.Zero(t, searchHits)
}

func TestMissAV_ParseRealProbeFixtures(t *testing.T) {
	searchBody, err := os.ReadFile("/tmp/probe/R_3.html")
	if err != nil {
		t.Skip("/tmp/probe/R_3.html is not available")
	}
	detailBody, err := os.ReadFile("/tmp/probe/R_4.html")
	if err != nil {
		t.Skip("/tmp/probe/R_4.html is not available")
	}
	m := New()
	base := m.URL()

	results, err := m.parseSearchResults(base, searchBody, "https://missav.ws/ja/search/IPZ-950", "IPZ-950")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "IPZ-950", results[0].ID)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", results[0].Title)
	assert.Equal(t, "https://missav.ws/dm102/ja/ipz-950", results[0].Homepage)
	assert.Equal(t, "https://d.surrit.com/ipz-950/cover-n.jpg", results[0].CoverURL)

	info, err := m.parseMovieInfo(base, detailBody, "IPZ-950", "https://missav.ws/dm102/ja/ipz-950")
	require.NoError(t, err)
	assert.Equal(t, "IPZ-950", info.Number)
	assert.Equal(t, "アタッカーズ全面監修 夫の目の前で犯●れて― 桃乃木かな", info.Title)
	assert.Equal(t, []string{"桃乃木かな"}, []string(info.Actors))
	assert.Equal(t,
		[]string{"人妻・主婦", "単体作品", "ドラマ", "デジモ", "ハイビジョン", "独占配信"},
		[]string(info.Genres))
	for _, menu := range []string{"VR", "無修正リーク", "女優ランキング", "ジャンル", "メーカー"} {
		assert.NotContains(t, []string(info.Genres), menu)
	}
	assert.Equal(t, "夫の目の前で犯●れて", info.Series)
	assert.Equal(t, "アイデアポケット", info.Maker)
	assert.Equal(t, "はんきゅう太郎", info.Director)
	assert.Equal(t, "ティッシュ", info.Label)
	assert.Equal(t, "2017-05-20", time.Time(info.ReleaseDate).Format("2006-01-02"))
	assert.Equal(t, 118, info.Runtime)
	assert.Equal(t, "https://d.surrit.com/ipz-950/cover-n.jpg", info.CoverURL)
	assert.Equal(t, "https://d.surrit.com/ipz-950/preview.mp4", info.PreviewVideoURL)
	assert.Contains(t, info.Summary, "愛理(桃乃木かな)は俊之と結婚し")
	assert.Empty(t, info.PreviewImages)
}
