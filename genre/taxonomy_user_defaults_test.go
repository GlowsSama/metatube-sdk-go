package genre

import "testing"

// TestUserDefaultGenres20261227 锁定 2026-12-27 用户确认为默认方案的 112 条静态映射/忽略。
func TestUserDefaultGenres20261227(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		kind Kind
	}{
		{"20代", "", KindNonContent},
		{"30代", "", KindNonContent},
		{"3d", "", KindNonContent},
		{"3p 乱交", "群P", KindContent},
		{"3p, 4p", "群P", KindContent},
		{"4k動画", "", KindNonContent},
		{"av女优片", "", KindNonContent},
		{"beautiful girl movie", "高颜值", KindContent},
		{"c109", "", KindNonContent},
		{"cosplayer", "角色扮演", KindContent},
		{"cuckold", "NTR", KindContent},
		{"hd高画质", "", KindNonContent},
		{"ltxクラック", "", KindNonContent},
		{"luna", "", KindNonContent},
		{"nasty, hardcore", "", KindNonContent},
		{"ol・お姉さん", "御姐", KindContent},
		{"sone", "", KindNonContent},
		{"ssis", "", KindNonContent},
		{"vol,2", "", KindNonContent},
		{"いたずら", "恶作剧", KindContent},
		{"お兄ちゃんはおしまい!", "", KindNonContent},
		{"かわいい", "高颜值", KindContent},
		{"どっきり", "恶作剧", KindContent},
		{"ひょこ", "", KindNonContent},
		{"アイデアポケットキャンペーン対象", "", KindNonContent},
		{"アジアンハードコア", "", KindNonContent},
		{"イラスト", "", KindNonContent},
		{"ウンコ", "排泄", KindContent},
		{"エビぞり", "", KindNonContent},
		{"オリジナル", "", KindNonContent},
		{"グラビア", "写真映像", KindContent},
		{"コスバニア", "", KindNonContent},
		{"コスプレイヤー", "角色扮演", KindContent},
		{"コスプレ初心者", "角色扮演", KindContent},
		{"ゴールド認定", "", KindNonContent},
		{"シルバニア", "", KindNonContent},
		{"ツルペタ", "贫乳", KindContent},
		{"ドスケベ", "痴女", KindContent},
		{"パンスト・網タイ", "丝袜", KindContent},
		{"ファン", "", KindNonContent},
		{"ファン感謝・訪問", "", KindNonContent},
		{"プレゼント付き商品", "", KindNonContent},
		{"ポッチャリ", "", KindNonContent},
		{"ワンナイト", "", KindNonContent},
		{"一本糞", "排泄", KindContent},
		{"中文", "", KindNonContent},
		{"主婦", "熟女", KindContent},
		{"人妻・熟女", "熟女", KindContent},
		{"人妻熟女", "熟女", KindContent},
		{"低画質", "", KindNonContent},
		{"個人撮影", "素人", KindContent},
		{"個撮", "素人", KindContent},
		{"写真", "写真映像", KindContent},
		{"写真プラン", "写真映像", KindContent},
		{"剛毛", "", KindNonContent},
		{"創作コスプレ", "角色扮演", KindContent},
		{"单人", "", KindNonContent},
		{"可愛い", "高颜值", KindContent},
		{"大便", "排泄", KindContent},
		{"大学生", "学生", KindContent},
		{"夫婦", "", KindNonContent},
		{"女性向け", "", KindNonContent},
		{"妊娠", "", KindNonContent},
		{"妊娠検査薬", "", KindNonContent},
		{"孕ませ", "中出内射", KindContent},
		{"学生妹", "学生", KindContent},
		{"学生風", "学生", KindContent},
		{"実写(写真・映像)", "", KindNonContent},
		{"寝取リ・寝取ラレ・ntr", "NTR", KindContent},
		{"小説", "", KindNonContent},
		{"尻", "美臀", KindContent},
		{"微乳・貧乳", "贫乳", KindContent},
		{"性転換・女体化", "", KindNonContent},
		{"抜ける", "", KindNonContent},
		{"换妻", "NTR", KindContent},
		{"日本男児vs", "", KindNonContent},
		{"本編", "", KindNonContent},
		{"李蓉蓉", "", KindNonContent},
		{"欲求不満", "", KindNonContent},
		{"正常位", "", KindNonContent},
		{"母乳", "", KindNonContent},
		{"汁", "", KindNonContent},
		{"汚いアナル", "", KindNonContent},
		{"淫乱", "痴女", KindContent},
		{"淫乱・过激系", "痴女", KindContent},
		{"清楚", "高颜值", KindContent},
		{"漫画", "", KindNonContent},
		{"潮吹キ", "潮吹", KindContent},
		{"無", "", KindNonContent},
		{"熟女/人妻", "熟女", KindContent},
		{"爱美臀", "美臀", KindContent},
		{"田舎", "", KindNonContent},
		{"男性向け", "", KindNonContent},
		{"白丝", "丝袜", KindContent},
		{"盗撮風", "偷拍偷窥", KindContent},
		{"種付け", "中出内射", KindContent},
		{"素股", "素股", KindContent},
		{"綺麗系", "高颜值", KindContent},
		{"绿帽", "NTR", KindContent},
		{"美人", "高颜值", KindContent},
		{"美腳", "美腿", KindContent},
		{"自拍", "素人", KindContent},
		{"艾悠", "", KindNonContent},
		{"触手", "", KindNonContent},
		{"貫通", "", KindNonContent},
		{"過去1", "", KindNonContent},
		{"都会のお姉さん", "御姐", KindContent},
		{"配信停止動画", "", KindNonContent},
		{"金8オリジナル", "", KindNonContent},
		{"隠し撮り", "偷拍偷窥", KindContent},
		{"音声作品・asmr", "", KindNonContent},
		{"黒スト", "丝袜", KindContent},
	}
	for _, c := range cases {
		if got, kind := Resolve(c.raw); got != c.want || kind != c.kind {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", c.raw, got, kind, c.want, c.kind)
		}
		// 大小写/全半角/前后空白归一后结果一致
		if got, kind := Resolve("  " + c.raw + " "); got != c.want || kind != c.kind {
			t.Errorf("Resolve with padding %q = (%q, %v), want (%q, %v)", c.raw, got, kind, c.want, c.kind)
		}
	}
}

// TestUserDefaultGenresBatch2_20261227 锁定第二批 20 条用户指定默认映射（含 低身長・小柄・ロリ -> 萝莉）。
func TestUserDefaultGenresBatch2_20261227(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		kind Kind
	}{
		{"breasts", "美乳", KindContent},
		{"ffm", "群P", KindContent},
		{"t-バック", "情趣内衣", KindContent},
		{"アヘ顔", "高潮", KindContent},
		{"オホ声", "呻吟", KindContent},
		{"オムニバス・総集編", "合集", KindContent},
		{"ケモ耳", "角色扮演", KindContent},
		{"チラリズム", "走光", KindContent},
		{"マゾ", "调教", KindContent},
		{"乳首", "恋乳", KindContent},
		{"低身長・小柄・ロリ", "萝莉", KindContent},
		{"口・舌・唾液", "接吻", KindContent},
		{"学園", "教室学校", KindContent},
		{"尿道口異物挿れ", "性玩具", KindContent},
		{"强迫口交", "口交", KindContent},
		{"指姦", "手交", KindContent},
		{"痙攣イキ", "高潮", KindContent},
		{"電気ドリル中出し掻き回し", "中出内射", KindContent},
		{"青姦", "户外", KindContent},
		{"風俗嬢", "风俗女郎", KindContent},
	}
	for _, c := range cases {
		if got, kind := Resolve(c.raw); got != c.want || kind != c.kind {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", c.raw, got, kind, c.want, c.kind)
		}
	}
}
