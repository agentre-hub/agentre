package chat_svc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	chatblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ErrPeerExecutionUnavailable is deliberately narrower than a generic remote
// dial failure: the desktop remains present and its persisted transcript can
// still be read, but the agentred pinned to this session cannot execute a new
// turn.
var ErrPeerExecutionUnavailable = errors.New("desktop history remains available, but the session execution target is unavailable")

// ErrPeerAgentNotFound 是 R17 建会话时对端点的 agentSyncId 在本机找不到（同步还没
// 落地 / 该 Agent 已删除）——不静默落到别的 Agent 上，也不建一条幽灵会话。
var ErrPeerAgentNotFound = errors.New("desktop peer agent not found")

// ErrPeerProjectNotFound 是 R17 建会话时对端点的 cwd 在本机找不到对应项目（项目刚被
// 删/改路径，与上报时不一致）——拒绝而不是静默把会话跑进一个错误的目录。
var ErrPeerProjectNotFound = errors.New("desktop peer project not found")

// peerMessageSource is source metadata carried by an account peer. It is
// persisted inside the existing text StoredBlock so it survives transcript
// reload without changing the chat_messages schema.
type peerMessageSource struct {
	Device devicefp.Initiator
	Name   string
}

// PeerSessionSource 是提交一条消息的设备。取自连接上认证过的身份;插话还可以由转交它的一方写明是
// 替谁提交的(见 internal/peer 的 steerSource)。
type PeerSessionSource struct {
	Device devicefp.Initiator
	Name   string
}

func (s PeerSessionSource) messageSource() peerMessageSource {
	return peerMessageSource(s)
}

// PeerSessionControlResult is returned by inbound decision handlers. A second
// winner is a normal, typed outcome rather than a transport failure.
type PeerSessionControlResult struct {
	AlreadyHandled bool `json:"alreadyHandled,omitempty"`
}

// RunPeerSession adapts the existing runtime.run wire request into the
// desktop's session-level Send path. Backend, queue, permission, and MCP
// selection remain entirely owned by Send; only the authenticated source is
// added to the persisted user row.
//
// 对端点到的会话在本机不存在时，这是 R17 的「浏览器把新对话派到这台桌面端上」：
// 会话行/标题/转录都在这台机器上新建并跑首轮（见 runFreshPeerSession）。会话存在时
// 原样续轮，行为不变。
func (s *chatSvc) RunPeerSession(ctx context.Context, params wire.RunParams, source PeerSessionSource) (*SendResponse, error) {
	// 退出应用的收尾开始后不再开新一轮:在碰会话行与转录之前拒掉。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if source.Device == "" {
		return nil, fmt.Errorf("invalid peer session run")
	}
	if err := conversationid.Validate(params.ConversationID); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrPeerSessionInvalidID, err)
	}
	// 附件在最前面解:解不开就拒绝整轮,而不是丢掉附件照跑 —— 静默跑一轮「用户以为
	// 发了图、模型没看见」的对话,比一个明确的错误更糟。解在建会话之前,失败时库里
	// 也不会留下一条为它新建的空会话(spec 2026-09-07-host-transcript-user-input 决策 3)。
	userBlocks, err := decodePeerUserBlocks(params.UserText, params.UserBlocks)
	if err != nil {
		return nil, err
	}
	sessionID, err := ResolvePeerConversation(ctx, params.ConversationID)
	if err != nil && !errors.Is(err, ErrPeerSessionNotFound) {
		return nil, err
	}
	// 解析不出来的是对端**新铸**的对话(R17:浏览器把新对话派到这台桌面端上跑)。
	// 新建的会话行与对端铸的号在这里对上,此后这条对话双向都寻址得到。
	if sessionID == 0 {
		return s.runFreshPeerSession(ctx, params, source, userBlocks)
	}
	session, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return s.runFreshPeerSession(ctx, params, source, userBlocks)
	}
	return s.send(ctx, &SendRequest{
		SessionID:             session.ID,
		Text:                  params.UserText,
		SurfaceReplies:        params.SurfaceReplies,
		Origin:                params.Origin,
		PermissionMode:        params.PermissionMode,
		EmitTurnStartedBypass: true,
		peerSource:            source.messageSource(),
		peerBlocks:            userBlocks,
	}, sendOptions{checkBackend: s.preflightPeerRemoteExecution})
}

// runFreshPeerSession 在桌面端上为远端对端新建一条会话并跑首轮（R17）。对端只携带
// 账号级 agentSyncId 与该项目在本机的 cwd，本机据此解析本地 agent / project 行，然后
// 走与桌面端自己发消息完全相同的 Send 路径（排队、权限模式、转录落库都发生）——
// 会话行、标题与转录因此都住在这台机器上，返回的也是本机的真实会话 id。
func (s *chatSvc) runFreshPeerSession(
	ctx context.Context, params wire.RunParams, source PeerSessionSource,
	userBlocks []cagoblocks.ContentBlock,
) (*SendResponse, error) {
	if strings.TrimSpace(params.AgentSyncID) == "" {
		return nil, fmt.Errorf("invalid fresh peer session run: agentSyncId is required")
	}
	agentID, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindAgent, params.AgentSyncID)
	if err != nil {
		return nil, err
	}
	if agentID <= 0 {
		return nil, fmt.Errorf("%w: agent sync id %q", ErrPeerAgentNotFound, params.AgentSyncID)
	}
	projectID, err := resolvePeerProjectID(ctx, strings.TrimSpace(params.Cwd))
	if err != nil {
		return nil, err
	}
	// 发起方选定了这台设备（与可选的「这次改用」引擎配置）：先复核本机自己通过派发，通过才
	// 建会话；不通过在建任何东西之前把原因返回发起方，绝不另挑设备或另选配置。
	pick, err := s.authorizePeerFresh(ctx, agentID, projectID, params.EngineProfileSyncID)
	if err != nil {
		return nil, err
	}
	// 号是对端铸的(v5/v7 都可能),本机派生不出来 —— 它随建行一起落进
	// chat_sessions.conversation_id,此后这条对话的 attach / pull / 控制请求都靠
	// 那一列的唯一索引寻址得到本机这一行,进程重启也不会丢。
	out, err := s.send(ctx, &SendRequest{
		AgentID:               agentID,
		ProjectID:             projectID,
		Text:                  params.UserText,
		SurfaceReplies:        params.SurfaceReplies,
		Origin:                params.Origin,
		PermissionMode:        params.PermissionMode,
		ProviderKey:           params.LLMProviderKey,
		ModelKey:              params.LLMModelKey,
		ReasoningEffort:       params.ReasoningEffort,
		CLIModelMode:          params.CLIModelMode,
		CLIModel:              params.CLIModel,
		ExecDevice:            pick.device,
		EngineProfileID:       pick.engineProfileID,
		EmitTurnStartedBypass: true,
		peerSource:            source.messageSource(),
		peerBlocks:            userBlocks,
		conversationID:        params.ConversationID,
	}, sendOptions{})
	if err != nil {
		return nil, err
	}
	// 本机界面不知道多了这一条:叫左栏重拉(见 SessionsChangedEvent)。
	s.emitter.Emit(ctx, SessionsChangedEvent, out.SessionID)
	return out, nil
}

// resolvePeerProjectID 把对端报告的 cwd（该桌面端自己上报过的本机项目路径）翻回本地
// project 行：会话要钉到用户挑的那个项目上，转录与后续轮次才带正确的项目上下文。
// cwd 为空（未挑项目的自由会话）返回 0；路径对不上本机任何已配置项目（项目刚被
// 删/改路径，与上报时不一致）时拒绝——把会话静默跑进一个错误的目录比报错更糟。
func resolvePeerProjectID(ctx context.Context, cwd string) (int64, error) {
	if cwd == "" {
		return 0, nil
	}
	rows, err := project_repo.Project().List(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range rows {
		if p != nil && p.IsActive() && !p.LocalPathMissing && strings.TrimSpace(p.Path) == cwd {
			return p.ID, nil
		}
	}
	return 0, fmt.Errorf("%w: project cwd %q", ErrPeerProjectNotFound, cwd)
}

// preflightPeerRemoteExecution 在对端续轮之前确认远端执行设备连得上;在本机跑的不用看。
func (s *chatSvc) preflightPeerRemoteExecution(ctx context.Context, backend *engine_profile_entity.Backend) error {
	if !backendTargetsRemote(backend) {
		return nil
	}
	_, release, err := s.probeRunner(ctx, backend)
	if err == nil {
		release()
		return nil
	}
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) && (httpErr.Code == code.RemoteRunnerDialFailed || httpErr.Code == code.EngineProfileInvalidDevice) {
		return fmt.Errorf("%w: %w", ErrPeerExecutionUnavailable, err)
	}
	return err
}

// EnqueuePeerSession uses the existing steer queue; source metadata is carried
// to the normal consumed-steer persistence path rather than creating a second
// queue for remote peers.
//
// params.ChangeMode 时它不是一条新消息,而是给已经排着的一条改送达方式:那条消息的来源
// 不变,谁改的都一样。
func (s *chatSvc) EnqueuePeerSession(ctx context.Context, params wire.SteerParams, source PeerSessionSource) (*EnqueueResponse, error) {
	sessionID, err := ResolvePeerConversation(ctx, params.ConversationID)
	if err != nil {
		return nil, err
	}
	if params.ChangeMode {
		return s.ChangeQueuedMode(ctx, &ChangeQueuedModeRequest{SessionID: sessionID, QueuedID: params.QueuedID, Mode: params.Mode})
	}
	// 附件解不开就整条拒绝,理由同 RunPeerSession。
	attachments, err := decodePeerUserBlocks(params.Text, params.UserBlocks)
	if err != nil {
		return nil, err
	}
	return s.enqueue(ctx, &EnqueueRequest{
		SessionID: sessionID, QueuedID: params.QueuedID, Text: params.Text, Mode: params.Mode,
		SurfaceReplies: params.SurfaceReplies, Origin: params.Origin,
		peerSource: source.messageSource(), peerBlocks: attachments,
	})
}

// CancelPeerSessionQueued 撤回这条会话里还没被取走的排队消息(空 QueuedID = 清空
// 整条队列),与 EnqueuePeerSession 成对。
//
// 浏览器与桌面端前端走的是**同一个**撤回实现(CancelQueued):撤不撤得掉、撤掉了哪
// 几条,都由那一处说了算,这一层只负责把会话身份解出来。
func (s *chatSvc) CancelPeerSessionQueued(ctx context.Context, params wire.CancelSteerParams) (*CancelQueuedResponse, error) {
	sessionID, err := ResolvePeerConversation(ctx, params.ConversationID)
	if err != nil {
		return nil, err
	}
	return s.CancelQueued(ctx, &CancelQueuedRequest{SessionID: sessionID, QueuedID: params.QueuedID})
}

// stopSettleLimit 是停止的应答最多等多久,好说出有几条排着的消息没有送到(同 agentred 的
// abortSettleLimit)。没有排着的不等。
const stopSettleLimit = 2 * time.Second

// trackUndelivered 在停止之前记下本机会话此刻排着的消息。交回的函数在停止之后调,报出其中几条没有送到:
// 这要等那一轮收场才定,而停不下来的一轮不能让停止一直等着。
func (s *chatSvc) trackUndelivered(sessionID int64) func(ctx context.Context) int {
	fate := s.turnHandover.TrackFate(sessionID)
	return func(ctx context.Context) int {
		settled, cancel := context.WithTimeout(ctx, stopSettleLimit)
		defer cancel()
		return fate(settled)
	}
}

// StopPeerSession 停下这条会话正在跑的那一轮,报出排着的消息里有几条因此没有送到。
func (s *chatSvc) StopPeerSession(ctx context.Context, conversationID string) (undelivered int, err error) {
	sessionID, err := ResolvePeerConversation(ctx, conversationID)
	if err != nil {
		return 0, err
	}
	undeliveredHere := s.trackUndelivered(sessionID)
	stopped, err := s.Stop(ctx, &StopRequest{SessionID: sessionID})
	if err != nil {
		return 0, err
	}
	if s.hostedQueueOf(sessionID) != nil {
		return stopped.Undelivered, nil // agentred 等过那一轮收场才应答
	}
	return undeliveredHere(ctx), nil
}

// PendingPeerSessionWaiters 是 AnswerPeerToolPermission / AnswerPeerUserQuestion 这两个
// 写侧的读侧（与 agentred 的 SessionCatchupHandlers.PendingWaiters 同一个方法、同一份
// 载荷形状）。浏览器不订阅桌面端的 Wails 事件，它画审批卡 / 提问卡的数据源就是这份
// 快照 —— 桌面端答不了它，托管在这台机器上的会话在浏览器上就永远没有卡可批。
//
// 快照来自 backend runtime 的进程内存而不是数据库：会话行只用来解「这条会话跑在哪个
// backend 上」。答案随后由写侧用同一个会话键投回同一个 runner，读写两侧因此永远对得上。
func (s *chatSvc) PendingPeerSessionWaiters(
	ctx context.Context, params wire.SessionPendingWaitersParams,
) (wire.SessionPendingWaitersResult, error) {
	sessionID, err := ResolvePeerConversation(ctx, params.ConversationID)
	if err != nil {
		return wire.SessionPendingWaitersResult{}, err
	}
	session, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return wire.SessionPendingWaitersResult{}, operationFailedWithCause(ctx, err)
	}
	if session == nil {
		return wire.SessionPendingWaitersResult{}, ErrPeerSessionNotFound
	}
	return s.pendingSessionWaiters(ctx, session)
}

// pendingSessionWaiters 是一条会话此刻卡着的待决策快照:对端(PendingPeerSessionWaiters)
// 与 agrctl(PendingCtlWaiters)读的是同一份。
func (s *chatSvc) pendingSessionWaiters(
	ctx context.Context, session *chat_entity.Session,
) (wire.SessionPendingWaitersResult, error) {
	backend, err := s.peerSessionExecBackend(ctx, session)
	if err != nil {
		return wire.SessionPendingWaitersResult{}, err
	}
	// 这一轮跑在另一台机器上:waiter 住在那台 agentred 的进程内存里，取它是一次会失败
	// 的 RPC，因此走一条**带错误返回**的独立路径而不是塞进 WaiterLister 的无错形状
	// （理由见 remote.Runtime.PendingWaiters）。
	if backendTargetsRemote(backend) {
		return s.remotePendingSessionWaiters(ctx, backend, session.ID)
	}
	lister := localWaiterLister(backend)
	if lister == nil {
		return wire.SessionPendingWaitersResult{}, nil
	}
	snapshot := lister.PendingWaiters(ctx, session.ID)
	return wire.SessionPendingWaitersResult{
		ToolPermissions:  snapshot.ToolPermissions,
		AskUserQuestions: snapshot.AskUserQuestions,
	}, nil
}

// remotePendingSessionWaiters 只读地问「那台 agentred 上这条会话此刻卡在哪些决策上」。
//
// 只看本机**已经在跑的**那条连接（cachedRemoteRuntime），不为这次查询借新的：没有在跑
// 的连接就意味着本机没有在那台设备上开着的轮次，那边也没有本机要照看的待决策；而借一条
// 会顺带拨号、占住池引用并落一次库（recordExecDaemon）——「浏览器查一眼待决策」不该改
// 会话的执行归属。
//
// 查询失败如实上报：降级成空快照等于告诉浏览器「没有待决策」，而远端 agent 正阻塞着等
// 答复 —— 一条「看起来空闲、实际卡在审批」的会话比一次可见的加载失败糟得多。
func (s *chatSvc) remotePendingSessionWaiters(
	ctx context.Context, backend *engine_profile_entity.Backend, sessionID int64,
) (wire.SessionPendingWaitersResult, error) {
	deviceID, ok := localPairedDeviceID(ctx, backend.DeviceFingerprint)
	if !ok {
		logger.Ctx(ctx).Warn("chat_svc.remotePendingSessionWaiters: exec device is not paired here",
			zap.Int64("sessionId", sessionID), zap.String("deviceId", string(backend.DeviceFingerprint)))
		return wire.SessionPendingWaitersResult{}, nil
	}
	rt := s.cachedRemoteRuntime(deviceID)
	if rt == nil {
		logger.Ctx(ctx).Debug("chat_svc.remotePendingSessionWaiters: no live connection to that device",
			zap.Int64("sessionId", sessionID), zap.Int64("deviceId", deviceID))
		return wire.SessionPendingWaitersResult{}, nil
	}
	result, err := rt.PendingWaiters(ctx, sessionID)
	if err != nil {
		return wire.SessionPendingWaitersResult{}, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sessionID), zap.Int64("deviceId", deviceID))
	}
	return result, nil
}

// localWaiterLister 解出本机 runtime 注册表里那一档的 waiter 读侧；没有读侧时回 nil。
//
// 没有审批协议的 backend 不实现 WaiterLister：R7 明写这一支回空列表而不是报错。
func localWaiterLister(backend *engine_profile_entity.Backend) agentruntime.WaiterLister {
	runner := agentruntime.RuntimeFor(engine_profile_entity.BackendType(backend.Type))
	if runner == nil {
		return nil
	}
	lister, _ := runner.(agentruntime.WaiterLister)
	return lister
}

// peerSessionExecBackend 解出这条会话的待决策该去哪一档 backend 上读。
//
// 待决策只挂在跑起来的一轮上，那一轮的会话已经钉住：读到的与写侧 AnswerToolPermission 投递的是
// 同一个 runner，否则浏览器会照着一份别处的 requestID 去答一个这里没有的问题。这里逐条会话轮询
// （agrctl pending），所以只看会话行上记着的设备、不派发。还没定设备的会话从没跑过，哪台设备上都
// 没有它的待决策；这时只看本进程内存里登记的（查一张表，不联系任何设备），并不是说它在本机。
func (s *chatSvc) peerSessionExecBackend(
	ctx context.Context, session *chat_entity.Session,
) (*engine_profile_entity.Backend, error) {
	agent, err := agent_repo.Agent().Find(ctx, session.AgentID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if agent == nil {
		return nil, fmt.Errorf("%w: agent %d", ErrPeerSessionNotFound, session.AgentID)
	}
	profile, err := sessionengine.ForSession(ctx, session, agent)
	if err != nil {
		return nil, err
	}
	if profile == nil {
		return nil, fmt.Errorf("%w: session %d has no engine profile", ErrPeerSessionMetadata, session.ID)
	}
	return engine_profile_entity.NewBackend(profile, recordedRemoteDevice(session, s.ownFingerprint)), nil
}

func (s *chatSvc) AnswerPeerUserQuestion(ctx context.Context, params wire.SubmitAnswerParams) (PeerSessionControlResult, error) {
	sessionID, err := ResolvePeerConversation(ctx, params.ConversationID)
	if err != nil {
		return PeerSessionControlResult{}, err
	}
	_, err = s.AnswerUserQuestion(ctx, &AnswerUserQuestionRequest{
		SessionID: sessionID, RequestID: params.RequestID,
		Answers: chatblocks.AnswersFromRuntime(params.Answers), Skipped: params.Skipped,
	})
	return peerSessionControlResult(err)
}

func (s *chatSvc) AnswerPeerToolPermission(ctx context.Context, params wire.SubmitToolPermissionParams) (PeerSessionControlResult, error) {
	sessionID, err := ResolvePeerConversation(ctx, params.ConversationID)
	if err != nil {
		return PeerSessionControlResult{}, err
	}
	_, err = s.AnswerToolPermission(ctx, &AnswerToolPermissionRequest{
		SessionID: sessionID, RequestID: params.RequestID, Allow: params.Allow,
		AlwaysAllowSession: params.AlwaysAllowSession, DenyReason: params.DenyReason,
	})
	return peerSessionControlResult(err)
}

func peerSessionControlResult(err error) (PeerSessionControlResult, error) {
	if errors.Is(err, agentruntime.ErrWaiterNotFound) || errors.Is(err, agentruntime.ErrNoActiveTurn) {
		return PeerSessionControlResult{AlreadyHandled: true}, nil
	}
	return PeerSessionControlResult{}, err
}

// persistPeerMessageSource 把提交方的设备身份盖进这条用户消息的正文。盖法归共用的
// 那一份(transcript.StampUserMessageSource):agentred 做宿主时盖的是同一处、同样的
// 键名,否则同一句话在两台宿主上投影出不同的来源。
func persistPeerMessageSource(message *chat_entity.Message, source peerMessageSource) error {
	if message == nil || source.Device == "" {
		return nil
	}
	stamped, err := transcript.StampUserMessageSource(message.BlocksJSON, source.Device, source.Name)
	if err != nil {
		return err
	}
	message.BlocksJSON = stamped
	return nil
}

// persistUserSurfaceReplies 把这条用户消息带的 SurfaceReply 盖进它的正文。
func persistUserSurfaceReplies(message *chat_entity.Message, replies []agentruntime.SurfaceReply) error {
	if message == nil || len(replies) == 0 {
		return nil
	}
	stamped, err := transcript.StampUserMessageSurfaceReplies(message.BlocksJSON, replies)
	if err != nil {
		return err
	}
	message.BlocksJSON = stamped
	return nil
}

// decodePeerUserBlocks 把 runtime.run / runtime.steer 带来的附件解成内容块。
//
// 空切片交回 nil:没带附件的那一轮不该因为这一格多出任何东西。解不开时交回参数错误
// —— 调用方(对端)给的这一轮本就不成立,拒绝比丢掉附件照跑更好交代。
//
// 交回的是**附件**而不是原样那一串:桌面端派过来的 userBlocks 是那条用户消息的全部块
// (buildRunRequest),里面已经含着与 userText 同一句话的文本块,而 send 那条汇合口
// 随后还会由 userBlocksForSend 自己补一个文本块。去重归共用的那一份
// (transcript.TurnAttachments),agentred 做宿主时过的是同一道 —— 否则同一句话在这一侧
// 落成两个文本块,还会把图片能力校验误判成「这一轮带了附件」。
func decodePeerUserBlocks(userText string, in []cagoblocks.StoredBlock) ([]cagoblocks.ContentBlock, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out, err := cagoblocks.DecodeAll(in)
	if err != nil {
		return nil, fmt.Errorf("invalid peer message: decode user blocks: %w", err)
	}
	// 桌面端做宿主时收的同样是**经中继来的**图(控制台驱动一条它托管的会话),所以
	// 这道闸与 agentred 那一侧同一个:同一个常量、同一条「拒整轮不截断」的处置。
	if err := transcript.CheckAttachmentBudget(out); err != nil {
		return nil, fmt.Errorf("invalid peer message: %w", err)
	}
	return transcript.TurnAttachments(userText, out), nil
}

// SessionsChangedEvent 是「这台桌面端上多了一条不是本机界面建的会话」在 Wails 事件
// 总线上的名字,载荷是新会话的本地 id。
//
// 桌面端左栏只在本机界面操作、多端同步落地(sync:applied)与本机改配置
// (config:changed)时重拉;对端把新对话派到这台机器上跑(R17)时三者都不发生,
// 那条对话于是迟迟不出现在「随手对话」/ 项目组里,直到用户碰巧做了点别的。
const SessionsChangedEvent = "chat:sessions-changed"

// peerFreshPick 是复核通过后第一轮要钉住的：引擎配置（0 = 成员生效的那份）与设备（恒为本机）。
type peerFreshPick struct {
	engineProfileID int64
	device          devicefp.Carrier
}

// authorizePeerFresh 复核发起方为新会话选定的「这台设备 + 引擎配置」：本机对「成员 + 配置 +
// 项目」通过共享派发规则才放行，随后第一轮按手动指定本机钉住，不再经自动挑选。配置以账号级
// 同步身份过线（两台机器的本地 ID 不同）；空 = 成员生效的那份。不通过时返回带本机原因的
// *NoEligibleDeviceError —— 只含本机一项：别的设备不是这一轮的候选。
func (s *chatSvc) authorizePeerFresh(ctx context.Context, agentID, projectID int64, profileSyncID string) (peerFreshPick, error) {
	var profileID int64
	if profileSyncID = strings.TrimSpace(profileSyncID); profileSyncID != "" {
		id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindEngineProfile, profileSyncID)
		if err != nil {
			return peerFreshPick{}, operationFailedWithCause(ctx, err, zap.String("engineProfileSyncId", profileSyncID))
		}
		if id <= 0 {
			return peerFreshPick{}, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
		profileID = id
	}
	dispatcher := dispatch_svc.Dispatch()
	if dispatcher == nil {
		return peerFreshPick{}, operationFailedWithCause(ctx, errors.New("dispatch service unavailable"), zap.Int64("agentId", agentID))
	}
	self := selfFingerprint()
	req := &dispatch_svc.PlanRequest{AgentID: agentID, ProjectID: projectID, EngineProfileID: profileID, ManualDevice: self}
	verr := dispatcher.ValidateManual(ctx, req)
	if verr == nil {
		return peerFreshPick{engineProfileID: profileID, device: self}, nil
	}
	plan, err := dispatcher.Plan(ctx, req)
	if err != nil || plan == nil {
		return peerFreshPick{}, verr
	}
	var mine []*dispatch_svc.DeviceResult
	for _, d := range plan.Devices {
		if d != nil && d.Fingerprint == self {
			mine = append(mine, d)
		}
	}
	if len(mine) == 0 {
		return peerFreshPick{}, verr
	}
	return peerFreshPick{}, newNoEligibleDeviceError(ctx, &dispatch_svc.Plan{Devices: mine})
}
