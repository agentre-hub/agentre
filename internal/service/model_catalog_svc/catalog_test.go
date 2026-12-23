package model_catalog_svc_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

func TestDecode_Golden(t *testing.T) {
	got, err := model_catalog_svc.Decode([]byte(syncwiretest.ModelCatalog))
	require.NoError(t, err)
	assert.Equal(t, "r-2026-12-22.3", got.Revision)
	assert.False(t, got.Unchanged)

	q := got.Catalog.Price("", "claude-sonnet-5-6", "2026-12-31")
	assert.Equal(t, usagekit.SourceOfficial, q.Source)
	assert.Equal(t, usagekit.Rate(2_000_000), q.Price.Input)
	require.NotNil(t, q.Price.CacheRead)
	assert.Equal(t, usagekit.Rate(100_000), *q.Price.CacheRead)
	later := got.Catalog.Price("", "claude-sonnet-5-6", "2027-01-01")
	assert.Equal(t, usagekit.Rate(1_234_567), later.Price.Input, "金额是精确的 6 位小数")
	assert.Nil(t, later.Price.CacheRead, "缺席的缓存价不是 0 元")
	m, ok := got.Catalog.Context("qwen3-max")
	assert.True(t, ok)
	assert.Equal(t, 262_144, m.Length)

	same, err := model_catalog_svc.Decode([]byte(syncwiretest.ModelCatalogUnchanged))
	require.NoError(t, err)
	assert.True(t, same.Unchanged)
	assert.Equal(t, "r-2026-12-22.3", same.Revision)
}

// server 的初始资料就是内置的一份:它过一遍线上结构必须原样被接受,金额与长度不变。
func TestDecode_TheBuiltinCatalogSurvivesTheWire(t *testing.T) {
	wire := syncwire.ModelCatalog{Revision: "r1"}
	want := builtin.BuiltinCatalog()
	cell := func(r *usagekit.Rate) *float64 {
		if r == nil {
			return nil
		}
		v := r.Float64()
		return &v
	}
	for i, m := range want.Models {
		e := syncwire.ModelCatalogEntry{Name: m.Name, ContextLength: m.ContextLength}
		for j, p := range m.Prices {
			e.Prices = append(e.Prices, syncwire.ModelCatalogPrice{
				EffectiveFrom: p.EffectiveFrom, Input: cell(&p.Price.Input), Output: cell(&p.Price.Output),
				CacheRead: cell(p.Price.CacheRead), CacheWrite5m: cell(p.Price.CacheWrite5m), CacheWrite1h: cell(p.Price.CacheWrite1h),
			})
			want.Models[i].Prices[j].SourceURL, want.Models[i].Prices[j].CheckedOn = "", ""
		}
		want.Models[i].Vendor = ""
		wire.Models = append(wire.Models, e)
	}
	data, err := json.Marshal(wire)
	require.NoError(t, err)
	got, err := model_catalog_svc.Decode(data)
	require.NoError(t, err)
	assert.Equal(t, want, got.Catalog)
}

// 整份拒绝:只要有一处不对,就当没取到。跳过坏项会让那个模型从表里消失、旧账改价。
func TestDecode_RejectsTheWholeAnswer(t *testing.T) {
	good := `{"name":"m","context_length":200000}`
	with := func(entry string) string { return `{"revision":"r","models":[` + good + `,` + entry + `]}` }
	cases := map[string]string{
		"not json":                  `{"revision":`,
		"null":                      `null`,
		"trailing data":             syncwiretest.ModelCatalog + `{}`,
		"unknown field on the top":  `{"revision":"r","models":[` + good + `],"extra":1}`,
		"unknown field on an entry": with(`{"name":"n","context_length":200000,"extra":1}`),
		"unknown field on a price":  with(`{"name":"n","prices":[{"effective_from":"2026-01-01","input":1,"output":2,"batch":1}]}`),
		"no models":                 `{"revision":"r","models":[]}`,
		"models absent":             `{"revision":"r"}`,
		"no revision":               `{"models":[` + good + `]}`,
		"unchanged with models":     `{"revision":"r","unchanged":true,"models":[` + good + `]}`,
		"nameless":                  with(`{"name":" ","context_length":200000}`),
		"series too broad":          with(`{"name":"*","context_length":200000}`),
		"neither length nor price":  with(`{"name":"n"}`),
		"length too small":          with(`{"name":"n","context_length":10}`),
		"negative length":           with(`{"name":"n","context_length":-1}`),
		"missing input":             with(`{"name":"n","prices":[{"effective_from":"2026-01-01","output":2}]}`),
		"negative price":            with(`{"name":"n","prices":[{"effective_from":"2026-01-01","input":-1,"output":2}]}`),
		"too many decimals":         with(`{"name":"n","prices":[{"effective_from":"2026-01-01","input":0.0000001,"output":2}]}`),
		"bad date":                  with(`{"name":"n","prices":[{"effective_from":"2026-13-01","input":1,"output":2}]}`),
		"same day twice": with(`{"name":"n","prices":[{"effective_from":"2026-01-01","input":1,"output":2},` +
			`{"effective_from":"2026-01-01","input":3,"output":2}]}`),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := model_catalog_svc.Decode([]byte(data))
			assert.Error(t, err, strings.TrimSpace(data))
		})
	}
}
