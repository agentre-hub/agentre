package chat_svc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// shouldSignChatGateway 决定本轮要不要给 CLI 子进程签一个 gateway token（spec
// 2026-08-10 决策 6）。Claude Code local 无论是否有 provider 都要签——PostToolUse
// hook 子进程访问 /hook/v1/inbox 靠它，与 LLM 是否走网关无关（网关路由那半独立由
// BuildClaudeCodeEnv 按 effective provider 门控）。Codex local 没有 hook，只有本轮
// 存在 effective provider（prov 非 nil：会话 provider_key 覆盖 agent 绑定后解析出的
// 那家，已过缺失/停用回退）时才该签，否则会把它自身的 CLI 登录态误打到本地网关
// ——门控看 prov 而不是 be.LLMProviderKey，是登录态会话能双向切换供应商的前提。
func shouldSignChatGateway(be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider) bool {
	if be == nil || be.IsBuiltin() {
		return false
	}
	if be.IsClaudeCode() {
		return true
	}
	return prov != nil
}

// gatewayRoutesLLM 报告这个后端的 LLM 流量是否真的经本机网关：claudecode 靠
// ANTHROPIC_BASE_URL、codex 靠 model_provider/base_url、antigravity 靠
// GOOGLE_GEMINI_BASE_URL + GEMINI_API_KEY、piagent 靠它的 models.json 指向网关并以会话
// 网关 token 为 apiKey（子进程环境里没有真实 key，agentruntime.BuildPiAgentProviderEnv）。
// 都是 spawn 时从网关派生的启动期参数，拿不到网关就没有任何路能打到所选供应商。
// 「有 effective provider 就必须有可用网关」这条门控对它们一律成立。
func gatewayRoutesLLM(be *engine_profile_entity.Backend) bool {
	return be != nil && engine_profile_entity.BackendType(be.Type).UsesModelProxy()
}

func remoteProviderNotConfiguredError(ctx context.Context, providerKey string) error {
	key := strings.TrimSpace(providerKey)
	if key == "" {
		key = "unknown"
	}
	return i18n.NewError(ctx, code.ChatRemoteProviderNotConfigured, key, key)
}

// signChatTokenFor 为需要 gateway 的 CLI 后端签一个 **会话级常驻** token。
// 返回 (gatewayURL, token)，任意一者为空时调用方按"不签"处理（CLI 走自身 login）。
//
// Claude Code local 会使用 token 访问 /hook/v1/inbox；绑定了 LLM provider 的
// Claude Code / Codex 会用它走 LLM 转发。Codex local 不应调用这里。
//
// 关键不变量:同一 session 跨轮返回 **同一个永久 token**。该 token 在首轮 spawn 时
// 烤进 claude 子进程 env(AGENTRE_GATEWAY_TOKEN),后续轮复用子进程时 env 不重建 ——
// 旧实现每轮重签 15min TTL 的新 token、却只有首轮那个被烤进去,导致长会话(>15min)
// 子进程手里的 token 过期、PostToolUse hook 撞 401、SteerInbox 整轮 drain 不到、
// steer 被压到轮末 DrainPending。改成 ttl=0 永久 + 跨轮复用,寿命跟随子进程,
// session 删除时由 Delete→revokeChatToken 撤销。
//
// providerKey 是**本轮真正要跑的那家供应商**(turn 入口按会话 provider_key 覆盖解析后的
// prov;回退过的话就是回退目标),token 按它路由。会话中途换了 target 时,下一轮走
// SetTokenTarget 改既有 token 的路由目标而**不重签** —— 见上面那条不变量,重签等于
// 让在跑的子进程手里那个立刻失效。空串 = CLI 自身登录态(token 只用于 hook inbox)。
func (s *chatSvc) signChatTokenFor(
	ctx context.Context, be *engine_profile_entity.Backend, sessionID int64, providerKey, modelKey string,
) (string, string) {
	if be == nil || s.gateway == nil {
		return "", ""
	}
	// 网关可用性与 URL 是宿主侧的事,缓存不管这两件(见 agentruntime.SessionTokenCache)。
	if s.gateway.Status().State != "running" {
		return "", ""
	}
	tok, err := s.tokenCache().EnsureToken(ctx, sessionID, be, providerKey, modelKey)
	if err != nil {
		return "", ""
	}
	return s.gateway.URL(), tok
}

// sessionGateway 交回会话连本机网关用的地址与常驻 token,路由对齐到 prov;turn 与 goal 共用。
//
// 有 effective provider 却拿不到网关(未注入/未运行)时报错：LLM 本该经本机网关转发
// 到所选供应商,此时装不上 ANTHROPIC_* / codex model_provider,子进程会**静默**
// 退回 CLI 自身登录态,把这段对话打到用户没选的那家上游。与 resolveBackend
// 对「backend 已绑 provider」那半的判定同一口径 —— 那半只看 be.LLMProviderKey,
// 覆盖不到「登录态 backend 上会话自己选了供应商」这条新路径(决策 6/7)。
// 只对真正经网关取 LLM 的后端成立,见 gatewayRoutesLLM。
func (s *chatSvc) sessionGateway(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider,
) (url, token string, err error) {
	url, token = s.signChatTokenFor(ctx, be, sess.ID, providerKeyOf(prov), sessionModelKeyFor(sess, be, prov))
	if prov != nil && gatewayRoutesLLM(be) && (url == "" || token == "") {
		return "", "", i18n.NewError(ctx, code.ChatBackendGatewayUnavailable)
	}
	return url, token, nil
}

// tokenCache 惰性构造会话 token 缓存。router 取值函数每次读 s.gateway —— 网关是
// bootstrap 在 chatSvc 之后注入的(RegisterGateway),构造期取不到。
func (s *chatSvc) tokenCache() *agentruntime.SessionTokenCache {
	s.tokenCacheOnce.Do(func() {
		s.chatTokens = agentruntime.NewSessionTokenCache("chat_svc.signChatTokenFor",
			func() agentruntime.SessionTokenRouter {
				if s.gateway == nil {
					return nil
				}
				return s.gateway
			})
	})
	return s.chatTokens
}

// revokeChatToken 撤销并清掉某 session 的常驻 token。Delete 关闭常驻子进程后调用,
// 让 token 寿命跟随子进程 —— 之后该 id 若复活会重签一个新的。
func (s *chatSvc) revokeChatToken(sessionID int64) {
	s.tokenCache().Revoke(sessionID)
}

// mapProviderSessionError 命中 Claude Code 或通用 runtime 的 SessionNotFound
// sentinel 时做两件事：
//  1. 清空 sess.ProviderSessionID 并立即持久化（context.WithoutCancel 防 abort
//     路径下 turnCtx 已 cancel 导致静默失败）—— 下一轮 Send 才能 spawn 全新
//     CLI 会话，而不是一直拿 --resume 撞同一个失效 id。
//  2. 把 err 替换成 ChatProviderSessionGone 的 i18n 错误，前端拿到的就是
//     "CLI 会话已过期 …" 中文人话，不是英文 stderr。
//
// 非 ErrSessionNotFound 原样返回，让上层走 default 失败路径。
func (s *chatSvc) mapProviderSessionError(ctx context.Context, sess *chat_entity.Session, src error) error {
	if !providerSessionNotFound(src) {
		return src
	}
	if sess != nil && sess.HasProviderSession() {
		sess.SetProviderSession("")
		_ = chat_repo.Session().Update(context.WithoutCancel(ctx), sess)
	}
	return i18n.NewError(ctx, code.ChatProviderSessionGone)
}

func providerSessionNotFound(err error) bool {
	return errors.Is(err, claudecode.ErrSessionNotFound) || errors.Is(err, agentruntime.ErrSessionNotFound)
}

// mapTurnError 把一轮的终止原因翻成**交到用户面前的那句话**。
//
// 远端的两种非失败终止在这里分道:R15 规定它们都沿用既有的 error 态、不新增第五个
// AgentStatus 取值,「由消息文案区分其与真实错误」—— 而消息文案就是这个返回值(经
// assistantMsg.ErrorText 持久化)。三句话必须互不相同:被打断(daemon 重启 / 会话在
// 那台机器上已中断)、连不上了(重连彻底失败)、真的跑失败了(原样透出后端错误)。
func (s *chatSvc) mapTurnError(ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, src error) error {
	if src == nil {
		return nil
	}
	if errors.Is(src, remote.ErrRunInterrupted) {
		return i18n.NewError(ctx, code.ChatRemoteRunInterrupted)
	}
	if errors.Is(src, remote.ErrDaemonDisconnected) {
		return i18n.NewError(ctx, code.ChatRemoteDaemonUnreachable)
	}
	if providerSessionNotFound(src) {
		// 分支首轮要派生的是**原对话**的 CLI 会话:它不在了,这个分支就派生不出来。分支
		// 自己的 provider 会话还是空的(派生之后才有),既没有可重置的会话,也不能说成
		// 「本对话已重置」—— 那句话会让用户以为分支自己坏了。待派生列照旧留着,下一轮
		// 再试(用户也可以删掉这个分支)。
		if sess != nil && sess.HasPendingFork() {
			return i18n.NewError(ctx, code.ChatForkSourceGone)
		}
		return s.mapProviderSessionError(ctx, sess, src)
	}
	// 这台设备上没有这条会话的引擎配置:执行端拒绝按默认设置续跑。用户要做的是回桌面端
	// 继续,所以它既不是「远端未配置该供应商」,也不是一条可以重试的普通失败。
	if errors.Is(src, remotewire.ErrEngineProfileUnavailable) ||
		(rpcCodeOf(src) == rpcerror.CodeRuntimeEngineProfileUnavailable) {
		return i18n.NewError(ctx, code.ChatRemoteEngineProfileUnavailable)
	}
	if mapped := code.RemoteSyncVersionError(ctx, src); mapped != nil {
		return mapped
	}
	var rpcErr *rpcerror.Error
	if errors.As(src, &rpcErr) && rpcErr.Code == rpcerror.CodeProviderLeaseUnavailable {
		return i18n.NewError(ctx, code.ChatRemoteProviderLeaseUnavailable)
	}
	if errors.As(src, &rpcErr) && rpcErr.Code == rpcerror.ErrProviderMissing.Code {
		key := ""
		if be != nil {
			key = be.LLMProviderKey
		}
		return remoteProviderNotConfiguredError(ctx, key)
	}
	return src
}

// rpcCodeOf 取过线的领域码;不是 *rpcerror.Error 时为 0。
func rpcCodeOf(err error) int32 {
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return rpcErr.Code
	}
	return 0
}

func chatRuntimeErrorLogFields(err error) []zap.Field {
	if err == nil {
		return nil
	}
	fields := []zap.Field{
		zap.String("errorClass", fmt.Sprintf("%T", err)),
		zap.Int("errorBytes", len(err.Error())),
	}
	var appErr *httputils.Error
	if errors.As(err, &appErr) {
		return append(fields, zap.Int("errorCode", appErr.Code))
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return append(fields, zap.Int32("errorCode", rpcErr.Code))
	}
	return fields
}

// persistUnstreamedAssistant 落一条还没开始流式的 assistant 的终态(failTurn /
// abortTurnBeforeStream):这一轮在 runner 吐出任何事件之前就结束了,正文仍是建行时落下的
// 那份,要写的只有元数据(error_text 等)。只写元数据行,不交块行 —— 不再整条删了重插。
func persistUnstreamedAssistant(ctx context.Context, msg *chat_entity.Message) error {
	return transcript_repo.Message().UpsertBlocks(ctx, msg, nil, -1)
}

// userMsg 见 emitUnstreamedTurnEnd。
func (s *chatSvc) failTurn(
	ctx context.Context, sess *chat_entity.Session, userMsg, msg *chat_entity.Message, stream string, err error,
) {
	s.failTurnWithOrigin(ctx, sess, nil, userMsg, msg, stream, err, nil)
}

func (s *chatSvc) failTurnWithOrigin(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	userMsg, msg *chat_entity.Message,
	stream string,
	err error,
	turnOrigin *pluginevents.Origin,
) {
	// 因退出应用被打断的一轮:不留信号名 / 退出码,也不改会话行、不发终态(见 interruptedByShutdown)。
	if interruptedByShutdown(err) {
		logger.Ctx(ctx).Info("chat_svc.failTurn: turn interrupted by app shutdown; session status left for next startup",
			zap.Int64("sessionId", sess.ID),
			zap.Int64("messageId", msg.ID),
			zap.String("stream", stream))
		return
	}
	// 一次落地点收所有 turn 级别错误(selectRunner / sessionCwd / runner.Run /
	// stream loop streamStopErr 等),给运维保留安全分类与定位 ID；完整错误仅继续走
	// 既有前端 StreamError 与持久化 ErrorText 边界。
	fields := make([]zap.Field, 0, 7)
	fields = append(fields,
		zap.Int64("sessionId", sess.ID),
		zap.Int64("messageId", msg.ID),
		zap.String("stream", stream),
		zap.String("agentStatus", sess.AgentStatus),
	)
	fields = append(fields, chatRuntimeErrorLogFields(err)...)
	logger.Ctx(ctx).Warn("chat_svc.failTurn: turn failed", fields...)
	// 终态一律用 WithoutCancel 落库:失败路径最常见的触发方式就是用户点「停止」把
	// turnCtx cancel 掉,若沿用同一个 ctx,这两条 Update 会被 DB 层直接拒掉,结果
	// agent_status 永远停在 running、error_text 也写不进去(前端既不报错也停不掉)。
	finalCtx := context.WithoutCancel(ctx)
	msg.ErrorText = err.Error()
	if uerr := persistUnstreamedAssistant(finalCtx, msg); uerr != nil {
		logger.Ctx(finalCtx).Error("chat_svc.failTurn: persist error text failed",
			zap.Int64("sessionId", sess.ID), zap.Int64("assistantMsgId", msg.ID), zap.Error(uerr))
	}
	sess.AgentStatus = "error"
	sess.NeedsAttention = false
	if uerr := chat_repo.Session().Update(finalCtx, sess); uerr != nil {
		logger.Ctx(finalCtx).Error("chat_svc.failTurn: persist session status failed",
			zap.Int64("sessionId", sess.ID), zap.Error(uerr))
	}
	// 这一轮到此为止:轮中扣下的切换 notice 放行(见 peer_notice_hold.go),
	// 行已落成 error,终态帧随后发出。
	s.peerTurnSettled(finalCtx, sess.ID, stream)
	s.publishPeerTurnEnded(sess.ID, msg, err)
	logger.Ctx(finalCtx).Info("chat_svc: session_status emit",
		zap.Int64("sessionId", sess.ID),
		zap.Int64("assistantMsgId", msg.ID),
		zap.String("stream", stream),
		zap.String("agentStatus", sess.AgentStatus),
		zap.Bool("needsAttention", sess.NeedsAttention),
		zap.String("source", "failTurn"))
	s.emitUnstreamedTurnEnd(finalCtx, sess, userMsg, msg, stream, ChatStreamEvent{Kind: StreamError, Error: err.Error()})
	s.emitTurnFailedEvent(finalCtx, sess, a, msg, err.Error(), turnOrigin)
	// 错误路径的唯一终态回灌点。failTurn 直线到此(无内部 early return),尾端单点
	// publish 即覆盖全部退出路径;与 finalize 互斥(调用方 failTurn 后立即 return)。
	s.publishTurnResult(sess.ID, TurnResult{
		SessionID:          sess.ID,
		AssistantMessageID: msg.ID,
		Err:                err,
	})
}

// turnAbortedByUser 判定「runner.Run 返回的这个错误其实是用户点了停止」。
// 只认两种信号:runtime 显式回 ErrAborted,或本会话已被 Stop 标记且错误确实是
// ctx 取消。普通故障(拨号失败等)即使碰巧带着 abort 标记也仍按错误处理,免得把
// 真故障伪装成"用户停的"。
func (s *chatSvc) turnAbortedByUser(sessionID int64, err error) bool {
	if errors.Is(err, agentruntime.ErrAborted) {
		s.aborted.LoadAndDelete(sessionID)
		return true
	}
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if _, ok := s.aborted.Load(sessionID); !ok {
		return false
	}
	s.aborted.LoadAndDelete(sessionID)
	return true
}

// abortTurnBeforeStream 收敛「Run 还没返回就被 Stop」的那一轮。此时 runtime 侧
// 还没注册 activeTurn(OpenClaw 要先跟网关握手),既没有流也没有产出,但会话已经是
// running —— 必须在这里落回 idle,否则侧栏一直转圈、且只有重启 app 才洗得掉。
// 与流式中途 abort 对齐:发 StreamAborted 而不是 StreamError,不写 ErrorText。
func (s *chatSvc) abortTurnBeforeStream(
	ctx context.Context, sess *chat_entity.Session, userMsg, msg *chat_entity.Message, stream string,
) {
	s.abortTurnBeforeStreamWithOrigin(ctx, sess, nil, userMsg, msg, stream, nil)
}

func (s *chatSvc) abortTurnBeforeStreamWithOrigin(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	userMsg, msg *chat_entity.Message,
	stream string,
	turnOrigin *pluginevents.Origin,
) {
	finalCtx := context.WithoutCancel(ctx)
	logger.Ctx(finalCtx).Info("chat_svc: turn aborted before stream started",
		zap.Int64("sessionId", sess.ID),
		zap.Int64("assistantMsgId", msg.ID),
		zap.String("stream", stream))
	if uerr := persistUnstreamedAssistant(finalCtx, msg); uerr != nil {
		logger.Ctx(finalCtx).Error("chat_svc.abortTurnBeforeStream: persist message failed",
			zap.Int64("sessionId", sess.ID), zap.Int64("assistantMsgId", msg.ID), zap.Error(uerr))
	}
	sess.AgentStatus = "idle"
	sess.NeedsAttention = false
	if uerr := chat_repo.Session().Update(finalCtx, sess); uerr != nil {
		logger.Ctx(finalCtx).Error("chat_svc.abortTurnBeforeStream: persist session status failed",
			zap.Int64("sessionId", sess.ID), zap.Error(uerr))
	}
	s.peerTurnSettled(finalCtx, sess.ID, stream)
	s.publishPeerTurnEnded(sess.ID, msg, agentruntime.ErrAborted)
	s.emitUnstreamedTurnEnd(finalCtx, sess, userMsg, msg, stream, ChatStreamEvent{Kind: StreamAborted})
	s.emitTurnSettledEvent(finalCtx, sess, a, msg, nil, nil, true, nil, turnOrigin)
	s.publishTurnResult(sess.ID, TurnResult{
		SessionID:          sess.ID,
		AssistantMessageID: msg.ID,
	})
}

func (s *chatSvc) lockFor(sessionID int64) *trylockMutex {
	v, _ := s.locks.LoadOrStore(sessionID, &trylockMutex{})
	return v.(*trylockMutex)
}

func (t *trylockMutex) TryLock() bool { return t.mu.TryLock() }
func (t *trylockMutex) Unlock()       { t.mu.Unlock() }
