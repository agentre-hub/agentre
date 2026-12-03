package engine_profile_entity

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 十四个**单类型独占**设置落在 config_json 这一列，形状就是同步契约的
// syncwire.EngineProfileConfig —— 键表只在契约里定义一份，本机的列、同步载荷的
// config 对象与 web API 是同一组 camelCase 键。
//
// 这些字段与收放它们的四个方法都长在 EngineProfile 上：设置只有这一份，执行视图按值
// 嵌入它，视图上的调用就是提升来的同一个方法。
//
// 为什么它们合成一列而不是各占一列：engine_profiles 是所有运行时类型共用的一张表，
// 而这些格里没有一格被两种类型同时认领 —— model_routes / default_permission_mode /
// default_model 只有 claudecode 认，sandbox / approval 只有 codex 认，四个 openclaw_*
// 只有 openclaw 认，hermes_* 只有 hermes 认，acpCommand / acpArgs 只有 acp 认。
// 其余类型的行上它们恒为空串，
// 且 kinds.go 的 ValidateExtra 会逐条拒绝写入。列的形态因此表达不出任何约束，只是把
// 「谁认识哪些字段」这件事在 schema 里又抄了一遍 —— 而那件事的真相源是 BackendKind。
//
// 代价是这些格不能再当查询条件（JSON 列上没有索引）。这不损失任何东西：全仓没有
// 一处按它们查询或排序，它们只在「取出这条后端 → 发起一轮」这一条路上被读。

// emptyModelRoutes 是 model_routes 这一格的「没配」形态。历史列带
// NOT NULL DEFAULT '{}'，读出来永远是 "{}" 而不是空串，消费侧（isEmptyJSONObject /
// ParseModelRoutes）也按这个形状写的 —— SetConfig 因此把缺键还原成 "{}"
// 而不是 ""，让换存储这件事对上层完全不可见。
const emptyModelRoutes = "{}"

// Config 把 Go 字段上的独占设置收成同步契约的形状。空路由不留键：否则每一行
// 非 claudecode 后端都平白带一个 {"modelRoutes":{}}。
func (p *EngineProfile) Config() syncwire.EngineProfileConfig {
	cfg := syncwire.EngineProfileConfig{
		Sandbox:               p.Sandbox,
		Approval:              p.Approval,
		DefaultPermissionMode: p.DefaultPermissionMode,
		DefaultModel:          p.DefaultModel,
		OpenClawGatewayURL:    p.OpenClawGatewayURL,
		OpenClawAgentID:       p.OpenClawAgentID,
		OpenClawDefaultModel:  p.OpenClawDefaultModel,
		OpenClawSessionMode:   p.OpenClawSessionMode,
		HermesURL:             p.HermesURL,
		HermesAuthProvider:    p.HermesAuthProvider,
		HermesUserID:          p.HermesUserID,
		ACPCommand:            p.ACPCommand,
		ACPArgs:               p.ACPArgs,
	}
	if routes := strings.TrimSpace(p.ModelRoutes); !isEmptyJSONObject(routes) {
		cfg.ModelRoutes = json.RawMessage(routes)
	}
	return cfg
}

// SetConfig 用 cfg **整体替换**全部独占设置：cfg 里缺席的键一律变空，不沿用旧值。
func (p *EngineProfile) SetConfig(cfg syncwire.EngineProfileConfig) {
	p.ModelRoutes = emptyModelRoutes
	if len(cfg.ModelRoutes) > 0 {
		p.ModelRoutes = string(cfg.ModelRoutes)
	}
	p.Sandbox = cfg.Sandbox
	p.Approval = cfg.Approval
	p.DefaultPermissionMode = cfg.DefaultPermissionMode
	p.DefaultModel = cfg.DefaultModel
	p.OpenClawGatewayURL = cfg.OpenClawGatewayURL
	p.OpenClawAgentID = cfg.OpenClawAgentID
	p.OpenClawDefaultModel = cfg.OpenClawDefaultModel
	p.OpenClawSessionMode = cfg.OpenClawSessionMode
	p.HermesURL = cfg.HermesURL
	p.HermesAuthProvider = cfg.HermesAuthProvider
	p.HermesUserID = cfg.HermesUserID
	p.ACPCommand = cfg.ACPCommand
	p.ACPArgs = cfg.ACPArgs
}

// MarshalConfig 把独占字段收进 p.ConfigJSON。写库前调用（见
// engine_profile_repo 的 Create / Update）。
//
// 全空时给出 "{}" 而不是 "null"：列是 NOT NULL DEFAULT '{}'，而 "null" 会让下一次
// UnmarshalConfig 解出一个 nil 配置。
func (p *EngineProfile) MarshalConfig() error {
	if p == nil {
		return nil
	}
	// json.Marshal 会校验 RawMessage 的内容，坏路由在这里就报出来而不是写进库。
	out, err := json.Marshal(p.Config())
	if err != nil {
		return fmt.Errorf("marshal agent backend config: %w", err)
	}
	p.ConfigJSON = string(out)
	return nil
}

// UnmarshalConfig 把 p.ConfigJSON 摊回独占字段。读库后调用（见
// engine_profile_repo 的 hydrateConfig）；绕过仓储裸读行的路径（同步上行的
// FindRow）同样要调它，否则拿到的是一排零值。
//
// 坏 JSON 报错而不是静默清零：这些格的零值都是**合法取值**（空 sandbox = 走 CLI
// 默认，空网关地址 = 还没配），清零之后没有任何一处会觉得不对。
func (p *EngineProfile) UnmarshalConfig() error {
	if p == nil {
		return nil
	}
	var cfg syncwire.EngineProfileConfig
	if raw := strings.TrimSpace(p.ConfigJSON); raw != "" && raw != emptyModelRoutes {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return fmt.Errorf("unmarshal agent backend config: %w", err)
		}
	}
	p.SetConfig(cfg)
	return nil
}
