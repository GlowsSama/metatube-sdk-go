package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/metatube-community/metatube-sdk-go/database"
	"github.com/metatube-community/metatube-sdk-go/genre"
	"github.com/metatube-community/metatube-sdk-go/model"
)

// GenreStat 一个规范标签与它在库里的影片数量。
type GenreStat struct {
	Name     string `json:"name"`
	Count    int    `json:"count"`
	Category string `json:"category"`
}

// GetGenreDecisions 读取全部用户决定（Normalise 后的原文 -> 规范标签，空串表示非内容）。
func (e *Engine) GetGenreDecisions() (map[string]string, error) {
	rows, err := e.ListGenreDecisions()
	if err != nil {
		return nil, err
	}
	decisions := make(map[string]string, len(rows))
	for _, row := range rows {
		decisions[row.SourceGenre] = row.Tag
	}
	return decisions, nil
}

// ListGenreDecisions 列出全部用户决定。
func (e *Engine) ListGenreDecisions() ([]model.GenreDecision, error) {
	var rows []model.GenreDecision
	err := e.db.Order("source_genre").Find(&rows).Error
	return rows, err
}

// SetGenreDecision 记录一条用户决定：把 rawGenre 收录成 tag（规范标签），或 tag 为空串表示判为非内容。
func (e *Engine) SetGenreDecision(rawGenre, tag string) (*model.GenreDecision, error) {
	key := genre.Normalise(rawGenre)
	if key == "" {
		return nil, fmt.Errorf("empty genre")
	}
	tag = strings.TrimSpace(tag)
	if utf8.RuneCountInString(tag) > 40 {
		return nil, fmt.Errorf("tag too long: %s", tag)
	}
	row := &model.GenreDecision{
		SourceGenre: key,
		RawGenre:    strings.Join(strings.Fields(rawGenre), " "),
		Tag:         tag,
		DecidedAt:   time.Now().UTC(),
	}
	if err := e.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(row).Error; err != nil {
		return nil, err
	}
	// 已经收录过的原文从未收录表里清掉。
	_ = e.db.Where("source_genre = ?", key).Delete(&model.GenreUnmapped{}).Error
	return row, nil
}

// DeleteGenreDecision 删除一条用户决定，该原文回到静态表的结果。
func (e *Engine) DeleteGenreDecision(rawGenre string) error {
	key := genre.Normalise(rawGenre)
	if key == "" {
		return fmt.Errorf("empty genre")
	}
	raw := rawGenre
	var existing model.GenreDecision
	if err := e.db.Where("source_genre = ?", key).First(&existing).Error; err == nil && existing.RawGenre != "" {
		raw = existing.RawGenre
	}
	if err := e.db.Where("source_genre = ?", key).Delete(&model.GenreDecision{}).Error; err != nil {
		return err
	}
	// 删除决定后，如果这个词重新变成未收录，放回未收录列表。
	if _, kind := genre.Resolve(raw); kind == genre.KindUnmapped {
		e.recordGenreUnmapped([]string{raw})
	}
	return nil
}

// ListGenreUnmapped 列出仍未收录的流派原文（按出现次数倒序）。
// 已经被静态词表或用户决定覆盖的旧记录不再返回，并顺手清掉。
func (e *Engine) ListGenreUnmapped() ([]model.GenreUnmapped, error) {
	var rows []model.GenreUnmapped
	if err := e.db.Order("count DESC, source_genre").Find(&rows).Error; err != nil {
		return nil, err
	}
	decisions, _ := e.GetGenreDecisions()
	pending := make([]model.GenreUnmapped, 0, len(rows))
	stale := make([]string, 0)
	for _, row := range rows {
		if _, ok := decisions[row.SourceGenre]; ok {
			stale = append(stale, row.SourceGenre)
			continue
		}
		if _, kind := genre.Resolve(row.RawGenre); kind != genre.KindUnmapped {
			stale = append(stale, row.SourceGenre)
			continue
		}
		pending = append(pending, row)
	}
	if len(stale) > 0 {
		_ = e.db.Where("source_genre IN ?", stale).Delete(&model.GenreUnmapped{}).Error
	}
	return pending, nil
}

// genreCounts 统计库里每个流派标签的影片数量。
func (e *Engine) genreCounts() (map[string]int, error) {
	counts := make(map[string]int)
	add := func(genres []string) {
		seen := make(map[string]struct{}, len(genres))
		for _, raw := range genres {
			name := raw
			if tag, kind := genre.Resolve(raw); kind == genre.KindContent {
				name = tag
			} else if kind == genre.KindNonContent {
				continue
			}
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			counts[name]++
		}
	}
	if e.DBDriver() == database.Postgres {
		var rows []struct {
			Genres pq.StringArray
		}
		if err := e.db.Model(&model.MovieInfo{}).Select("genres").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			add(row.Genres)
		}
	} else {
		// sqlite 把 pq.StringArray 存成 `{"a","b"}` 文本；历史记录可能没有流派（NULL）。
		var rows []string
		if err := e.db.Raw("SELECT COALESCE(genres, '') AS genres FROM movie_metadata").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, raw := range rows {
			if raw == "" {
				continue
			}
			var arr pq.StringArray
			if err := arr.Scan(raw); err != nil {
				continue
			}
			add(arr)
		}
	}
	return counts, nil
}

// GenreStats 统计每个规范标签在库里的影片数量（按 CanonicalTags 的顺序返回）。
func (e *Engine) GenreStats() ([]GenreStat, error) {
	counts, err := e.genreCounts()
	if err != nil {
		return nil, err
	}
	tags := genre.CanonicalTags()
	stats := make([]GenreStat, 0, len(tags))
	for _, tag := range tags {
		stats = append(stats, GenreStat{Name: tag, Count: counts[tag], Category: genre.Category(tag)})
	}
	return stats, nil
}

// CustomGenreStats 统计用户自定义标签（不在内置词表里的标签）的影片数量。
func (e *Engine) CustomGenreStats() ([]GenreStat, error) {
	counts, err := e.genreCounts()
	if err != nil {
		return nil, err
	}
	set := make(map[string]struct{})
	if rows, err := e.ListGenreDecisions(); err == nil {
		for _, row := range rows {
			if row.Tag != "" && !genre.IsCanonical(row.Tag) {
				set[row.Tag] = struct{}{}
			}
		}
	}
	for name := range counts {
		if name != "" && !genre.IsCanonical(name) {
			set[name] = struct{}{}
		}
	}
	stats := make([]GenreStat, 0, len(set))
	for name := range set {
		stats = append(stats, GenreStat{Name: name, Count: counts[name]})
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Name < stats[j].Name })
	return stats, nil
}

// recordGenreUnmapped 把未收录原文写进 genre_unmapped（次数累加）。
func (e *Engine) recordGenreUnmapped(unmapped []string) {
	now := time.Now().UTC()
	for _, raw := range unmapped {
		key := genre.Normalise(raw)
		if key == "" {
			continue
		}
		row := &model.GenreUnmapped{SourceGenre: key, RawGenre: raw, Count: 1, LastSeen: now}
		_ = e.db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "source_genre"}},
			DoUpdates: clause.Assignments(map[string]any{
				"count":     gorm.Expr("count + 1"),
				"last_seen": now,
			}),
		}).Create(row).Error
	}
}
