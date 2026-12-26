package engine

import (
	"testing"

	"github.com/lib/pq"
	"gorm.io/gorm/logger"

	"github.com/metatube-community/metatube-sdk-go/database"
	"github.com/metatube-community/metatube-sdk-go/model"
)

func newGenreTestEngine(t *testing.T, name string) *Engine {
	t.Helper()
	db, err := database.Open(&database.Config{
		DSN:                  "file:" + name + "?mode=memory&cache=shared",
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
	e := newGenreTestEngine(t, "engine-genre-test")

	info := &model.MovieInfo{
		ID: "1", Number: "ABC-001", Title: "t", Provider: "javdb",
		Homepage: "https://example.com/1", CoverURL: "https://example.com/c.jpg",
		Genres: pq.StringArray{"3P", "單體作品", "3人以上"},
	}
	e.normalizeMovieGenres(info)
	if got := []string(info.Genres); len(got) != 1 || got[0] != "群P" {
		t.Fatalf("genres = %v, want [群P]", got)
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
	if _, err := e.SetGenreDecision("3人以上", "群P"); err != nil {
		t.Fatalf("set decision: %v", err)
	}
	// 自定义标签（不在内置词表里）也允许
	if _, err := e.SetGenreDecision("3人以上", "出道作"); err != nil {
		t.Fatalf("custom tag should be allowed: %v", err)
	}
	custom, err := e.CustomGenreStats()
	if err != nil || len(custom) != 1 || custom[0].Name != "出道作" {
		t.Fatalf("custom stats = %v, err = %v", custom, err)
	}
	// 改回内置标签
	if _, err := e.SetGenreDecision("3人以上", "群P"); err != nil {
		t.Fatalf("set decision: %v", err)
	}

	info2 := &model.MovieInfo{
		ID: "2", Number: "ABC-002", Title: "t2", Provider: "javdb",
		Homepage: "https://example.com/2", CoverURL: "https://example.com/c2.jpg",
		Genres: pq.StringArray{"3P", "3人以上"},
	}
	e.normalizeMovieGenres(info2)
	if got := []string(info2.Genres); len(got) != 1 || got[0] != "群P" {
		t.Fatalf("genres = %v, want [群P]", got)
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
	if counts["群P"] != 1 {
		t.Fatalf("群P count = %d, want 1", counts["群P"])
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

func TestGenreDecisionAppliesToCachedRows(t *testing.T) {
	e := newGenreTestEngine(t, "engine-genre-cache-test")

	// 模拟库里已缓存的一行：投影过的 Genres + 原始 GenresRaw
	row := &model.MovieInfo{
		ID: "1", Number: "XYZ-001", Title: "t", Provider: "javdb",
		Homepage: "https://example.com/1", CoverURL: "https://example.com/c.jpg",
		Genres:    pq.StringArray{"高颜值", "骑乘"},
		GenresRaw: pq.StringArray{"美少女", "女上位", "パイパン"},
	}
	if err := e.db.Create(row).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	// 用户决定：パイパン -> 白虎
	if _, err := e.SetGenreDecision("パイパン", "白虎"); err != nil {
		t.Fatalf("set decision: %v", err)
	}

	// 从库里读回再投影，决定必须生效（旧的 Genres 是投影过的，不能直接当原始值用）
	cached := &model.MovieInfo{}
	if err := e.db.Where("id = ? AND provider = ?", "1", "javdb").First(cached).Error; err != nil {
		t.Fatalf("load: %v", err)
	}
	e.normalizeMovieGenres(cached)
	if got := []string(cached.Genres); len(got) != 3 || got[0] != "高颜值" || got[1] != "骑乘" || got[2] != "白虎" {
		t.Fatalf("genres = %v, want [高颜值 骑乘 白虎]", got)
	}
	if len(cached.GenresUnmapped) != 0 {
		t.Fatalf("unmapped = %v, want empty", cached.GenresUnmapped)
	}
}

func TestUnmappedListDropsCoveredTerms(t *testing.T) {
	e := newGenreTestEngine(t, "engine-genre-unmapped-test")

	info := &model.MovieInfo{
		ID: "1", Number: "U-001", Title: "t", Provider: "javdb",
		Homepage: "https://example.com/u1", CoverURL: "https://example.com/u1.jpg",
		Genres: pq.StringArray{"3人以上"},
	}
	e.normalizeMovieGenres(info)
	if err := e.db.Create(info).Error; err != nil {
		t.Fatalf("seed movie: %v", err)
	}
	rows, err := e.ListGenreUnmapped()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, err = %v", rows, err)
	}

	// 用户决定收录后，未收录列表不再返回该词
	if _, err := e.SetGenreDecision("3人以上", "群P"); err != nil {
		t.Fatalf("set decision: %v", err)
	}
	rows, err = e.ListGenreUnmapped()
	if err != nil || len(rows) != 0 {
		t.Fatalf("after decision rows = %v, err = %v", rows, err)
	}

	// 删除决定后该词回到未收录列表
	if err := e.DeleteGenreDecision("3人以上"); err != nil {
		t.Fatalf("delete decision: %v", err)
	}
	rows, err = e.ListGenreUnmapped()
	if err != nil || len(rows) != 1 || rows[0].SourceGenre != "3人以上" {
		t.Fatalf("after delete rows = %v, err = %v", rows, err)
	}
}

func TestGenreStatsHandlesNullGenres(t *testing.T) {
	e := newGenreTestEngine(t, "engine-genre-null-test")
	if err := e.db.Exec("INSERT INTO movie_metadata (id, number, title, provider, homepage, cover_url) VALUES (?, ?, ?, ?, ?, ?)",
		"null-1", "NULL-001", "t", "javdb", "https://example.com/n", "https://example.com/n.jpg").Error; err != nil {
		t.Fatalf("seed null genres row: %v", err)
	}
	if _, err := e.GenreStats(); err != nil {
		t.Fatalf("GenreStats with NULL genres: %v", err)
	}
}

func TestGenreDecisionRejectsDirtyTagAndNormalisesSource(t *testing.T) {
	e := newGenreTestEngine(t, "engine-genre-sanitize-test")
	if _, err := e.SetGenreDecision("3人以上", "<script>"); err == nil {
		t.Fatalf("expected dirty tag to be rejected")
	}
	if _, err := e.SetGenreDecision("3人以上", "a\tb"); err != nil {
		t.Fatalf("whitespace in tag should be collapsed: %v", err)
	}
	row, err := e.SetGenreDecision("ＡＩ生成作品", "AI生成")
	if err != nil {
		t.Fatalf("set decision: %v", err)
	}
	if row.SourceGenre != "ai生成作品" {
		t.Fatalf("source = %q", row.SourceGenre)
	}
	if row.RawGenre != "AI生成作品" {
		t.Fatalf("raw = %q", row.RawGenre)
	}
}
