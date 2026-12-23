package usagekit

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// trailingDecoration 匹配名字末尾的一个附加段:[1m] 一类的方括号或圆括号标记、
// :beta 一类的冒号标记,以及 -20251001 / -2025-10-01 / @20251001 一类的日期后缀。
var trailingDecoration = regexp.MustCompile(
	`(\[[^\[\]]*\]|\([^()]*\)|:[^:\[(]*|[-@]20\d\d(-(0[1-9]|1[0-2])-|(0[1-9]|1[0-2]))(0[1-9]|[12]\d|3[01]))$`)

// Normalize 把模型名或系列写法整理成用来比较的形式:忽略大小写、首尾空白与厂商前缀。
// 模型名还会去掉日期后缀和方括号、圆括号、冒号标记,整理后完全相同才是同一个模型。
//
// 带 * 的系列写法不去日期与标记 —— 去掉会改变它匹配的范围(*-20251001 会变成 *),
// 这样的写法由 ValidatePattern 拒绝。
func Normalize(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSpace(n[strings.LastIndex(n, "/")+1:])
	if isSeries(n) {
		return n
	}
	return stripDecorations(n)
}

func stripDecorations(n string) string {
	for {
		next := strings.TrimSpace(trailingDecoration.ReplaceAllString(n, ""))
		if next == n {
			return n
		}
		n = next
	}
}

func isSeries(name string) bool { return strings.Contains(name, "*") }

// ValidatePattern 校验一个系列写法,不合法时返回 *FieldError(Field 为 "name")。
// 系列要带 *,除 * 外至少有 2 个字母或数字,并且不含整理后的模型名里不会出现的标记与日期后缀。
func ValidatePattern(pattern string) error {
	p := Normalize(pattern)
	if !isSeries(p) {
		return &FieldError{Field: FieldName, Reason: ReasonNoWildcard}
	}
	alnum := 0
	for _, r := range p {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			alnum++
		}
	}
	if alnum < 2 {
		return &FieldError{Field: FieldName, Reason: ReasonTooBroad}
	}
	if strings.ContainsAny(p, "[]():") || stripDecorations(p) != p {
		return &FieldError{Field: FieldName, Reason: ReasonNeverMatches}
	}
	return nil
}

// matchSeries 判断整理后的模型名是否符合整理后的系列写法,* 代表任意长度(可以为空)。
func matchSeries(pattern, model string) bool {
	parts := strings.Split(pattern, "*")
	first, last := parts[0], parts[len(parts)-1]
	if len(model) < len(first)+len(last) || !strings.HasPrefix(model, first) || !strings.HasSuffix(model, last) {
		return false
	}
	rest := model[len(first) : len(model)-len(last)]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	return true
}

// nameMatch 是资料里符合某个模型名的一项。
type nameMatch[T any] struct {
	item    T
	name    string // 这一项的原写法
	key     string // 整理后的写法
	series  bool
	literal int // 除 * 外的字符数
}

// matching 返回 items 里符合 model 的项,按优先级排好:完整模型名优先于系列;系列之间
// 除 * 外字符多的优先,再按字母顺序。结果与 items 的顺序无关。
func matching[T any](model string, items []T, name func(T) string) []nameMatch[T] {
	model = Normalize(model)
	if model == "" {
		return nil
	}
	var out []nameMatch[T]
	for _, item := range items {
		m := nameMatch[T]{item: item, name: name(item)}
		m.key = Normalize(m.name)
		if m.series = isSeries(m.key); m.series {
			if ValidatePattern(m.key) != nil || !matchSeries(m.key, model) {
				continue
			}
			m.literal = len([]rune(strings.ReplaceAll(m.key, "*", "")))
		} else if m.key != model {
			continue
		}
		out = append(out, m)
	}
	slices.SortStableFunc(out, func(a, b nameMatch[T]) int {
		if a.series != b.series {
			if a.series {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(b.literal, a.literal), cmp.Compare(a.key, b.key), cmp.Compare(a.name, b.name))
	})
	return out
}
