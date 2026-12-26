package engine

import "testing"

func TestGetMovieProviderByURLLooseHost(t *testing.T) {
	e := New(nil)
	cases := map[string]string{
		"https://aventertainments.com/dvd/detail?pro=161989&lang=2&cat=29":   "AVE",
		"https://www.aventertainments.com/dvd/detail?pro=161989&lang=2":      "AVE",
		"https://sod.co.jp/agecheck/?next=/":                                 "SOD",
		"https://www.sod.co.jp/newreleases/?release_date=20261222#START-695": "SOD",
		"https://javlibrary.com/ja/javli1abc.html":                           "JavLibrary",
		"https://www.javlibrary.com/ja/main.php":                             "JavLibrary",
		"https://heyzo.com/movie/0841":                                       "HEYZO",
		"https://www.heyzo.com/movie/0841":                                   "HEYZO",
		"https://duga.jp/ppv/glory-4262/":                                    "DUGA",
		"https://fc2db.net/work/2812904/":                                    "FC2DB",
		"https://fc2cmadb.com/articles/2812904":                              "FC2CMADB",
		"https://fc2hub.net/fc2ppv-4979341-some-title/":                      "FC2HUB",
	}
	for raw, want := range cases {
		p, err := e.GetMovieProviderByURL(raw)
		if err != nil {
			t.Errorf("GetMovieProviderByURL(%q) error: %v", raw, err)
			continue
		}
		if p.Name() != want {
			t.Errorf("GetMovieProviderByURL(%q) provider = %s, want %s", raw, p.Name(), want)
		}
	}
}
