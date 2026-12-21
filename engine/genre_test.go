package engine

import (
	"testing"

	"github.com/lib/pq"
	"gorm.io/gorm/logger"

	"github.com/metatube-community/metatube-sdk-go/database"
	"github.com/metatube-community/metatube-sdk-go/model"
)

func newGenreTestEngine(t *testing.T) *Engine {
	t.Helper()
	db, err := database.Open(&database.Config{
		DSN:                  "file:engine-genre-test?mode=memory&cache=shared",
		DisableAutomaticPing: true,
		LogLevel:             logger.Silent,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	e := New(db)
	if err := e.DBAutoMigrate(true); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return e
}

func TestNormalizeMovieGenresAndDecisions(t *testing.T) {
	e := newGenreTestEngine(t)

	info := &model.MovieInfo{
		ID: "1", Number: "ABC-001", Title: "t", Provider: "javdb",
		Homepage: "https://example.com/1", CoverURL: "https://example.com/c.jpg",
		Genres: pq.StringArray{"3P", "單體作品", "3人以上"},
	}
	e.normalizeMovieGenres(info)
	if got := []string(info.Genres); len(got) != 1 || got[0] != "3P多人" {
		t.Fatalf("genres = %v, want [3P多人]", got)
	}
	if got := info.GenresUnmapped; len(got) != 1 || got[0] != "3人以上" {
		t.Fatalf("unmapped = %v, want [3人以上]", got)
	}

	// 未收录原文进表
	unmapped, err := e.ListGenreUnmapped()
	if err != nil {
		t.Fatalf("list unmapped: %v", err)
	}
	if len(unmapped) != 1 || unmapped[0].SourceGenre != "3人以上" || unmapped[0].Count != 1 {
		t.Fatalf("unmapped rows = %+v", unmapped)
	}

	// 用户决定：3人以上 -> 多人
	if _, err := e.SetGenreDecision("3人以上", "多人"); err != nil {
		t.Fatalf("set decision: %v", err)
	}
	// 决定必须落在规范词表里
	if _, err := e.SetGenreDecision("3人以上", "不存在的标签"); err == nil {
		t.Fatalf("expected unknown tag error")
	}

	info2 := &model.MovieInfo{
		ID: "2", Number: "ABC-002", Title: "t2", Provider: "javdb",
		Homepage: "https://example.com/2", CoverURL: "https://example.com/c2.jpg",
		Genres: pq.StringArray{"3P", "3人以上"},
	}
	e.normalizeMovieGenres(info2)
	if got := []string(info2.Genres); len(got) != 2 || got[0] != "3P多人" || got[1] != "多人" {
		t.Fatalf("genres = %v, want [3P多人 多人]", got)
	}
	if len(info2.GenresUnmapped) != 0 {
		t.Fatalf("unmapped = %v, want empty", info2.GenresUnmapped)
	}

	// 统计
	if err := e.db.Create(&model.MovieInfo{
		ID: "1", Number: "ABC-001", Title: "t", Provider: "javdb",
		Homepage: "https://example.com/1", CoverURL: "https://example.com/c.jpg",
		Genres: pq.StringArray{"3P多人"},
	}).Error; err != nil {
		t.Fatalf("seed movie: %v", err)
	}
	stats, err := e.GenreStats()
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	counts := map[string]int{}
	for _, s := range stats {
		counts[s.Name] = s.Count
	}
	if counts["3P多人"] != 1 {
		t.Fatalf("3P多人 count = %d, want 1", counts["3P多人"])
	}

	// 删除决定后回到静态表结果
	if err := e.DeleteGenreDecision("3人以上"); err != nil {
		t.Fatalf("delete decision: %v", err)
	}
	info3 := &model.MovieInfo{
		ID: "3", Number: "ABC-003", Title: "t3", Provider: "javdb",
		Homepage: "https://example.com/3", CoverURL: "https://example.com/c3.jpg",
		Genres: pq.StringArray{"3人以上"},
	}
	e.normalizeMovieGenres(info3)
	if len(info3.Genres) != 0 || len(info3.GenresUnmapped) != 1 {
		t.Fatalf("after delete: genres=%v unmapped=%v", info3.Genres, info3.GenresUnmapped)
	}
}
