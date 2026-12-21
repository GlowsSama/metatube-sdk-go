package genre

import (
	"slices"
	"testing"
)

func TestNormalise(t *testing.T) {
	cases := map[string]string{
		" 3P ":        "3p",
		"３Ｐ":          "3p",
		" Big  Tits ": "big tits",
		"顏射":          "顏射",
	}
	for raw, want := range cases {
		if got := Normalise(raw); got != want {
			t.Errorf("Normalise(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		kind Kind
	}{
		{"3P", "3P多人", KindContent},
		{"３Ｐ", "3P多人", KindContent},
		{"Threesome", "3P多人", KindContent},
		{"兩女一男", "3P多人", KindContent},
		{"多P", "多人", KindContent},
		{"乱交", "多人", KindContent},
		{"輪姦", "多人", KindContent},
		{"顏射", "颜射", KindContent},
		{"颜射", "颜射", KindContent},
		{"Facial", "颜射", KindContent},
		{"中出し", "中出内射", KindContent},
		{"數位馬賽克", "有码", KindContent},
		{"單體作品", "", KindNonContent},
		{"4K", "4K", KindContent},
		{"无码", "", KindNonContent},
		{"人妻・主婦", "人妻", KindContent},
		{"MarriedWoman", "人妻", KindContent},
		{"ハイビジョン", "", KindNonContent},
		{"Solowork", "", KindNonContent},
		{"DigitalMosaic", "有码", KindContent},
		{"3人以上", "", KindUnmapped},
		{"不存在的标签", "", KindUnmapped},
	}
	for _, c := range cases {
		got, kind := Resolve(c.raw)
		if got != c.want || kind != c.kind {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", c.raw, got, kind, c.want, c.kind)
		}
	}
}

func TestMapGenres(t *testing.T) {
	tags, unmapped := MapGenres([]string{
		"3P", "Threesome", "３Ｐ", // 同一标签去重
		"多P",
		"數位馬賽克", // 非内容，静默排除
		"3人以上",  // 未收录
		"3人以上",  // 未收录去重
		"",      // 空值忽略
	})
	wantTags := []string{"3P多人", "多人", "有码"}
	if !slices.Equal(tags, wantTags) {
		t.Errorf("tags = %v, want %v", tags, wantTags)
	}
	if !slices.Equal(unmapped, []string{"3人以上"}) {
		t.Errorf("unmapped = %v, want [3人以上]", unmapped)
	}
}

func TestMapGenresEmpty(t *testing.T) {
	tags, unmapped := MapGenres(nil)
	if len(tags) != 0 || len(unmapped) != 0 {
		t.Errorf("MapGenres(nil) = (%v, %v), want empty", tags, unmapped)
	}
}

func TestCanonicalVocabulary(t *testing.T) {
	tags := CanonicalTags()
	if len(tags) != 174 {
		t.Errorf("CanonicalTags() = %d tags, want 174", len(tags))
	}
	if got := Category("3P多人"); got != "position" {
		t.Errorf("Category(3P多人) = %q, want position", got)
	}
	if got := Category("巨乳"); got != "appearance" {
		t.Errorf("Category(巨乳) = %q, want appearance", got)
	}
	if got := Category("不存在"); got != "" {
		t.Errorf("Category(不存在) = %q, want empty", got)
	}
	// 每个规范标签都必须在内容表里可达
	reachable := map[string]bool{}
	for _, tag := range contentGenres {
		reachable[tag] = true
	}
	for _, tag := range tags {
		if !reachable[tag] {
			t.Errorf("canonical tag %q has no source term", tag)
		}
	}
}
