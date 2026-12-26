package model

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestMovieInfoMarshalJSONReleaseDate(t *testing.T) {
	base := MovieInfo{
		ID:             "1",
		Number:         "TEST-001",
		Title:          "タイトル",
		Provider:       "TEST",
		Homepage:       "https://example.test/1",
		CoverURL:       "https://example.test/cover.jpg",
		Actors:         pq.StringArray{"Actor"},
		Genres:         pq.StringArray{"Genre"},
		GenresRaw:      pq.StringArray{"raw"},
		GenresUnmapped: []string{"unmapped"},
		TimeTracker: TimeTracker{
			CreatedAt: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC),
			UpdatedAt: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC),
		},
	}

	t.Run("zero date becomes null", func(t *testing.T) {
		raw, err := json.Marshal(&base)
		require.NoError(t, err)
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &obj))
		assert.Equal(t, "null", string(obj["release_date"]))
		assert.Equal(t, `"TEST-001"`, string(obj["number"]))
		_, hasRaw := obj["GenresRaw"]
		assert.False(t, hasRaw)
		_, hasTracker := obj["TimeTracker"]
		assert.False(t, hasTracker)
		assert.Equal(t, `["unmapped"]`, string(obj["genres_unmapped"]))
	})

	t.Run("non-zero date keeps datatypes.Date format", func(t *testing.T) {
		date := time.Date(2022, 4, 19, 0, 0, 0, 0, time.UTC)
		base.ReleaseDate = datatypes.Date(date)
		raw, err := json.Marshal(&base)
		require.NoError(t, err)
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &obj))
		var got time.Time
		require.NoError(t, json.Unmarshal(obj["release_date"], &got))
		assert.True(t, got.Equal(date))
		assert.NotEqual(t, "null", string(obj["release_date"]))
	})
}

func TestMovieSearchResultMarshalJSONReleaseDate(t *testing.T) {
	result := MovieSearchResult{
		ID:       "1",
		Number:   "TEST-001",
		Title:    "タイトル",
		Provider: "TEST",
		Homepage: "https://example.test/1",
	}
	raw, err := json.Marshal(&result)
	require.NoError(t, err)
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &obj))
	assert.Equal(t, "null", string(obj["release_date"]))
	_, hasTracker := obj["TimeTracker"]
	assert.False(t, hasTracker)

	result.ReleaseDate = datatypes.Date(time.Date(2017, 5, 20, 0, 0, 0, 0, time.UTC))
	raw, err = json.Marshal(result)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &obj))
	assert.NotEqual(t, "null", string(obj["release_date"]))
	assert.Contains(t, string(obj["release_date"]), "2017-05-20")
}
