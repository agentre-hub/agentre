package chat_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// 会话级 LLM 供应商：切换入口 + 有效供应商解析的唯一口径。
// 规格：docs/specs/2026-08-10-session-provider-switch.md

// effectiveProviderKey 是「这条会话下一轮用哪个供应商」的**唯一**解析口（spec
// 「有效供应商解析（唯一口径）」）：会话级 provider_key 非空取它，否则取 agent 绑定；
// 两者皆空表示无供应商，即 CLI 自身登录态。
//
// 任何消费点（turn 解析、网关 token、CLI env/config 门控、goal 入口、LoadSession 展示、
// 复制启动命令、远端 wire）都必须走这里，不得再各自直接读 be.LLMProviderKey —— 各读各的
// 正是「会话选了供应商却打到 agent 绑定那家」的成因。goal 尤其不能漏：它与 turn 共用同
// 一个 CLI 会话池，两边解析不一致会让启动期比对键（决策 4）反复翻转、把在用的子进程
// evict 掉重 spawn。
func effectiveProviderKey(sess *chat_entity.Session, be *engine_profile_entity.Backend) string {
	var sessKey, agentKey string
	if sess != nil {
		sessKey = sess.ProviderKey
	}
	if be != nil {
		agentKey = be.LLMProviderKey
	}
	if strings.TrimSpace(sessKey) != "" {
		return sessKey
	}
	if strings.TrimSpace(agentKey) != "" {
		return agentKey
	}
	return ""
}

// providerKeyOf 是「本轮解析出来的这家供应商的 key」，nil（CLI 自身登录态，没有任何
// 供应商）返回空串。turn 侧把它交给网关 token 用：解析后的 prov 才是真正会被请求打到的
// 那家（会话所选缺失/停用时已回退过），拿 effectiveProviderKey 的原始值反而会让回退的
// 那一轮在网关上 502。
func providerKeyOf(prov *llm_provider_entity.LLMProvider) string {
	if prov == nil {
		return ""
	}
	return prov.ProviderKey
}

// resolveEffectiveProvider 把 effectiveProviderKey 解析成 provider 实体，供**展示侧**
// 消费点（LoadSession 的供应商类型/上下文窗口、复制启动命令）使用。
//
// 会话所选供应商缺失/停用/与后端 kind 不兼容时回落 agent 绑定 —— 与 turn 侧
// sessionProviderOverride 同一段代码、同一套回退语义，展示因此不会与真正会执行的那家
// 供应商说两套话（回退 notice 只在真正跑轮时产出，展示侧丢弃）。
//
// 返回的 error 只来自 agent 绑定那一次查询：调用方（复制启动命令）沿用既有的「查询
// 失败即报错」；会话所选 key 的查询失败按回退处理，不把展示整块打挂。
func (s *chatSvc) resolveEffectiveProvider(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
) (*llm_provider_entity.LLMProvider, error) {
	if be == nil {
		return nil, nil
	}
	var base *llm_provider_entity.LLMProvider
	if be.LLMProviderKey != "" {
		var err error
		base, err = llm_provider_repo.LLMProvider().FindByKey(ctx, be.LLMProviderKey)
		if err != nil {
			return nil, err
		}
	}
	if sess == nil || strings.TrimSpace(sess.ProviderKey) == "" {
		return base, nil
	}
	prov, _, err := s.sessionProviderOverride(ctx, be, sess.ProviderKey, sess.ModelKey, base)
	if err != nil {
		// 展示路径容忍 fixed-model 目标失效：strict-block 只在真正跑轮时强制（决策 7），
		// LoadSession / 复制启动命令不能因为目标失效就整块打挂 —— 前端 Picker 的
		// invalid 标记（目录里解析不出 target）负责呈现「目标已失效」。这里回落到 agent
		// 绑定供头部展示，next 轮仍会被 turn 入口严格阻止。
		return base, nil //nolint:nilerr // 展示路径故意容忍目标失效，不把 LoadSession 整块打挂
	}
	return prov, nil
}

// SetChatSessionModelTarget 切换已有会话的 LLM ModelTarget（spec 2026-08-11 决策 1）。
//
// 只写 chat_sessions.provider_key + model_key 两列（同一原子语句）：agent / backend /
// cli_path / reasoning_effort / permission mode / cwd / 钉住的引擎配置与设备一律不动（硬不变量
// 2），也不写回 agent 绑定。允许在轮中调用：本轮已 spawn 的子进程不受影响，新 target 自
// 下一轮生效（决策 8），所以这里不加 turn 锁、也不 evict 任何东西。
//
// 校验与新建会话同一套口径（validateSessionModelTarget）：provider-default 校验 provider
// 存在 / active / enabled / 与后端 kind 兼容；fixed-model 再校验 model 存在 / enabled /
// 归属该 provider；inherit-agent（双空）不校验。不通过一律拒绝写库并原样报错，会话保持原
// target —— 不产生「写进去了但下一轮必然失败」的会话。
//
// no-op：选中当前已生效的同一**完整组合**（ProviderKey + ModelKey 都相同）不写库、也不
// 追加 notice —— 否则每点一次就往 transcript 里塞一条「已改用 X」。（spec 决策 1：组合
// 比较，不能只比 providerKey。）
//
// 错误码：
//   - SessionID <= 0 → InvalidParameter
//   - 会话不存在 → ChatSessionNotFound
//   - agent/backend 解析不出来 → AgentNotFound / ChatAgentNoBackend
//   - 所选 provider/model 不可用 → ChatAgentNotChattable / LLMProviderModel* 系列
func (s *chatSvc) SetChatSessionModelTarget(ctx context.Context, req *SetChatSessionModelTargetRequest) (*SetChatSessionModelTargetResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	lk := s.modelChoiceLock(req.SessionID)
	lk.Lock()
	defer lk.Unlock()
	providerKey := strings.TrimSpace(req.ProviderKey)
	modelKey := strings.TrimSpace(req.ModelKey)

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", req.SessionID))
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	be, err := sessionProviderBackend(ctx, sess)
	if err != nil {
		return nil, err
	}
	// 选中的就是当前生效的同一完整组合（弹层里点已选中的行）：什么都不变，不写库也不
	// 追加 notice。组合比较：同一 provider 的 provider-default 与 fixed-model 是两个不同
	// 目标，不能因为 providerKey 相同就误判为 no-op。
	if providerKey == sess.ProviderKey && modelKey == sess.ModelKey && sess.CLIModelMode == "" && sess.CLIModel == "" {
		return &SetChatSessionModelTargetResponse{
			ProviderKey: providerKey, ModelKey: modelKey,
			AgentProviderKey: be.LLMProviderKey, AgentModelKey: be.LLMModelKey,
		}, nil
	}
	// 校验顺带解析出的实体留着给 notice 当展示名（2026-08-10 显示缺陷修复决策 1）：
	// 校验已经查过一次，不再为取名字重复查询。
	prov, model, err := s.validateSessionModelTarget(ctx, be, providerKey, modelKey)
	if err != nil {
		return nil, err
	}
	if err := chat_repo.Session().UpdateModelTarget(ctx, sess.ID, providerKey, modelKey); err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", sess.ID))
	}
	sess.ProviderKey = providerKey
	sess.ModelKey = modelKey
	sess.CLIModelMode, sess.CLIModel = "", ""
	logger.Ctx(ctx).Info("chat_svc.SetChatSessionModelTarget: session model target switched",
		zap.Int64("sessionId", sess.ID),
		zap.String("providerKey", providerKey),
		zap.String("modelKey", modelKey),
		zap.String("agentProviderKey", be.LLMProviderKey),
		zap.String("backendType", be.Type))
	providerName := ""
	if prov != nil {
		providerName = prov.Name
	}
	s.appendProviderSwitchNotice(ctx, sess, be, providerKey, modelKey, providerName, model.DisplayName())
	return &SetChatSessionModelTargetResponse{
		ProviderKey: providerKey, ModelKey: modelKey,
		AgentProviderKey: be.LLMProviderKey, AgentModelKey: be.LLMModelKey,
	}, nil
}

// SetChatSessionReasoningEffort 切换已有会话的思考力度（spec 2026-09-01 决策 1）。
//
// 只写 chat_sessions.reasoning_effort 一列：agent / backend 配置 / ModelTarget /
// permission mode / 钉住的引擎配置与设备一律不动 —— 用户在会话里选的档位不该悄悄改掉别的
// 会话（决策 1 否决了「下拉框直接改后端行」）。允许在轮中调用：本轮已 spawn 的子进程
// 不受影响，新档位自下一轮 spawn 生效（「生效时机」），所以这里不加 turn 锁、也不
// evict 任何东西 —— 下一轮 launchIdentity 因力度变化而与池里那条不符，池自己会驱逐。
//
// 空串是要写下去的值，表示「改回跟随后端配置」，不是「不改」。
//
// no-op：选中的就是**会话行上**已有的同一个值时不写库、不落 notice —— 否则每点一次
// 已选中项就往转录里塞一条「已切换到 high」。比较的是会话行而不是有效档位：会话行为空
// 而后端配置是 high 时，用户显式选 high 是一次真实写入（把「跟随后端」钉成「就是
// high」）。
//
// 错误码（一律复用既有码，本功能不新增）：
//   - SessionID <= 0 → InvalidParameter
//   - 档位不在六档表里 → EngineProfileInvalidReasoningEffort
//   - 会话不存在 → ChatSessionNotFound（不折成成功）
//   - agent/backend 解析不出来 → AgentNotFound / ChatAgentNoBackend
func (s *chatSvc) SetChatSessionReasoningEffort(ctx context.Context, req *SetChatSessionReasoningEffortRequest) (*SetChatSessionReasoningEffortResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	effort := strings.TrimSpace(req.ReasoningEffort)
	// 档位校验走 entity 那张唯一的六档表：与后端级配置、agentred 侧同一口径，非法值
	// 拒绝写库而不是靠下游 runtime 静默丢弃（「失败与恢复」：非法值原样报错，会话保持
	// 原档位）。查库之前先判——非法请求不值得一次 IO。
	if !engine_profile_entity.IsValidReasoningEffort(effort) {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidReasoningEffort)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", req.SessionID))
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	// 后端配置档位随响应回传，供弹层「默认」区块的 `→ 跟随后端配置 · <档位>` 解析副行
	// 渲染（决策 11）：那行要在用户选之前就说清跟随会拿到什么。
	be, err := sessionProviderBackend(ctx, sess)
	if err != nil {
		return nil, err
	}
	if effort == sess.ReasoningEffort {
		return &SetChatSessionReasoningEffortResponse{
			ReasoningEffort: effort, BackendReasoningEffort: be.ReasoningEffort,
		}, nil
	}
	if err := chat_repo.Session().UpdateReasoningEffort(ctx, sess.ID, effort); err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", sess.ID))
	}
	sess.ReasoningEffort = effort
	logger.Ctx(ctx).Info("chat_svc.SetChatSessionReasoningEffort: session reasoning effort switched",
		zap.Int64("sessionId", sess.ID),
		zap.String("reasoningEffort", effort),
		zap.String("engineProfileReasoningEffort", be.ReasoningEffort),
		zap.String("backendType", be.Type))
	// notice 写失败只记日志、不改变这里的返回值（「失败与恢复」）。
	s.appendSessionNotice(ctx, sess, be, "chat_svc.appendReasoningEffortSwitchNotice",
		view.EncodeReasoningEffortSwitch(effort))
	return &SetChatSessionReasoningEffortResponse{
		ReasoningEffort: effort, BackendReasoningEffort: be.ReasoningEffort,
	}, nil
}

// validateSessionModelTarget 校验一个将要持久化的会话 ModelTarget（新建随首条消息落库、
// 已有会话经 SetChatSessionModelTarget），spec 2026-08-11 决策 2/3：
//   - 双空（inherit-agent）→ 不校验，返回 (nil, nil, nil)；
//   - providerKey 非空 → provider 必须可用（共享规则）且与后端 kind 兼容；
//   - 双非空（fixed-model）→ 再校验 model 存在、IsEnabled 且归属该 provider。
//
// 返回解析出的 provider 与 model（仅 fixed-model 时有值），供 notice 展示名使用 —— 校验
// 已查过一次，不再为取名字重复查询。
func (s *chatSvc) validateSessionModelTarget(ctx context.Context, be *engine_profile_entity.Backend, providerKey, modelKey string) (*llm_provider_entity.LLMProvider, *llm_provider_model_entity.LLMProviderModel, error) {
	key := strings.TrimSpace(providerKey)
	mk := strings.TrimSpace(modelKey)
	if key == "" {
		// fixed-model 必须有 provider：modelKey 单独出现是畸形目标，拒绝写库，
		// 否则会产生「没有 provider 的固定模型」这种下一轮必失败的会话。
		if mk != "" {
			return nil, nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		return nil, nil, nil
	}
	prov, err := s.validateNewSessionProvider(ctx, be, key)
	if err != nil {
		return nil, nil, err
	}
	if mk == "" {
		return prov, nil, nil
	}
	m, err := llm_provider_repo.LLMProvider().FindModelByKey(ctx, mk)
	if err != nil {
		return nil, nil, operationFailedWithCause(ctx, err)
	}
	if m == nil {
		return nil, nil, i18n.NewError(ctx, code.LLMProviderModelNotFound)
	}
	if !m.IsEnabled() {
		return nil, nil, i18n.NewError(ctx, code.LLMProviderModelDisabled)
	}
	if m.ProviderID != prov.ID {
		return nil, nil, i18n.NewError(ctx, code.LLMProviderModelNotOwned)
	}
	return prov, m, nil
}

// validateNewSessionTarget 在 validateSessionModelTarget 之上再检查所选供应商会用到的路由
// 供应商：引擎自己没绑供应商时派发不看路由，选了供应商之后请求经网关、路由才生效。
func (s *chatSvc) validateNewSessionTarget(
	ctx context.Context, be *engine_profile_entity.Backend, providerKey, modelKey string,
) (*llm_provider_entity.LLMProvider, error) {
	prov, _, err := s.validateSessionModelTarget(ctx, be, providerKey, modelKey)
	if err != nil {
		return nil, err
	}
	if err := requireProvidersAvailable(ctx, be, providerKeyOf(prov)); err != nil {
		return nil, err
	}
	return prov, nil
}

// providerBlock 用派发、租约共用的规则判断 be 所在的设备（空 = 本机）能不能用这家供应商，
// 可用时是零值。
func providerBlock(
	key string, prov *llm_provider_entity.LLMProvider, be *engine_profile_entity.Backend,
) dispatch.Reason {
	device := be.DeviceFingerprint
	if device == "" {
		device = dispatch_svc.SelfOnce()()
	}
	return dispatch.CheckProvider(key, prov.ForDispatch(), string(device), syncwire.LeasePurposeTurn)
}

// requireProvidersAvailable 要求主供应商 providerKey 与模型分级路由用到的全部供应商都可用，
// 否则报第一个共享原因。providerKey 为空（CLI 自身登录）时没有要检查的。
func requireProvidersAvailable(
	ctx context.Context, be *engine_profile_entity.Backend, providerKey string,
) error {
	engine := dispatch.EngineFrom(be.SyncID, syncwire.EngineProfilePayload{
		Type: be.Type, Name: be.Name, ProviderKey: providerKey, Config: be.Config(),
	})
	for _, key := range engine.ProviderKeys {
		prov, err := llm_provider_repo.LLMProvider().FindByKey(ctx, key)
		if err != nil {
			return operationFailedWithCause(ctx, err, zap.String("providerKey", key))
		}
		if reason := providerBlock(key, prov, be); reason.Code != dispatch.ReasonNone {
			return providerBlockedError(ctx, reason)
		}
	}
	return nil
}

// remoteRunProviderKey 是远端这一轮会用的主供应商：会话选的优先，否则引擎绑定的。与 daemon
// 的解析一致：会话没固定模型、所选那家又不存在时，它会回退到引擎绑定的那家；停用或连不到
// 不会回退，只会在申请租约时失败。
func remoteRunProviderKey(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend,
) (string, error) {
	if sess == nil || strings.TrimSpace(sess.ProviderKey) == "" {
		return be.LLMProviderKey, nil
	}
	key := strings.TrimSpace(sess.ProviderKey)
	if strings.TrimSpace(sess.ModelKey) != "" {
		return key, nil
	}
	prov, err := llm_provider_repo.LLMProvider().FindByKey(ctx, key)
	if err != nil {
		return "", operationFailedWithCause(ctx, err, zap.String("providerKey", key))
	}
	if !prov.IsActive() {
		return be.LLMProviderKey, nil
	}
	return key, nil
}

// sessionProviderBackend 解析这条会话「下一轮用哪份引擎配置」的后端视图：钉住的那份优先
// （决策 10），还没钉的会话是成员此刻生效的那份（sessionengine.ForSession）。设备只取会话行上
// 已经记着的：改设置看的是引擎配置，没有设备能跑时也要能改，所以这里不派发；还没定设备的会话从没
// 跑过、哪台设备上都没有它的进程，设置只落库、留给第一轮 ——
// 与会话头 / 工具审批取的是同一份，切换校验因此对的是用户真正会跑的那个后端 kind。只读仓储，
// 无副作用。
func sessionProviderBackend(ctx context.Context, sess *chat_entity.Session) (*engine_profile_entity.Backend, error) {
	a, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("agentId", sess.AgentID))
	}
	if a == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	// 改会话模型要算「跟随」解析到什么（CLI 模型切回跟随时交给 CLI 的值），与轮次入口同一口径：
	// 成员覆盖落在会话的引擎配置上。
	profile, err := sessionengine.ForSessionWithMember(ctx, sess, a)
	if err != nil {
		return nil, err
	}
	if profile == nil {
		return nil, i18n.NewError(ctx, code.ChatAgentNoBackend)
	}
	return engine_profile_entity.NewBackend(profile, recordedRemoteDevice(sess, dispatch_svc.SelfOnce())), nil
}

// appendProviderSwitchNotice 在 transcript 追加一条持久 notice，标出「从这里起换了
// ModelTarget」（决策 9）：两家供应商配同一个 model 时，逐条消息的 model 字段看不出分界。
// 负载与既有回退 notice 同构（结构化 JSON + 前端 t() 渲染，不把原始 JSON 泄漏给前端），
// 仍用 kind=switch，仅扩展 providerKey/modelKey + 展示名。
//
// 落库失败只记日志：切换本身已经成功落库，为了一条提示把整个切换报成失败，会让用户以为
// 没切成（实际下一轮已经换了）——这里的降级方向必须是「少一条提示」。
func (s *chatSvc) appendProviderSwitchNotice(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	providerKey string,
	modelKey string,
	providerName string,
	modelName string,
) {
	s.appendSessionNotice(ctx, sess, be, "chat_svc.appendProviderSwitchNotice",
		view.EncodeProviderSwitch(providerKey, modelKey, providerName, modelName))
}

// appendSessionNotice 是这类「自此改了某个会话级设置」持久 notice 的唯一落库骨架：
// 建一条只带一个 info 级 NoticeBlock 的 assistant 消息，取 seq 与落库同一事务。text 是结构化
// 负载（view.EncodeXxx），前端解回字段后走 t() 渲染，不把原始 JSON 泄漏出去。
//
// where 是调用方的 package.Method 名，只用于日志前缀 —— 三处降级日志因此仍指得出是
// 哪一种 notice 没落上。
//
// 落库失败只记日志：切换本身已经成功落库，为了一条提示把整个切换报成失败，会让用户
// 以为没切成（实际下一轮已经换了）——这里的降级方向必须是「少一条提示」。
//
// 落库之后作为持久帧发给已 attach 的对端：不发的话对端当场看不到，而这条消息的帧
// 一直没号，要等下一次建编号宇宙才惰性补到末尾号 —— notice 就被排到之后那一轮后面。
// 轮中切换的那一条扣到本轮收口之后再发（publishSessionNotice）。
func (s *chatSvc) appendSessionNotice(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	where string,
	text string,
) {
	msg := &chat_entity.Message{
		SessionID:         sess.ID,
		DeviceFingerprint: be.DeviceFingerprint,
		Role:              "assistant",
		BlocksJSON:        "[]",
	}
	if err := msg.SetBlocks([]blocks.ContentBlock{blocks.NoticeBlock{
		Level: "info",
		Text:  text,
	}}); err != nil {
		logger.Ctx(ctx).Warn(where+": encode notice failed",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	// 取号与建行必须在同一个事务里:这条 notice 可能与轮内事务的 NextSeq 交错,
	// 事务外先取号再建行会与之拿到同一个 seq。
	if err := transcript_repo.Message().CreateAtNextSeq(ctx, msg); err != nil {
		logger.Ctx(ctx).Warn(where+": persist notice failed",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	s.publishSessionNotice(ctx, sess.ID, msg)
}
