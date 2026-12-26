package genre

import (
	"sort"
	"strings"
	"sync"
	"unicode"
)

type genreToken struct {
	text  string
	runes []rune
}

var (
	splitOnce  sync.Once
	splitWords []genreToken
)

// splitWordList 从内容流派表中提取日文流派原词，按词长降序排列用于最长匹配。
// 只收纯日文词（含假名或汉字、不含空格、长度 2~12），避免英文短词在连写串里误切。
func splitWordList() []genreToken {
	splitOnce.Do(func() {
		seen := make(map[string]struct{})
		for key := range contentGenres {
			if _, dup := seen[key]; dup {
				continue
			}
			if strings.Contains(key, " ") {
				continue
			}
			r := []rune(key)
			if len(r) < 2 || len(r) > 12 {
				continue
			}
			hasJp := false
			nonJpOnly := true
			for _, c := range r {
				if unicode.Is(unicode.Hiragana, c) || unicode.Is(unicode.Katakana, c) {
					hasJp = true
					nonJpOnly = false
				} else if unicode.Is(unicode.Han, c) {
					hasJp = true
					nonJpOnly = false
				} else if c != '・' && c != '-' && c != 'ー' {
					nonJpOnly = true
					break
				}
			}
			if !hasJp || nonJpOnly {
				continue
			}
			seen[key] = struct{}{}
			splitWords = append(splitWords, genreToken{text: key, runes: r})
		}
		sort.Slice(splitWords, func(i, j int) bool {
			if len(splitWords[i].runes) != len(splitWords[j].runes) {
				return len(splitWords[i].runes) > len(splitWords[j].runes)
			}
			return splitWords[i].text < splitWords[j].text
		})
	})
	return splitWords
}

func isJpWordRune(c rune) bool {
	return unicode.Is(unicode.Hiragana, c) || unicode.Is(unicode.Katakana, c) || unicode.Is(unicode.Han, c)
}

// SplitConcatenatedGenres 把源站连写、缺少分隔符的流派串（如
// "単体作品お嬢様ハメ撮り..."）用已知流派词表按最长匹配拆回独立流派原词。
// 已是单个流派词时返回自身（单元素切片）；未命中词表的短残留片段（>=2 个日文字符）
// 也会保留，不会静默丢弃。
func SplitConcatenatedGenres(raw string) []string {
	s := Normalise(raw)
	if s == "" {
		return nil
	}
	words := splitWordList()
	rs := []rune(s)
	out := make([]string, 0, 4)
	seen := make(map[string]struct{})
	appendWord := func(w string) {
		w = strings.TrimSpace(w)
		if w == "" {
			return
		}
		if _, ok := seen[w]; ok {
			return
		}
		seen[w] = struct{}{}
		out = append(out, w)
	}

	flushGap := func(gap []rune) {
		trimmed := strings.Trim(string(gap), " 　・|/、,，")
		gr := []rune(trimmed)
		if len(gr) < 2 || len(gr) > 12 {
			return
		}
		hasJp := false
		for _, c := range gr {
			if isJpWordRune(c) {
				hasJp = true
				break
			}
		}
		if hasJp {
			appendWord(Normalise(trimmed))
		}
	}

	var gap []rune
	for i := 0; i < len(rs); {
		matched := ""
		matchedLen := 0
		for _, w := range words {
			if len(w.runes) > len(rs)-i {
				continue
			}
			ok := true
			for k := range w.runes {
				if rs[i+k] != w.runes[k] {
					ok = false
					break
				}
			}
			if ok {
				matched = w.text
				matchedLen = len(w.runes)
				break
			}
		}
		if matched != "" {
			if len(gap) > 0 {
				flushGap(gap)
				gap = gap[:0]
			}
			appendWord(matched)
			i += matchedLen
		} else {
			gap = append(gap, rs[i])
			i++
		}
	}
	if len(gap) > 0 {
		flushGap(gap)
	}
	return out
}
