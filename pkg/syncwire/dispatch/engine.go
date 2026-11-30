package dispatch

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ── 生效引擎 ────────────────────────────────────────────────────────────────
//
// 成员指定的 → 最近的上级部门指定的 → 账号默认。引用的配置已删除或找不到时继续找下一级;
// 部门循环引用时每个部门只看一次,走完后照样落到账号默认。
//
// K 是宿主的标识类型(桌面端的本地 id、server 的同步标识),零值 = 没有引用;P 是宿主自己的
// 引擎配置类型,规则不看它的内容,只原样交还指针。

// EngineSource 是生效的引擎配置来自哪一级。
type EngineSource string

const (
	EngineSourceNone           EngineSource = "" // 哪一级都没有
	EngineSourceMember         EngineSource = "member"
	EngineSourceDepartment     EngineSource = "department"
	EngineSourceAccountDefault EngineSource = "account_default"
)

// MemberRefs 是成员的两条引用:自己指定的引擎配置与所在部门。只填 Department 即问
// 「跟随部门会落到哪份」。
type MemberRefs[K comparable] struct {
	Profile    K
	Department K
}

// DepartmentRefs 是部门的两条引用:上级部门与它给成员设的默认引擎配置。
type DepartmentRefs[K comparable] struct {
	Parent  K
	Profile K
}

// EngineLookup 是规则要读的三样数据,nil 表示没有(不存在或已删除)。规则逐级读、找到就停,
// 所以逐条查库的宿主不会多查;一次解析里同一个部门只读一次。给一批成员解析时用
// AccountEngines,不要每名成员各查一遍。
type EngineLookup[K comparable, P any] interface {
	Profile(id K) (*P, error)
	Department(id K) (*DepartmentRefs[K], error)
	AccountDefault() (*P, error)
}

// EffectiveEngine 是解析结果。Source 为 EngineSourceNone 时 Profile 为 nil;Department 只在
// Source 为 EngineSourceDepartment 时有值,是提供这份配置的部门。
type EffectiveEngine[K comparable, P any] struct {
	Profile    *P
	Source     EngineSource
	Department K
}

// ResolveEngine 解析一名成员生效的引擎配置。读取出错时原样返回错误,不当作「没有」。
func ResolveEngine[K comparable, P any](lookup EngineLookup[K, P], refs MemberRefs[K]) (EffectiveEngine[K, P], error) {
	var none K
	find := func(id K) (*P, error) {
		if id == none {
			return nil, nil
		}
		return lookup.Profile(id)
	}
	if p, err := find(refs.Profile); err != nil {
		return EffectiveEngine[K, P]{}, err
	} else if p != nil {
		return EffectiveEngine[K, P]{Profile: p, Source: EngineSourceMember}, nil
	}
	visited := map[K]bool{}
	for id := refs.Department; id != none && !visited[id]; {
		visited[id] = true
		d, err := lookup.Department(id)
		if err != nil {
			return EffectiveEngine[K, P]{}, err
		}
		if d == nil {
			break
		}
		if p, err := find(d.Profile); err != nil {
			return EffectiveEngine[K, P]{}, err
		} else if p != nil {
			return EffectiveEngine[K, P]{Profile: p, Source: EngineSourceDepartment, Department: id}, nil
		}
		id = d.Parent
	}
	p, err := lookup.AccountDefault()
	if err != nil || p == nil {
		return EffectiveEngine[K, P]{}, err
	}
	return EffectiveEngine[K, P]{Profile: p, Source: EngineSourceAccountDefault}, nil
}

// AccountEngines 是一次读出的账号数据(只含没删除的),给一批成员逐个解析时不再读取。
type AccountEngines[K comparable, P any] struct {
	Profiles    map[K]*P
	Departments map[K]DepartmentRefs[K]
	Default     *P // 账号默认;没有时为 nil
}

// Resolve 与 ResolveEngine 同一套规则。
func (a AccountEngines[K, P]) Resolve(refs MemberRefs[K]) EffectiveEngine[K, P] {
	eff, _ := ResolveEngine(accountLookup[K, P]{a}, refs) // 内存里的查找不会出错
	return eff
}

type accountLookup[K comparable, P any] struct{ account AccountEngines[K, P] }

func (l accountLookup[K, P]) Profile(id K) (*P, error) { return l.account.Profiles[id], nil }

func (l accountLookup[K, P]) Department(id K) (*DepartmentRefs[K], error) {
	d, ok := l.account.Departments[id]
	if !ok {
		return nil, nil
	}
	return &d, nil
}

func (l accountLookup[K, P]) AccountDefault() (*P, error) { return l.account.Default, nil }

// ── 引擎配置 → 判定输入 ──────────────────────────────────────────────────────

// modelRoutesKey 是配置里模型分级路由的键名,也用来指出坏掉的路由。
const modelRoutesKey = "modelRoutes"

// EngineFrom 把引擎配置换成判定用的那几项。有供应商的是 ModelProvider,ProviderKeys 列出它
// 会用到的全部供应商;没有的走 CLI 自身的登录(或自带凭据),是 ModelNative,一家都不列:
// 这时请求不经网关,分级路由不起作用。
func EngineFrom(syncID string, p syncwire.EngineProfilePayload) EngineProfile {
	engine := EngineProfile{SyncID: syncID, Name: p.Name, Runtime: p.Type, ModelSource: ModelNative}
	if key := strings.TrimSpace(p.ProviderKey); key != "" {
		engine.ModelSource = ModelProvider
		engine.ProviderKeys = providerKeys(key, p.Config.ModelRoutes)
	}
	return engine
}

// providerKeys 列出主供应商与分级路由用到的供应商:主供应商最前,路由按档位名(大写、去空白)
// 的字节序排列,同一家只列一次。
//
// 读不出的路由、没写供应商的档位在开跑时会被网关拒绝,这里用一个不可能存在的 key 占位,让
// 派发给出「找不到供应商」,而不是当作没有这条路由。
func providerKeys(main string, routes json.RawMessage) []string {
	keys := []string{main}
	if len(routes) == 0 {
		return keys
	}
	var parsed map[string]struct {
		ProviderKey string `json:"providerKey"`
	}
	if json.Unmarshal(routes, &parsed) != nil {
		return append(keys, modelRoutesKey)
	}
	type route struct{ alias, provider string }
	ordered := make([]route, 0, len(parsed))
	for alias, target := range parsed {
		r := route{strings.ToUpper(strings.TrimSpace(alias)), strings.TrimSpace(target.ProviderKey)}
		if r.provider == "" {
			r.provider = modelRoutesKey + "." + r.alias
		}
		ordered = append(ordered, r)
	}
	slices.SortFunc(ordered, func(a, b route) int {
		if c := strings.Compare(a.alias, b.alias); c != 0 {
			return c
		}
		return strings.Compare(a.provider, b.provider)
	})
	for _, r := range ordered {
		if !slices.Contains(keys, r.provider) {
			keys = append(keys, r.provider)
		}
	}
	return keys
}
