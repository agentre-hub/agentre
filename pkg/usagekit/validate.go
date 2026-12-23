package usagekit

import (
	"math"
	"strconv"
	"strings"
)

// Field 指出校验失败的是哪个字段,取值与 JSON 键一致。
type Field string

// 可能出错的字段。
const (
	FieldName          Field = "name"
	FieldInput         Field = "input"
	FieldOutput        Field = "output"
	FieldCacheRead     Field = "cacheRead"
	FieldCacheWrite5m  Field = "cacheWrite5m"
	FieldCacheWrite1h  Field = "cacheWrite1h"
	FieldContextLength Field = "contextLength"
)

// Reason 是校验失败的原因码,界面据此挑文案。
type Reason string

// 校验失败的原因。
const (
	ReasonRequired        Reason = "required"
	ReasonNotFinite       Reason = "not_finite"
	ReasonOutOfRange      Reason = "out_of_range"
	ReasonTooManyDecimals Reason = "too_many_decimals"
	ReasonNotInteger      Reason = "not_integer"
	ReasonNoWildcard      Reason = "no_wildcard"
	ReasonTooBroad        Reason = "too_broad"
	ReasonNeverMatches    Reason = "never_matches"
)

// FieldError 是带字段与原因的校验错误。
type FieldError struct {
	Field  Field
	Reason Reason
}

func (e *FieldError) Error() string {
	return "usagekit: invalid " + string(e.Field) + ": " + string(e.Reason)
}

// PriceDraft 是尚未校验的一条单价(美元 / 百万 token),nil 表示没填。
type PriceDraft struct {
	Input        *float64 `json:"input"`
	Output       *float64 `json:"output"`
	CacheRead    *float64 `json:"cacheRead"`
	CacheWrite5m *float64 `json:"cacheWrite5m"`
	CacheWrite1h *float64 `json:"cacheWrite1h"`
}

const (
	ratePerDollar = 1_000_000
	rateDecimals  = 6
	maxPrice      = 10_000

	minContextLength = 1_000
	maxContextLength = 100_000_000
)

// parseRate 把一个美元数换成 Rate;超出范围或精度时返回原因,成功时原因为空。
func parseRate(v float64) (Rate, Reason) {
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0):
		return 0, ReasonNotFinite
	case v < 0 || v > maxPrice:
		return 0, ReasonOutOfRange
	}
	// 从最短十进制写法取整数,不做浮点乘法,避免引入误差。
	whole, frac, _ := strings.Cut(strconv.FormatFloat(math.Abs(v), 'f', -1, 64), ".")
	if len(frac) > rateDecimals {
		return 0, ReasonTooManyDecimals
	}
	n, err := strconv.ParseInt(whole+frac+strings.Repeat("0", rateDecimals-len(frac)), 10, 64)
	if err != nil {
		return 0, ReasonOutOfRange
	}
	return Rate(n), ""
}

// ValidatePrice 校验单价并换成精确表示:输入与输出必填,每格在 0 到 10,000 之间、
// 最多 6 位小数。失败时返回 *FieldError,指出第一个不合法的字段。
func ValidatePrice(d PriceDraft) (Price, error) {
	var p Price
	for _, f := range []struct {
		field    Field
		value    *float64
		required *Rate
		optional **Rate
	}{
		{field: FieldInput, value: d.Input, required: &p.Input},
		{field: FieldOutput, value: d.Output, required: &p.Output},
		{field: FieldCacheRead, value: d.CacheRead, optional: &p.CacheRead},
		{field: FieldCacheWrite5m, value: d.CacheWrite5m, optional: &p.CacheWrite5m},
		{field: FieldCacheWrite1h, value: d.CacheWrite1h, optional: &p.CacheWrite1h},
	} {
		if f.value == nil {
			if f.required != nil {
				return Price{}, &FieldError{Field: f.field, Reason: ReasonRequired}
			}
			continue
		}
		rate, reason := parseRate(*f.value)
		if reason != "" {
			return Price{}, &FieldError{Field: f.field, Reason: reason}
		}
		if f.required != nil {
			*f.required = rate
		} else {
			*f.optional = &rate
		}
	}
	return p, nil
}

// ValidateContextLength 校验上下文长度是 1,000 到 100,000,000 的整数;
// 失败时返回 *FieldError。
func ValidateContextLength(v float64) (int, error) {
	var reason Reason
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0):
		reason = ReasonNotFinite
	case v < minContextLength || v > maxContextLength:
		reason = ReasonOutOfRange
	case v != math.Trunc(v):
		reason = ReasonNotInteger
	default:
		return int(v), nil
	}
	return 0, &FieldError{Field: FieldContextLength, Reason: reason}
}
