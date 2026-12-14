// Package sessionengine 回答「一条已有会话用哪份引擎配置」的只读那一半（spec 2026-11-25
// 决策 10：会话第一轮钉住设备与引擎配置，此后不再改变）。会话在哪台设备、哪个目录不归它管，
// 由 dispatch_svc 的 SessionPlace / SessionCwd 回答。
//
// 单开一个叶子包而不是留在 chat_svc：chat_svc 的轮次入口、它的只读读者（工具审批、提问
// 应答、ctl 详情、会话头）与 chat_svc/peerstream 交给账号对端的会话摘要要同一份口径，
// 而 peerstream 是 chat_svc 的叶子，反向 import 不成立（与 projectsync 同一理由）。
//
// 写的那一半（第一轮按派发结果钉住）在 chat_svc：只有起一轮的入口才派发、才写库。
package sessionengine

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/svcerr"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

var sessionEngineErrors = svcerr.Reporter{LogMessage: "chat_svc.sessionengine: operation failed", CallerSkip: 1}

func operationFailedWithCause(ctx context.Context, cause error, fields ...zap.Field) error {
	return sessionEngineErrors.OperationFailedWithCause(ctx, cause, fields...)
}

// EffectiveFunc 成员生效的引擎配置（成员自己引用的 › 部门链 › 账号默认，agent_svc 的那条
// 继承链）；无处可用时为 nil。
type EffectiveFunc func(ctx context.Context, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error)

var effective EffectiveFunc

// RegisterEffective 由 bootstrap 接上 agent_svc 的生效解析。未注册时一律视为「没有生效的
// 引擎配置」。
func RegisterEffective(fn EffectiveFunc) { effective = fn }

// Effective 成员此刻生效的引擎配置；没有（或未接线）时为 nil。
func Effective(ctx context.Context, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	if effective == nil || a == nil {
		return nil, nil
	}
	return effective(ctx, a)
}

// EffectiveBatchFunc 一批成员各自生效的引擎配置，按成员 id 索引；无处可用的成员不在结果里。
// 读取次数与成员数无关（ListAgents 的 SQL 条数不随 agent 数增长）。
type EffectiveBatchFunc func(ctx context.Context, agents []*agent_entity.Agent) (map[int64]*engine_profile_entity.EngineProfile, error)

var effectiveBatch EffectiveBatchFunc

// RegisterEffectiveBatch 由 bootstrap 接上 department_svc 的批量生效解析。
func RegisterEffectiveBatch(fn EffectiveBatchFunc) { effectiveBatch = fn }

// EffectiveAll 一批成员各自生效的引擎配置。接了批量口就一次解析；没接时逐个走 Effective
// （单测与未装配的宿主）。
func EffectiveAll(ctx context.Context, agents []*agent_entity.Agent) (map[int64]*engine_profile_entity.EngineProfile, error) {
	if effectiveBatch != nil {
		return effectiveBatch(ctx, agents)
	}
	out := make(map[int64]*engine_profile_entity.EngineProfile, len(agents))
	for _, a := range agents {
		p, err := Effective(ctx, a)
		if err != nil {
			return nil, err
		}
		if a != nil && p != nil {
			out[a.ID] = p
		}
	}
	return out, nil
}

// Pinned 已钉住的会话用的引擎配置；ok=false 表示还没钉（第一轮由派发决定）。钉住的是那份配置
// 此刻的设置，被删的按最后的设置。
func Pinned(ctx context.Context, sess *chat_entity.Session) (*engine_profile_entity.EngineProfile, bool, error) {
	if !sess.Pinned() {
		return nil, false, nil
	}
	profile, err := engine_profile_repo.EngineProfile().FindAnyStatus(ctx, sess.EngineProfileID)
	if err != nil {
		return nil, false, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID), zap.Int64("engineProfileId", sess.EngineProfileID))
	}
	if profile == nil {
		return nil, false, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	return profile, true, nil
}

// ForSession 会话的引擎配置，给只读的读者：已钉住就是钉住的那份；还没钉（建好还没跑过第一轮
// 的会话）时是成员此刻生效的那份。都没有时为 nil。
func ForSession(ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	profile, ok, err := Pinned(ctx, sess)
	if err != nil || ok {
		return profile, err
	}
	return Effective(ctx, a)
}

// ForSessionWithMember 是 ForSession 再叠上成员覆盖（WithMemberOverride）：会话「跟随」那一层
// 实际会拿到的模型与力度。要读模型 / 力度的读者（LoadSession 的跟随值、改会话模型）用它；
// 只看类型 / 名字的读者用 ForSession，不为此多解析一次成员生效的配置。
func ForSessionWithMember(ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	profile, pinned, err := Pinned(ctx, sess)
	if err != nil {
		return nil, err
	}
	if pinned {
		return WithMemberOverride(ctx, a, profile)
	}
	// 还没钉住：用的就是成员生效的那份，不必再解析一次来比较。
	profile, err = Effective(ctx, a)
	if err != nil || profile == nil {
		return profile, err
	}
	return withMemberModel(ctx, a, profile)
}

// WithMemberOverride 把成员的模型 / 力度覆盖落到会话用的这份引擎配置上（spec 2026-12-10
// 决策 3：会话 > 成员 > 引擎配置；会话那一层由各消费点照旧叠在结果之上）。
//
// 只有这份正是成员此刻生效的那份时才用（决策 4：会话这次改用了别的配置、或钉住的配置后来
// 不再是成员生效的那份，都完全按那份配置跑）；哪一项适用只有共享规则一份
// （agent_entity.MemberModelFor → dispatch.ApplyMemberOverride），不适用的那一项按引擎配置跑。
//
// 覆盖写在交回的**副本**上，引擎配置的身份（ID、同步标识）不变 —— 钉住与派发看的仍是它；
// 下游（本机 runtime、agentred 的线上引擎配置与 keys-only 目标）照旧只读 LLMModelKey /
// DefaultModel / ReasoningEffort。成员没设任何覆盖时原样交回，不解析成员生效的配置。
func WithMemberOverride(
	ctx context.Context, a *agent_entity.Agent, p *engine_profile_entity.EngineProfile,
) (*engine_profile_entity.EngineProfile, error) {
	if p == nil || a == nil {
		return p, nil
	}
	if o := a.GetMemberOverride(); o.Model == nil && o.ReasoningEffort == "" {
		return p, nil
	}
	member, err := Effective(ctx, a)
	if err != nil {
		return nil, err
	}
	if member == nil || !dispatch.SessionUsesMemberEngine(p.ID, member.ID) {
		return p, nil
	}
	return withMemberModel(ctx, a, p)
}

// withMemberModel 把成员覆盖中适用的那几项（MemberModel）写到 p 的副本上；一项都不适用时
// 原样交回 p。调用方已确认 p 就是成员生效的那份。
func withMemberModel(
	ctx context.Context, a *agent_entity.Agent, p *engine_profile_entity.EngineProfile,
) (*engine_profile_entity.EngineProfile, error) {
	m, err := MemberModel(ctx, a, p)
	if err != nil {
		return nil, err
	}
	if !m.ModelOverridden && !m.EffortOverridden {
		return p, nil
	}
	out := *p
	if m.ModelOverridden {
		out.LLMModelKey, out.DefaultModel = m.ModelKey, m.CLIModel
	}
	if m.EffortOverridden {
		out.ReasoningEffort = m.ReasoningEffort
	}
	return &out, nil
}

// MemberModel 是成员覆盖落到 p（调用方已确认是成员生效的那份）之后这一轮实际跑的值：哪一项
// 适用由共享规则判定（agent_entity.MemberModelFor → dispatch.ApplyMemberOverride）；模型覆盖
// 指向的固定模型已被停用 / 删除 / 不再属于该供应商时，这一轮的模型回落到跟随（规格「不适用的
// 判定」末段：不把失效的 key 交给这一轮去硬失败），ModelOverridden 为 false、模型取 p 的，
// 力度覆盖照用。轮次入口与所有「跟随」显示（会话列表、新会话草稿）都走这一份，显示的就是
// 下一轮会跑的值。
func MemberModel(
	ctx context.Context, a *agent_entity.Agent, p *engine_profile_entity.EngineProfile,
) (dispatch.MemberModel, error) {
	profile := p.OverrideProfile()
	m := a.MemberModelFor(profile)
	if !m.ModelOverridden {
		return m, nil
	}
	usable, err := providerModelUsable(ctx, a.GetMemberOverride().Model)
	if err != nil {
		return dispatch.MemberModel{}, err
	}
	if !usable {
		return m.WithUnavailableModelTarget(profile), nil
	}
	return m, nil
}

// MemberModelsBatchFunc 是 MemberModel 的批量形态：一批成员的覆盖落到各自生效的配置（profiles，
// 按成员 id）之后的结果，与 MemberModel 同一口径；没有生效配置的成员不在结果里。读取次数与成员数
// 无关。
type MemberModelsBatchFunc func(
	ctx context.Context, agents []*agent_entity.Agent, profiles map[int64]*engine_profile_entity.EngineProfile,
) (map[int64]dispatch.MemberModel, error)

var memberModelsBatch MemberModelsBatchFunc

// RegisterMemberModelsBatch 由 bootstrap 接上 department_svc 的批量解析（MemberModels）。
func RegisterMemberModelsBatch(fn MemberModelsBatchFunc) { memberModelsBatch = fn }

// MemberModels 一批成员各自这一层之后实际跑的值（侧栏成员列表）。接了批量口就一次解析；没接时
// 逐个走 MemberModel（单测与未装配的宿主），与 EffectiveAll 同理。
func MemberModels(
	ctx context.Context, agents []*agent_entity.Agent, profiles map[int64]*engine_profile_entity.EngineProfile,
) (map[int64]dispatch.MemberModel, error) {
	if memberModelsBatch != nil {
		return memberModelsBatch(ctx, agents, profiles)
	}
	out := make(map[int64]dispatch.MemberModel, len(agents))
	for _, a := range agents {
		p := profiles[a.ID]
		if p == nil {
			continue
		}
		m, err := MemberModel(ctx, a, p)
		if err != nil {
			return nil, err
		}
		out[a.ID] = m
	}
	return out, nil
}

// providerModelUsable 报告模型覆盖还能不能跑：只有供应商来源的固定模型要查目录（模型在、已启用、
// 属于所选供应商）；供应商默认与 CLI 来源（自由文本）没有可失效的目标。
func providerModelUsable(ctx context.Context, o *syncwire.ModelOverride) (bool, error) {
	if !dispatch.HasModelTarget(o) {
		return true, nil
	}
	repo := llm_provider_repo.LLMProvider()
	model, err := repo.FindModelByKey(ctx, o.ModelKey)
	if err != nil {
		return false, operationFailedWithCause(ctx, err, zap.String("modelKey", o.ModelKey))
	}
	if !model.IsEnabled() {
		return false, nil
	}
	provider, err := repo.FindByKey(ctx, o.ProviderKey)
	if err != nil {
		return false, operationFailedWithCause(ctx, err, zap.String("providerKey", o.ProviderKey))
	}
	return provider != nil && provider.ID == model.ProviderID, nil
}
