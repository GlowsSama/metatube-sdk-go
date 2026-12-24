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
	if len(tags) != 181 {
		t.Errorf("CanonicalTags() = %d tags, want 181", len(tags))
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
	if got := Category("地下室"); got != "scene" {
		t.Errorf("Category(地下室) = %q, want scene", got)
	}
	if got := Category("牛仔裤"); got != "appearance" {
		t.Errorf("Category(牛仔裤) = %q, want appearance", got)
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

// TestProviderGenreSamples 各 provider 的常见流派写法（取自 provider 测试样本）都应投到规范词表，
// 只有确实没有对应标签的少数原文会落到未收录。
func TestProviderGenreSamples(t *testing.T) {
	samples := []string{
		// javbus / javlibrary / avsox
		"巨乳", "中出し", "単体作品", "ハイビジョン", "人妻", "調教",
		// javverse / avmoo
		"人妻・主婦", "ドラマ", "デジモ", "独占配信",
		// manko
		"Solowork", "Married Woman", "Training", "Rape", "Drama", "Digital Mosaic",
		// av123 / 7mmtv / avfan
		"イラマチオ", "淫乱・ハード系", "4K", "SNOS",
		// javdb
		"3P", "多P", "顏射", "數位馬賽克", "潮吹", "騎乗位",
	}
	tags, unmapped := MapGenres(samples)
	wantTags := []string{
		"巨乳", "中出内射", "人妻", "调教", "剧情", "有码", "强制剧情",
		"深喉", "痴女", "4K", "3P多人", "多人", "颜射", "潮吹", "骑乘",
	}
	if !slices.Equal(tags, wantTags) {
		t.Errorf("tags = %v, want %v", tags, wantTags)
	}
	if !slices.Equal(unmapped, []string{"SNOS"}) {
		t.Errorf("unmapped = %v, want [SNOS]", unmapped)
	}
}

func TestMGSJapaneseGenreMappings(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		kind Kind
	}{
		{"スレンダー", "苗条", KindContent},
		{"細身・スレンダー", "苗条", KindContent},
		{"ギリモザ", "薄码", KindContent},
		{"辱め", "羞耻", KindContent},
		{"輪姦中出し", "中出内射", KindContent},
		{"3P～複数プレイ", "3P多人", KindContent},
		{"オモチャ・異物挿入", "性玩具", KindContent},
		{"アイドル・芸能人", "偶像艺人", KindContent},
		{"パンスト・タイツ", "丝袜", KindContent},
		{"クスコ膣内見せ", "局部特写", KindContent},
		{"美肌・美白", "白皙", KindContent},
		{"アナルマンコ同時挿入", "双洞齐插", KindContent},
		{"黒人男優", "黑人", KindContent},
		{"4K・HD", "4K", KindContent},
		{"フルハイビジョン(FHD)", "", KindNonContent},
		{"★週間ランク1位獲得作品", "", KindNonContent},
		{"キャットウォーク (BLU-RAY) $13.50", "", KindNonContent},
		{"尻フェチ", "美臀", KindContent},
		{"~の目の前で", "绿帽NTR", KindContent},
		{"モニタープレイ", "偷拍偷窥", KindContent},
		{"ウェット&メッシー", "油压", KindContent},
		{"座位", "骑乘", KindContent},
		{"癒し系", "高颜值", KindContent},
		{"フェチ", "恋物癖", KindContent},
		{"その他フェチ", "恋物癖", KindContent},
		{"地下室", "地下室", KindContent},
		{"トイレ", "厕所", KindContent},
		{"トイレ内", "厕所内", KindContent},
		{"和室・畳部屋", "和室", KindContent},
		{"ソファ", "沙发", KindContent},
		{"鏡", "镜子", KindContent},
		{"ジーンズ", "牛仔裤", KindContent},
		{"素股", "", KindUnmapped},
		{"孕ませ", "", KindUnmapped},
	}
	for _, c := range cases {
		got, kind := Resolve(c.raw)
		if got != c.want || kind != c.kind {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", c.raw, got, kind, c.want, c.kind)
		}
	}
}

func TestDecisionsOverrideStaticTables(t *testing.T) {
	decisions := map[string]string{
		Normalise("SNOS"):   "剧情",
		Normalise("巨乳"):     "", // 判为非内容
		Normalise("新写法XYZ"): "多人",
	}
	tags, unmapped := MapGenresWithDecisions([]string{"SNOS", "巨乳", "新写法XYZ", "3P"}, decisions)
	if !slices.Equal(tags, []string{"剧情", "多人", "3P多人"}) {
		t.Errorf("tags = %v", tags)
	}
	if len(unmapped) != 0 {
		t.Errorf("unmapped = %v, want empty", unmapped)
	}
}
