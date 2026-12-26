package fanza

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metatube-community/metatube-sdk-go/model"
)

func TestFANZA_FilterSearchResultsDeduplicatesByNumberKeepingFirst(t *testing.T) {
	results := []*model.MovieSearchResult{
		{ID: "ipx00001", Number: "IPX-001", Title: "Official first", Provider: Name, Homepage: baseURL + "digital/videoa/-/detail/=/cid=ipx00001/"},
		{ID: "ipx001", Number: "IPX-001", Title: "Duplicate second", Provider: Name, Homepage: baseURL + "digital/videoa/-/detail/=/cid=ipx001/"},
	}
	got := New().filterSearchResults(results, "IPX-001")
	require.Len(t, got, 1)
	assert.Equal(t, "ipx00001", got[0].ID)

	abp := []*model.MovieSearchResult{
		{ID: "118abp177", Number: "ABP-177", Title: "ABP", Provider: Name},
		{ID: "118abp177dod", Number: "ABP-177", Title: "ABP (DOD)", Provider: Name},
	}
	gotABP := New().filterSearchResults(abp, "ABP-177")
	require.Len(t, gotABP, 1)
	assert.Equal(t, "118abp177", gotABP[0].ID)
}
