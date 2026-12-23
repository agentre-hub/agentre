// Package model_catalog_svc 从账号 server 取最新的模型资料(官方价与上下文长度)、存在本机、
// 换进本进程使用的那一份。桌面端与 agentred 共用这一份实现,账号、请求、落盘与换上的地方
// 由宿主注入。
//
// 用哪一份:登录着且手里有这台 server 给的资料时用它,否则用程序内置的。资料不是账号数据,
// 但它属于一台 server —— 登出或换 server 之后不再沿用。取不到就继续用已有的。
package model_catalog_svc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// Answer 是一次读取的应答里可以用的内容。
type Answer struct {
	Revision string
	// Unchanged 为 true 表示请求带的版本号仍是当前的,Catalog 为空。
	Unchanged bool
	Catalog   usagekit.Catalog
}

// Decode 读一份应答。整份要么可用要么拒绝:解析不了、带未知字段、整表为空、任何一项不合
// usagekit 的校验,都返回错误。不挑着用 —— 少一项就是那个模型从表里消失,旧账跟着改价。
func Decode(data []byte) (Answer, error) {
	var wire syncwire.ModelCatalog
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return Answer{}, fmt.Errorf("decode model catalog: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Answer{}, errors.New("model catalog: data after the answer")
	}
	switch {
	case wire.Revision == "":
		return Answer{}, errors.New("model catalog: no revision")
	case wire.Unchanged && len(wire.Models) > 0:
		return Answer{}, errors.New("model catalog: unchanged answer with models")
	case wire.Unchanged:
		return Answer{Revision: wire.Revision, Unchanged: true}, nil
	case len(wire.Models) == 0:
		return Answer{}, errors.New("model catalog: no models")
	}
	out := Answer{Revision: wire.Revision}
	for _, e := range wire.Models {
		entry, err := modelEntry(e)
		if err != nil {
			return Answer{}, fmt.Errorf("model catalog: entry %q: %w", e.Name, err)
		}
		out.Catalog.Models = append(out.Catalog.Models, entry)
	}
	return out, nil
}

func modelEntry(e syncwire.ModelCatalogEntry) (usagekit.ModelEntry, error) {
	out := usagekit.ModelEntry{Name: e.Name, ContextLength: e.ContextLength}
	if usagekit.Normalize(e.Name) == "" {
		return out, errors.New("no name")
	}
	if strings.Contains(e.Name, "*") {
		if err := usagekit.ValidatePattern(e.Name); err != nil {
			return out, err
		}
	}
	if e.ContextLength == 0 && len(e.Prices) == 0 {
		return out, errors.New("neither context length nor price")
	}
	if e.ContextLength != 0 {
		if _, err := usagekit.ValidateContextLength(float64(e.ContextLength)); err != nil {
			return out, err
		}
	}
	days := map[string]bool{}
	for _, p := range e.Prices {
		if _, err := time.Parse(time.DateOnly, p.EffectiveFrom); err != nil || days[p.EffectiveFrom] {
			return out, fmt.Errorf("bad or repeated effective date %q", p.EffectiveFrom)
		}
		days[p.EffectiveFrom] = true
		price, err := usagekit.ValidatePrice(usagekit.PriceDraft{
			Input: p.Input, Output: p.Output,
			CacheRead: p.CacheRead, CacheWrite5m: p.CacheWrite5m, CacheWrite1h: p.CacheWrite1h,
		})
		if err != nil {
			return out, err
		}
		out.Prices = append(out.Prices, usagekit.DatedPrice{EffectiveFrom: p.EffectiveFrom, Price: price})
	}
	return out, nil
}
