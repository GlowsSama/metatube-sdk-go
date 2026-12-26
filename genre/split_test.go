package genre

import "testing"

func TestSplitConcatenatedGenres(t *testing.T) {
	got := SplitConcatenatedGenres("単体作品お嬢様ハメ撮りデビュー作品顔射スレンダーデジモ")
	want := []string{"単体作品", "お嬢様", "ハメ撮り", "デビュー作品", "顔射", "スレンダー", "デジモ"}
	if len(got) != len(want) {
		t.Fatalf("got %v (%d), want %v (%d)", got, len(got), want, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("index %d: got %q want %q (all=%v)", i, got[i], want[i], got)
		}
	}
	// Single unknown Japanese genre passes through unchanged
	if single := SplitConcatenatedGenres("未知の特殊プレイ"); len(single) != 1 || single[0] != "未知の特殊プレイ" {
		t.Fatalf("unexpected single passthrough: %v", single)
	}
}
