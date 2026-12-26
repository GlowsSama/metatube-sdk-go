package engine

import (
	"testing"

	"github.com/metatube-community/metatube-sdk-go/model"
)

func TestDedupSingleNumberProviderResults(t *testing.T) {
	live := &model.MovieSearchResult{Provider: "JavArchive", ID: "351855-fhd-ipx-001", Number: "IPX-001"}
	cached := &model.MovieSearchResult{Provider: "JavArchive", ID: "351003-long-slug", Number: "ipx001"}
	other := &model.MovieSearchResult{Provider: "JavArchive", ID: "other-1", Number: "IPX-002"}

	got := dedupSingleNumberProviderResults("JavArchive", []*model.MovieSearchResult{live, cached, other})
	if len(got) != 2 || got[0].ID != "351855-fhd-ipx-001" {
		t.Fatalf("unexpected dedup result: %+v", got)
	}
	// Other providers keep original slice untouched
	otherSlice := []*model.MovieSearchResult{live, cached}
	if len(dedupSingleNumberProviderResults("JavBus", otherSlice)) != 2 {
		t.Fatal("non-target provider must not be deduplicated here")
	}
}

func TestHasControlKeyword(t *testing.T) {
	if !hasControlKeyword("\x00") || !hasControlKeyword("ab\x00cd") {
		t.Fatal("control char must be rejected")
	}
	if hasControlKeyword("IPX-001") {
		t.Fatal("normal keyword must pass")
	}
}
