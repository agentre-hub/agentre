package handlers

// engine_profile.go 决定「这一轮按哪份账号引擎配置跑」,并把**空壳**派发与**完整**
// 派发分开处理(spec 2026-11-25 决策 10:会话建立时钉住引擎配置,此后不换)。
//
// 为什么必须钉住:控制台与 agrctl 的账号模式派发只点名一份配置(同步身份 + 运行时
// 类型),续聊与 compact 更是只带 {type}。这些请求自己说不出沙盒、审批、环境变量、
// ACP 命令、供应商与模型 —— 一旦按「请求上有什么就用什么」执行,一份只读的 Codex
// 会话就会落回 Codex 自己的 workspace-write 默认,是权限放宽。所以:
//
//   - 空壳请求按会话钉住的那份配置跑;解不出来就**拒绝这一轮**,绝不按默认设置跑。
//   - 桌面端交来的完整配置照旧(它就是配置本体),不受影响。

import (
	"context"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// turnEngineProfile 是这一轮用哪份账号引擎配置。
type turnEngineProfile struct {
	// syncID 是要落到会话行上的钉住值(空 = 这一轮没点名任何账号配置)。
	syncID string
	// profile 是账号快照里那份配置;只有 overlay 为真时有意义。
	profile enginesnapshot.Profile
	// overlay 为真：整份替换请求上的独占设置（设置、供应商与模型、思考力度、环境变量）。
	overlay bool
	// stub 为真：请求只点名配置、不带设置，profile 就是这一轮的全部设置。
	stub bool
	// epoch 是解出这份配置时账号数据所在的段（见 AccountDataPort）。段变了，profile 就不能
	// 再用：它来自换掉的账号连接，或者中间因版本不一致暂停过。
	epoch uint64
}

// accountDataGone 报这一轮用的账号配置是否已经不能再用；没用账号配置的一轮不受影响。
func (h *RuntimeHandlers) accountDataGone(eng turnEngineProfile) bool {
	return eng.overlay && eng.epoch != h.accountEpoch()
}

func (h *RuntimeHandlers) accountEpoch() uint64 {
	if h.deps.AccountData == nil {
		return 0
	}
	return h.deps.AccountData.Epoch()
}

// accountRefusal 是「与 server 的同步版本不一致」那条稳定错误；没有暂停时是 nil。
func (h *RuntimeHandlers) accountRefusal() error {
	if h.deps.AccountData == nil {
		return nil
	}
	return h.deps.AccountData.Refusal()
}

// engineProfileCarriesSettings 报这份引擎配置是**完整配置**还是「空壳」，只看有没有名称。
//
// 完整配置一定有名称：它必经 Backend.Check，空名称在那里就报 InvalidParameter。所以
// 设置全是默认值的完整配置不会被当成空壳。反过来不能看设置：会话级的思考力度是 run 的参数，
// Run 在这之前已经把它写到 be 上，控制台与 agrctl 续聊都会带它；拿「有一格设置」当完整配置，
// 这类续聊就会绕过钉住的配置、按默认沙盒跑。没有名称却夹带了设置的也是空壳，夹带的一律不用
// （见 applyTurnEngineProfile）。
//
// 也不看调用方身份、连接类型或附带租约：桌面端直连与账号侧派发可能来自同一条连接。
func engineProfileCarriesSettings(be *engine_profile_entity.Backend) bool {
	return be != nil && strings.TrimSpace(be.Name) != ""
}

// resolveTurnEngineProfile 决定这一轮用哪份账号引擎配置。run 与 goal 共用这一份,
// 不另写第二份。空壳一轮的 profile 已叠上 agentSyncID 那名成员的覆盖(见 withMemberOverride),
// 所以缓存的也是叠好的那份。
//
// cached/hasCached 是 Pi 同一轮三次调用（register / prepare / start）第一次解出的结果:
// 快照可能在三次之间到达或删掉这份配置,三次必须按同一份跑。它只给同一种请求用：登记时是
// 完整配置（照请求跑）、之后却只带类型的，要重新解析，不能按默认设置跑。账号数据在三次
// 之间不能再用了（accountDataGone）也重新解析：空壳会被拒绝，完整配置按它自己的设置跑。
func (h *RuntimeHandlers) resolveTurnEngineProfile(
	ctx context.Context,
	peer devicefp.Initiator,
	conversationID string,
	be *engine_profile_entity.Backend,
	requestSyncID string,
	agentSyncID string,
	cached turnEngineProfile,
	hasCached bool,
) (turnEngineProfile, error) {
	if be == nil {
		return turnEngineProfile{}, nil
	}
	stub := !engineProfileCarriesSettings(be)
	if hasCached && cached.stub == stub && !h.accountDataGone(cached) {
		return cached, nil
	}
	epoch := h.accountEpoch()
	requested := strings.TrimSpace(requestSyncID)
	if requested == "" {
		requested = strings.TrimSpace(be.SyncID)
	}
	if !stub {
		// 完整配置：照旧按请求跑，不看会话行；账号快照里有这份就整份覆盖（同一份同步数据的
		// 权威副本）。
		out := turnEngineProfile{syncID: requested, epoch: epoch}
		if requested != "" && h.deps.EngineProfileForSyncID != nil {
			if account, authoritative := h.deps.EngineProfileForSyncID(requested); authoritative {
				out.profile, out.overlay = account, true
			}
		}
		return out, nil
	}
	pinned, visible, err := h.pinnedEngineProfileSyncID(ctx, peer, conversationID)
	if err != nil {
		// 读不出会话行是这一轮的内部错误：既不能当作「没钉住」，也不能说成「没有引擎配置」。
		logEngineProfileRefusal(ctx, conversationID, requested, "session-read", err)
		return turnEngineProfile{}, rpcerror.ErrInternal
	}
	if !visible {
		// 会话挂在别的对端名下：不是新会话，但这个对端看不到它。答复与「解不出来」相同，
		// 不说出它存在、也不说出它钉的是什么。
		return turnEngineProfile{}, h.refuseEngineProfileUnavailable(ctx, conversationID, requested, "other-peer")
	}
	// 空壳:一条会话从不换配置,钉住值与请求点名的必须一致。
	if pinned != "" && requested != "" && pinned != requested {
		return turnEngineProfile{}, h.refuseEngineProfileInvalid(ctx, conversationID, requested,
			"pinned-mismatch", "runtime.run: a session keeps the engine profile it was started with")
	}
	target := pinned
	if target == "" {
		target = requested
	}
	if target == "" {
		return turnEngineProfile{}, h.refuseEngineProfileUnavailable(ctx, conversationID, "", "no-id")
	}
	// 已钉住的会话才能读到「被删配置的最后一份副本」(只服务它,新会话拿不到)。
	profile, ok, refusal := syncgate.Find(h.accountRefusal, func() (enginesnapshot.Profile, bool) {
		return h.lookupEngineProfile(target, pinned != "")
	})
	if refusal != nil {
		// 版本不一致时快照整份不用，要等恢复后重新拉取；「没有引擎配置」是另一回事。
		logEngineProfileRefusal(ctx, conversationID, target, "sync-version", nil)
		return turnEngineProfile{}, refusal
	}
	if !ok {
		return turnEngineProfile{}, h.refuseEngineProfileUnavailable(ctx, conversationID, target, "not-found")
	}
	if want := strings.TrimSpace(be.Type); want != "" && profile.Type != "" && profile.Type != want {
		return turnEngineProfile{}, h.refuseEngineProfileInvalid(ctx, conversationID, target,
			"type-mismatch", "runtime.run: the engine profile is a different runtime than the request")
	}
	profile = h.withMemberOverride(ctx, profile, target, agentSyncID)
	return turnEngineProfile{syncID: target, profile: profile, overlay: true, stub: true, epoch: epoch}, nil
}

// withMemberOverride 给空壳一轮叠上成员那一层(规格「会话 > 成员 > 引擎配置」):快照里有这名
// 成员、它生效的正是这一轮的配置时,按共享规则把适用的覆盖写进配置的模型 / CLI 模型 / 力度,
// 不适用的那一项保持配置的值。会话那一层不在这里 —— 请求上的供应商与模型由 resolveTarget、
// CLI 模型由 runtime、力度由 Run 在之后叠上,非空就胜过这里的值。
//
// 桌面端交来的完整配置不走这里:桌面端已经按三层解析好了。
//
// 覆盖指向的固定模型已不在这台机器看得到的供应商目录里(被删 / 停用)时,这一轮的模型回落到
// 跟随(规格「不适用的判定」末段):不把失效的 key 交给这一轮去硬失败,力度覆盖照用。
func (h *RuntimeHandlers) withMemberOverride(
	ctx context.Context, profile enginesnapshot.Profile, profileSyncID, agentSyncID string,
) enginesnapshot.Profile {
	if h.deps.MemberForSyncID == nil {
		return profile
	}
	member, ok := h.deps.MemberForSyncID(agentSyncID)
	if !ok || !dispatch.SessionUsesMemberEngine(profileSyncID, member.EngineProfileSyncID) {
		return profile
	}
	resolved := dispatch.ApplyMemberOverride(member.Override, dispatch.OverrideProfile{
		Runtime:         profile.Type,
		ProviderKey:     profile.ProviderKey,
		ModelKey:        profile.ModelKey,
		CLIDefaultModel: profile.DefaultModel,
		ReasoningEffort: profile.ReasoningEffort,
	})
	if resolved.ModelOverridden && !h.memberModelUsable(ctx, member.Override.Model) {
		resolved.ModelKey, resolved.CLIModel = profile.ModelKey, profile.DefaultModel
	}
	profile.ModelKey = resolved.ModelKey
	profile.DefaultModel = resolved.CLIModel
	profile.ReasoningEffort = resolved.ReasoningEffort
	return profile
}

// memberModelUsable 报告成员的模型覆盖还能不能跑:只有供应商来源的固定模型要查目录(与这一轮
// 之后解析模型的是同一个 Lookup);供应商默认与 CLI 来源没有可失效的目标。
func (h *RuntimeHandlers) memberModelUsable(ctx context.Context, o *syncwire.ModelOverride) bool {
	if o == nil || o.Source != syncwire.ModelOverrideSourceProvider || o.ModelKey == "" || h.deps.Lookup == nil {
		return true
	}
	_, err := h.deps.Lookup.ResolveModel(ctx, o.ProviderKey, o.ModelKey)
	return err == nil
}

// refuseUnsuppliedAccountProvider 在任何副作用之前拒绝一轮：版本不一致，而它要的供应商既不是
// 本机添加的，也没有桌面端附带的有效租约（连同供应商元数据）。没有暂停时什么都不查 —— 平时
// 拿不拿得到 key 由 resolveTarget 判断。
func (h *RuntimeHandlers) refuseUnsuppliedAccountProvider(
	ctx context.Context, conversationID, providerKey string, attached []leases.Lease,
) error {
	if providerKey == "" || h.deps.Lookup == nil || h.accountRefusal() == nil {
		return nil
	}
	now := time.Now()
	for _, lease := range attached {
		if strings.TrimSpace(lease.ProviderKey) == providerKey && lease.Provider != nil &&
			lease.APIKey != "" && now.Before(lease.ExpiresAt) {
			return nil
		}
	}
	_, err := h.deps.Lookup.FindByKey(ctx, providerKey)
	mismatch := rpcerror.AsSyncVersionMismatch(err)
	if mismatch == nil {
		return nil
	}
	logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.Run: refused the turn, account provider unavailable",
		zap.String("conversationId", conversationID),
		zap.String("providerKey", providerKey),
		zap.String("reason", "sync-version"))
	return mismatch
}

// lookupEngineProfile 先看当前账号快照;allowLastKnown 为真时再让到「被删配置的最后
// 一份副本」(只经 enginesnapshot 的钉住解析路交出来,件件都在内存里)。
func (h *RuntimeHandlers) lookupEngineProfile(syncID string, allowLastKnown bool) (enginesnapshot.Profile, bool) {
	if allowLastKnown && h.deps.PinnedEngineProfileForSyncID != nil {
		return h.deps.PinnedEngineProfileForSyncID(syncID)
	}
	if h.deps.EngineProfileForSyncID == nil {
		return enginesnapshot.Profile{}, false
	}
	return h.deps.EngineProfileForSyncID(syncID)
}

// pinnedEngineProfileSyncID 按**对端的权限**读这条会话钉住的配置同步 ID。visible=false
// 表示会话存在、但挂在别的对端名下；没有这条会话（第一轮）是空串且 visible=true。读失败是
// 这一轮的错误，绝不当作「没钉住」。
func (h *RuntimeHandlers) pinnedEngineProfileSyncID(
	ctx context.Context, peer devicefp.Initiator, conversationID string,
) (syncID string, visible bool, err error) {
	if h.deps.SessionQuery == nil {
		return "", true, nil
	}
	row, err := h.deps.SessionQuery.Find(ctx, peer, conversationID)
	if err != nil {
		return "", false, err
	}
	if row != nil {
		return strings.TrimSpace(row.EngineProfileSyncID), true, nil
	}
	if h.deps.ConversationExists == nil {
		return "", true, nil
	}
	exists, err := h.deps.ConversationExists(ctx, conversationID)
	return "", !exists, err
}

// cachedPiEngineProfile 取这条 Pi generation 已经解出的那份配置(第一次进入 Run 时
// 落在属主上)。属主不在或还是接管占位行时没有缓存 —— 占位行背后没有一轮。
func (h *RuntimeHandlers) cachedPiEngineProfile(owner *runtimeSession) (turnEngineProfile, bool) {
	if owner == nil || owner.adopted {
		return turnEngineProfile{}, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return owner.engineProfile, owner.engineProfileSet
}

// refuseEngineProfileUnavailable 拒绝这一轮:这台设备上解不出这份账号配置。日志只记
// 会话、配置同步 ID 与短原因词 —— 绝不记设置 / 环境变量 / argv。
func (h *RuntimeHandlers) refuseEngineProfileUnavailable(
	ctx context.Context, conversationID, syncID, reason string,
) error {
	logEngineProfileRefusal(ctx, conversationID, syncID, reason, nil)
	// 需要「配置解不出来」这一稳定语义的调用方按 sentinel 分支;码是同一件事的过线形态
	// (wire.ToRPCError 把 sentinel 翻成码,消息不含任何设置)。
	return wire.ErrEngineProfileUnavailable
}

// refuseEngineProfileInvalid 拒绝这一轮:请求本身把配置写错了(两份配置不一致 / 类型
// 对不上)。它是一次可以就地改正的调用方错误,所以码是 invalid params。
func (h *RuntimeHandlers) refuseEngineProfileInvalid(
	ctx context.Context, conversationID, syncID, reason, message string,
) error {
	logEngineProfileRefusal(ctx, conversationID, syncID, reason, nil)
	return &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: message}
}

func logEngineProfileRefusal(ctx context.Context, conversationID, syncID, reason string, cause error) {
	logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.Run: refused the turn, engine profile unavailable",
		zap.String("conversationId", conversationID),
		zap.String("engineProfileSyncId", syncID),
		zap.String("reason", reason),
		zap.Error(cause))
}

// applyTurnEngineProfile 把解出的账号配置整份盖到这一轮的后端副本上。只改**本轮**
// 的副本(be 是 Run 里的局部变量),请求里的那份不动。
func applyTurnEngineProfile(be *engine_profile_entity.Backend, eng turnEngineProfile) {
	if be == nil || !eng.overlay {
		return
	}
	account := eng.profile
	be.SetConfig(account.EngineProfileConfig)
	if be.SyncID == "" {
		be.SyncID = eng.syncID
	}
	if eng.stub {
		// 空壳自己没有设置，夹带的也不用，供应商、模型与环境变量同样整份来自账号配置。会话级
		// 的供应商、模型与力度是 run 的参数，不在这里：前两样之后由 resolveTarget 处理，力度
		// 由 Run 在这之后写回。
		be.LLMProviderKey, be.LLMModelKey = account.ProviderKey, account.ModelKey
		be.EnvJSON = account.EnvJSON
		be.ReasoningEffort = account.ReasoningEffort
		return
	}
	// 绑定的供应商与固定模型同属账号配置：账号侧派发不带它们，「跟随配置」的一轮要跑的
	// 供应商 / 模型只能从这里来。桌面端交来的整份配置带了绑定就不动。
	if be.LLMProviderKey == "" && be.LLMModelKey == "" {
		be.LLMProviderKey, be.LLMModelKey = account.ProviderKey, account.ModelKey
	}
	// 配置自己的思考力度与透传环境变量同理;会话级力度(请求上那一格)非空就不被盖掉。
	if be.ReasoningEffort == "" {
		be.ReasoningEffort = account.ReasoningEffort
	}
	if be.EnvJSON == "" {
		be.EnvJSON = account.EnvJSON
	}
}
