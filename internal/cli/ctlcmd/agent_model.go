package ctlcmd

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	syncdispatch "github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 成员的模型与思考力度覆盖（spec 2026-12-10「agrctl」）。覆盖只能在成员生效的那份引擎配置
// 的同一个模型来源里选，运行时支不支持覆盖由共享规则 pkg/syncwire/dispatch 判定——与成员
// 详情、执行者同一份规则。违反规则是用法错误（退出码 2），在发写请求之前就判；执行者仍会
// 再校验一遍（例如模型已被停用）。

const (
	overrideFollow          = "follow"           // 清除覆盖：跟随引擎配置
	overrideProviderDefault = "provider-default" // 跟随提供方的默认模型
	overrideCLIDefault      = "cli-default"      // 跟随 CLI 的默认模型
)

// effortLevels 是 --effort 接受的档位（与引擎配置的 reasoningEffort 同一组）。
var effortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// 「来源」的三种标记：成员设定 / 跟随引擎配置 / 存着的覆盖不适用（值是引擎配置实际跑的）。
const (
	settingFromMember        = "member"
	settingFromEngine        = "engine"
	settingFromNotApplicable = "not-applicable"
	// settingFromMemberUnavailable：成员的固定模型已停用或删除，这一轮回落到引擎配置的值。
	settingFromMemberUnavailable = "member (target unavailable)"
)

// memberOverrideNotes 是 help agent 里覆盖的规则（与成员详情相同）。
const memberOverrideNotes = `Model and effort (update only):
  The agent runs its engine's model and effort unless it overrides them. An override stays
  within the engine's model source: --model for an engine bound to a provider (a model of
  that provider, or provider-default), --cli-model for an engine using the CLI's own login
  (any model name the CLI takes, or cli-default). follow clears the override.
  openclaw, hermes and acp engines take no override; antigravity takes no effort.
  get agent shows what runs and where it comes from: member, engine, or not-applicable
  (the override is kept but does not fit the agent's current engine, which then decides).`

// memberOverrideFlags 是 update agent 的三个覆盖 flag。--model 与 --cli-model 写同一个字段，
// 同时给出就是「cannot be combined」。
func memberOverrideFlags() []*flagDef {
	a := func(w *writeCtx) *agentrewire.CtlAgent { return w.doc.GetAgent() }
	return []*flagDef{
		{name: "model", value: "<model>", field: "modelOverride", notEmpty: true,
			usage: "model override, engine bound to a provider: a model id of that provider, a numeric id, " +
				overrideProviderDefault + " or " + overrideFollow,
			apply: func(w *writeCtx, v string) error {
				o, err := w.providerModelOverride(v)
				if err == nil {
					a(w).ModelOverride = o
				}
				return err
			}},
		{name: "cli-model", value: "<model>", field: "modelOverride", notEmpty: true,
			usage: "model override, engine using the CLI's own login: a model name, " + overrideCLIDefault + " or " + overrideFollow,
			apply: func(w *writeCtx, v string) error {
				o, err := w.cliModelOverride(v)
				if err == nil {
					a(w).ModelOverride = o
				}
				return err
			}},
		{name: "effort", value: "<level>", field: "reasoningEffortOverride", notEmpty: true,
			usage: "reasoning effort override: " + strings.Join(effortLevels, " | ") + " or " + overrideFollow,
			apply: func(w *writeCtx, v string) error {
				effort, err := w.effortOverride(v)
				if err == nil {
					a(w).ReasoningEffortOverride = effort
				}
				return err
			}},
	}
}

// memberEngine 是被更新的成员生效的那份引擎配置；成员没有任何一级的引擎配置时是用法错误。
// 不支持成员覆盖的运行时同样在这里拒绝。
func (w *writeCtx) memberEngine(flag string) (*agentrewire.CtlEngine, error) {
	agent := w.target.GetAgent()
	it := w.cat.byID(agentrewire.CtlKind_CTL_KIND_ENGINE, agent.GetEngineId())
	if it == nil {
		return nil, usageErrorf("--%s: agent %s has no engine configuration", flag, agent.GetName())
	}
	e := it.GetEngine()
	if !syncdispatch.MemberOverrideSupported(e.GetType()) {
		return nil, usageErrorf("--%s: engine %s (%s) does not support member overrides", flag, e.GetName(), e.GetType())
	}
	return e, nil
}

// providerModelOverride 解析 --model：生效引擎配置要绑着提供方，模型要在该提供方下。
func (w *writeCtx) providerModelOverride(v string) (*agentrewire.CtlModelOverride, error) {
	if v == overrideFollow {
		return nil, nil
	}
	e, err := w.memberEngine("model")
	if err != nil {
		return nil, err
	}
	if e.GetProviderId() == 0 {
		return nil, usageErrorf("--model: engine %s uses the CLI's own login; use --cli-model", e.GetName())
	}
	o := &agentrewire.CtlModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderId: e.GetProviderId()}
	if v == overrideProviderDefault {
		return o, nil
	}
	if o.ModelId, err = w.modelUnder(e.GetProviderId(), v); err != nil {
		return nil, err
	}
	return o, nil
}

// modelUnder 把 --model 的值解析成提供方下那个模型的 id：该提供方下的 ModelID 或数字 id。
// 不在该提供方下是用法错误（它不在这个模型来源里）；同名的多个模型走通常的歧义提示。
func (w *writeCtx) modelUnder(providerID int64, v string) (int64, error) {
	if id, err := strconv.ParseInt(v, 10, 64); err == nil {
		if it := w.cat.byID(agentrewire.CtlKind_CTL_KIND_MODEL, id); it != nil && it.GetModel().GetProviderId() == providerID {
			return id, nil
		}
	}
	var matches []*agentrewire.CtlModel
	for _, m := range w.cat.modelsOf(providerID) {
		if m.GetModelId() == v {
			matches = append(matches, m)
		}
	}
	switch len(matches) {
	case 0:
		return 0, usageErrorf("--model: provider %s has no model %q", w.cat.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, providerID), v)
	case 1:
		return matches[0].GetId(), nil
	default:
		it, err := w.cat.locate(kindModel, w.cat.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, providerID)+"/"+v)
		if err != nil {
			return 0, err
		}
		return docOf(it).id, nil
	}
}

// cliModelOverride 解析 --cli-model：生效引擎配置要走 CLI 自身登录。CLI 的模型是自由文本，
// 交给 CLI 自己认。
func (w *writeCtx) cliModelOverride(v string) (*agentrewire.CtlModelOverride, error) {
	if v == overrideFollow {
		return nil, nil
	}
	e, err := w.memberEngine("cli-model")
	if err != nil {
		return nil, err
	}
	if e.GetProviderId() != 0 {
		return nil, usageErrorf("--cli-model: engine %s is bound to provider %s; use --model",
			e.GetName(), w.cat.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, e.GetProviderId()))
	}
	o := &agentrewire.CtlModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: e.GetType()}
	if v != overrideCLIDefault {
		o.CliModel = v
	}
	return o, nil
}

// effortOverride 解析 --effort：生效运行时要真的下发思考力度。
func (w *writeCtx) effortOverride(v string) (string, error) {
	if v == overrideFollow {
		return "", nil
	}
	if !slices.Contains(effortLevels, v) {
		return "", usageErrorf("--effort: unknown level %q (one of: %s | %s)", v, strings.Join(effortLevels, " | "), overrideFollow)
	}
	e, err := w.memberEngine("effort")
	if err != nil {
		return "", err
	}
	if !syncdispatch.ReasoningEffortSupported(e.GetType()) {
		return "", usageErrorf("--effort: engine %s (%s) does not take a reasoning effort", e.GetName(), e.GetType())
	}
	return v, nil
}

// settingView 是 get agent 里模型 / 力度的一项：实际跑的值与它的来源。
type settingView struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// memberSettings 是 get agent 的模型与力度两项。成员没有引擎配置、或运行时不支持成员覆盖
// 时两项都没有；运行时不下发思考力度时没有力度那一项。
func (c *catalog) memberSettings(a *agentrewire.CtlAgent) (model, effort *settingView) {
	it := c.byID(agentrewire.CtlKind_CTL_KIND_ENGINE, a.GetEngineId())
	if it == nil || !syncdispatch.MemberOverrideSupported(it.GetEngine().GetType()) {
		return nil, nil
	}
	e := it.GetEngine()
	model = &settingView{
		Value:  c.effectiveModel(e, a),
		Source: settingSource(a.GetModelOverride() != nil, a.GetModelOverrideApplicable()),
	}
	if a.GetModelOverrideUnavailable() {
		model.Source = settingFromMemberUnavailable
	}
	// 运行时不下发力度时，存着的力度覆盖照样显示（标不适用）；什么都没存就没有这一项。
	if syncdispatch.ReasoningEffortSupported(e.GetType()) || a.GetReasoningEffortOverride() != "" {
		value := a.GetEffectiveReasoningEffort()
		if value == "" {
			value = "default"
		}
		effort = &settingView{
			Value:  value,
			Source: settingSource(a.GetReasoningEffortOverride() != "", a.GetReasoningEffortOverrideApplicable()),
		}
	}
	return model, effort
}

func settingSource(overridden, applicable bool) string {
	switch {
	case !overridden:
		return settingFromEngine
	case applicable:
		return settingFromMember
	default:
		return settingFromNotApplicable
	}
}

// effectiveModel 写出实际跑的模型：绑提供方时是 提供方/ModelID（提供方默认时写出那个默认
// 模型并注明），走 CLI 登录时是交给 CLI 的模型，跟随 CLI 默认时是它实际解析成的型号并注明。
func (c *catalog) effectiveModel(e *agentrewire.CtlEngine, a *agentrewire.CtlAgent) string {
	if e.GetProviderId() == 0 {
		if m := a.GetEffectiveCliModel(); m != "" {
			return m
		}
		return cliDefaultValue(a)
	}
	if id := a.GetEffectiveModelId(); id != 0 {
		return c.path(agentrewire.CtlKind_CTL_KIND_MODEL, id)
	}
	provider := c.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, e.GetProviderId())
	if p := c.byID(agentrewire.CtlKind_CTL_KIND_PROVIDER, e.GetProviderId()); p != nil {
		if def := c.defaultModelID(p.GetProvider()); def != "" {
			return fmt.Sprintf("%s/%s (provider default)", provider, def)
		}
	}
	return provider + " (provider default)"
}

// cliDefaultValue 是跟随 CLI 默认时的那一项：执行者（账号模式下是 agrctl 自己）解析出的实际
// 型号；解析不出时写 CLI default 与简短原因，执行者什么都没报（旧版本）时也照实说。
func cliDefaultValue(a *agentrewire.CtlAgent) string {
	if m := a.GetCliDefaultModel(); m != "" {
		return m + " (CLI default)"
	}
	reason := a.GetCliDefaultUnresolved()
	if reason == "" {
		reason = "the executor did not report it"
	}
	return "CLI default (model not resolved: " + reason + ")"
}

// resolveCLIDefault 是账号模式 get agent 的那一步：账号 server 不查 CLI 目录，agrctl 与控制台
// 同一个来源去查（派发计划里第一台能跑它的设备）。成员不跟随 CLI 默认时不连 relay。
func (c *catalog) resolveCLIDefault(s *sys, a *agentrewire.CtlAgent) {
	it := c.byID(agentrewire.CtlKind_CTL_KIND_ENGINE, a.GetEngineId())
	if it == nil || !ctlaccount.FollowsCLIDefault(it.GetEngine(), a) {
		return
	}
	acct := newAccountChat(s, c.x, c.args)
	defer acct.Close()
	acct.ResolveCLIDefault(context.Background(), a, it.GetEngine())
}
