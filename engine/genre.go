package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
	"golang.org/x/text/unicode/norm"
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

// cleanGenreTag 归一用户输入的自定义标签：折叠空白并拒绝 HTML/控制字符。
func cleanGenreTag(tag string) (string, error) {
	tag = strings.Join(strings.Fields(tag), " ")
	if utf8.RuneCountInString(tag) > 40 {
		return "", fmt.Errorf("tag too long: %s", tag)
	}
	for _, r := range tag {
		if r < 0x20 || r == 0x7f || r == '<' || r == '>' || r == '&' || r == '"' {
			return "", fmt.Errorf("invalid character in tag: %q", r)
		}
	}
	return tag, nil
}

// SetGenreDecision 记录一条用户决定：把 rawGenre 收录成 tag（规范标签），或 tag 为空串表示判为非内容。
func (e *Engine) SetGenreDecision(rawGenre, tag string) (*model.GenreDecision, error) {
	key := genre.Normalise(rawGenre)
	if key == "" {
		return nil, fmt.Errorf("empty genre")
	}
	cleaned, err := cleanGenreTag(tag)
	if err != nil {
		return nil, err
	}
	tag = cleaned
	row := &model.GenreDecision{
		SourceGenre: key,
		RawGenre:    norm.NFKC.String(strings.Join(strings.Fields(rawGenre), " ")),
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
	// 未收录列表由 ListGenreUnmapped 按库里 genres_raw 实时重算，这里不再手工累加。
	_ = raw
	return nil
}

// ListGenreUnmapped 列出仍未收录的流派原文（按出现次数倒序）。
// 计数直接按 movie_metadata.genres_raw（缺失时回退 genres）与当前用户决定实时重算，
// 保证与配置页展示/投影逻辑一致，而不是依赖历史累加值。
func (e *Engine) ListGenreUnmapped() ([]model.GenreUnmapped, error) {
	decisions, _ := e.GetGenreDecisions()
	counts := make(map[string]int)
	rawNames := make(map[string]string)
	add := func(rawGenres []string) {
		for _, raw := range rawGenres {
			key := genre.Normalise(raw)
			if key == "" {
				continue
			}
			if _, ok := decisions[key]; ok {
				continue
			}
			if _, kind := genre.Resolve(raw); kind != genre.KindUnmapped {
				continue
			}
			counts[key]++
			if _, ok := rawNames[key]; !ok {
				rawNames[key] = strings.Join(strings.Fields(raw), " ")
			}
		}
	}
	if e.DBDriver() == database.Postgres {
		var rows []struct {
			Genres    pq.StringArray
			GenresRaw pq.StringArray `gorm:"column:genres_raw"`
		}
		if err := e.db.Model(&model.MovieInfo{}).Select("genres, genres_raw").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			raw := row.GenresRaw
			if len(raw) == 0 {
				raw = row.Genres
			}
			add(raw)
		}
	} else {
		var rows []struct {
			Genres    string `gorm:"column:genres"`
			GenresRaw string `gorm:"column:genres_raw"`
		}
		if err := e.db.Raw("SELECT COALESCE(genres, '') AS genres, COALESCE(genres_raw, '') AS genres_raw FROM movie_metadata").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			var arr, rawArr pq.StringArray
			if row.Genres != "" {
				_ = arr.Scan(row.Genres)
			}
			if row.GenresRaw != "" {
				_ = rawArr.Scan(row.GenresRaw)
			}
			raw := rawArr
			if len(raw) == 0 {
				raw = arr
			}
			add(raw)
		}
	}

	var existing []model.GenreUnmapped
	if err := e.db.Find(&existing).Error; err != nil {
		return nil, err
	}
	existingByKey := make(map[string]model.GenreUnmapped, len(existing))
	for _, row := range existing {
		existingByKey[row.SourceGenre] = row
	}

	now := time.Now().UTC()
	pending := make([]model.GenreUnmapped, 0, len(counts))
	for key, count := range counts {
		row, ok := existingByKey[key]
		if !ok {
			row = model.GenreUnmapped{SourceGenre: key, RawGenre: rawNames[key], Count: count, LastSeen: now}
			_ = e.db.Create(&row).Error
		} else {
			row.RawGenre = rawNames[key]
			row.Count = count
			if row.LastSeen.IsZero() {
				row.LastSeen = now
			}
			if old, okOld := existingByKey[key]; !okOld || old.Count != count || old.RawGenre != row.RawGenre {
				_ = e.db.Model(&model.GenreUnmapped{}).Where("source_genre = ?", key).
					Updates(map[string]interface{}{"count": count, "raw_genre": row.RawGenre}).Error
			}
		}
		pending = append(pending, row)
	}
	stale := make([]string, 0)
	for key, row := range existingByKey {
		if _, ok := counts[key]; ok {
			continue
		}
		// 历史登记过但库里当前没有对应行（或测试/旧数据未落库）时保留原记录，
		// 但已被静态词表或用户决定覆盖的旧记录要清掉。
		if _, decided := decisions[key]; decided {
			stale = append(stale, key)
			continue
		}
		if _, kind := genre.Resolve(row.RawGenre); kind != genre.KindUnmapped {
			stale = append(stale, key)
			continue
		}
		pending = append(pending, row)
	}
	if len(stale) > 0 {
		_ = e.db.Where("source_genre IN ?", stale).Delete(&model.GenreUnmapped{}).Error
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].Count != pending[j].Count {
			return pending[i].Count > pending[j].Count
		}
		return pending[i].SourceGenre < pending[j].SourceGenre
	})
	return pending, nil
}

// genreCounts 统计库里每个流派标签的影片数量。
// 优先从原始流派 genres_raw 出发套用最新用户决定（含自定义流派），保证改了决定/建了自定义词后数量立即准确。
func (e *Engine) genreCounts() (map[string]int, error) {
	counts := make(map[string]int)
	decisions, _ := e.GetGenreDecisions()
	add := func(rawGenres, projected []string) {
		genres := rawGenres
		useDecisions := len(rawGenres) > 0
		if len(genres) == 0 {
			genres = projected
		}
		seen := make(map[string]struct{}, len(genres))
		for _, raw := range genres {
			name := raw
			if useDecisions {
				tag, kind := genre.ResolveWithDecisions(raw, decisions)
				if kind != genre.KindContent {
					continue
				}
				name = tag
			} else if tag, kind := genre.Resolve(raw); kind == genre.KindContent {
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
			Genres    pq.StringArray
			GenresRaw pq.StringArray `gorm:"column:genres_raw"`
		}
		if err := e.db.Model(&model.MovieInfo{}).Select("genres, genres_raw").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			add(row.GenresRaw, row.Genres)
		}
	} else {
		// sqlite 把 pq.StringArray 存成 `{"a","b"}` 文本；历史记录可能没有流派（NULL）。
		var rows []struct {
			Genres    string `gorm:"column:genres"`
			GenresRaw string `gorm:"column:genres_raw"`
		}
		if err := e.db.Raw("SELECT COALESCE(genres, '') AS genres, COALESCE(genres_raw, '') AS genres_raw FROM movie_metadata").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			var arr, rawArr pq.StringArray
			if row.Genres != "" {
				_ = arr.Scan(row.Genres)
			}
			if row.GenresRaw != "" {
				_ = rawArr.Scan(row.GenresRaw)
			}
			add(rawArr, arr)
		}
	}
	return counts, nil
}

// GenreProjectionItem 是一条库内影片的流派重投影结果，供 Emby 插件写回影片 Genres。
type GenreProjectionItem struct {
	Provider string   `json:"provider"`
	ID       string   `json:"id"`
	Number   string   `json:"number"`
	Genres   []string `json:"genres"`
}

// GenreProjection 按当前内置词表与用户决定，从 genres_raw 重新投影流派并分页返回。
func (e *Engine) GenreProjection(offset, limit int) ([]GenreProjectionItem, int, error) {
	decisions, err := e.GetGenreDecisions()
	if err != nil {
		return nil, 0, err
	}
	all := make([]GenreProjectionItem, 0)
	if e.DBDriver() == database.Postgres {
		var rows []struct {
			Provider  string
			ID        string
			Number    string
			Genres    pq.StringArray
			GenresRaw pq.StringArray `gorm:"column:genres_raw"`
		}
		if err := e.db.Model(&model.MovieInfo{}).Select("provider, id, number, genres, genres_raw").Order("provider, id").Scan(&rows).Error; err != nil {
			return nil, 0, err
		}
		for _, row := range rows {
			raw := row.GenresRaw
			if len(raw) == 0 {
				raw = row.Genres
			}
			tags, _ := genre.MapGenresWithDecisions(raw, decisions)
			if tags == nil {
				tags = []string{}
			}
			all = append(all, GenreProjectionItem{Provider: row.Provider, ID: row.ID, Number: row.Number, Genres: tags})
		}
	} else {
		var rows []struct {
			Provider  string `gorm:"column:provider"`
			ID        string `gorm:"column:id"`
			Number    string `gorm:"column:number"`
			Genres    string `gorm:"column:genres"`
			GenresRaw string `gorm:"column:genres_raw"`
		}
		if err := e.db.Raw("SELECT provider, id, COALESCE(number, '') AS number, COALESCE(genres, '') AS genres, COALESCE(genres_raw, '') AS genres_raw FROM movie_metadata ORDER BY provider, id").Scan(&rows).Error; err != nil {
			return nil, 0, err
		}
		for _, row := range rows {
			var arr, rawArr pq.StringArray
			if row.Genres != "" {
				_ = arr.Scan(row.Genres)
			}
			if row.GenresRaw != "" {
				_ = rawArr.Scan(row.GenresRaw)
			}
			raw := rawArr
			if len(raw) == 0 {
				raw = arr
			}
			tags, _ := genre.MapGenresWithDecisions(raw, decisions)
			if tags == nil {
				tags = []string{}
			}
			all = append(all, GenreProjectionItem{Provider: row.Provider, ID: row.ID, Number: row.Number, Genres: tags})
		}
	}
	total := len(all)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 2000
	}
	if limit > 5000 {
		limit = 5000
	}
	if offset >= total {
		return []GenreProjectionItem{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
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
