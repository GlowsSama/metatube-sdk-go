// Package genre 把各来源的流派原文投影到 metatube 的规范中文标签。
//
// 三种结果分开，不能混成「没有」：
//   - 命中内容表：投到规范标签。
//   - 命中非内容表/规则：来源确实给了值，但它描述的是画质、发行、促销或合集，
//     不是内容。明确排除，不算遗漏。
//   - 两边都不命中：未收录。原文回传给调用方登记（日志 / API），
//     不允许静默停在「不知道」。
package genre

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Kind 是一个来源原文的去向。
type Kind int

const (
	// KindUnmapped 表示表里没有收录这个写法。
	KindUnmapped Kind = iota
	// KindContent 表示命中内容表，标签是规范中文标签。
	KindContent
	// KindNonContent 表示明确排除（画质、发行、促销、合集等）。
	KindNonContent
)

// Normalise 把原文归一成查表用的键：NFKC（全半角、兼容字符）、小写、空白折叠。
// 表里的键都是 Normalise 之后的结果，所以大小写与全半角写法不必穷举。
func Normalise(raw string) string {
	s := norm.NFKC.String(raw)
	s = strings.ToLower(s)
	return strings.Join(strings.Fields(s), " ")
}

// Resolve 返回一个来源原文的去向：规范标签（KindContent）、空串（KindNonContent）
// 或空串（KindUnmapped）。
func Resolve(raw string) (string, Kind) {
	key := Normalise(raw)
	if key == "" {
		return "", KindUnmapped
	}
	if tag, ok := contentGenres[key]; ok {
		return tag, KindContent
	}
	// 规范标签本身视为内容标签，保证投影幂等（已投影过的标签再次投影仍是它自己）。
	if tag, ok := canonicalIndex[key]; ok {
		return tag, KindContent
	}
	if _, ok := nonContentGenres[key]; ok {
		return "", KindNonContent
	}
	for _, pattern := range nonContentPatterns {
		if pattern.MatchString(key) {
			return "", KindNonContent
		}
	}
	return "", KindUnmapped
}

// MapGenres 把一组来源原文投影成规范标签与未收录原文。
// 标签按首次出现去重保序；已判定为非内容的原文两边都不出现；
// 未收录原文原样回传，供调用方登记。
func MapGenres(genres []string) (tags []string, unmapped []string) {
	seenTags := make(map[string]struct{}, len(genres))
	seenUnmapped := make(map[string]struct{}, len(genres))
	for _, raw := range genres {
		key := Normalise(raw)
		if key == "" {
			continue
		}
		tag, kind := Resolve(raw)
		switch kind {
		case KindNonContent:
			continue
		case KindUnmapped:
			if _, ok := seenUnmapped[key]; !ok {
				seenUnmapped[key] = struct{}{}
				unmapped = append(unmapped, strings.Join(strings.Fields(raw), " "))
			}
			continue
		}
		if _, ok := seenTags[tag]; !ok {
			seenTags[tag] = struct{}{}
			tags = append(tags, tag)
		}
	}
	return tags, unmapped
}

// ResolveWithDecisions 同 Resolve，但先看用户决定：decisions 的键是 Normalise 后的原文，
// 值是规范标签；空串表示用户判它不是内容。
func ResolveWithDecisions(raw string, decisions map[string]string) (string, Kind) {
	key := Normalise(raw)
	if key == "" {
		return "", KindUnmapped
	}
	if decisions != nil {
		if tag, ok := decisions[key]; ok {
			if tag == "" {
				return "", KindNonContent
			}
			return tag, KindContent
		}
	}
	return Resolve(raw)
}

// MapGenresWithDecisions 同 MapGenres，但把用户决定排在静态表前面。
func MapGenresWithDecisions(genres []string, decisions map[string]string) (tags []string, unmapped []string) {
	seenTags := make(map[string]struct{}, len(genres))
	seenUnmapped := make(map[string]struct{}, len(genres))
	for _, raw := range genres {
		key := Normalise(raw)
		if key == "" {
			continue
		}
		tag, kind := ResolveWithDecisions(raw, decisions)
		switch kind {
		case KindNonContent:
			continue
		case KindUnmapped:
			if _, ok := seenUnmapped[key]; !ok {
				seenUnmapped[key] = struct{}{}
				unmapped = append(unmapped, strings.Join(strings.Fields(raw), " "))
			}
			continue
		}
		if _, ok := seenTags[tag]; !ok {
			seenTags[tag] = struct{}{}
			tags = append(tags, tag)
		}
	}
	return tags, unmapped
}

// IsCanonical 判断一个标签是否在规范词表里。
func IsCanonical(tag string) bool {
	_, ok := tagCategories[tag]
	return ok
}
