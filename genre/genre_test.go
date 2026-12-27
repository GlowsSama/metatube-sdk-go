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
		{"3P", "群P", KindContent},
		{"３Ｐ", "群P", KindContent},
		{"Threesome", "群P", KindContent},
		{"兩女一男", "群P", KindContent},
		{"多P", "群P", KindContent},
		{"乱交", "群P", KindContent},
		{"輪姦", "群P", KindContent},
		{"顏射", "颜射", KindContent},
		{"颜射", "颜射", KindContent},
		{"Facial", "颜射", KindContent},
		{"中出し", "中出内射", KindContent},
		{"數位馬賽克", "", KindNonContent},
		{"單體作品", "", KindNonContent},
		{"4K", "", KindNonContent},
		{"无码", "", KindNonContent},
		{"人妻・主婦", "人妻", KindContent},
		{"MarriedWoman", "人妻", KindContent},
		{"ハイビジョン", "", KindNonContent},
		{"Solowork", "", KindNonContent},
		{"DigitalMosaic", "", KindNonContent},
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
		"數位馬賽克", // 已移除的码制标签，静默排除
		"3人以上",  // 未收录
		"3人以上",  // 未收录去重
		"",      // 空值忽略
	})
	wantTags := []string{"群P"}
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
	if len(tags) != 176 {
		t.Errorf("CanonicalTags() = %d tags, want 176", len(tags))
	}
	if got := Category("群P"); got != "position" {
		t.Errorf("Category(群P) = %q, want position", got)
	}
	if got := Category("NTR"); got != "story" {
		t.Errorf("Category(NTR) = %q, want story", got)
	}
	if got := Category("催眠"); got != "story" {
		t.Errorf("Category(催眠) = %q, want story", got)
	}
	if got := Category("初拍"); got != "meta" {
		t.Errorf("Category(初拍) = %q, want meta", got)
	}
	if got := Category("淫语"); got != "story" {
		t.Errorf("Category(淫语) = %q, want story", got)
	}
	if got := Category("恋足"); got != "story" {
		t.Errorf("Category(恋足) = %q, want story", got)
	}
	if got := Category("户外露出"); got != "story" {
		t.Errorf("Category(户外露出) = %q, want story", got)
	}
	if got := Category("痴汉"); got != "role" {
		t.Errorf("Category(痴汉) = %q, want role", got)
	}
	if got := Category("傲娇"); got != "role" {
		t.Errorf("Category(傲娇) = %q, want role", got)
	}
	if got := Category("百合"); got != "relationship" {
		t.Errorf("Category(百合) = %q, want relationship", got)
	}
	if got := Category("厕所"); got != "scene" {
		t.Errorf("Category(厕所) = %q, want scene", got)
	}
	for _, removed := range []string{"4K", "薄码", "有码", "3P多人", "多人", "厕所内", "绿帽NTR", "催眠剧情"} {
		if got := Category(removed); got != "" {
			t.Errorf("Category(%s) = %q, want empty", removed, got)
		}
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
		"巨乳", "中出内射", "人妻", "调教", "剧情", "强制",
		"深喉", "痴女", "群P", "颜射", "潮吹", "骑乘",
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
		{"ギリモザ", "", KindNonContent},
		{"辱め", "羞耻", KindContent},
		{"輪姦中出し", "中出内射", KindContent},
		{"3P～複数プレイ", "群P", KindContent},
		{"オモチャ・異物挿入", "性玩具", KindContent},
		{"アイドル・芸能人", "偶像艺人", KindContent},
		{"パンスト・タイツ", "丝袜", KindContent},
		{"クスコ膣内見せ", "局部特写", KindContent},
		{"美肌・美白", "白皙", KindContent},
		{"アナルマンコ同時挿入", "双洞齐插", KindContent},
		{"黒人男優", "黑人", KindContent},
		{"4K・HD", "", KindNonContent},
		{"フルハイビジョン(FHD)", "", KindNonContent},
		{"★週間ランク1位獲得作品", "", KindNonContent},
		{"キャットウォーク (BLU-RAY) $13.50", "", KindNonContent},
		{"尻フェチ", "美臀", KindContent},
		{"~の目の前で", "NTR", KindContent},
		{"モニタープレイ", "偷拍偷窥", KindContent},
		{"ウェット&メッシー", "油压", KindContent},
		{"座位", "骑乘", KindContent},
		{"癒し系", "高颜值", KindContent},
		{"フェチ", "恋物癖", KindContent},
		{"その他フェチ", "恋物癖", KindContent},
		{"地下室", "地下室", KindContent},
		{"トイレ", "厕所", KindContent},
		{"トイレ内", "厕所", KindContent},
		{"和室・畳部屋", "和室", KindContent},
		{"ソファ", "沙发", KindContent},
		{"鏡", "镜子", KindContent},
		{"ジーンズ", "牛仔裤", KindContent},
		{"催眠剧情", "催眠", KindContent},
		{"科幻剧情", "科幻", KindContent},
		{"强制剧情", "强制", KindContent},
		{"妄想剧情", "妄想", KindContent},
		{"性骚扰剧情", "性骚扰", KindContent},
		{"绿帽NTR", "NTR", KindContent},
		{"多人", "群P", KindContent},
		{"3P多人", "群P", KindContent},
		{"厕所内", "厕所", KindContent},
		{"有码", "", KindNonContent},
		{"薄码", "", KindNonContent},
		{"素股", "素股", KindContent},
		{"孕ませ", "中出内射", KindContent},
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
		Normalise("新写法XYZ"): "群P",
	}
	tags, unmapped := MapGenresWithDecisions([]string{"SNOS", "巨乳", "新写法XYZ", "3P"}, decisions)
	if !slices.Equal(tags, []string{"剧情", "群P"}) {
		t.Errorf("tags = %v", tags)
	}
	if len(unmapped) != 0 {
		t.Errorf("unmapped = %v, want empty", unmapped)
	}
}

func TestCanonicalTagsAreIdempotentAndCollectionsIgnored(t *testing.T) {
	canonicals := []string{"兔女郎", "女医生", "紧身衣", "萝莉", "裸体围裙", "赛车女郎", "饮尿", "M字开腿", "NTR", "OL制服", "VR"}
	for _, raw := range canonicals {
		got, kind := Resolve(raw)
		if kind != KindContent || got != raw {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", raw, got, kind, raw, KindContent)
		}
	}
	for _, raw := range []string{"精选合集", "精選合集"} {
		if got, kind := Resolve(raw); kind != KindNonContent {
			t.Errorf("Resolve(%q) = (%q, %v), want non-content", raw, got, kind)
		}
	}
}
