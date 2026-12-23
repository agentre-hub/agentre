package model_price_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func amount(v float64) *float64 { return &v }

func rate(v int64) *usagekit.Rate { r := usagekit.Rate(v); return &r }

// Given 一条合法的单价 When 建行 Then 五格精确存下、留空的缓存格仍是留空，名字保留用户的写法，
// 匹配键是整理后的形式；交给取价的那一份能对上带日期与厂商前缀的模型名。
func TestNew_KeepsTheWritingAndDerivesTheKey(t *testing.T) {
	row, err := New(" relay ", " anthropic/Claude-Opus-5-6 ", usagekit.PriceDraft{
		Input: amount(4.5), Output: amount(22.5), CacheRead: amount(0.000001),
	})
	require.NoError(t, err)
	assert.True(t, row.IsActive())
	assert.Equal(t, "relay", row.ProviderKey)
	assert.Equal(t, "anthropic/Claude-Opus-5-6", row.Name)
	assert.Equal(t, "claude-opus-5-6", row.NameKey)

	custom := row.Custom()
	assert.Equal(t, usagekit.CustomPrice{
		ProviderKey: "relay", Name: "anthropic/Claude-Opus-5-6",
		Price: usagekit.Price{Input: 4_500_000, Output: 22_500_000, CacheRead: rate(1)},
	}, custom)
	quote := usagekit.Catalog{Custom: []usagekit.CustomPrice{custom}}.Price("relay", "claude-opus-5-6-20261001", "2026-01-01")
	assert.Equal(t, usagekit.SourceCustom, quote.Source)
}

// 不合法的写法与数字都指出是哪一个字段。
func TestNew_NamesTheInvalidField(t *testing.T) {
	ok := usagekit.PriceDraft{Input: amount(1), Output: amount(2)}
	for _, c := range []struct {
		name   string
		model  string
		draft  usagekit.PriceDraft
		field  usagekit.Field
		reason usagekit.Reason
	}{
		{"没有模型名", "  ", ok, usagekit.FieldName, usagekit.ReasonRequired},
		{"整理后什么都不剩", "[1m]", ok, usagekit.FieldName, usagekit.ReasonRequired},
		{"系列太宽", "*", ok, usagekit.FieldName, usagekit.ReasonTooBroad},
		{"系列永远匹配不到", "glm*[1m]", ok, usagekit.FieldName, usagekit.ReasonNeverMatches},
		{"缺输出", "glm-5", usagekit.PriceDraft{Input: amount(1)}, usagekit.FieldOutput, usagekit.ReasonRequired},
		{"缓存价太贵", "glm*", usagekit.PriceDraft{Input: amount(1), Output: amount(2), CacheWrite1h: amount(10_001)}, usagekit.FieldCacheWrite1h, usagekit.ReasonOutOfRange},
	} {
		t.Run(c.name, func(t *testing.T) {
			row, err := New("", c.model, c.draft)
			assert.Nil(t, row)
			var fieldErr *usagekit.FieldError
			require.ErrorAs(t, err, &fieldErr)
			assert.Equal(t, usagekit.FieldError{Field: c.field, Reason: c.reason}, *fieldErr)
		})
	}
}
