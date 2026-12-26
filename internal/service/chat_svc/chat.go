// Package chat_svc 提供聊天会话 / 消息的业务逻辑层。
package chat_svc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/gogo"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/idgen"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"

	// 显式 blank import 触发本地 runtime 子包 init() 把 *Runtime 注册到 RuntimeFor。
	// remote 是显式构造,不参与全局注册;以下几种为本地后端,必须自注册才能被
	// selectRunner 与 ipc.PermissionModeMetaFor 解析到。
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/acp"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/builtin"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/codex"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/openclaw"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	chatblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/app_settings_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/goal"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/ipc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/peerstream"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/projectsync"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/remotepool"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/transcriptfork"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/issue_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

const (
	maxSendImages         = 4
	maxSendImageBytes     = 5 * 1024 * 1024
	dataURLBase64Token    = ";base64,"
	piStopAbortWriteBound = 500 * time.Millisecond
)

var sendImageMediaTypes = map[string]struct{}{
	"image/png":  {},
	"image/jpeg": {},
	"image/webp": {},
}

type ChatSvc interface {
	ListAgents(ctx context.Context, req *ListAgentsRequest) (*ListAgentsResponse, error)
	ListAgentSessions(ctx context.Context, req *ListAgentSessionsRequest) (*ListAgentSessionsResponse, error)
	// ListIndexSessions 给单一会话索引翻页：scope=recent 是跨 agent、跨项目的全局
	// 最近活动（「按时间」档），scope=free 是未挂项目的会话（「随手对话」组）。
	ListIndexSessions(ctx context.Context, req *ListIndexSessionsRequest) (*ListIndexSessionsResponse, error)
	// ListSessionsByIDs 按 id 取一组会话的索引行（与 ListIndexSessions 同形），不拉消息：
	// 给恢复的会话标签补标题与 agent 用。不认识的 id 不出现，不算错。
	ListSessionsByIDs(ctx context.Context, req *ListSessionsByIDsRequest) (*ListSessionsByIDsResponse, error)
	LoadSession(ctx context.Context, req *LoadSessionRequest) (*LoadSessionResponse, error)
	// RequestLiveSnapshot 让一条在跑的 per-turn 流补发一份「到此刻为止的全部内容」
	// (StreamLiveSnapshot)。中途打开会话的前端在订阅好这条流之后调它。
	RequestLiveSnapshot(ctx context.Context, req *RequestLiveSnapshotRequest) (*RequestLiveSnapshotResponse, error)
	// LoadMessageBlocks 取回更早一段消息的正文(前端向上滚动时续接转录)。
	LoadMessageBlocks(ctx context.Context, req *LoadMessageBlocksRequest) (*LoadMessageBlocksResponse, error)
	// LoadSessionBlocksByType 给派生视图按块类型点查整条会话的那一类块。
	LoadSessionBlocksByType(ctx context.Context, req *LoadSessionBlocksByTypeRequest) (*LoadSessionBlocksByTypeResponse, error)
	GetLaunchCommand(ctx context.Context, req *LaunchCommandRequest) (*LaunchCommandResponse, error)
	GetSessionGitState(ctx context.Context, req *GetSessionGitStateRequest) (*GetSessionGitStateResponse, error)
	Send(ctx context.Context, req *SendRequest) (*SendResponse, error)
	Compact(ctx context.Context, req *CompactRequest) (*CompactResponse, error)
	// ListSessionsSharingRoot 汇总与本会话在同一执行设备同一工作根上运行的其它会话
	// (本桌面端拥有、正在运行含后台活动),并标出与本会话写过同一文件的重叠。
	ListSessionsSharingRoot(ctx context.Context, sessionID int64) ([]*SharingRootSession, error)
	GetGoal(ctx context.Context, req *GoalRequest) (*GoalResponse, error)
	SetGoal(ctx context.Context, req *SetGoalRequest) (*GoalResponse, error)
	StartGoal(ctx context.Context, req *StartGoalRequest) (*StartGoalResponse, error)
	ClearGoal(ctx context.Context, req *ClearGoalRequest) (*ClearGoalResponse, error)
	Enqueue(ctx context.Context, req *EnqueueRequest) (*EnqueueResponse, error)
	// ChangeQueuedMode 给一条还没送达的排队消息改送达方式。
	ChangeQueuedMode(ctx context.Context, req *ChangeQueuedModeRequest) (*EnqueueResponse, error)
	CancelQueued(ctx context.Context, req *CancelQueuedRequest) (*CancelQueuedResponse, error)
	ClaimQueuedMessages(ctx context.Context, req *ClaimQueuedMessagesRequest) (*ClaimQueuedMessagesResponse, error)
	MessageQueues(ctx context.Context) []ChatMessageQueue
	Stop(ctx context.Context, req *StopRequest) (*StopResponse, error)
	StopBackgroundTask(ctx context.Context, req *StopBackgroundTaskRequest) (*StopBackgroundTaskResponse, error)
	SetPermissionMode(ctx context.Context, req *SetPermissionModeRequest) (*SetPermissionModeResponse, error)
	// SetChatSessionModelTarget 切换已有会话的 LLM ModelTarget（空串 = 跟随 agent 绑定）。
	// 原子写 provider_key + model_key 两列，自下一轮生效，不打断正在进行的轮。
	SetChatSessionModelTarget(ctx context.Context, req *SetChatSessionModelTargetRequest) (*SetChatSessionModelTargetResponse, error)
	SetChatSessionCLIModel(ctx context.Context, req *SetChatSessionCLIModelRequest) (*SetChatSessionCLIModelResponse, error)
	// SetChatSessionReasoningEffort 切换已有会话的思考力度（空串 = 跟随后端配置）。
	// 只写 reasoning_effort 一列，自下一轮 spawn 生效，不打断正在进行的轮。
	SetChatSessionReasoningEffort(ctx context.Context, req *SetChatSessionReasoningEffortRequest) (*SetChatSessionReasoningEffortResponse, error)
	Regenerate(ctx context.Context, req *RegenerateRequest) (*SendResponse, error)
	Edit(ctx context.Context, req *EditRequest) (*SendResponse, error)
	// Fork 从一条已完成的回复分叉出一条新会话(spec 2026-12-04):新会话继承归属与执行
	// 配置、拿到到这条回复为止(含)的整段转录,并记下来源与首轮要派生的位置。原对话
	// 不被改写。见 fork.go。
	Fork(ctx context.Context, req *ForkRequest) (*ForkResponse, error)
	Rename(ctx context.Context, req *RenameRequest) (*RenameResponse, error)
	GenerateTitle(ctx context.Context, req *GenerateTitleRequest) (*GenerateTitleResponse, error)
	// Delete 只删本机这一份，不往外传播 —— 入站删除（server / 别的设备发来的
	// SESSION_DELETE）走它。
	Delete(ctx context.Context, req *DeleteRequest) (*DeleteResponse, error)
	// DeleteByUser 是用户发起的删除：本机删完后连带请 server / 执行端删除，发不出去的
	// 记成本地待删除。
	DeleteByUser(ctx context.Context, req *DeleteRequest) (*DeleteResponse, error)
	// PreviewCleanup / ExecuteCleanup 是设置里的「清理对话历史」：先按条件预览，再删预览
	// 那一刻的那些对话（见 cleanup.go）。
	PreviewCleanup(ctx context.Context, req *PreviewCleanupRequest) (*PreviewCleanupResponse, error)
	ExecuteCleanup(ctx context.Context, req *ExecuteCleanupRequest) (*ExecuteCleanupResponse, error)
	MarkSessionRead(ctx context.Context, req *MarkSessionReadRequest) (*MarkSessionReadResponse, error)
	AnswerUserQuestion(ctx context.Context, req *AnswerUserQuestionRequest) (*AnswerUserQuestionResponse, error)
	AnswerToolPermission(ctx context.Context, req *AnswerToolPermissionRequest) (*AnswerToolPermissionResponse, error)
	ResolveExecApproval(ctx context.Context, req *ResolveExecApprovalRequest) (*ResolveExecApprovalResponse, error)
	ResolvePlanAction(ctx context.Context, req *ResolvePlanActionRequest) (*ResolvePlanActionResponse, error)
	// EnsureSession 是 chat_sessions 的统一创建/复用边界。其它 domain 不直接写 chat_repo.Session().Create。
	EnsureSession(ctx context.Context, req *EnsureSessionRequest) (*EnsureSessionResponse, error)
	// ObserveTurn 订阅指定 session 下一次 turn 完成(服务端, 不经 Wails)。
	ObserveTurn(sessionID int64) (<-chan TurnResult, func())
	// SubscribeSessionEvents 订阅指定会话的流事件(进程内扇出, 不经 Wails)。
	// 返回只读通道 + 取消函数;取消后通道关闭。未接 NewFanoutEmitter 时返回已关闭通道。
	SubscribeSessionEvents(sessionID int64) (<-chan ChatStreamEvent, func())
	// BackendHasCapability 报告某 agent 的后端 runtime 是否声明指定能力(领域无关探针)。
	// 后端缺失/类型无法解析 → (false, nil)。MVP 仅解析本地 runtime; 远程后端目前返回 (false, nil)。
	BackendHasCapability(ctx context.Context, agentID int64, wantCap capability.Capability) (bool, error)
	// BackendCapabilities 报告一档后端此刻的能力集及是否真的知道：本机查 runtime 注册表，
	// 远端只读本机已连着那台设备时缓存的矩阵，没有连接或没预取成功即 known=false（不拨号）。
	BackendCapabilities(ctx context.Context, be *engine_profile_entity.Backend) (caps capability.Capabilities, known bool, err error)
	CountActiveSessions(ctx context.Context) (int, error)
	// BeginToolApproval 在 sessionID 当前活跃 turn 上登记一条 pending 工具审批、推流,
	// 并返回等待 channel;无活跃 turn → error(工具 MCP handler 据此拒绝工具调用)。
	// org / hook 等内置写工具共用此入口。
	BeginToolApproval(ctx context.Context, sessionID int64, blk *chatblocks.ToolApprovalBlock) (<-chan agenttool.Decision, error)
	// AnswerToolApproval 按 requestID 唤醒挂起的工具审批(前端审批入口、控制台 relay 与外部回调共用);
	// 未知/重复/已超时 → error。
	AnswerToolApproval(ctx context.Context, sessionID int64, requestID string, decision agenttool.Decision) error
	// FinishToolApproval 把审批置为终态(approved/denied/expired)并推 resolved 事件;
	// requestID 不在在跑的那一轮上(这一轮已收口)→ error。
	FinishToolApproval(ctx context.Context, sessionID int64, requestID, status, result string, decision agenttool.Decision) error
	// RequestPluginApproval 供插件工具闸门请求审批并等待回答（once/session/always/deny）或作废。
	RequestPluginApproval(ctx context.Context, sessionID int64, req agenttool.PluginApprovalRequest) (agenttool.Decision, error)
	// AppendPluginPage 把插件工具返回的自带页面块追加到当前活跃轮次转录（HTML 超 1 MiB 拒绝）。
	AppendPluginPage(ctx context.Context, sessionID int64, page chatblocks.PluginPageBlock) error
	// AppendPluginNotice 把已授权插件不可用的行内提示块追加到当前活跃轮次转录。
	AppendPluginNotice(ctx context.Context, sessionID int64, notice chatblocks.PluginNoticeBlock) error
	// PendingStillOpen 报告 conversationID 下的审批或提问 requestID 此刻是否仍在等待回答。
	PendingStillOpen(conversationID, requestID string) bool
	// FinalAssistantText 读取某 assistant message 的纯文本(拼接所有 TextBlock)。
	FinalAssistantText(ctx context.Context, messageID int64) (string, error)
	// SessionProjectID 返回某会话所属的 project id(0=未挂项目);子 agent 工具用它继承调用方项目/cwd。
	SessionProjectID(ctx context.Context, sessionID int64) (int64, error)
	// CatchUpRemoteSessions 在 App 启动后按 chat_sessions.exec_device_id 连回各台配对
	// daemon,把桌面端离线期间远端产生的转录与待决策补回来。见 remote_catchup.go。
	CatchUpRemoteSessions(ctx context.Context) error
	// CatchUpRemoteDevice 在某台 daemon 每次重新上线时补齐它上面本进程没有轮次在跑的会话
	// (启动那次没做成的补齐,以及断连期间 agentred 发来的卡片改写)。见 remote_catchup.go。
	CatchUpRemoteDevice(ctx context.Context, deviceID int64) error
	// SettleUnfinishedNativeCards 是桌面端启动清理收尾原生任务卡的那一步:本机会话里、建于
	// cutoff(启动时刻)之前、没有结果或旧状态 stopped 的原生卡,按「任务的最终状态」收尾,
	// 这次运行里已被进程认领的任务不动。交回改了的张数。见 unfinished_card_settle.go。
	SettleUnfinishedNativeCards(ctx context.Context, cutoff time.Time) (int, error)
	// ObserveAILocation 是不随工具事件到达的位置信号的入口(Claude Code init 帧目录、
	// PostToolUse hook 的 cwd、ExitWorktree 选择删除),与工具事件上的 Cwd 走同一条路:
	// 更新 AI 当前位置(子代理信号只认领)、认领、按需撤销,变化时推 chat:workroots:<sid>。
	// 见 ai_location.go。
	ObserveAILocation(ctx context.Context, sessionID int64, sig AILocationSignal)
	// AILocation 返回会话的 AI 当前位置(执行设备上的目录);空串 = 没有位置记录,即会话
	// 工作目录。workspace_fs_svc 据它标出 AI 所在的工作根。
	AILocation(ctx context.Context, sessionID int64) (string, error)
}

var defaultChat ChatSvc

var defaultGateway httpgateway.TokenRouter

func Chat() ChatSvc { return defaultChat }

func RegisterChat(impl ChatSvc) {
	if s, ok := impl.(*chatSvc); ok {
		if s.gateway == nil {
			s.gateway = defaultGateway
		}
		ipc.RegisterSessionDelivery(s)
	}
	defaultChat = impl
}

// HasActiveTurns 报本机此刻是否有任一会话的轮次在跑(按 activeCancels:每个在跑的轮次
// 都登记一个控制对象)。宿主据它判断应用空不空闲 —— 空闲页的定时回收只在空闲时做。
// 聊天服务还没注册时视为空闲。
func HasActiveTurns() bool {
	s, ok := defaultChat.(*chatSvc)
	if !ok || s == nil || s.activeCancels == nil {
		return false
	}
	active := false
	s.activeCancels.Range(func(_, _ any) bool {
		active = true
		return false
	})
	return active
}

func NewChat(emitter Emitter) ChatSvc {
	if emitter == nil {
		emitter = NoopEmitter{}
	}
	s := &chatSvc{
		emitter:       emitter,
		locks:         &sync.Map{},
		activeCancels: &sync.Map{},
		aborted:       &sync.Map{},
		turnObservers: &sync.Map{},
		gateway:       defaultGateway,
	}
	s.dispatcher = newPackageDispatcher(s)
	if sub, ok := emitter.(SessionEventSubscriber); ok {
		s.sessionEvents = sub
	}
	s.turnHandover.Observe(s.publishMessageQueue)
	return s
}

// RegisterGateway 由 bootstrap 注入 httpgateway 单例；
// 没有注入时（早期单测、headless 启动）走 CLI 自身 login 路径。
//
// 要的是 TokenRouter 而不是 TokenIssuer：chat flow 的 token 按会话 effective provider
// 路由，且会话中途换供应商时要能在**不换 token 字符串**的前提下改它的路由目标（决策 3）。
func RegisterGateway(g httpgateway.TokenRouter) {
	defaultGateway = g
	if s, ok := defaultChat.(*chatSvc); ok {
		s.gateway = g
	}
}

const renameTitleMaxRunes = 200

type activeTurnControl struct {
	cancel context.CancelFunc

	mu            sync.RWMutex
	gracefulAbort agentruntime.Aborter
}

func (c *activeTurnControl) setGracefulAbort(aborter agentruntime.Aborter) {
	if c == nil || aborter == nil {
		return
	}
	c.mu.Lock()
	c.gracefulAbort = aborter
	c.mu.Unlock()
}

func (c *activeTurnControl) gracefulAborter() (agentruntime.Aborter, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.gracefulAbort, c.gracefulAbort != nil
}

type chatSvc struct {
	emitter Emitter
	// cliModels 是「模型与上次不同」提示读 CLI 模型目录的来源；nil = engine_profile_svc 的默认服务。
	cliModels cliModelSource
	// sessionEvents 是 emitter 上的订阅能力(只有 NewFanoutEmitter 才实现)。
	// nil 表示没有装配扇出 —— SubscribeSessionEvents 返回已关闭通道,调用方不阻塞。
	sessionEvents SessionEventSubscriber
	// dispatcher 是 svc-bound turn.Dispatcher,注册了带 chat_svc 适配器的 18 个 handler。
	// 在 NewChat 时构造一次(svc-bound,handlers 的 Writer/Persister 持 *chatSvc 引用)。
	// AGENTRE_NEW_DISPATCHER=1 时 runTurn drain loop 通过它处理 Event;默认关。
	dispatcher *turn.Dispatcher
	locks      *sync.Map
	// activeCancels：sessionID(int64) → *activeTurnControl。控制对象也是 generation
	// token；旧 turn 收尾只 CompareAndDelete 自己，不能删掉即时重试的新 cancel。
	activeCancels *sync.Map
	// aborted：sessionID(int64) → struct{}。Stop 触发时 store；runTurn 收尾时
	// LoadAndDelete 判定是否走 StreamAborted 路径 + 跳过 DrainPending 自动接续。
	aborted *sync.Map
	// activeTurns: sessionID(int64) → 当前活跃 turn(*turnRun)。runTurn 起止维护;
	// 工具审批(BeginToolApproval)据此把审批卡落进这一轮的转录并路由到它的流。
	activeTurns sync.Map

	// cardFollowers 数还在写回轮外卡片更新的协程(followSubagentCards),随 agent 进程退出。
	cardFollowers sync.WaitGroup
	// contextWindows 见 liveContextWindows。
	contextWindows liveContextWindows
	// liveStreams 登记此刻有一轮在跑的 per-turn 流,见 live_snapshot.go。
	liveStreams liveStreamRegistry
	// peerNoticeHolds: sessionID(int64) → *peerNoticeHold。轮中落库的会话设置切换
	// notice 扣到本轮收口之后再发给对端,见 peer_notice_hold.go。
	peerNoticeHolds sync.Map
	// modelChoiceLocks 串行化同一会话的两套互斥模型选择。
	modelChoiceLocks sync.Map
	// previewStreams 该会话此刻这一轮的预览帧通道。远端执行的预览帧从 *remote.Runtime 的读循环进来,
	// 由本轮的 turnRun 消费(见 preview_stream.go)。
	previewStreams previewStreamTable
	// turnHandover 记着排队中与未发送的消息(见 message_queue.go),以及占着会话的那一轮(见
	// queued_turn.go)。
	turnHandover turnhandover.Table[*queuedTurn]
	// queuedSessions: sessionID(int64) → struct{},此刻队列不空的会话,见 publishMessageQueue。
	queuedSessions sync.Map
	// hostedQueues: sessionID(int64) → *hostedQueue,在 agentred 上执行的会话的队列,见 hosted_queue.go。
	hostedQueues sync.Map
	// selfFingerprint 是读成功过的本机指纹，见 ownFingerprint。
	selfFingerprint atomic.Pointer[devicefp.Carrier]
	// ctlSendWatches: 子会话 sessionID(int64) → 它的 `agrctl send --wait` 登记
	// (*ctlSendWatch,见 ctl_subagent.go)。子会话的事件循环经 mirrorCtlSendChild 查它。
	ctlSendWatches sync.Map
	// toolApprovalWaiters: requestID(string) → chan bool(buffered=1)。BeginToolApproval
	// 登记,AnswerToolApproval LoadAndDelete 后回灌决策,FinishToolApproval 终态兜底清。
	toolApprovalWaiters sync.Map
	// turnObservers：sessionID(int64) → *sync.Map(chan TurnResult → struct{})。
	// 服务端 turn 完成观察口(不经 Wails);调度方在 Send 前 ObserveTurn 订阅,
	// finalize / failTurn 各回灌恰好一条终态用于释放调度位 + 判定 quiesce。
	turnObservers *sync.Map
	// peerStreamImpl 惰性构造(peerStreamOnce),见 peer_session.go / chat_svc/peerstream。
	// 每条会话那份唯一有序的通知宇宙住在那个包里;它的寿命跟这个 chatSvc 实例。
	peerStreamOnce sync.Once
	peerStreamImpl *peerstream.Publisher
	// pendingOpen 按 conversationID 记录此刻仍在等待回答的原生权限/提问与工具审批 requestID，
	// 供插件事件发布器在断线补送前过滤已解决或已作废的等待项。
	pendingOpenMu sync.RWMutex
	pendingOpen   map[string]map[string]struct{}
	// autoWatchers：processWatcherKey → *turnWatcher。startAutonomousWatcher 用它防同一会话上的
	// 同一进程重复起 watcher goroutine(每进程一个,惰性启动);watcher 在底层
	// AutonomousTurns channel close(子进程 evict / CloseSession)时退出并清这条。
	autoWatchers sync.Map
	// usageByProcess：processWatcherKey → usage_svc.Attribution。用户轮留下的用量归属，同一
	// 进程随后自己跑起来的轮沿用它；进程退出收尾时清掉。见 usage_ledger.go。
	usageByProcess sync.Map
	// sessionHintsWatchers：processWatcherKey → struct{}。startSessionHintsWatcher 用它防
	// 同一会话上的同一进程重复起会话级提示 watcher（prompt_suggestion / session_title_changed）。
	sessionHintsWatchers sync.Map
	// autoTurnsInFlight：sessionID(int64) → *int32 计数。driveAutonomousTurn 从读首条事件
	// 前到收尾登记一次 —— 「此刻有一轮自主续轮在往最后那条 assistant 上写」。与
	// autoWatchers 不同：监听器在会话整段生命周期都挂着，挂着 ≠ 有轮在跑。
	autoTurnsInFlight sync.Map
	// catchUpLocks：deviceID(int64) → *sync.Mutex。同一台设备的补齐一次只跑一趟,见 catchUpDevice。
	catchUpLocks sync.Map
	// subagentActivityWatchers：processWatcherKey → struct{}。startSubagentActivityWatcher
	// 用它防同一会话上的同一进程重复起后台 subagent 活动 watcher(每进程一个,惰性启动);
	// watcher 在底层 SubagentActivity channel close(子进程 evict / CloseSession)时退出并清这条。
	subagentActivityWatchers sync.Map
	// backgroundWork: sessionID(int64) → *sessionWork,见 background_work.go。
	backgroundWork sync.Map
	gateway        httpgateway.TokenRouter
	// chatTokens 是会话常驻 gateway token 的缓存,实现在 agentruntime(桌面与 daemon
	// 共用同一份签发/改道/撤销规则)。惰性构造(tokenCacheOnce):不少单测直接字面量
	// 构造 chatSvc,拿不到 NewChat 的构造时机。
	tokenCacheOnce sync.Once
	chatTokens     *agentruntime.SessionTokenCache

	// taskOwners 记本机 agent 进程对任务卡的归属(哪个进程开始或重新叫起了它),零值可用。
	// 每轮的 TurnContext 带上它,开始帧按它判断能否认领任务,见 internal/pkg/transcript/taskowner。
	taskOwners taskowner.Registry
	// processExits 记每个本机 agent 进程(会话 + 进程)还有几份消费没处理完,进程退出且这些
	// 都处理完之后才收尾它的任务,零值可用。见 process_exit.go。
	processExits agentruntime.ProcessHolds[processWatcherKey]

	// goalsImpl 惰性构造,见「目标」一节。
	goalsOnce sync.Once
	goalsImpl *goal.Controller

	// permissionModesImpl 惰性构造,见「权限模式」一节。
	permissionModesOnce sync.Once
	permissionModesImpl *ipc.PermissionModeController

	// remotePoolImpl 惰性构造(remotePoolOnce),见 remote_pool.go。
	remotePoolOnce sync.Once
	remotePoolImpl *remotepool.Pool
	// connStates: sessionID(int64) → 该会话此刻偏离缺省的连接态。onRemoteConnState
	// (chat:conn:<sid> 的发布方)维护,LoadSession 同步读。见 remote_reconnect.go。
	connMu     sync.Mutex
	connStates map[int64]remote.ConnState
	// testHookPool 如果非 nil,代替 remote_device_svc.Default().Pool() 用于测试注入。
	testHookPool remote_device_svc.ConnPool

	// AI 当前位置与工作根认领,见 ai_location.go。workRoots 为 nil 时走
	// workspace_fs_svc.Default();workRootsRunner 为 nil 时认领在后台 goroutine 里跑
	// (单测换成同步执行)。
	workRoots       WorkRootsPort
	workRootsRunner func(func())
	aiLocations     aiLocationBook
	// writtenPaths 取会话写过的路径(「同一份代码上在跑」的重叠判定);nil 时走 SessionWrittenPaths。
	writtenPaths func(ctx context.Context, sessionID int64) ([]workspace_fs_svc.WrittenPath, error)
}

// ── ListAgents ───────────────────────────────────────────────────────────────

// CountActiveSessions 返回正在进行的会话总数,供退出二次确认判断:一轮在跑(running|waiting)
// 的,加上主对话已结束、但还有 AI 在后台干活的。同一会话只计一次。
func (s *chatSvc) CountActiveSessions(ctx context.Context) (int, error) {
	n, err := chat_repo.Session().CountActive(ctx, []string{"running", "waiting"})
	if err != nil {
		return 0, err
	}
	outside, err := s.countWorkingOutsideTurns(ctx)
	if err != nil {
		return 0, err
	}
	return int(n + outside), nil
}

// countWorkingOutsideTurns 数主对话那一轮已经结束、但还有 AI 在后台干活的会话。
func (s *chatSvc) countWorkingOutsideTurns(ctx context.Context) (int64, error) {
	var n int64
	for _, id := range s.sessionsWithBackgroundAgents() {
		sess, err := chat_repo.Session().Find(ctx, id)
		if err != nil {
			return 0, err
		}
		if sess != nil && sess.IsActive() && !isInFlightStatus(sess.AgentStatus) {
			n++
		}
	}
	return n, nil
}

func (s *chatSvc) ListAgents(ctx context.Context, _ *ListAgentsRequest) (*ListAgentsResponse, error) {
	agents, err := agent_repo.Agent().List(ctx)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	resp := &ListAgentsResponse{Agents: make([]ChatAgentItem, 0, len(agents))}
	if len(agents) == 0 {
		return resp, nil
	}

	// 每个成员生效的引擎配置（成员 › 部门链 › 账号默认）一次解析完，SQL 条数与 agent 数
	// 无关。成员没有设备：这里判的是它在本机的视图。
	profiles, err := sessionengine.EffectiveAll(ctx, agents)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 「跟随」值与轮次入口同一口径（含固定模型失效时回落到引擎配置），同样一批解析完。
	models, err := sessionengine.MemberModels(ctx, agents, profiles)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	agentIDs := make([]int64, 0, len(agents))
	for _, a := range agents {
		agentIDs = append(agentIDs, a.ID)
	}
	counts, err := chat_repo.Session().CountRunningByAgents(ctx, agentIDs)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	totals, err := chat_repo.Session().CountByAgents(ctx, agentIDs)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	sessionIDs, err := chat_repo.Session().ListIDsByAgents(ctx, agentIDs)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 批量取每个 agent 最近 5 条 / 关注 20 条会话,避免逐 agent 各发一次查询的
	// N+1(要求 18 / A14):SQL 条数与 agent 数无关。口径不变,只是把循环体里的
	// ListByAgent / ListAttentionByAgent 换成批量版本,提前在循环外查完。
	recentByAgent, err := chat_repo.Session().ListRecentByAgents(ctx, agentIDs, 5)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	attentionByAgent, err := chat_repo.Session().ListAttentionByAgents(ctx, agentIDs, 20)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}

	for _, a := range agents {
		ids := sessionIDs[a.ID]
		if ids == nil {
			ids = []int64{}
		}
		item := ChatAgentItem{
			ID:            a.ID,
			Name:          a.Name,
			AvatarColor:   a.AvatarColor,
			AvatarIcon:    a.AvatarIcon,
			AvatarDataURL: a.AvatarDataURL,
			// 置顶完全由 DB 的 pinned 列承载（含系统 Agent/CEO）：系统 Agent 不再被
			// IsSystem() 强制浮顶，用户置顶/取消后这里透传 DB 值（R: ceo-unpin）。
			Pinned:        a.Pinned,
			ActiveCount:   counts[a.ID],
			TotalSessions: totals[a.ID],
			SessionIDs:    ids,
		}
		if p := profiles[a.ID]; p != nil {
			m := models[a.ID]
			item.BackendType = p.Type
			item.EngineProfileID = p.ID
			item.AgentCLIModel = m.CLIModel
			item.LLMProviderKey = p.LLMProviderKey
			item.LLMModelKey = m.ModelKey
			item.ReasoningEffort = m.ReasoningEffort
			if engine_profile_entity.BackendType(p.Type) == engine_profile_entity.TypeClaudeCode {
				// 仅 claudecode 透出；entity.Check 限定其它后端为空串。
				item.DefaultPermissionMode = p.DefaultPermissionMode
			}
			// 只要有生效的引擎配置就能选这名成员新建会话；实际能不能跑只由派发结果决定
			// （spec 2026-11-30「能否对话」）。
			item.Chattable = true
		} else {
			item.BlockReason = BlockReasonNoBackend
		}

		sessions := recentByAgent[a.ID]
		item.RecentCount = len(sessions)
		item.Sessions = s.sessionLitesFromEntities(ctx, sessions)

		// sidebar 折叠态 attention bubble：拉所有 running/waiting/error 会话。
		// 不受 5 行常规列表的约束；limit=20 防异常数据撑爆 UI，前端去重与本组 sessions 的重叠。
		attention := attentionByAgent[a.ID]
		item.AttentionSessions = s.sessionLitesFromEntities(ctx, attention)
		resp.Agents = append(resp.Agents, item)
	}
	return resp, nil
}

// ── ListIndexSessions ────────────────────────────────────────────────────────

// ListIndexSessions 见接口注释。两个 scope 各给出一个别的接口拿不全的集合：
//
//   - recent —— 跨 agent、跨项目的全局最近活动。ListChatAgents 每个 agent 只给前 5
//     条，把它们并起来是一个窗口而不是全量；「按时间」这一档要的正是全量的头部。
//   - free —— project_id = 0 的会话。ListSessions 挡在 projectID > 0（0 不是一个
//     项目），ListChatAgents 又只给每个 agent 前 5 条，自由会话只有这里拿得全。
//
// 分页口径与 ListAgentSessions 完全一致（默认 20 / 上限 100），前端两处翻页逻辑同形。
func (s *chatSvc) ListIndexSessions(ctx context.Context, req *ListIndexSessionsRequest) (*ListIndexSessionsResponse, error) {
	if req == nil || req.Offset < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	// 认不出的 scope 直接拒绝，不默默当成 recent —— 静默降级会让调用方以为自己拿到的
	// 是「随手对话」，实际是全部会话。
	switch req.Scope {
	case SessionScopeRecent, SessionScopeFree:
	case SessionScopeProject:
		// projectID 0 有专门的 scope（free），从 project 这条路进来必是调用方漏传。
		if req.ProjectID <= 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
	case SessionScopeMachine:
		// 这里**放行 0**：它是本机（chat_entity.Session 的约定），不是「没有机器」。
		// 拒掉它，本机那一组就永远空着 —— 而绝大多数会话都在本机。
		if req.DeviceID < 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
	case SessionScopeAgent:
		// 与项目同一格判据：0 不是「不限 agent」，recent 才是。
		if req.AgentID <= 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
	case SessionScopeFiltered:
		// 至少指定一个维度（全空走 recent），两维都不能有负值；ProjectIDs 里的 0 合法（未挂项目）。
		if req.AgentID < 0 || (len(req.ProjectIDs) == 0 && req.AgentID == 0) {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		for _, pid := range req.ProjectIDs {
			if pid < 0 {
				return nil, i18n.NewError(ctx, code.InvalidParameter)
			}
		}
	default:
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = listAgentSessionsDefaultLimit
	}
	if limit > listAgentSessionsMaxLimit {
		limit = listAgentSessionsMaxLimit
	}

	// scope 挑「按哪一维收窄」，Keyword 与它正交地叠上去；列表与总数收同一个 filter，
	// 组头计数因此不会和它下面的行打架。
	filter := chat_repo.SessionIndexFilter{Keyword: req.Keyword}
	switch req.Scope {
	case SessionScopeFree:
		free := int64(0)
		filter.ProjectID = &free
	case SessionScopeProject:
		filter.ProjectID = &req.ProjectID
	case SessionScopeMachine:
		filter.DeviceID = &req.DeviceID
	case SessionScopeAgent:
		filter.AgentID = &req.AgentID
	case SessionScopeFiltered:
		if len(req.ProjectIDs) > 0 {
			filter.ProjectIDs = req.ProjectIDs
		}
		if req.AgentID > 0 {
			filter.AgentID = &req.AgentID
		}
	}

	sessions, err := chat_repo.Session().ListIndexPaged(ctx, filter, req.Offset, limit)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	total, err := chat_repo.Session().CountIndex(ctx, filter)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}

	resp := &ListIndexSessionsResponse{
		Sessions: s.sessionLitesFromEntities(ctx, sessions),
		Total:    total,
		HasMore:  int64(req.Offset+len(sessions)) < total,
	}
	return resp, nil
}

// ── ListSessionsByIDs ────────────────────────────────────────────────────────

// ListSessionsByIDs 见接口注释。行由 sessionLiteFromEntity 组装，与索引翻页同一处，
// 两边因此不会对同一条会话给出两种形状。
func (s *chatSvc) ListSessionsByIDs(ctx context.Context, req *ListSessionsByIDsRequest) (*ListSessionsByIDsResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	ids := make([]int64, 0, len(req.IDs))
	seen := make(map[int64]struct{}, len(req.IDs))
	for _, id := range req.IDs {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	resp := &ListSessionsByIDsResponse{Sessions: []ChatSessionLite{}}
	if len(ids) == 0 {
		return resp, nil
	}
	sessions, err := chat_repo.Session().FindByIDs(ctx, ids)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	resp.Sessions = s.sessionLitesFromEntities(ctx, sessions)
	return resp, nil
}

// ── ListAgentSessions ────────────────────────────────────────────────────────

// ListAgentSessions 给「查看全部 N 个会话」popover 翻页拉数据用。
// 服务侧在这里做参数 clamp（offset≥0、limit∈[1,100]），repo 只忠实按参数查；
// hasMore 按 offset+len < total 判定，让前端不用自己算页数。
const (
	listAgentSessionsDefaultLimit = 20
	listAgentSessionsMaxLimit     = 100
)

func (s *chatSvc) ListAgentSessions(ctx context.Context, req *ListAgentSessionsRequest) (*ListAgentSessionsResponse, error) {
	if req == nil || req.AgentID <= 0 || req.Offset < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = listAgentSessionsDefaultLimit
	}
	if limit > listAgentSessionsMaxLimit {
		limit = listAgentSessionsMaxLimit
	}

	sessions, err := chat_repo.Session().ListByAgentPaged(ctx, req.AgentID, req.Offset, limit)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	total, err := chat_repo.Session().CountByAgent(ctx, req.AgentID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}

	resp := &ListAgentSessionsResponse{
		Sessions: s.sessionLitesFromEntities(ctx, sessions),
		Total:    total,
		HasMore:  int64(req.Offset+len(sessions)) < total,
	}
	return resp, nil
}

// SessionOriginLookup 按 conversationID 批量查询由应用或插件发起的会话来源。
type SessionOriginLookup func(ctx context.Context, conversationIDs []string) map[string]*agentruntime.TurnOrigin

var (
	sessionOriginLookupMu sync.RWMutex
	sessionOriginLookup   SessionOriginLookup
)

// RegisterSessionOriginLookup 注入会话列表来源查询端口（由 bootstrap 接线，保持 chat_svc 不反向依赖 app/plugin 域）。
func RegisterSessionOriginLookup(fn SessionOriginLookup) SessionOriginLookup {
	sessionOriginLookupMu.Lock()
	prev := sessionOriginLookup
	sessionOriginLookup = fn
	sessionOriginLookupMu.Unlock()
	return prev
}

func lookupRegisteredSessionOrigins(ctx context.Context, conversationIDs []string) map[string]*agentruntime.TurnOrigin {
	sessionOriginLookupMu.RLock()
	lookup := sessionOriginLookup
	sessionOriginLookupMu.RUnlock()
	if lookup == nil || len(conversationIDs) == 0 {
		return nil
	}
	return lookup(ctx, conversationIDs)
}

func (s *chatSvc) sessionLitesFromEntities(ctx context.Context, sessions []*chat_entity.Session) []ChatSessionLite {
	out := make([]ChatSessionLite, 0, len(sessions))
	var origins map[string]*agentruntime.TurnOrigin
	if len(sessions) > 0 {
		cids := make([]string, 0, len(sessions))
		for _, sess := range sessions {
			if sess != nil && sess.ConversationID != "" {
				cids = append(cids, sess.ConversationID)
			}
		}
		if len(cids) > 0 {
			origins = lookupRegisteredSessionOrigins(ctx, cids)
		}
	}
	for _, sess := range sessions {
		lite := s.sessionLiteFromEntity(sess)
		if sess != nil && origins != nil {
			lite.Origin = origins[sess.ConversationID]
		}
		out = append(out, lite)
	}
	return out
}

func (s *chatSvc) sessionLiteFromEntity(sess *chat_entity.Session) ChatSessionLite {
	if sess == nil {
		return ChatSessionLite{}
	}
	work := s.workCounts(sess.ID)
	return ChatSessionLite{
		ID:                sess.ID,
		ConversationID:    sess.ConversationID,
		ProviderSessionID: sess.ProviderSessionID,
		AgentID:           sess.AgentID,
		ProjectID:         sess.ProjectID,
		ExecDeviceID:      sess.ExecDeviceID,
		Title:             sess.Title,
		Status:            sess.AgentStatus,
		NeedsAttention:    sess.IsWaitingForUser(),
		BgRunning:         work.Agents > 0,
		BgAgents:          work.Agents,
		BgCommands:        work.Commands,
		LastMessageAt:     sess.LastMessageAt,
		LastReadAt:        sess.LastReadAt,
		Forked:            sess.IsBranch(),
	}
}

// activeStreamName 给 LoadSession 用:turn 进行中时,让中途打开该会话的前端能重挂到
// per-turn 实时流。per-turn 流名只在用户主动 Send 时由响应给出;子 agent 调用轮 / 自主轮等"非
// 前端发起"的 turn 前端拿不到这个名字 —— 这里按在跑 turn 的(末条真实)assistant 消息把它
// 重建出来,前端据此 openStream 续看。无活跃 turn / 还没建出 assistant 消息时返回空串。
func activeStreamName(activeTurn bool, sessionID int64, msgs []*chat_entity.Message) string {
	if !activeTurn {
		return ""
	}
	if i := view.LastTurnAssistantIndex(msgs); i >= 0 {
		return StreamName(sessionID, msgs[i].ID)
	}
	return ""
}

func (s *chatSvc) LoadSession(ctx context.Context, req *LoadSessionRequest) (*LoadSessionResponse, error) {
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	a, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 读路径是「元数据全量 + 块按需取」(决策 6,**不是**历史截断):元数据一条不少,
	// 正文只取最近一个窗口。窗口外的正文有两条按需取回的路 —— 向上滚动走
	// LoadMessageBlocks,派生视图走 LoadSessionBlocksByType 的按类型点查。
	msgs, err := transcript_repo.Message().ListMeta(ctx, sess.ID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 增量读(SinceVersion>0)只交回版本新于游标的消息,正文也只补其中落在窗口里的那几条;
	// 交回的每一条与全量读里的同一条逐字一致。元数据仍取全量:活跃流名、上下文窗口
	// 与 id 列表都要看整条会话,而它不碰块表。
	served := changedSince(msgs, req.SinceVersion)
	if window := changedSince(transcriptWindow(msgs), req.SinceVersion); req.SinceVersion <= 0 || len(window) > 0 {
		if err := transcript_repo.Message().FillBlocks(ctx, window); err != nil {
			return nil, operationFailedWithCause(ctx, err)
		}
	}
	work := s.workCounts(sess.ID)
	resp := &LoadSessionResponse{
		Session: ChatSessionDetail{
			ID:                     sess.ID,
			ConversationID:         sess.ConversationID,
			AgentID:                sess.AgentID,
			Title:                  sess.Title,
			AgentStatus:            sess.AgentStatus,
			NeedsAttention:         sess.IsWaitingForUser(),
			BgRunning:              work.Agents > 0,
			BgAgents:               work.Agents,
			BgCommands:             work.Commands,
			LastMessageAt:          sess.LastMessageAt,
			LastReadAt:             sess.LastReadAt,
			Createtime:             sess.Createtime,
			PermissionMode:         sess.PermissionMode,
			PermissionModeAtLaunch: sess.PermissionModeAtLaunch,
			ProviderKey:            sess.ProviderKey,
			CLIModelMode:           sess.CLIModelMode,
			CLIModel:               sess.CLIModel,
			ModelKey:               sess.ModelKey,
			ReasoningEffort:        sess.ReasoningEffort,
			ProjectID:              sess.ProjectID,
			ProviderSessionID:      sess.ProviderSessionID,
			CarriedMemory:          carriedMemory(sess),
			EngineProfileID:        sess.EngineProfileID,
		},
		Messages: make([]ChatMessage, 0, len(served)),
	}
	resp.Version, resp.MessageIDs = transcriptCursor(msgs)
	// 游标只进不退:最大版本那条消息被删时,现存消息的最大版本会低于前端的游标,而之后
	// 签发的版本都大于任何已签发的版本,留着更高的游标不会漏掉谁。
	resp.Version = max(resp.Version, req.SinceVersion)
	// 诊断: 记录这次 serve 出去的 agentStatus + 后端此刻是否有活跃 turn。
	// 前端「过期快照覆盖 running」竞态在 serve 端通常看着无辜(turn 还没起、DB 还是
	// idle),但若 serve 时已有活跃 turn 却吐 非 running/waiting,就是后端侧能直接抓到
	// 的不一致。配合前端 LogClient 上报的 apply 时刻能把竞态时间线对上。
	_, activeTurn := s.activeCancels.Load(sess.ID)
	// 自主续轮不占轮次锁、不进 activeCancels,它开着与否只记在开轮登记里(anyTurnOpen)。
	// 只看 activeCancels 会让中途打开的前端拿不到它的流,这一轮之后的内容与审批卡全收
	// 不到(sess-5405)。
	activeTurn = activeTurn || s.anyTurnOpen(sess.ID)
	// ActiveStream 让中途打开本会话的前端重挂到 per-turn 实时流(子 agent 调用轮 / 自主轮等
	// 非前端发起的 turn 没有 Send 响应入口)。无活跃 turn 时为空,前端不重挂。
	resp.Session.ActiveStream = s.activeStream(activeTurn, sess.ID, msgs)
	// 连接态随响应同步返回:重挂上来的前端要在订阅 chat:conn:<sid> 之前就知道这条会话
	// 此刻是不是断着的,否则整个退避窗口里只剩打字指示器。
	resp.Session.ConnectionState = string(s.sessionConnState(sess.ID))
	// 分支会话的来源(非分支为 nil):会话头据此渲染「分叉自」。
	s.applyForkOrigin(ctx, sess, &resp.Session)
	applySessionUsage(ctx, sess, &resp.Session)
	if activeTurn &&
		sess.AgentStatus != "running" && sess.AgentStatus != "waiting" {
		logger.Ctx(ctx).Warn("chat_svc: LoadSession served non-running status while turn active",
			zap.Int64("sessionId", sess.ID),
			zap.String("agentStatus", sess.AgentStatus),
			zap.Bool("activeTurn", true))
	} else {
		logger.Ctx(ctx).Debug("chat_svc: LoadSession served",
			zap.Int64("sessionId", sess.ID),
			zap.String("agentStatus", sess.AgentStatus))
	}
	// 分叉资格的后端视图:只有看到后端类型才判得出「这个后端支不支持分叉」。
	var forkBackendView *engine_profile_entity.Backend
	if a != nil {
		resp.Session.AgentName = a.Name
		resp.Session.AgentColor = a.AvatarColor
		resp.Session.AgentIcon = a.AvatarIcon
		resp.Session.AgentAvatarDataURL = a.AvatarDataURL
		// BackendType 给前端判断「复制启动命令」这类仅 CLI 后端有效的菜单是否显示。
		// 上下文窗口的先后次序见 resolveContextWindow。
		// 查询失败一律不阻塞加载会话本身。
		var prov *llm_provider_entity.LLMProvider
		var be *engine_profile_entity.Backend
		// 展示口径与执行口径同一份：会话钉住的引擎配置，还没钉住时是成员此刻生效的那份；成员
		// 覆盖照轮次入口同一规则落在上面，「跟随」值因此就是下一轮会跑的值。
		// 读不出时整组后端字段留空，不让 LoadSession 整体失败。引擎与「在哪」分开取：没有设备
		// 能跑这条会话时，模型等引擎字段照常显示。
		if profile, err := sessionengine.ForSessionWithMember(ctx, sess, a); err == nil && profile != nil {
			be = engine_profile_entity.NewBackend(profile, "")
		}
		// 分叉资格用同一份后端视图(只问类型):后端解析不出来时没有任何回复可分叉。
		forkBackendView = be
		place, placeErr := sessionPlace(ctx, sess)
		if placeErr != nil {
			logger.Ctx(ctx).Debug("chat_svc.LoadSession: place unresolved",
				zap.Int64("sessionID", sess.ID), zap.Error(placeErr))
		}
		if be != nil {
			if place != nil {
				be.DeviceFingerprint = place.Device
			}
			resp.Session.BackendType = be.Type
			// 钉了引擎配置时 be 就是那份配置摊成的视图（sessionengine.Pinned），同步标识随它
			// 来；没钉时 be 是成员此刻生效的那份，不是这条会话的钉住，不报。
			if sess.Pinned() {
				resp.Session.EngineProfileSyncID = be.SyncID
			}
			// 展示口径（spec 2026-08-10）：按 effective provider（会话 provider_key >
			// agent 绑定）解析，与这条会话下一轮真正会用的那家一致；agent 绑定 key
			// 一并回传，供 composer 的供应商 pill 渲染「跟随绑定」时的标签。
			prov, _ = s.resolveEffectiveProvider(ctx, sess, be)
			resp.Session.AgentCLIModel = be.DefaultModel
			resp.Session.AgentProviderKey = be.LLMProviderKey
			resp.Session.AgentModelKey = be.LLMModelKey
			// 后端配置的思考力度：弹层「默认」区块的「→ 跟随后端配置 · <档位>」
			// 解析副行要在用户选之前就说清跟随会拿到什么（决策 11）。
			resp.Session.AgentReasoningEffort = be.ReasoningEffort
		}
		if prov != nil {
			resp.Session.LLMProviderType = prov.Type
		}
		// 展示侧使用同一解析规则（EffectiveLLMConfig v1 seam）：上下文窗口 / 模型目录
		// 走解析出的模型，不直接读 Provider 行。查询失败不阻塞加载会话本身（与 prov
		// 同一容忍度）。modelKey 与 turn 同一口径（sessionModelKeyFor）：会话钉了
		// fixed-model 时展示会话那个模型，而不是 backend 的绑定（spec「Effective
		// configuration」：展示与执行同一解析结果）。
		cfg, _ := s.effectiveLLMForTurn(ctx, prov, sessionModelKeyFor(sess, be, prov))
		resp.Session.ContextWindow = resolveContextWindow(sess, cfg, s.currentModel(sess.ID, msgs))

		// Device + cwd 信息: 给前端 chat header 渲染"远端运行 · /home/me/proj"小字使用。
		// device 离线 / cwd 查询失败时容忍降级 (字段留空,不让 LoadSession 整体失败);降级路径都补
		// debug log,给排查 blank DeviceName / missing Cwd 留信号。答不出在哪(无处可跑、读取失败)
		// 时整组留空:DeviceID 为空且 ExecTargetCount 为 0,聊天头不显示机器,不会写成「本机」。
		if be != nil && place != nil {
			// place.Device 已把本机自己的指纹收成空串：device 字段整组只对另一台机器才有意义。
			// pairedDeviceID 供远端会话的 CLI 模型账复用这一次设备查询，不再查第二遍。
			var pairedDeviceID int64
			if deviceID := place.Device; deviceID != "" {
				resp.Session.DeviceID = deviceID
				if st := sessionDeviceState(ctx, deviceID); st != nil {
					resp.Session.DeviceName = st.Name
					resp.Session.Online = st.Online
					resp.Session.DeviceRemoved = st.Removed
					pairedDeviceID = st.ID
				} else {
					logger.Ctx(ctx).Debug("chat_svc.LoadSession: device lookup degraded",
						zap.String("deviceFingerprint", string(deviceID)),
						zap.Int64("sessionID", sess.ID))
				}
			}
			// ExecTargetCount 给前端聊天头 chip 守卫用：远端会话总显示机器 chip；本机会话在这名
			// 成员还能派到别的设备时也显示 —— 会话钉在哪台才有意义。
			// 刚为它现算过派发时直接数那份方案，不再派发第二遍。
			switch {
			case place.Device != "":
			case place.Plan != nil:
				resp.Session.ExecTargetCount = len(place.Plan.Devices)
			default:
				resp.Session.ExecTargetCount = dispatchableDeviceCount(ctx, sess.AgentID)
			}
			if reader := s.cliModelStateReader(ctx, be, sess.ID, pairedDeviceID); reader != nil {
				state := reader.CLIModelState(ctx, sess.ID)
				resp.Session.ActualCLIModel, resp.Session.CLIModelError = state.ModelID, state.Error
				resp.Session.CLIModelPending = cliModelPending(state, sess, be)
			}
			if cwd, cerr := sessionCwd(ctx, sess, place.Device); cerr == nil {
				resp.Session.Cwd = cwd
			} else {
				resp.Session.CwdUnavailableReason = cwdUnavailableReasonFor(cerr)
				logger.Ctx(ctx).Debug("LoadSession: cwd resolve degraded",
					zap.Int64("sessionID", sess.ID),
					zap.Error(cerr))
			}
		}
	}
	resp.MessageQueue = s.sessionMessageQueue(sess)
	resp.ForkableMessageIDs, resp.ForkableUntilNextTurnIDs = forkableMessageIDs(sess, forkBackendView, msgs, s.forkTurnRunning(sess.ID))
	for _, m := range served {
		cm, err := toChatMessage(m)
		if err != nil {
			return nil, i18n.NewError(ctx, code.ChatBlocksMalformed)
		}
		resp.Messages = append(resp.Messages, cm)
	}
	s.reconcileOpenRequests(ctx, sess, activeTurn, resp.Messages)
	return resp, nil
}

// dropPendingForkInTx:重写还没派生的分支的**第一轮**时,BackendForkAnchor 已把内存里的
// 待派生清掉(这一轮从头开新 CLI 会话)。两列在截断转录的同一个事务里落库清空 —— 留着的话
// 下一条消息会再从分叉点派生,把刚被重写掉的内容带回来。其余情况原样交回 preTx。
func dropPendingForkInTx(
	sess *chat_entity.Session,
	hadPendingFork bool,
	preTx func(txCtx context.Context) error,
) func(txCtx context.Context) error {
	if !hadPendingFork || sess.HasPendingFork() {
		return preTx
	}
	return func(txCtx context.Context) error {
		if preTx != nil {
			if err := preTx(txCtx); err != nil {
				return err
			}
		}
		return chat_repo.Session().CompleteFork(txCtx, sess.ID, "")
	}
}

// forkableMessageIDs 给整条转录一次性列出「此刻可以作为分叉点」的回复 id:判据是 Fork
// 用的同一份(transcriptfork.BranchForkPoints),所以分叉图标只在点击一定会成功的地方出现。
// 第二份是其中「下一轮一开始就失效」的那几条(见 BranchForkPoint.UntilNextTurn)。
// 它只读已经取回来的整条元数据,不额外查库;增量读只交回一段消息时结果也覆盖整条会话。
func forkableMessageIDs(
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	msgs []*chat_entity.Message,
	turnRunning bool,
) (forkable, untilNextTurn []int64) {
	forkable, untilNextTurn = []int64{}, []int64{}
	for i, point := range transcriptfork.BranchForkPoints(sess, be, msgs, turnRunning) {
		if !point.Forkable {
			continue
		}
		forkable = append(forkable, msgs[i].ID)
		if point.UntilNextTurn {
			untilNextTurn = append(untilNextTurn, msgs[i].ID)
		}
	}
	return forkable, untilNextTurn
}

// applyForkOrigin 填分支会话的「分叉自」:标题一律取来源会话行上的那一格 —— 来源还在就是它
// 此刻的标题(改名后跟着改);来源已删(软删,行还在)就是删除那一刻的标题,并标 deleted,那一段
// 据此显示为不可点。来源行都读不到时才退回分叉那一刻保存的标题。非分支会话三格保持零值。
func (s *chatSvc) applyForkOrigin(ctx context.Context, sess *chat_entity.Session, detail *ChatSessionDetail) {
	if !sess.IsBranch() {
		return
	}
	detail.ForkedFromSessionID = sess.ForkedFromSessionID
	detail.ForkedFromTitle = sess.ForkedFromTitle
	source, err := chat_repo.Session().FindAnyStatus(ctx, sess.ForkedFromSessionID)
	if err != nil {
		logger.Ctx(ctx).Debug("chat_svc.LoadSession: fork origin lookup degraded",
			zap.Int64("sessionId", sess.ID),
			zap.Int64("forkedFromSessionId", sess.ForkedFromSessionID),
			zap.Error(err))
		detail.ForkedFromDeleted = true
		return
	}
	if source == nil {
		detail.ForkedFromDeleted = true
		return
	}
	detail.ForkedFromTitle = source.Title
	detail.ForkedFromDeleted = source.Status != consts.ACTIVE
}

// dispatchableDeviceCount 这台桌面端此刻能把这名成员的会话派到几台设备：成员派发方案里
// 参与的设备数（本机、已配对的 agentred、账号里的其它桌面端与 agentred，口径与派发同一份）。
// 方案算不出来时报 0（不知道），聊天头按「只有远端会话才显示」处理。
func dispatchableDeviceCount(ctx context.Context, agentID int64) int {
	dispatcher := dispatch_svc.Dispatch()
	if dispatcher == nil {
		return 0
	}
	plan, err := dispatcher.Availability(ctx, agentID)
	if err != nil || plan == nil {
		logger.Ctx(ctx).Debug("chat_svc.dispatchableDeviceCount: dispatch plan unavailable",
			zap.Int64("agentId", agentID), zap.Error(err))
		return 0
	}
	return len(plan.Devices)
}

// GetLaunchCommand 把当前 session 关联的 CLI 后端配置拼成一条人类可读、可在终端
// 粘贴运行的命令。Token 故意写成占位符 <TOKEN>，不发放实际 token —— 用户自行替换。
//
// builtin 后端没有外部 CLI，直接返回 ChatLaunchCommandNotAvailable。
func (s *chatSvc) GetLaunchCommand(ctx context.Context, req *LaunchCommandRequest) (*LaunchCommandResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	a, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if a == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	// 钉住的那份优先（决策 10）：启动命令要跟这条会话续轮实际用的那份引擎配置一致，否则
	// 复制出去的是另一份的供应商 / 模型 / 网关口令。
	be, err := sessionExecBackend(ctx, sess, a)
	if err != nil {
		return nil, err
	}
	if be == nil {
		return nil, i18n.NewError(ctx, code.ChatAgentNoBackend)
	}
	if be.IsBuiltin() {
		return nil, i18n.NewError(ctx, code.ChatLaunchCommandNotAvailable)
	}

	// 按 effective provider 解析（会话 provider_key > agent 绑定，spec 2026-08-10）：
	// 复制出去的命令要与这条会话实际执行的那家供应商一致，否则用户拿到的是 agent
	// 绑定那家的 BASE_URL / model。
	prov, err := s.resolveEffectiveProvider(ctx, sess, be)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 执行侧配置（EffectiveLLMConfig v1 seam）：--model 用解析出的 ModelID，
	// 不再读 Provider 旧单模型字段。modelKey 与 turn 同一口径（sessionModelKeyFor），
	// 保证复制出去的启动命令与这条会话实际执行用的模型一致（spec 2026-08-11
	// 「Effective configuration」：复制启动命令与执行同一解析结果）。
	cfg, err := s.effectiveLLMForTurn(ctx, prov, sessionModelKeyFor(sess, be, prov))
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}

	// 关联 provider 时拼 gateway URL 并签一个"进程内永久"的 token 内联进命令；
	// CLI 自身 login 模式则什么也不传，BuildLaunchCommand 不会写 BASE_URL/API_KEY。
	//
	// TTL=0 = 永久（gateway 进程生命周期内）。这意味着 gateway 重启所有这种 token
	// 都会失效——这是 token 仅存在内存里的天然安全护栏，前端 toast 已告知用户。
	gatewayURL, gatewayToken := "", ""
	if prov != nil && s.gateway != nil {
		gatewayURL = s.gateway.URL()
		// 按 effective target 签：复制出去的命令要打到这条会话实际用的那家 +
		// 模型（spec 2026-08-11 决策 9：token 路由目标 = ProviderKey+ModelKey）。
		if tok, terr := s.gateway.IssueTokenFor(ctx, be, prov.ProviderKey, sessionModelKeyFor(sess, be, prov), 0); terr == nil {
			gatewayToken = tok
		}
	}

	cwd, err := sessionCwd(ctx, sess, be.DeviceFingerprint)
	if err != nil {
		return nil, err
	}
	// 可执行文件与续轮同一个：这台设备上这种运行时的 CLI 路径覆盖（见 withDeviceCLIOverlay）。
	launchBackend, err := withDeviceCLIOverlay(ctx, effectiveBackendForSession(sess, be))
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	cmd, err := agentruntime.BuildLaunchCommand(agentruntime.LaunchCommandSpec{
		Backend:           launchBackend,
		Effective:         cfg,
		AgentID:           a.ID,
		SessionID:         sess.ID,
		Cwd:               cwd,
		ProviderSessionID: sess.ProviderSessionID,
		GatewayURL:        gatewayURL,
		Token:             gatewayToken,
	})
	if err != nil {
		return nil, i18n.NewError(ctx, code.ChatLaunchCommandNotAvailable)
	}
	return &LaunchCommandResponse{Command: cmd, BackendType: be.Type}, nil
}

type sendOptions struct {
	allowPlanWaiting bool
	// checkBackend 在解析出已有会话这一轮的后端之后、占用轮次之前再核对一次;交回错误则不起轮。
	checkBackend func(ctx context.Context, be *engine_profile_entity.Backend) error
}

func (s *chatSvc) Send(ctx context.Context, req *SendRequest) (*SendResponse, error) {
	return s.send(ctx, req, sendOptions{})
}

func (s *chatSvc) Compact(ctx context.Context, req *CompactRequest) (*CompactResponse, error) {
	// 退出应用的收尾开始后不再开新一轮:在碰会话行与转录之前拒掉。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	a, be, prov, pin, err := s.resolveTurn(ctx, sess, sess.AgentID, sess.ProjectID, turnPick{})
	if err != nil {
		return nil, err
	}
	// 会话 provider_key 优先于 agent 绑定解析（决策 3），与 send / Regenerate / Edit
	// 同源：Compact 也是本地 turn 入口，#26 时代经 prepareTurnRun 的 ModelOverride 走
	// 会话级模型覆盖，override 移除后这里必须补上同款解析，否则带 provider_key 的会话
	// 在 compact 轮会悄悄退回 agent 绑定。provider-default 所选供应商缺失/停用/禁用/不兼容
	// → 回退 agent 绑定并追加一条持久 notice（决策 8，随 turnExtras 携带）；fixed-model
	// 目标失效 → 严格阻止本轮（决策 7）。远端 backend 在这里只检查可用性——用哪家由
	// daemon 按透传的 key 自解（决策 9）。
	prov, providerFallbackNotice, err := s.resolveSessionProvider(ctx, sess, be, prov)
	if err != nil {
		return nil, err
	}
	gate, err := s.acquireTurnGate(ctx, sess, be)
	if err != nil {
		return nil, err
	}
	gateOwned := true
	defer func() {
		if gateOwned {
			gate.lock.Unlock()
		}
	}()
	// Codex and Pi Agent compact an existing provider-native session; neither may
	// create an empty replacement session merely to satisfy an explicit compact.
	if compactRequiresProviderSession(be) && strings.TrimSpace(sess.ProviderSessionID) == "" {
		return nil, i18n.NewError(ctx, code.ChatCompactNoSession)
	}
	runner, release, err := s.probeRunner(ctx, be)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.Compact: selectRunner failed",
			zap.Int64("sessionId", sess.ID),
			zap.String("backendType", be.Type),
			zap.Error(err))
		return nil, i18n.NewError(ctx, code.ChatCompactUnsupported)
	}
	defer release()
	if !runner.Capabilities().Has(capability.CapCompact) {
		return nil, i18n.NewError(ctx, code.ChatCompactUnsupported)
	}
	gateOwned = false
	return s.startCompactTurn(ctx, sess, a, be, prov, turnExtras{
		providerFallbackNotice: providerFallbackNotice,
		pin:                    pin,
	}, gate.lock)
}

func compactRequiresProviderSession(be *engine_profile_entity.Backend) bool {
	return be != nil && (be.IsCodex() || be.IsPiAgent())
}

// chatGoalHost 把 chatSvc 适配成 goal.Host —— 目标链路唯一伸进 chat_svc 的那几件事。
type chatGoalHost struct{ s *chatSvc }

// 编译期确认适配器满足端口。
var _ goal.Host = chatGoalHost{}

func (s *chatSvc) send(ctx context.Context, req *SendRequest, opts sendOptions) (_ *SendResponse, err error) {
	// 退出应用的收尾开始后不再开新一轮:在碰会话行与转录之前拒掉。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	text := strings.TrimSpace(req.Text)
	imageBlocks, err := blocksFromSendImages(ctx, req.Images)
	if err != nil {
		return nil, err
	}
	// 对端带来的附件在这里汇合:此后的空判、图片能力校验与 userBlocksForSend 都不必
	// 区分它是本机拖进来的还是对端发过来的 —— 两条路落下的用户消息因此同形(决策 3)。
	imageBlocks = append(imageBlocks, req.peerBlocks...)
	if text == "" && len(imageBlocks) == 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if len(text) > chat_entity.MessageTextMaxBytes {
		return nil, i18n.NewError(ctx, code.ChatTextTooLong)
	}
	if req.SessionID < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var (
		sess          *chat_entity.Session
		gate          *sessionTurnGate
		targetAgentID = req.AgentID
		userBlocks    = userBlocksForSend(text, imageBlocks)
		extras        = turnExtras{
			peerSource:            req.peerSource,
			surfaceReplies:        req.SurfaceReplies,
			origin:                cloneTurnOrigin(req.Origin),
			eventOrigin:           clonePluginOrigin(req.EventOrigin),
			emitTurnStartedBypass: req.EmitTurnStartedBypass,
		}
	)
	if req.SessionID == 0 && req.IssueID > 0 {
		if repo := issue_repo.Issue(); repo != nil {
			if iss, ierr := repo.Find(ctx, req.IssueID); ierr == nil && iss != nil {
				extras.issueKickoff = issue_svc.ReviewKickoffInstruction(iss)
			}
		}
	}
	// 交给 startTurn 之后,没能开跑的通知与轮次锁都归它。
	handedOver := false
	defer func() {
		if handedOver {
			return
		}
		if err != nil {
			s.announceTurnRefused(ctx, sess, userBlocks, extras, err)
		}
		if gate != nil {
			gate.lock.Unlock()
		}
	}()
	if req.SessionID > 0 {
		sess, err = chat_repo.Session().Find(ctx, req.SessionID)
		if err != nil {
			return nil, operationFailedWithCause(ctx, err)
		}
		if sess == nil {
			return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
		}
		targetAgentID = sess.AgentID
	}
	if targetAgentID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	// sess 非 nil 时是续轮（通常已经钉住，决策 10）；sess 为 nil 时是全新会话，还没有
	// 钉住什么，projectID 用请求原始值(下面新建 sess 时也是它)。
	pickProjectID := req.ProjectID
	if sess != nil {
		pickProjectID = sess.ProjectID
	}
	var (
		a    *agent_entity.Agent
		be   *engine_profile_entity.Backend
		prov *llm_provider_entity.LLMProvider
	)
	if sess != nil {
		a, be, prov, extras.pin, err = s.resolveTurn(ctx, sess, targetAgentID, pickProjectID, turnPick{})
		if err == nil && opts.checkBackend != nil {
			err = opts.checkBackend(ctx, be)
		}
	} else {
		// 新会话第一轮的手动选择（设备、「这次改用」的引擎配置）只在这里起作用；钉住随下面
		// 建会话行一起写入。
		pick, perr := s.sendTurnPick(ctx, req)
		if perr != nil {
			return nil, perr
		}
		a, be, prov, extras.pin, err = s.resolveTurn(ctx, nil, targetAgentID, pickProjectID, pick)
	}
	if err != nil {
		return nil, err
	}
	if req.SessionID > 0 {
		gate, err = s.acquireTurnGate(ctx, sess, be)
		if err != nil {
			return nil, err
		}
	}
	// 指向本机指纹的档（R13 认领后本机 backend 的 DeviceID == 本机指纹）按本机处理：
	// 图片能力校验同样适用于它——它跑在本地 runtime 上，缺 CapImageInput 时也该早退
	// EngineProfileTypeUnsupported，而不是绕过校验把图喂给不支持的 runtime。
	if len(imageBlocks) > 0 && !backendTargetsRemote(be) {
		runner, err := s.selectRunner(ctx, be, req.SessionID)
		if err != nil {
			return nil, err
		}
		if !runner.Capabilities().Has(capability.CapImageInput) {
			return nil, i18n.NewError(ctx, code.EngineProfileTypeUnsupported)
		}
	}

	if req.SessionID == 0 {
		// 新建会话所选 LLM ModelTarget（可选，决策 2）：非空时校验供应商/模型存在、启用、
		// 归属与后端 kind 兼容，校验通过后与 Session 一起 Create 落库（spec 2026-08-11
		// 「新建与已有会话流程」：新会话选择保持瞬态，首条 Send 创建 Session 时与
		// ProviderKey/ModelKey 一起持久化）；双空 = 跟随 agent 绑定。
		providerKey := strings.TrimSpace(req.ProviderKey)
		modelKey := strings.TrimSpace(req.ModelKey)
		req.CLIModelMode, req.CLIModel = strings.TrimSpace(req.CLIModelMode), strings.TrimSpace(req.CLIModel)
		if err := validateDraftCLIModel(ctx, req, be); err != nil {
			return nil, err
		}
		// 草稿态选中的思考力度同一条规则（spec 2026-09-01「新建会话」）：随首条消息与
		// Session 一同落库；档位表走 entity 那张唯一的六档表，与
		// SetChatSessionReasoningEffort 同一口径 —— 非法值在落库前报错，不留给下游
		// runtime 静默丢弃。已有会话不读这一格（分支之外）。
		reasoningEffort := strings.TrimSpace(req.ReasoningEffort)
		if !engine_profile_entity.IsValidReasoningEffort(reasoningEffort) {
			return nil, i18n.NewError(ctx, code.EngineProfileInvalidReasoningEffort)
		}
		if providerKey != "" || modelKey != "" {
			sessionProv, perr := s.validateNewSessionTarget(ctx, be, providerKey, modelKey)
			if perr != nil {
				return nil, perr
			}
			prov = sessionProv
		}
		// 项目上下文（可选）：仅在新建会话时生效；已存在的会话不再换项目。
		projectID, perr := s.resolveProjectContext(ctx, req.ProjectID, targetAgentID)
		if perr != nil {
			return nil, perr
		}
		permissionMode, perr := ipc.CreatePermissionMode(ctx, be, req.PermissionMode)
		if perr != nil {
			return nil, perr
		}
		sess = &chat_entity.Session{
			AgentID:        targetAgentID,
			ProjectID:      projectID,
			Cwd:            strings.TrimSpace(req.Cwd),
			PermissionMode: permissionMode,
			// at_launch 同步落库,避免 runtime 在 spawn goroutine 里写入跟前端 LoadSession
			// 抢跑——前端拿到空串后 messages.length>0 时会把 bypass pill 错灰。
			// runtime 后续仍按 resolveLaunchMode 结果幂等覆盖,处理后端默认值回落。
			PermissionModeAtLaunch: permissionMode,
			ProviderKey:            providerKey,
			ModelKey:               modelKey,
			CLIModelMode:           req.CLIModelMode,
			CLIModel:               req.CLIModel,
			ReasoningEffort:        reasoningEffort,
			Title:                  sessionTitleFromFirstMessage(text),
			// idle 落库;running 由 startTurn 事务内的 Update 原子翻转 —— 事务失败
			// 时不残留 running(否则空会话永久卡 running,还会 block 退出)。
			AgentStatus: "idle",
			Status:      consts.ACTIVE,
			// 对端铸的号(R17)原样落库;本地发起时为空,由 chat_repo.Create 铸一个新的。
			ConversationID: req.conversationID,
		}
		if err := s.createPinnedSession(ctx, sess, extras.pin); err != nil {
			return nil, err
		}
	} else {
		planWaiting, err := s.permissionModes().CanContinuePlanWaiting(ctx, sess, be, opts.allowPlanWaiting)
		if err != nil {
			return nil, err
		}
		extras.permission = requestedPermission{mode: req.PermissionMode, allowWaiting: planWaiting}
	}

	// 已有会话：会话 provider_key 优先于 agent 绑定解析（决策 3）；所选供应商缺失/停用/
	// 不兼容 → 回退 agent 绑定并追加一条持久 notice（决策 8）。新建会话已在校验后落库,
	// 无需再走覆盖。
	// 远端 backend 在这里只检查可用性：用哪家由 daemon 按透传的 key 自解（决策 9, task 2）。
	if req.SessionID > 0 {
		prov, extras.providerFallbackNotice, err = s.resolveSessionProvider(ctx, sess, be, prov)
		if err != nil {
			return nil, err
		}
	}

	var prelocked *trylockMutex
	if gate != nil {
		prelocked = gate.lock
	}
	handedOver = true
	return s.startTurn(ctx, sess, a, be, prov, userBlocks, nil /*preTxHook*/, nil /*replacement*/, "" /*forkAnchor*/, extras, prelocked)
}

// sendTurnPick 把新会话请求里的手动选择（设备 / 这次改用的引擎配置）翻成 turnPick。
func (s *chatSvc) sendTurnPick(ctx context.Context, req *SendRequest) (turnPick, error) {
	if req.EngineProfileID < 0 {
		return turnPick{}, i18n.NewError(ctx, code.InvalidParameter)
	}
	return turnPick{device: req.ExecDevice, engineProfileID: req.EngineProfileID}, nil
}

func userBlocksForSend(text string, imageBlocks []blocks.ContentBlock) []blocks.ContentBlock {
	out := make([]blocks.ContentBlock, 0, 1+len(imageBlocks))
	if strings.TrimSpace(text) != "" {
		out = append(out, &blocks.TextBlock{Text: text})
	}
	out = append(out, imageBlocks...)
	return out
}

func blocksFromSendImages(ctx context.Context, images []SendImage) ([]blocks.ContentBlock, error) {
	if len(images) == 0 {
		return nil, nil
	}
	if len(images) > maxSendImages {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	out := make([]blocks.ContentBlock, 0, len(images))
	for _, img := range images {
		mediaType, payload, ok := strings.Cut(strings.TrimSpace(img.DataURL), dataURLBase64Token)
		if !ok || !strings.HasPrefix(mediaType, "data:") {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		mediaType = strings.TrimPrefix(mediaType, "data:")
		if _, ok := sendImageMediaTypes[mediaType]; !ok {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		decoded, err := base64.StdEncoding.DecodeString(payload)
		if err != nil || len(decoded) == 0 || len(decoded) > maxSendImageBytes {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		out = append(out, blocks.ImageBlock{
			MediaType: mediaType,
			Source:    blocks.BlobSource{Inline: decoded},
		})
	}
	// 总量是与上面两道**各自独立**的第三道:单张 5 MB、四张都合法,加起来却把
	// runtime.run 那一个请求撑过链路读上限 —— 而桌面端驱远端 agentred 走的正是
	// wire,超限拆掉的是整条物理连接,这台机器上所有会话一起重连。上限对本机那一跳
	// 同样生效:一条消息能带多少附件不该因为它这一轮恰好跑在哪儿而不同。
	if err := transcript.CheckAttachmentBudget(out); err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	return out, nil
}

// EncodeSendImages 按本机发送的同一套规则校验图片,编成过线的块:发往另一台桌面端的消息在
// 出发前就要拦下不合规的图片。
func EncodeSendImages(ctx context.Context, images []SendImage) ([]blocks.StoredBlock, error) {
	decoded, err := blocksFromSendImages(ctx, images)
	if err != nil {
		return nil, err
	}
	return blocks.EncodeAll(decoded)
}

// resolveProjectContext 校验新建会话的项目参数。返回 (projectID, err)。
// projectID=0 表示自由会话（不属于任何项目）。
//
// 规则：
//   - projectID=0 → 直接返回（自由会话）。
//   - 项目必须存在且 active；agent 必须是项目直接成员或继承成员。
//
// cwd 解析交给 project_svc.ResolveSessionCwd，永远 = project.Path。
func (s *chatSvc) resolveProjectContext(ctx context.Context, projectID int64, agentID int64) (int64, error) {
	if projectID == 0 {
		return 0, nil
	}
	p, err := project_repo.Project().Find(ctx, projectID)
	if err != nil {
		return 0, operationFailedWithCause(ctx, err)
	}
	if p == nil || !p.IsActive() {
		return 0, i18n.NewError(ctx, code.ProjectNotFound)
	}
	if ok, mErr := s.isAgentInProjectChain(ctx, agentID, p); mErr != nil {
		return 0, mErr
	} else if !ok {
		return 0, i18n.NewError(ctx, code.ProjectAgentNotMember)
	}
	return p.ID, nil
}

// isAgentInProjectChain 自下而上扫一遍 parent 链，看 agent 是不是直接 / 继承成员。
// 走批量 ListByProjects 一次拉完，避免 N+1。
func (s *chatSvc) isAgentInProjectChain(ctx context.Context, agentID int64, p *project_entity.Project) (bool, error) {
	ids := []int64{p.ID}
	cur := p
	for cur.ParentID > 0 {
		parent, err := project_repo.Project().Find(ctx, cur.ParentID)
		if err != nil {
			return false, operationFailedWithCause(ctx, err)
		}
		if parent == nil {
			break
		}
		ids = append(ids, parent.ID)
		cur = parent
	}
	mapByProj, err := project_repo.ProjectAgent().ListByProjects(ctx, ids)
	if err != nil {
		return false, operationFailedWithCause(ctx, err)
	}
	for _, list := range mapByProj {
		for _, pa := range list {
			if pa.AgentID == agentID {
				return true, nil
			}
		}
	}
	return false, nil
}

// resolveBackend 查 agent → 这一轮的后端 → provider 并做完整的"可对话"校验，是
// 会话钉住（spec 2026-11-25 决策 10）的唯一解析点：
//
//   - 已钉住：直接用钉住的那份（sessionengine.Pinned）、在钉住的那台设备上（sessionPlace），
//     不重新派发（同一台设备、同一份模型 / 力度 / 权限设置）。
//   - 还没钉（第一轮，或从没跑过的会话）：按派发方案选设备与引擎配置（resolveTurn）。
//
// 本函数只读不写。真正起一轮的入口（Send / Regenerate / Edit / Compact / 设置目标）改调
// resolveTurn，在开跑之前把交回的钉住写进会话行（pinTurn；新会话是 createPinnedSession）——
// 「第一轮发出时」钉住，停止、查进程这类只读入口不会提前钉。
func (s *chatSvc) resolveBackend(ctx context.Context, sess *chat_entity.Session, agentID, projectID int64) (
	*agent_entity.Agent,
	*engine_profile_entity.Backend,
	*llm_provider_entity.LLMProvider,
	error,
) {
	a, be, prov, _, err := s.resolveTurn(ctx, sess, agentID, projectID, turnPick{})
	return a, be, prov, err
}

// turnPick 是新会话第一轮的手动选择（spec「会话」）：Device 是「在哪台设备上跑」弹层里点
// 的那台（空 = 自动；它之后变得不可用时由派发回落到自动结果），EngineProfileID 是模型胶囊
// 弹层里「这次改用」的那份引擎配置（0 = 成员生效的那份）。第一轮发出后会话已钉住，它们
// 不再起作用。
type turnPick struct {
	device          devicefp.Carrier
	engineProfileID int64
}

// turnPin 是第一轮派发出来、还没写进会话行的钉住：引擎配置与设备（空 = 本机）。
type turnPin struct {
	engineProfileID int64
	device          devicefp.Carrier
}

// resolveTurn 是 resolveBackend 的解析半边：只读不写，没钉住的会话额外交回要写的
// turnPin（已钉住时为 nil）。
func (s *chatSvc) resolveTurn(
	ctx context.Context, sess *chat_entity.Session, agentID, projectID int64, pick turnPick,
) (*agent_entity.Agent, *engine_profile_entity.Backend, *llm_provider_entity.LLMProvider, *turnPin, error) {
	a, err := agent_repo.Agent().Find(ctx, agentID)
	if err != nil {
		return nil, nil, nil, nil, operationFailedWithCause(ctx, err)
	}
	if a == nil {
		return nil, nil, nil, nil, i18n.NewError(ctx, code.NotFound)
	}
	profile, pinned, err := sessionengine.Pinned(ctx, sess)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var (
		be  *engine_profile_entity.Backend
		pin *turnPin
	)
	if pinned {
		place, err := sessionPlace(ctx, sess)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if profile, err = sessionengine.WithMemberOverride(ctx, a, profile); err != nil {
			return nil, nil, nil, nil, err
		}
		be = engine_profile_entity.NewBackend(profile, place.Device)
	} else if be, pin, err = s.planTurn(ctx, sess, a, projectID, pick); err != nil {
		return nil, nil, nil, nil, err
	}
	prov, err := s.validateTurnBackend(ctx, be)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return a, be, prov, pin, nil
}

// planTurn 为还没钉住的会话派发第一轮：引擎配置取「这次改用」的那份，否则成员生效的那份；
// 设备取派发方案选中的那台。会话已经定了设备（导入的会话，只差引擎配置没钉）时设备不再变 ——
// 会话不能换设备。所有设备都不通过时报 *NoEligibleDeviceError，带上每台设备的原因。
func (s *chatSvc) planTurn(
	ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent, projectID int64, pick turnPick,
) (*engine_profile_entity.Backend, *turnPin, error) {
	profile, err := s.turnEngineProfile(ctx, a, pick.engineProfileID)
	if err != nil {
		return nil, nil, err
	}
	d, err := dispatcher(ctx)
	if err != nil {
		return nil, nil, err
	}
	device, locked := dispatch_svc.ReadRecordedPlace(sess, dispatch_svc.SelfOnce()).Device()
	manual := pick.device
	if locked {
		manual = device
	}
	plan, err := d.Plan(ctx, &dispatch_svc.PlanRequest{
		AgentID: a.ID, ProjectID: projectID, EngineProfileID: profile.ID, ManualDevice: manual,
	})
	if err != nil {
		return nil, nil, err
	}
	if !locked {
		if !plan.Found {
			return nil, nil, newNoEligibleDeviceError(ctx, plan)
		}
		device = remote_device_svc.ExternalDeviceID(plan.Chosen)
	}
	if profile, err = sessionengine.WithMemberOverride(ctx, a, profile); err != nil {
		return nil, nil, err
	}
	return engine_profile_entity.NewBackend(profile, device), &turnPin{engineProfileID: profile.ID, device: device}, nil
}

// turnEngineProfile 第一轮用的引擎配置：「这次改用」的那份（须是活的），否则成员生效的那份。
func (s *chatSvc) turnEngineProfile(
	ctx context.Context, a *agent_entity.Agent, overrideID int64,
) (*engine_profile_entity.EngineProfile, error) {
	if overrideID > 0 {
		p, err := engine_profile_repo.EngineProfile().Find(ctx, overrideID)
		if err != nil {
			return nil, operationFailedWithCause(ctx, err, zap.Int64("engineProfileId", overrideID))
		}
		if !p.IsActive() {
			return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
		return p, nil
	}
	p, err := sessionengine.Effective(ctx, a)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}
	return p, nil
}

// sessionPinFor 把派发出来的 turnPin 补成要写进会话行的全部列：远端设备还要它在本机配对表里
// 的行号。没有配对行是正常的（行号记 0）；配对表没读出来则报错，不能当成没有配对行去写。
// 没有引擎配置的钉住只有一半，拒绝。
func sessionPinFor(ctx context.Context, pin *turnPin) (chat_repo.SessionPin, error) {
	if pin.engineProfileID <= 0 {
		return chat_repo.SessionPin{}, errors.New("the pin has no engine profile")
	}
	out := chat_repo.SessionPin{EngineProfileID: pin.engineProfileID, ExecDeviceFingerprint: pin.device}
	view, err := remote_device_svc.ByDaemonFingerprint(ctx, pin.device)
	if err != nil {
		return chat_repo.SessionPin{}, fmt.Errorf("look up the paired device: %w", err)
	}
	if view != nil {
		out.ExecDeviceID = view.ID
	}
	return out, nil
}

func applySessionPin(sess *chat_entity.Session, pin chat_repo.SessionPin) {
	sess.EngineProfileID = pin.EngineProfileID
	sess.ExecDeviceID, sess.ExecDeviceFingerprint = pin.ExecDeviceID, pin.ExecDeviceFingerprint
}

// createPinnedSession 建一条新会话：会话行与第一轮的钉住在同一条 INSERT 里。没保存成功就没有
// 会话行，重试从派发开始重来 —— 手动选的设备与「这次改用」的配置只在请求里，留下一条没钉住
// 的会话会让重试把它们丢掉。
func (s *chatSvc) createPinnedSession(ctx context.Context, sess *chat_entity.Session, pin *turnPin) error {
	fields := []zap.Field{
		zap.Int64("agentId", sess.AgentID), zap.Int64("engineProfileId", pin.engineProfileID),
		zap.String("deviceFingerprint", string(pin.device)),
	}
	values, err := sessionPinFor(ctx, pin)
	if err != nil {
		return sessionPinFailed(ctx, err, fields...)
	}
	applySessionPin(sess, values)
	if err := chat_repo.Session().Create(ctx, sess); err != nil {
		return sessionPinFailed(ctx, err, fields...)
	}
	logger.Ctx(ctx).Info("chat_svc.createPinnedSession: session created and pinned",
		zap.Int64("sessionId", sess.ID), zap.Int64("engineProfileId", values.EngineProfileID),
		zap.String("deviceFingerprint", string(values.ExecDeviceFingerprint)))
	return nil
}

// pinTurn 在第一轮开跑之前把派发出来的设备与引擎配置一次写进已落库的会话（决策 10：此后不再
// 改变）。返回错误时这一轮不能开跑：会话行与内存里的 sess 都没有变，再发一次会重新派发，或
// 直接用已经钉住的那份。
//
//   - pin 为 nil：会话早已钉住，什么都不做。
//   - 已经钉成同一份（并发的另一个第一轮、重试、重放 turnExtras）：照常跑，不再写。
//   - 已经钉在别的配置或设备上：派发结果已过时，拒绝 —— 绝不在与会话不同的地方跑。这一轮的
//     后端、供应商与权限模式都是按过时的结果解析的，不在这里改派，留给重试从头解析。
//   - 会话在派发之后被删除：报会话不存在，重发也没用。
func (s *chatSvc) pinTurn(ctx context.Context, sess *chat_entity.Session, pin *turnPin) error {
	if pin == nil {
		return nil
	}
	if sess == nil || sess.ID <= 0 {
		return sessionPinFailed(ctx, errors.New("the session is not saved yet"))
	}
	fields := []zap.Field{
		zap.Int64("sessionId", sess.ID), zap.Int64("engineProfileId", pin.engineProfileID),
		zap.String("deviceFingerprint", string(pin.device)),
	}
	if sess.Pinned() {
		if sess.EngineProfileID == pin.engineProfileID && sess.ExecDeviceFingerprint == pin.device {
			return nil
		}
		return sessionPinConflict(ctx, chat_repo.SessionPin{
			EngineProfileID: sess.EngineProfileID, ExecDeviceFingerprint: sess.ExecDeviceFingerprint,
		}, fields...)
	}
	values, err := sessionPinFor(ctx, pin)
	if err != nil {
		return sessionPinFailed(ctx, err, fields...)
	}
	res, err := chat_repo.Session().PinSession(ctx, sess.ID, values)
	if err != nil {
		return sessionPinFailed(ctx, err, fields...)
	}
	switch res.Outcome {
	case chat_repo.SessionPinSaved, chat_repo.SessionPinUnchanged:
		applySessionPin(sess, res.Stored)
		logger.Ctx(ctx).Info("chat_svc.pinTurn: session pinned",
			append(fields, zap.Bool("alreadyStored", res.Outcome == chat_repo.SessionPinUnchanged))...)
		return nil
	case chat_repo.SessionPinConflict:
		return sessionPinConflict(ctx, res.Stored, fields...)
	case chat_repo.SessionPinMissing:
		return i18n.NewError(ctx, code.ChatSessionNotFound)
	default:
		return sessionPinFailed(ctx, fmt.Errorf("unknown pin outcome %d", res.Outcome), fields...)
	}
}

// validateTurnBackend 检查开跑的硬性要求：必须绑供应商的类型绑了、供应商类型与后端兼容、
// 本机经网关取 LLM 的后端要求网关在跑、不能远端执行的类型在远端设备上直接拒绝。供应商可不
// 可用（存在 / 启用 / 连得到）不在这里判，见 resolveSessionProvider。
func (s *chatSvc) validateTurnBackend(
	ctx context.Context, be *engine_profile_entity.Backend,
) (*llm_provider_entity.LLMProvider, error) {
	if be == nil {
		return nil, i18n.NewError(ctx, code.ChatAgentNotChattable)
	}
	kind := be.Kind()
	if kind == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}

	var (
		prov *llm_provider_entity.LLMProvider
		err  error
	)
	switch engine_profile_entity.BackendType(be.Type) {
	case engine_profile_entity.TypeBuiltin:
		// 内置引擎没有 CLI 登录可退：必须绑供应商。
		if be.LLMProviderKey == "" {
			return nil, i18n.NewError(ctx, code.ChatAgentNotChattable)
		}
		prov, err = llm_provider_repo.LLMProvider().FindByKey(ctx, be.LLMProviderKey)
		if err != nil {
			return nil, operationFailedWithCause(ctx, err)
		}
	case engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent,
		engine_profile_entity.TypeAntigravity:
		// antigravity 与 claudecode/codex 同档经网关取 LLM，但没有 CLI 登录态可退：必须绑供应商。
		if be.LLMProviderKey == "" && be.IsAntigravity() {
			return nil, i18n.NewError(ctx, code.ChatAgentNotChattable)
		}
		if be.LLMProviderKey != "" {
			prov, err = llm_provider_repo.LLMProvider().FindByKey(ctx, be.LLMProviderKey)
			if err != nil {
				return nil, operationFailedWithCause(ctx, err)
			}
			if prov != nil && !kind.ProviderTypeMatch(llm_provider_entity.ProviderType(prov.Type)) {
				return nil, i18n.NewError(ctx, code.ChatAgentNotChattable)
			}
			if backendTargetsRemote(be) {
				break
			}
			if s.gateway == nil || s.gateway.Status().State != "running" {
				return nil, i18n.NewError(ctx, code.ChatBackendGatewayUnavailable)
			}
		}
		// LLMProviderKey == "" → CLI 自身 login 状态生效，不强制 gateway。
	case engine_profile_entity.TypeHermes:
		if backendTargetsRemote(be) {
			// Hermes 只在运行 `hermes serve` 的那台桌面端本机工作，没有派发到
			// agentred 的执行通道；明确拒绝，而不是让它悄悄走远端池。
			return nil, i18n.NewError(ctx, code.ChatBackendRemoteHermesUnavailable)
		}
		// 本机 hermes 自带 provider/model/凭证，不绑定 Agentre LLMProvider，也不经
		// 本地网关转发：不查 provider、不要求 gateway。URL 连不上由轮次启动时报错。
	case engine_profile_entity.TypeACP:
		// acp 跑 backend 声明的本机 CLI 子进程，本地与远端 agentred 都可执行；
		// ACP Agent 自带 provider/model/凭证，不查 provider、不要求 gateway。
		// 子进程起不来 / 握手失败由轮次启动时报出可读错误。
	case engine_profile_entity.TypeOpenClaw:
		if backendTargetsRemote(be) {
			return nil, fmt.Errorf("openclaw remote secret enrollment is unavailable")
		}
	default:
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}

	return prov, nil
}

// validateNewSessionProvider 校验新建会话所选供应商（spec 决策 2）：非空时供应商必须
// 可用（共享规则）且与后端 kind 兼容（ProviderTypeMatch），否则 Send 直接报错，不在落库后
// 才发现。返回该校验通过的供应商供本轮 prov 使用。
func (s *chatSvc) validateNewSessionProvider(ctx context.Context, be *engine_profile_entity.Backend, providerKey string) (*llm_provider_entity.LLMProvider, error) {
	key := strings.TrimSpace(providerKey)
	if key == "" {
		return nil, nil
	}
	kind := be.Kind()
	if kind == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}
	prov, err := llm_provider_repo.LLMProvider().FindByKey(ctx, key)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if reason := providerBlock(key, prov, be); reason.Code != dispatch.ReasonNone {
		return nil, providerBlockedError(ctx, reason)
	}
	if !kind.ProviderTypeMatch(llm_provider_entity.ProviderType(prov.Type)) {
		return nil, i18n.NewError(ctx, code.ChatAgentNotChattable)
	}
	return prov, nil
}

// resolveSessionProvider 把「会话 provider_key > agent 绑定」应用到已有会话的 turn 入口
// （send / Regenerate / Edit / Compact，决策 3）：本地后端按会话 provider_key 解析 prov，
// provider-default 的所选供应商不可用/不兼容时回退 agent 绑定并返回一条持久 notice
// （决策 8）；fixed-model 目标失效时返回 error，由调用方严格阻止本轮（决策 7，绝不回退）。
// 远端后端用哪家由 daemon 按透传的 key 自己解析、回退提示也由它回传（决策 9），这里原样
// 交回 prov。
//
// 已钉住的会话不再派发，所以本机与远端都在这里用共享规则判断这一轮要用的供应商，按它所在
// 的那台设备算（spec 2026-11-30「供应商可用」）；不可用时报共享原因，这一轮不开跑。
func (s *chatSvc) resolveSessionProvider(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
) (*llm_provider_entity.LLMProvider, *blocks.NoticeBlock, error) {
	if be == nil {
		return prov, nil, nil
	}
	if backendTargetsRemote(be) {
		key, err := remoteRunProviderKey(ctx, sess, be)
		if err != nil {
			return nil, nil, err
		}
		if err := requireProvidersAvailable(ctx, be, key); err != nil {
			return nil, nil, err
		}
		return prov, nil, nil
	}
	effective, notice := prov, (*blocks.NoticeBlock)(nil)
	if sess != nil {
		var err error
		effective, notice, err = s.sessionProviderOverride(ctx, be, sess.ProviderKey, sess.ModelKey, prov)
		if err != nil {
			return nil, nil, err
		}
	}
	key := providerKeyOf(effective)
	if key == "" {
		key = be.LLMProviderKey // 绑了却查不到：由共享规则报「找不到供应商」
	}
	if err := requireProvidersAvailable(ctx, be, key); err != nil {
		return nil, nil, err
	}
	return effective, notice, nil
}

// sessionProviderOverride 应用「会话 provider_key > agent 绑定」的供应商优先级
// （spec 决策 3 + 2026-08-11 决策 7 的失败语义）。sessKey 为空时原样返回 baseProv（无会话
// 覆盖）。sessModelKey 用于区分 provider-default 与 fixed-model：
//
//   - provider-default（sessModelKey 空）：会话所选供应商缺失 / 停用（enabled=0）/
//     软删除 / 与后端 kind 不兼容 → 回退 agent 绑定（baseProv）并返回一条持久 notice
//     （决策 8），provider_key 不清除，供应商恢复后自动回到会话所选。
//   - fixed-model（sessModelKey 非空）：Provider 或 Model 缺失 / 停用 / 禁用 / 类型
//     不兼容 → 返回 error（spec 决策 7「fixed-model 失效严格阻止下一轮」），绝不回退
//     Agent、不改用 Provider 默认、不清除 key —— 系统保留原 target，Picker 显示失效。
func (s *chatSvc) sessionProviderOverride(
	ctx context.Context,
	be *engine_profile_entity.Backend,
	sessKey, sessModelKey string,
	baseProv *llm_provider_entity.LLMProvider,
) (*llm_provider_entity.LLMProvider, *blocks.NoticeBlock, error) {
	key := strings.TrimSpace(sessKey)
	if key == "" {
		return baseProv, nil, nil
	}
	prov, err := llm_provider_repo.LLMProvider().FindByKey(ctx, key)
	if err != nil {
		return nil, nil, operationFailedWithCause(ctx, err, zap.String("providerKey", key))
	}
	kind := be.Kind()
	reason := providerBlock(key, prov, be)
	// 展示名(决策 2):实体查到了(只是停用/类型不兼容)就带上它的名字;实体本身不存在
	// (供应商已删)则留空,notice 保持只显示 key。
	name := ""
	if prov != nil {
		name = prov.Name
	}
	if reason.Code == dispatch.ReasonNone && kind != nil &&
		kind.ProviderTypeMatch(llm_provider_entity.ProviderType(prov.Type)) {
		return prov, nil, nil
	}
	// fixed-model：严格阻止下一轮，绝不回退（spec 2026-08-11 决策 7 / Failure）。
	if strings.TrimSpace(sessModelKey) != "" {
		if reason.Code != dispatch.ReasonNone {
			return nil, nil, providerBlockedError(ctx, reason)
		}
		return nil, nil, i18n.NewError(ctx, code.LLMProviderModelTargetInvalid)
	}
	return baseProv, &blocks.NoticeBlock{
		Level: "info",
		Text:  view.EncodeProviderFallback(key, name),
	}, nil
}

// BackendHasCapability 报告某 agent 的后端 runtime 是否声明指定能力(领域无关探针)。
//
// 复用 resolveBackend 的 agent → backend 解析链;对本地后端经全局 runtime 注册表
// (RuntimeFor)取能力矩阵。后端缺失/类型无法解析 → (false, nil)。
// MVP: 远程后端的能力探测需借 session(borrowRemoteRuntime),这里没有 session,
// 暂统一返回 (false, nil)。
func (s *chatSvc) BackendHasCapability(ctx context.Context, agentID int64, wantCap capability.Capability) (bool, error) {
	// 无 session 上下文的探针：没有会话可粘、projectID 也无从谈起。
	_, be, _, err := s.resolveBackend(ctx, nil, agentID, 0)
	if err != nil {
		return false, err
	}
	if be == nil {
		return false, nil
	}
	if backendTargetsRemote(be) {
		return false, nil
	}
	r := agentruntime.RuntimeFor(engine_profile_entity.BackendType(be.Type))
	if r == nil {
		return false, nil
	}
	return r.Capabilities().Has(wantCap), nil
}

// Enqueue 在 AI 还在回答时收下一条新的用户消息，按 req.Mode 送达（见
// agentruntime.DeliveryMode）；怎么送由 runtime 自己定。
//
// 这里不创建 chat_messages 行：引擎报告 AI 读到了它（SteerConsumed），或它开启了下一轮时才落。
//
// 应答里带着引擎对这一条的回执:实际采用的送达方式、状态、撤不撤得回来。
//
// 返回错误码：
//   - ChatSteerNoActive: 没有正在进行的 turn
//   - ChatSteerUnsupported: 后端不实现 Steerer，或不支持这种送达方式
//   - InvalidParameter / EngineProfileTypeUnsupported: 图片不合规 / 引擎不收图片，同 Send
//   - ChatQueuedIDExists: 编号用过了
//   - ChatSteerInternal: 实现层 I/O 失败，没有收下
//   - RemoteRunnerConnectionLost: 等 agentred 应答时断了线，不知道它收没收下
func (s *chatSvc) Enqueue(ctx context.Context, req *EnqueueRequest) (*EnqueueResponse, error) {
	return s.enqueue(ctx, req)
}

func (s *chatSvc) enqueue(ctx context.Context, req *EnqueueRequest) (*EnqueueResponse, error) {
	if req == nil || req.SessionID <= 0 || (req.QueuedID != "" && !turnhandover.ValidCallerID(req.QueuedID)) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	// 先排好先后再做别的:解图片、查库都有快有慢。
	leave, err := s.turnHandover.InOrder(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	defer leave()
	text := strings.TrimSpace(req.Text)
	imageBlocks, err := blocksFromSendImages(ctx, req.Images)
	if err != nil {
		return nil, err
	}
	imageBlocks = append(imageBlocks, req.peerBlocks...)
	if text == "" && len(imageBlocks) == 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	_, be, _, err := s.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		return nil, err
	}

	runner, err := s.selectRunner(ctx, be, sess.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.Enqueue: selectRunner failed",
			zap.Int64("sessionId", sess.ID),
			zap.String("backendType", be.Type),
			zap.Error(err))
		return nil, i18n.NewError(ctx, code.ChatSteerUnsupported)
	}
	steerer, ok := runner.(agentruntime.Steerer)
	if !ok {
		return nil, i18n.NewError(ctx, code.ChatSteerUnsupported)
	}
	if len(imageBlocks) > 0 && !runner.Capabilities().Has(capability.CapImageInput) {
		return nil, i18n.NewError(ctx, code.EngineProfileTypeUnsupported)
	}
	_, hosted := runner.(remoteTurns)
	queuedID := req.QueuedID
	switch {
	case queuedID == "":
		queuedID = idgen.New()
	case !hosted && s.turnHandover.Used(sess.ID, queuedID): // 在 agentred 上的由那边判
		return nil, i18n.NewError(ctx, code.ChatQueuedIDExists)
	}
	steer := agentruntime.SteerRequest{
		QueuedID: queuedID, Text: text,
		Mode:           queuedSteerMode(ctx, runner, sess, be, req.Mode),
		SurfaceReplies: req.SurfaceReplies,
		SourcePeer:     req.peerSource.Device, SourceName: req.peerSource.Name, Origin: cloneTurnOrigin(req.Origin),
	}
	if len(imageBlocks) > 0 {
		steer.Blocks = userBlocksForSend(text, imageBlocks)
	}
	_, engineOpens := runner.(agentruntime.AutonomousTurnSource)
	accepted := s.turnHandover.Accept(sess.ID, turnhandover.Message{
		ID: queuedID, Text: text, Blocks: steer.Blocks,
		Source: turnhandover.Source{
			Device: req.peerSource.Device, Name: req.peerSource.Name, Origin: cloneTurnOrigin(req.Origin),
		},
		SurfaceReplies: req.SurfaceReplies, EventOrigin: clonePluginOrigin(req.EventOrigin),
		HostOpens: !engineOpens,
	})
	receipt, revision, steerErr := steerVia(ctx, steerer, sess.ID, steer)
	lost := hosted && remote.OutcomeUnknown(steerErr)
	if steerErr != nil {
		switch {
		case lost: // 照样可能送达,之后要认得出
			s.noteQueueRequestUnanswered(sess.ID)
		case accepted:
			s.turnHandover.Take(sess.ID, queuedID)
		}
		var refused *rpcerror.Error
		switch {
		case errors.Is(steerErr, agentruntime.ErrNoActiveTurn):
			// 界面随即改成直接发送,那时要拿得到会话。
			s.turnHandover.EngineIdle(sess.ID)
			return nil, i18n.NewError(ctx, code.ChatSteerNoActive)
		case errors.Is(steerErr, agentruntime.ErrUnsupported) && len(imageBlocks) > 0:
			return nil, i18n.NewError(ctx, code.EngineProfileTypeUnsupported)
		case errors.Is(steerErr, agentruntime.ErrUnsupported):
			return nil, i18n.NewError(ctx, code.ChatSteerUnsupported)
		case hosted && errors.As(steerErr, &refused) && refused.Code == rpcerror.CodeInvalidParams:
			return nil, i18n.NewError(ctx, code.ChatQueuedIDExists) // 我们发的请求只有编号会不合规:那边用过了
		}
		logger.Ctx(ctx).Warn("chat_svc.Enqueue: steerer.Steer failed",
			zap.Int64("sessionId", sess.ID),
			zap.String("queuedId", queuedID),
			zap.String("backendType", be.Type), zap.Bool("outcomeUnknown", lost),
			zap.Error(steerErr))
		return nil, queueCallError(ctx, runner, steerErr, code.ChatSteerUnsupported)
	}
	resp := enqueueResponse(sess.ID, queuedID, receipt)
	if hosted { // 界面看到的由 agentred 说
		resp.QueueRevision = revision
		return resp, nil
	}
	// 点名的方式按用户说的算:因为别的缘故改成留给下一轮的(queuedSteerMode)不能再切回插入。
	resp.QueueRevision = s.turnHandover.Update(sess.ID, queuedID, agentruntime.DeliveryProfileOf(runner, sess.ID), req.Mode, receipt)
	return resp, nil
}

func enqueueResponse(sessionID int64, queuedID string, receipt agentruntime.SteerReceipt) *EnqueueResponse {
	return &EnqueueResponse{
		SessionID: sessionID, Queued: true, QueuedID: queuedID,
		Mode: receipt.Mode, State: receipt.State,
		Cancellable: receipt.Cancellable, CanSendNow: receipt.CanSendNow,
	}
}

// ChangeQueuedMode 给一条还没送达的排队消息改送达方式,交回它的新回执。
//
// 返回错误码：
//   - ChatCancelNotFound:   已经被 AI 读走、撤回了,或本来就没有这一条
//   - ChatSteerNoActive:    没有正在进行的 turn
//   - ChatSteerUnsupported: 引擎不支持改,或这一条改不成那种方式
func (s *chatSvc) ChangeQueuedMode(ctx context.Context, req *ChangeQueuedModeRequest) (*EnqueueResponse, error) {
	if req == nil || req.SessionID <= 0 || req.QueuedID == "" || req.Mode == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	_, be, _, err := s.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		return nil, err
	}
	runner, err := s.selectRunner(ctx, be, sess.ID)
	if err != nil {
		return nil, i18n.NewError(ctx, code.ChatSteerUnsupported)
	}
	changer, ok := runner.(agentruntime.SteerModeChanger)
	if !ok {
		return nil, i18n.NewError(ctx, code.ChatSteerUnsupported)
	}
	receipt, err := changer.ChangeSteerMode(ctx, sess.ID, req.QueuedID, req.Mode)
	if err != nil {
		failure := queueCallError(ctx, runner, err, code.ChatSteerUnsupported)
		if hasErrCode(failure, code.ChatSteerInternal) || hasErrCode(failure, code.RemoteRunnerConnectionLost) {
			logger.Ctx(ctx).Warn("chat_svc.ChangeQueuedMode: runner refused",
				zap.Int64("sessionId", sess.ID), zap.String("queuedId", req.QueuedID),
				zap.String("mode", string(req.Mode)), zap.Error(err))
		}
		return nil, failure
	}
	if _, hosted := runner.(remoteTurns); !hosted {
		s.turnHandover.Update(sess.ID, req.QueuedID, agentruntime.DeliveryProfileOf(runner, sess.ID), req.Mode, receipt)
	}
	return enqueueResponse(sess.ID, req.QueuedID, receipt), nil
}

// 权限模式状态机已迁到 chat_svc/ipc(ipc.PermissionModeController + 一组自由函数),
// 这里只留会话/后端解析与 DTO 边界。permissionModes() 惰性构造控制器:不少单测直接
// 字面量构造 chatSvc,拿不到 NewChat 的构造时机。
func (s *chatSvc) permissionModes() *ipc.PermissionModeController {
	s.permissionModesOnce.Do(func() {
		s.permissionModesImpl = ipc.NewPermissionModeController(
			chatRunnerSource{s: s}, planBlockProbe{}, func(ctx context.Context, cause error) error {
				return operationFailedWithCause(ctx, cause)
			})
	})
	return s.permissionModesImpl
}

// chatRunnerSource / planBlockProbe 把 chatSvc 适配成 ipc 侧声明的两个窄端口。
type chatRunnerSource struct{ s *chatSvc }

// SelectRunner 已钉住的会话照常借到自己名下。还没钉住的会话（第一轮之前改权限模式，例如
// agrctl send --session --permission-mode）没有一轮会来归还，只临时占一下。
func (r chatRunnerSource) SelectRunner(
	ctx context.Context, be *engine_profile_entity.Backend, sess *chat_entity.Session,
) (agentruntime.Runtime, func(), error) {
	if !sess.Pinned() {
		return r.s.probeRunner(ctx, be)
	}
	runner, err := r.s.selectRunner(ctx, be, sess.ID)
	return runner, func() {}, err
}

type planBlockProbe struct{}

func (planBlockProbe) HasActionablePlan(bs []blocks.ContentBlock) bool {
	return hasActionablePlanBlock(bs)
}

// SetPermissionMode 让前端把 CLI 会话切到指定 mode。
//
// claudecode 使用 Claude permission mode；codex 使用 Codex collaboration mode
// 的 default / plan 子集。写 DB 在 runtime 之前，进程未启动时也会在下次启动生效。
// 校验/落库/下发本身在 ipc.PermissionModeController.SetMode,错误码见那里。
func (s *chatSvc) SetPermissionMode(ctx context.Context, req *SetPermissionModeRequest) (*SetPermissionModeResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if !ipc.IsKnownPermissionMode(req.Mode) {
		return nil, i18n.NewError(ctx, code.ChatPermissionModeInvalid)
	}

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	_, be, _, err := s.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		return nil, err
	}

	// 后端变更类操作同样必须先对账未决的 Pi transcript recovery：会话可能带着 Pi
	// 替换标记（标记把 provider session + running 态原子落库）后切换了后端，把
	// permission mode 下发到新后端前必须先把标记恢复/清理掉，否则 provider 状态
	// 会建立在未决恢复之上。这里不加 session turn 锁：SetPermissionMode 是允许
	// claudecode 轮内切换的轻量操作（与 Enqueue 一致），真正在跑的轮子在其起点已
	// 通过 gate 对账；未决标记只可能由持有锁的 Pi 轮产生，而 Pi 后端在下方
	// supported 检查就被拒，故此处对账不会与创建标记的轮子并发。
	if _, rerr := transcriptfork.Reconcile(ctx, sess, be); rerr != nil {
		return nil, operationFailedWithCause(ctx, rerr,
			zap.Int64("sessionId", sess.ID),
			zap.String("backendType", be.Type))
	}

	mode, err := s.permissionModes().SetMode(ctx, sess, be, req.Mode)
	if err != nil {
		return nil, err
	}
	return &SetPermissionModeResponse{Applied: true, Mode: mode}, nil
}

func (s *chatSvc) CancelQueued(ctx context.Context, req *CancelQueuedRequest) (*CancelQueuedResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	var removed []string
	// 与领取排同一个队:两处撤同一条时,后到的看不见它,而不是向引擎再撤一次。
	_, err := s.turnHandover.Claim(req.SessionID, "", func() (taken []turnhandover.Message, err error) {
		removed, taken, err = s.withdrawAndTake(ctx, req.SessionID, req.QueuedID)
		return taken, err
	})
	if err != nil {
		return nil, err
	}
	return &CancelQueuedResponse{Removed: removed}, nil
}

// withdrawQueued 从引擎的队列里撤回一条(空 = 全部),交回撤掉的;出错时可能已经撤掉了几条。怎么
// 处置它们由调用方定。be 是这条会话的后端。
func (s *chatSvc) withdrawQueued(
	ctx context.Context, sessionID int64, queuedID string,
) (removed []string, be *engine_profile_entity.Backend, err error) {
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return nil, nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	_, be, _, err = s.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		return nil, nil, err
	}

	// 连不上那台机器不等于那边没有可撤的:界面拿到「不支持 / 没有」会当作撤成了、让用户重发。
	runner, err := s.selectRunner(ctx, be, sess.ID)
	if err != nil {
		return nil, be, err
	}
	canceler, ok := runner.(agentruntime.SteerCanceler)
	if !ok {
		return nil, be, i18n.NewError(ctx, code.ChatCancelUnsupported)
	}
	removed, err = canceler.CancelSteer(ctx, sess.ID, queuedID)
	if removed == nil {
		removed = []string{}
	}
	if err != nil {
		return removed, be, queueCallError(ctx, runner, err, code.ChatSteerInternal)
	}
	return removed, be, nil
}

// Regenerate 截到目标 assistant 消息之前，用同一段 user 文本重新走一遍 turn。
//
// 支持策略：
//   - builtin: history 每轮从 chat_messages 重建，删 DB 即足够。
//   - claudecode: 透传 ForkAnchor 给 runner，由 CLI fork 到新 session。
//   - codex: 根据目标 user 到末尾的 user 消息数计算 thread/rollback 的 numTurns。
//   - piagent: 透传持久化的精确 user entry ID；旧空 anchor 显式拒绝。
func (s *chatSvc) Regenerate(ctx context.Context, req *RegenerateRequest) (*SendResponse, error) {
	// 退出应用的收尾开始后不再开新一轮:在碰会话行与转录之前拒掉。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if req == nil || req.SessionID <= 0 || req.MessageID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	target, err := transcript_repo.Message().Find(ctx, req.MessageID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if target == nil || (target.SessionID >= 0 && target.SessionID != sess.ID) {
		return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
	}
	if target.Role != "assistant" {
		return nil, i18n.NewError(ctx, code.ChatRegenerateNotAssistant)
	}

	a, be, prov, pin, err := s.resolveTurn(ctx, sess, sess.AgentID, sess.ProjectID, turnPick{})
	if err != nil {
		return nil, err
	}
	gate, err := s.acquireTurnGate(ctx, sess, be)
	if err != nil {
		return nil, err
	}
	gateOwned := true
	defer func() {
		if gateOwned {
			gate.lock.Unlock()
		}
	}()
	if gate.reconciled {
		target, err = transcript_repo.Message().Find(ctx, req.MessageID)
		if err != nil {
			return nil, operationFailedWithCause(ctx, err)
		}
		if target == nil || target.SessionID != sess.ID {
			return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
		}
		if target.Role != "assistant" {
			return nil, i18n.NewError(ctx, code.ChatRegenerateNotAssistant)
		}
	}
	if target.SessionID != sess.ID {
		return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
	}

	// 找紧邻 target 之前的最后一条 user 消息（按 seq）：只点查这一条，不读回整条转录。
	userAnchor, err := transcript_repo.Message().LatestBeforeSeq(ctx, sess.ID, "user", target.Seq)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if userAnchor == nil {
		return nil, i18n.NewError(ctx, code.ChatRegenerateNoUserAnchor)
	}
	userBlocks, err := userAnchor.GetBlocks()
	if err != nil {
		return nil, i18n.NewError(ctx, code.ChatBlocksMalformed)
	}

	hadPendingFork := sess.HasPendingFork()
	forkAnchor, ferr := transcriptfork.BackendForkAnchor(ctx, sess, be, userAnchor)
	if ferr != nil {
		return nil, ferr
	}

	// preTx 在同一事务里先截掉 user 锚点（含）开始的全部历史，
	// 然后 startTurn 的标准路径会以新的 NextSeq 写回 user + assistant。
	anchorSeq := userAnchor.Seq
	var replacement *transcriptfork.Lifecycle
	preTx := func(txCtx context.Context) error {
		_, derr := transcript_repo.Message().DeleteFromSeq(txCtx, sess.ID, anchorSeq)
		return derr
	}
	if be.IsPiAgent() {
		replacement = transcriptfork.NewLifecycle(sess.ID, anchorSeq, req.MessageID)
		preTx = nil
	}
	preTx = dropPendingForkInTx(sess, hadPendingFork, preTx)
	// 会话 provider_key 优先于 agent 绑定解析（决策 3），与 send 同源；provider-default
	// 所选供应商缺失/停用/禁用/不兼容 → 回退 agent 绑定并追加一条持久 notice（决策 8）；
	// fixed-model 目标失效 → 严格阻止本轮（决策 7）。
	prov, providerFallbackNotice, err := s.resolveSessionProvider(ctx, sess, be, prov)
	if err != nil {
		return nil, err
	}
	gateOwned = false
	return s.startTurn(ctx, sess, a, be, prov, userBlocks, preTx, replacement, forkAnchor, turnExtras{
		surfaceReplies:         transcript.UserMessageSurfaceReplies(userAnchor.BlocksJSON),
		providerFallbackNotice: providerFallbackNotice,
		pin:                    pin,
		permission:             requestedPermission{mode: req.PermissionMode},
	}, gate.lock)
}

// Edit 编辑历史 user 消息后用新文本重跑 turn。截到目标 user 消息（含）开始的全部
// chat_messages，把新文本作为 user 消息再走 startTurn。
//
// 跟 Regenerate 的区别：
//   - target 必须是 user 而非 assistant
//   - 用 req.Text 替换原始文本（Regenerate 是回放原文）
//   - fork anchor 直接拿 target.ForkAnchor（Regenerate 是先找上一条 user）
func (s *chatSvc) Edit(ctx context.Context, req *EditRequest) (*SendResponse, error) {
	// 退出应用的收尾开始后不再开新一轮:在碰会话行与转录之前拒掉。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if req == nil || req.SessionID <= 0 || req.MessageID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if len(text) > chat_entity.MessageTextMaxBytes {
		return nil, i18n.NewError(ctx, code.ChatTextTooLong)
	}

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	target, err := transcript_repo.Message().Find(ctx, req.MessageID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if target == nil || (target.SessionID >= 0 && target.SessionID != sess.ID) {
		return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
	}
	if target.Role != "user" {
		return nil, i18n.NewError(ctx, code.ChatEditNotUser)
	}

	a, be, prov, pin, err := s.resolveTurn(ctx, sess, sess.AgentID, sess.ProjectID, turnPick{})
	if err != nil {
		return nil, err
	}
	gate, err := s.acquireTurnGate(ctx, sess, be)
	if err != nil {
		return nil, err
	}
	gateOwned := true
	defer func() {
		if gateOwned {
			gate.lock.Unlock()
		}
	}()
	if gate.reconciled {
		target, err = transcript_repo.Message().Find(ctx, req.MessageID)
		if err != nil {
			return nil, operationFailedWithCause(ctx, err)
		}
		if target == nil || target.SessionID != sess.ID {
			return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
		}
		if target.Role != "user" {
			return nil, i18n.NewError(ctx, code.ChatEditNotUser)
		}
	}
	if target.SessionID != sess.ID {
		return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
	}
	targetBlocks, err := target.GetBlocks()
	if err != nil {
		return nil, i18n.NewError(ctx, code.ChatBlocksMalformed)
	}

	hadPendingFork := sess.HasPendingFork()
	forkAnchor, ferr := transcriptfork.BackendForkAnchor(ctx, sess, be, target)
	if ferr != nil {
		return nil, ferr
	}

	anchorSeq := target.Seq
	var replacement *transcriptfork.Lifecycle
	preTx := func(txCtx context.Context) error {
		_, derr := transcript_repo.Message().DeleteFromSeq(txCtx, sess.ID, anchorSeq)
		return derr
	}
	if be.IsPiAgent() {
		replacement = transcriptfork.NewLifecycle(sess.ID, anchorSeq, req.MessageID)
		preTx = nil
	}
	preTx = dropPendingForkInTx(sess, hadPendingFork, preTx)
	// 会话 provider_key 优先于 agent 绑定解析（决策 3），与 send 同源；provider-default
	// 所选供应商缺失/停用/禁用/不兼容 → 回退 agent 绑定并追加一条持久 notice（决策 8）；
	// fixed-model 目标失效 → 严格阻止本轮（决策 7）。
	prov, providerFallbackNotice, err := s.resolveSessionProvider(ctx, sess, be, prov)
	if err != nil {
		return nil, err
	}
	gateOwned = false
	return s.startTurn(
		ctx,
		sess,
		a,
		be,
		prov,
		transcriptfork.ReplaceTextPreserveImages(text, targetBlocks),
		preTx,
		replacement,
		forkAnchor,
		turnExtras{
			providerFallbackNotice: providerFallbackNotice,
			pin:                    pin,
			permission:             requestedPermission{mode: req.PermissionMode},
		},
		gate.lock,
	)
}

// startTurn is the common tail shared by Send and Regenerate: acquire the
// per-session lock, persist a fresh user+assistant pair in a transaction (with
// an optional pre-step running inside the same tx), then kick off runTurn. Pi
// replacements first prepare, then atomically activate recovery+messages+native
// identity before Start is allowed to send the prompt.
//
// Caller is responsible for resolving sess/a/be/prov consistently with the
// session's actual agent (Send for new sessions, Regenerate for in-place
// rewind). userBlocks is the user message body that will be re-played to the runtime.
//
// preTx, if non-nil, runs at the very top of a normal turn transaction. Non-Pi
// rewinds use it to free seq numbers. Pi replacement activation owns its full
// transaction separately. Returning an error aborts the whole turn (and unlocks).
// turnExtras 是从 SendRequest 透传到 runTurn 的领域无关可选项;普通会话一律零值。
// 在同一会话的自动续轮(auto-continue)里需要保持不变,所以随 runTurn 一路携带。
type turnExtras struct {
	// peerSource marks the normal persisted user row as having been submitted
	// by an attached account peer. Local sends keep this zero value.
	peerSource peerMessageSource
	// surfaceReplies says which plugin-rendered passages the persisted user row
	// answers, so the transcript knows they are settled.
	surfaceReplies []agentruntime.SurfaceReply
	// origin 标记用户消息的外部展示来源（应用或插件回调）。
	origin *agentruntime.TurnOrigin
	// eventOrigin 标记触发本轮的插件同步标识与外部用户 ID，供插件事件归属判定。
	eventOrigin *pluginevents.Origin
	// emitTurnStartedBypass: 见 SendRequest.EmitTurnStartedBypass。startTurn 在建好
	// assistant 消息后, 经会话级旁路把 per-turn 流名推给已打开的查看者。
	emitTurnStartedBypass bool
	// providerFallbackNotice:会话 provider_key 指向的供应商缺失/停用/不兼容,本轮回退
	// agent 绑定(spec 决策 8)时由 send 填充;runTurn 把它追加成一条持久 transcript notice。
	// 随自动续轮一路携带 —— 回退期间每轮都提示,与 #26 偏离提示"每次发生都提示"先例一致。
	providerFallbackNotice *blocks.NoticeBlock
	// pin 是这一轮派发出来的设备与引擎配置（会话早已钉住时为 nil）；startTurn /
	// startCompactTurn 在这一轮产生任何副作用之前写进会话行（pinTurn），同一份再来一次不再写。
	pin *turnPin
	// permission 是随这一轮请求带上来的权限模式，startTurn 在钉住之后应用；自动续轮不再看它。
	permission requestedPermission
	// issueKickoff 是从看板任务发起首轮会话时附带的审阅交付说明；普通会话为空。
	issueKickoff string
	// seat 是占着会话的那一份登记,接着跑的每一轮沿用同一份。
	seat *turnSeat
}

// requestedPermission 是随一轮请求带上来的权限模式（mode 空 = 不带）。allowWaiting 放行停在
// 等待中的计划会话继续。
type requestedPermission struct {
	mode         string
	allowWaiting bool
}

type sessionTurnGate struct {
	lock       *trylockMutex
	reconciled bool
}

func (s *chatSvc) acquireTurnGate(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
) (*sessionTurnGate, error) {
	lock := s.lockFor(sess.ID)
	if !lock.TryLock() {
		// 上一轮已经跑完、只是在等引擎为排队消息开下一轮:让给用户这一轮。
		if !s.turnHandover.Yield(ctx, sess.ID) || !lock.TryLock() {
			return nil, i18n.NewError(ctx, code.ChatSendInFlight)
		}
		if err := refreshAfterTurn(ctx, sess); err != nil {
			lock.Unlock()
			return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", sess.ID))
		}
	}
	reconciled, err := transcriptfork.Reconcile(ctx, sess, be)
	if err != nil {
		lock.Unlock()
		return nil, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID),
			zap.String("backendType", be.Type))
	}
	return &sessionTurnGate{lock: lock, reconciled: reconciled}, nil
}

// refreshAfterTurn 把刚让出会话的那一轮收尾时写下的几格补进更早读出来的 sess。
func refreshAfterTurn(ctx context.Context, sess *chat_entity.Session) error {
	fresh, err := chat_repo.Session().Find(ctx, sess.ID)
	if err != nil || fresh == nil {
		return err
	}
	sess.ProviderSessionID, sess.PermissionModeAtLaunch = fresh.ProviderSessionID, fresh.PermissionModeAtLaunch
	sess.PendingForkProviderSessionID, sess.PendingForkAnchor = fresh.PendingForkProviderSessionID, fresh.PendingForkAnchor
	sess.ContextWindow = fresh.ContextWindow
	sess.AgentStatus, sess.NeedsAttention = fresh.AgentStatus, fresh.NeedsAttention
	return nil
}

func (s *chatSvc) startTurn(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
	userBlocks []blocks.ContentBlock,
	preTx func(txCtx context.Context) error,
	replacement *transcriptfork.Lifecycle,
	forkAnchor string,
	extras turnExtras,
	prelocked *trylockMutex,
) (*SendResponse, error) {
	lock := prelocked
	if lock == nil {
		gate, err := s.acquireTurnGate(ctx, sess, be)
		if err != nil {
			return nil, err
		}
		lock = gate.lock
	}
	ts := &turnStart{
		svc:         s,
		sess:        sess,
		a:           a,
		be:          be,
		prov:        prov,
		userBlocks:  userBlocks,
		preTx:       preTx,
		replacement: replacement,
		forkAnchor:  forkAnchor,
		extras:      extras,
		lock:        lock,
	}
	if err := ts.open(ctx); err != nil {
		s.announceTurnRefused(ctx, sess, userBlocks, extras, err)
		lock.Unlock()
		return nil, err
	}
	stream := StreamName(ts.sess.ID, ts.assistantMsg.ID)

	ts.emitTurnStarted(ctx, stream)

	if ts.savedFailure != nil {
		s.failTurnWithOrigin(ctx, sess, ts.a, ts.userMsg, ts.assistantMsg, stream, ts.savedFailure, ts.extras.eventOrigin)
		lock.Unlock()
	} else {
		ts.dispatchTurn(ctx, stream)
	}

	return &SendResponse{
		SessionID:          ts.sess.ID,
		UserMessageID:      ts.userMsg.ID,
		AssistantMessageID: ts.assistantMsg.ID,
		Stream:             stream,
		UserMessageSeq:     ts.userMessageSeq,
		UserMessageMinSeq:  ts.userMessageMinSeq,
	}, nil
}

func (s *chatSvc) discardPreparedTurn(sessionID int64, prepared *preparedTurnRun) {
	if prepared == nil {
		return
	}
	if prepared.deferred != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), transcriptfork.RecoveryTimeout)
		_ = prepared.deferred.Close(closeCtx)
		cancel()
	} else if prepared.events != nil {
		if aborter, ok := prepared.runner.(agentruntime.Aborter); ok {
			_, _ = aborter.Abort(context.Background(), sessionID, 0)
		}
	}
	if prepared.events == nil {
		prepared.releaseResources()
		return
	}
	gogo.Go(func() error {
		for range prepared.events {
		}
		prepared.releaseResources()
		return nil
	}, gogo.WithIgnorePanic())
}

func (s *chatSvc) startCompactTurn(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
	extras turnExtras,
	prelocked *trylockMutex,
) (*CompactResponse, error) {
	lock := prelocked
	if lock == nil {
		gate, err := s.acquireTurnGate(ctx, sess, be)
		if err != nil {
			return nil, err
		}
		lock = gate.lock
	}

	// 解析本轮执行侧配置（EffectiveLLMConfig v1 seam）：compact 也是执行入口，
	// assistantMsg.Model 用解析出的 ModelID 占位（真正执行后由 result.Model 覆盖）。
	cfg, err := s.effectiveLLMForNonRemoteTurn(ctx, sess, be, prov)
	if err != nil {
		lock.Unlock()
		return nil, err
	}
	model := ""
	if cfg != nil {
		model = cfg.ModelID
	}
	assistantMsg := &chat_entity.Message{
		SessionID:         sess.ID,
		DeviceFingerprint: be.DeviceFingerprint,
		Role:              "assistant",
		BlocksJSON:        "[]",
		Model:             model,
	}
	if err := s.pinTurn(ctx, sess, extras.pin); err != nil {
		lock.Unlock()
		return nil, err
	}

	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		nextSeq, err := transcript_repo.Message().NextSeq(txCtx, sess.ID)
		if err != nil {
			return err
		}
		assistantMsg.Seq = nextSeq
		if err := transcript_repo.Message().Create(txCtx, assistantMsg); err != nil {
			return err
		}
		sess.AgentStatus = "running"
		sess.NeedsAttention = false
		sess.LastMessageAt = time.Now().UnixMilli()
		return chat_repo.Session().Update(txCtx, sess)
	}); err != nil {
		lock.Unlock()
		return nil, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID),
			zap.Int64("agentId", a.ID),
			zap.String("backendType", be.Type))
	}

	stream := StreamName(sess.ID, assistantMsg.ID)
	s.markStreamRunningForTest(assistantMsg.ID)
	runCtx := db.WithContextDB(context.Background(), db.Ctx(ctx))
	turnCtx, cancel := context.WithCancel(runCtx)
	turnControl := &activeTurnControl{cancel: cancel}
	s.activeCancels.Store(sess.ID, turnControl)
	seat := s.turnHandover.Begin(sess.ID)
	extras.seat = seat
	gogo.Go(func() error {
		defer s.leaveSeat(sess.ID, seat)
		defer lock.Unlock()
		defer s.markStreamDoneForTest(assistantMsg.ID)
		defer func() {
			s.activeCancels.CompareAndDelete(sess.ID, turnControl)
			cancel()
		}()
		s.runTurn(turnCtx, sess, a, be, prov, nil, assistantMsg, stream, "", true, nil, extras)
		return nil
	}, gogo.WithIgnorePanic())

	return &CompactResponse{
		SessionID:          sess.ID,
		AssistantMessageID: assistantMsg.ID,
		Stream:             stream,
	}, nil
}

// markSessionWaiting 把 session 翻成「等用户操作」态：AgentStatus="waiting"，
// 并推送带派生 NeedsAttention=true 的 StreamSessionStatus patch 给前端。turn 进行中遇到 AskUserQuestion / ToolPermission
// 请求时调用，应答后由 markSessionRunning 翻回。
//
// 写库用 context.WithoutCancel(ctx)：用户在等待期间点「停止」会 cancel turnCtx，但等待状态本身
// 仍需要持久化（否则下次 LoadSession 会显示旧的 running，sidebar attention 也会丢）。
// 当前 sess.AgentStatus 已经是目标值时短路，避免重复 emit。
func (s *chatSvc) markSessionWaiting(ctx context.Context, sess *chat_entity.Session, stream string) {
	if sess == nil || sess.IsWaitingForUser() {
		return
	}
	sess.AgentStatus = "waiting"
	sess.NeedsAttention = true
	_ = chat_repo.Session().Update(context.WithoutCancel(ctx), sess)
	logger.Ctx(ctx).Info("chat_svc: session_status emit",
		zap.Int64("sessionId", sess.ID),
		zap.String("stream", stream),
		zap.String("agentStatus", sess.AgentStatus),
		zap.Bool("needsAttention", sess.NeedsAttention),
		zap.String("source", "markSessionWaiting"))
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind:          StreamSessionStatus,
		SessionStatus: s.sessionStatusPatch(sess),
	})
	s.mirrorCtlSendStatus(sess.ID, ctlSendChildWaiting)
}

// markSessionRunning 把 session 从 waiting 翻回 running：清掉 NeedsAttention。
// 在 EventAskUserQuestionAnswered / EventToolPermissionResolved 处调用。
func (s *chatSvc) markSessionRunning(ctx context.Context, sess *chat_entity.Session, stream string) {
	if sess == nil || (sess.AgentStatus == "running" && !sess.IsWaitingForUser()) {
		return
	}
	sess.AgentStatus = "running"
	sess.NeedsAttention = false
	_ = chat_repo.Session().Update(context.WithoutCancel(ctx), sess)
	logger.Ctx(ctx).Info("chat_svc: session_status emit",
		zap.Int64("sessionId", sess.ID),
		zap.String("stream", stream),
		zap.String("agentStatus", sess.AgentStatus),
		zap.Bool("needsAttention", sess.NeedsAttention),
		zap.String("source", "markSessionRunning"))
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind:          StreamSessionStatus,
		SessionStatus: s.sessionStatusPatch(sess),
	})
	s.mirrorCtlSendStatus(sess.ID, ctlSendChildRunning)
}

// persistSessionStatus 持久化 turn 收尾的 session 状态翻转(idle/error/waiting)：
// 写失败时重试一次,仍失败则把错误返回出来 —— 不再像旧的 `_ = Update` 那样静默吞掉。
//
// 背景:状态写丢失会让会话永久停在 running(turn 其实已 finalize 成 idle),
// 唯一兜底是下次启动 ResetActiveSessions 把残留 running 翻成 error。session 162
// 正是 abort finalize 成 idle 后这一刀写库失败被 `_` 吞掉,结果 DB 卡在 running、
// updatetime 停在写丢失之前。这里做到「重试 + 不静默」,并把真实失败原因(锁竞争 /
// 收尾期连接关闭等)暴露到日志,便于后续定位根因。
func (s *chatSvc) persistSessionStatus(ctx context.Context, sess *chat_entity.Session) error {
	if sess == nil {
		return nil
	}
	err := chat_repo.Session().Update(ctx, sess)
	if err == nil {
		return nil
	}
	logger.Ctx(ctx).Warn("chat_svc: session status persist failed, retrying",
		zap.Int64("sessionId", sess.ID),
		zap.String("agentStatus", sess.AgentStatus),
		zap.Error(err))
	if err := chat_repo.Session().Update(ctx, sess); err != nil {
		logger.Ctx(ctx).Error("chat_svc: session status persist failed after retry",
			zap.Int64("sessionId", sess.ID),
			zap.String("agentStatus", sess.AgentStatus),
			zap.Error(err))
		return err
	}
	return nil
}

type preparedTurnRun struct {
	runner     agentruntime.Runtime
	events     <-chan agentruntime.Event
	result     *agentruntime.RunResult
	req        agentruntime.RunRequest
	deferred   piagentrt.PreparedRun
	deferStart bool
	release    func()
	releaseOne sync.Once
	// engine 非 nil 时这一轮是引擎自己开的,已经在跑;previews 是它的预览帧流。
	engine   *queuedTurn
	previews <-chan agentruntime.Event
}

func (p *preparedTurnRun) providerSessionIDBeforeStart() (string, error) {
	if p == nil || p.deferred == nil {
		return "", errors.New("pi prepared run has no pre-prompt identity")
	}
	identity, ok := p.deferred.(piagentrt.PreparedRunIdentity)
	if !ok {
		return "", errors.New("pi prepared run does not expose pre-prompt identity")
	}
	providerSessionID := strings.TrimSpace(identity.ProviderSessionID())
	if providerSessionID == "" {
		return "", errors.New("pi prepared run returned an empty pre-prompt identity")
	}
	return providerSessionID, nil
}

func (p *preparedTurnRun) start(ctx context.Context) error {
	if p == nil || (p.deferred == nil && !p.deferStart) {
		return nil
	}
	// 扣着的 prompt 一发出去就是开了一轮:退出应用的收尾开始后不再发。
	if err := agentruntime.AdmitTurn(); err != nil {
		return err
	}
	var err error
	switch {
	case p.deferred != nil:
		p.events, p.result, err = p.deferred.Start(ctx)
	case p.deferStart:
		p.events, p.result, err = p.runner.Run(ctx, p.req)
	}
	return err
}

func (p *preparedTurnRun) releaseResources() {
	if p == nil {
		return
	}
	p.releaseOne.Do(p.release)
}

func (s *chatSvc) prepareTurnRun(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
	userMsg, assistantMsg *chat_entity.Message,
	forkAnchor string,
	compact bool,
	deferPrompt bool,
) (*preparedTurnRun, error) {
	runner, release, err := s.selectTurnRunner(ctx, sess, be)
	if err != nil {
		return nil, err
	}
	s.bindLocalPiAbort(ctx, sess.ID, be, runner)
	fail := func(err error) (*preparedTurnRun, error) {
		release()
		return nil, err
	}
	if userMsg != nil && transcriptfork.MessageHasImage(userMsg) && !runner.Capabilities().Has(capability.CapImageInput) {
		return fail(agentruntime.ErrUnsupported)
	}

	req, err := s.buildRunRequest(ctx, sess, a, be, prov, userMsg, assistantMsg, forkAnchor, compact, runner)
	if err != nil {
		return fail(err)
	}
	s.meterGatewayUsage(ctx, sess, be, req)

	prepared := &preparedTurnRun{runner: runner, req: req, release: release}
	if deferPrompt {
		if preparer, ok := runner.(piagentrt.RunPreparer); ok {
			deferred, err := preparer.PrepareRun(ctx, req)
			if err != nil {
				return fail(s.mapTurnError(ctx, sess, be, err))
			}
			prepared.deferred = deferred
		} else {
			prepared.deferStart = true
		}
		return prepared, nil
	}

	events, result, err := runner.Run(ctx, req)
	if err != nil {
		// 用户在 Run 返回前就点了停止(网关型后端要先握手,这个窗口是真实存在的):
		// 这是中止而不是故障,交给调用方按 idle 收敛,别让会话卡在 running / 弹错误卡。
		if s.turnAbortedByUser(sess.ID, err) {
			return fail(errTurnAbortedBeforeStream)
		}
		return fail(s.mapTurnError(ctx, sess, be, err))
	}
	prepared.events = events
	prepared.result = result
	return prepared, nil
}

// selectTurnRunner 解析本轮该用的 runtime:远端 backend 从池里 borrow(带 release),
// 本地按类型取已注册实现。真错必须透传给调用方交给 failTurn。
//
// 成功时第二个返回值恒非 nil(本地档是 no-op),调用方必须调它;出错时交回 nil,
// 调用方直接 return 即可 —— 远端借用失败本就没占住任何租约(见
// borrowRemoteRuntimeForTurn 的错误契约)。
func (s *chatSvc) selectTurnRunner(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
) (agentruntime.Runtime, func(), error) {
	var (
		runner  agentruntime.Runtime
		release = func() {}
		err     error
	)
	if backendTargetsRemote(be) {
		runner, release, err = s.borrowRemoteRuntimeForTurn(ctx, be, sess.ID)
	} else {
		runner, err = s.selectRunner(ctx, be, sess.ID)
	}
	if err != nil {
		// 真错(RemoteRunnerDialFailed / EngineProfileInvalidDevice / EngineProfileInvalidType)
		// 必须透传给调用方交给 failTurn,否则前端永远只看到误导的
		// "unsupported backend type: X",远端 daemon 离线 / DeviceID 失效 /
		// 类型未注册三种情况无法区分。
		fields := make([]zap.Field, 0, 6)
		fields = append(fields,
			zap.Int64("sessionID", sess.ID),
			zap.String("backendType", be.Type),
			zap.String("deviceID", string(be.DeviceFingerprint)),
		)
		fields = append(fields, chatRuntimeErrorLogFields(err)...)
		logger.Ctx(ctx).Error("chat_svc.prepareTurnRun: selectRunner failed", fields...)
		return nil, nil, err
	}
	return runner, release, nil
}

// effectiveBackendForSession 是「有效力度的合成边界」（spec 2026-09-01 硬不变量 2）
// 的唯一实现:有效力度 = 会话行上的值非空则用它,否则用后端配置的值,写在返回的
// backend **副本**上。buildRunRequest 与 GetLaunchCommand 是仅有的两个把 Backend
// 交给 agentruntime 的地方,都经它合成 —— 下游 launchIdentity、四个 runtime、
// BuildLaunchCommand 一字不改,继续只读 Backend.ReasoningEffort 一个字段。
//
// 否决在各 runtime 里读会话行:agentruntime 不依赖 chat 域,且会变成四份重复判断。
// 否决就地改 be:be 是本轮解析出的实体,写脏了会让它在别的读路径(如
// LoadSession/GetLaunchCommand 之外别的调用)上带上这条会话专属的值。
func effectiveBackendForSession(sess *chat_entity.Session, be *engine_profile_entity.Backend) *engine_profile_entity.Backend {
	if be == nil || sess == nil {
		return be
	}
	if strings.TrimSpace(sess.ReasoningEffort) == "" {
		return be
	}
	beCopy := *be
	beCopy.ReasoningEffort = sess.ReasoningEffort
	return &beCopy
}

// buildRunRequest 组出本轮下发给 runtime 的 RunRequest:cwd / 生效 LLM 配置 /
// builtin 历史 / 网关签名 / 权限模式。调用方在出错时负责 release。
func (s *chatSvc) buildRunRequest(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
	userMsg, assistantMsg *chat_entity.Message,
	forkAnchor string,
	compact bool,
	runner agentruntime.Runtime,
) (agentruntime.RunRequest, error) {
	cwd, err := sessionCwd(ctx, sess, be.DeviceFingerprint)
	if err != nil {
		return agentruntime.RunRequest{}, err
	}
	// 解析本轮执行侧配置（EffectiveLLMConfig v1 seam）：provider-default 在每轮准备时
	// 解析 Provider 当前默认模型；远端 backend 由 daemon 自家解析，desktop 不发本地结果。
	// 解析失败（配置损坏）阻止本轮，不静默降级。
	cfg, err := s.effectiveLLMForNonRemoteTurn(ctx, sess, be, prov)
	if err != nil {
		return agentruntime.RunRequest{}, err
	}
	// 项目的账号级同步标识随一轮过线：远端把它记进自己的会话行，日活跃统计据此
	// 按项目分组（那条通道只上行计数、不上行路径，服务端推不出来）。
	projectSyncID, err := projectsync.OfSession(ctx, sess)
	if err != nil {
		return agentruntime.RunRequest{}, err
	}
	turnCaps := turnCapabilities(runner, be)
	// 记忆快照按本轮选中的 runtime 判档,首个回合取下后各回合原样沿用(spec 2026-11-11 决策 11/12)。
	memorySnapshot, err := s.sessionMemorySnapshot(ctx, sess, a, MemoryTier(turnCaps, be.Type))
	if err != nil {
		return agentruntime.RunRequest{}, err
	}
	// 执行设备的 cli_path 覆盖写在交给 runtime 的副本上（见 withDeviceCLIOverlay）。
	runBackend, err := withDeviceCLIOverlay(ctx, effectiveBackendForSession(sess, be))
	if err != nil {
		return agentruntime.RunRequest{}, err
	}
	var pluginTurn TurnPluginResult
	if turnPluginProvider != nil {
		suppressUISkills := false
		if turnCaps.PluginSkillsRoute() != capability.PluginSkillsRouteNone {
			suppressUISkills = sessionSuppressesUISkills(ctx, sess, userMsg)
		}
		pluginTurn = buildTurnPlugins(ctx, TurnPluginInput{
			Agent:            a,
			Session:          sess,
			Capabilities:     turnCaps,
			SuppressUISkills: suppressUISkills,
		})
	}
	sysPrompt := agentruntime.AppendPromptSection(strings.Join(a.GetPrompt(), "\n"), memorySnapshot)
	if turnCaps.PluginSkillsRoute() == capability.PluginSkillsRouteSystemPrompt {
		sysPrompt = agentruntime.AppendPromptSection(sysPrompt, pluginTurn.SkillsPrompt)
	}
	mcpServers := appendTurnMCP(ctx, nil, a, sess.ID, turnCaps.Has(capability.CapMCPTools))
	if turnCaps.Has(capability.CapMCPTools) && len(pluginTurn.MCPServers) > 0 {
		mcpServers = append(mcpServers, pluginTurn.MCPServers...)
	}
	req := agentruntime.RunRequest{
		Backend:           runBackend,
		EngineProfileID:   sess.EngineProfileID,
		Provider:          prov,
		Effective:         cfg,
		AgentID:           a.ID,
		SessionID:         sess.ID,
		ConversationID:    sess.ConversationID,
		Cwd:               cwd,
		Title:             sess.Title,
		AgentSyncID:       a.SyncID,
		ProjectSyncID:     projectSyncID,
		SystemPrompt:      sysPrompt,
		ProviderSessionID: sess.ProviderSessionID,
		// 挂账修复(2026-08-11):本地没有可续的原生会话(regenerate 无锚点 / provider 会话
		// 失效恢复 / 首轮)时声明 freshSession,远端 daemon 据此不拿落库旧 id 续话。
		FreshSession:   strings.TrimSpace(sess.ProviderSessionID) == "",
		Compact:        compact,
		ForkAnchor:     forkAnchor,
		MCPServers:     mcpServers,
		EnabledPlugins: enabledPluginsForTurn(ctx, a, be.Type, runner.Capabilities().Has(capability.CapSkills)),
	}
	applySessionCLIModel(&req, sess)
	// 分支的首轮从**原对话**的 CLI 会话派生一个新会话(spec 2026-12-04「续聊」):
	// 请求指向源会话与分叉点,派生语义置位,而不是从空会话开始。待派生列只要还在就
	// 一直这么起轮 —— 首轮失败时它不清,下一次发送重新从源会话派,直到真的拿到
	// 一个新会话(见 turnRun.finalize 的认领)。builtin 分支没有源会话可派生(待派生
	// 列为空),直接用复制过来的历史,这里不动它。
	//
	// 重新生成 / 编辑落在还没派生的分支上时,forkAnchor 已经按源会话算成「被重写那一轮
	// 之前」(transcriptfork.BackendForkAnchor),派生点用它而不是分叉点。
	if sess.HasPendingFork() {
		req.ProviderSessionID = sess.PendingForkProviderSessionID
		if forkAnchor == "" {
			// 分叉时记下的位置按源会话此刻的状态重新定位(分叉之后原对话可能又聊了几轮)。
			anchor, err := transcriptfork.ResolvePendingForkAnchor(ctx, sess, be)
			if err != nil {
				return agentruntime.RunRequest{}, err
			}
			req.ForkAnchor = anchor
		}
		req.ForkSession = true
		req.FreshSession = false
	}
	if userMsg != nil {
		req.UserText = textOfMessage(userMsg)
		if bs, err := userMsg.GetBlocks(); err == nil {
			req.UserBlocks = bs
		}
		req.SurfaceReplies = transcript.UserMessageSurfaceReplies(userMsg.BlocksJSON)
	}
	if be.IsBuiltin() {
		// builtin 没有持久化 session — 把历史从 chat_messages 重建后透传。
		msgs, err := transcript_repo.Message().List(ctx, sess.ID)
		if err != nil {
			return agentruntime.RunRequest{}, err
		}
		history := make([]agentruntime.HistoryMessage, 0, len(msgs))
		for _, m := range msgs {
			if m.ID == assistantMsg.ID || (userMsg != nil && m.ID == userMsg.ID) {
				continue
			}
			bs, _ := m.GetBlocks()
			history = append(history, agentruntime.HistoryMessage{Role: m.Role, Blocks: bs})
		}
		req.History = history
	}
	if backendTargetsRemote(be) {
		// 远端 backend: daemon 自家有 ProviderLookup + Gateway,该自家解。
		// GatewayURL/Token 是 desktop 的 127.0.0.1，Provider 又含明文 APIKey，
		// 都不跨机器；wire 透传 effectiveProviderKey（会话 provider_key 优先，
		// 决策 9），daemon 按它从自己的配置解析；无会话 key 时回落 agent 绑定。
		req.LLMProviderKey = effectiveProviderKey(sess, be)
		req.Provider = nil
	} else if shouldSignChatGateway(be, prov) {
		// Claude Code local 需要 gateway token 给 PostToolUse hook；Codex local
		// 没有 hook，只有本轮存在 effective provider 时才该走 gateway（决策 6），
		// 否则会覆盖其原生 login 并误打到本地 gateway。
		//
		// 按 prov 路由而不是 be.LLMProviderKey：prov 是 turn 入口按会话 provider_key
		// 覆盖解析出来的那家（缺失/停用已回退过），也正是本轮 `--model` 用的那家 ——
		// 会话换了供应商，token 的上游随之改变，字符串不变（决策 3）。modelKey 与
		// effectiveLLMForNonRemoteTurn 同一口径（sessionModelKeyFor）：会话固定模型时带
		// ModelKey（fixed-model 路由到指定模型），provider-default 时为空串（Gateway
		// 每轮解析 Provider 当前默认，决策 9）。
		var err error
		if req.GatewayURL, req.GatewayToken, err = s.sessionGateway(ctx, sess, be, prov); err != nil {
			return agentruntime.RunRequest{}, err
		}
	}
	switch engine_profile_entity.BackendType(be.Type) {
	case engine_profile_entity.TypeClaudeCode:
		req.PermissionMode = ipc.NormalizeStoredPermissionMode(engine_profile_entity.TypeClaudeCode, sess.PermissionMode)
		// 原生记忆开关只存本机(决策 13):只管本机起的 Claude Code,远程设备上的不受它管。
		if !backendTargetsRemote(be) {
			req.DisableNativeAutoMemory = !app_settings_svc.AppSettings().ClaudeNativeMemoryEnabled(ctx)
		}
	case engine_profile_entity.TypeCodex:
		req.CollaborationMode = ipc.NormalizeStoredPermissionMode(engine_profile_entity.TypeCodex, sess.PermissionMode)
	case engine_profile_entity.TypeHermes:
		// 故意什么都不下发：Hermes 的权限/审批由它自己的 `serve` 配置决定，Agentre
		// 没有对应字段。历史也不经 RunRequest.History（那是 builtin 专用），它自带
		// provider 会话、由 ProviderSessionID 续话，因此这里保持空值是正确语义，
		// 不是遗漏。
	}
	return req, nil
}

// errTurnAbortedBeforeStream 表示这一轮在 runner.Run 返回之前就被用户点了停止。
// 它不是故障:调用方走 abortTurnBeforeStream 按 idle 收敛,而不是 failTurn。
var errTurnAbortedBeforeStream = errors.New("chat_svc: turn aborted before stream")

func (s *chatSvc) bindLocalPiAbort(
	ctx context.Context,
	sessionID int64,
	be *engine_profile_entity.Backend,
	runner agentruntime.Runtime,
) {
	if be == nil || !be.IsPiAgent() || backendTargetsRemote(be) || runner == nil {
		return
	}
	aborter, ok := runner.(agentruntime.Aborter)
	if !ok {
		return
	}
	raw, ok := s.activeCancels.Load(sessionID)
	if !ok {
		return
	}
	control, _ := raw.(*activeTurnControl)
	control.setGracefulAbort(aborter)
}

func (s *chatSvc) persistUserAnchor(
	ctx context.Context,
	userMsg *chat_entity.Message,
	anchor string,
	hardFailure bool,
) error {
	if userMsg == nil || strings.TrimSpace(anchor) == "" {
		return nil
	}
	userMsg.ForkAnchor = anchor
	if !hardFailure {
		_ = transcript_repo.Message().Update(ctx, userMsg)
		return nil
	}
	if err := transcript_repo.Message().Update(ctx, userMsg); err != nil {
		logger.Ctx(ctx).Warn("chat_svc.persistUserAnchor: message update failed, retrying",
			zap.Int64("sessionId", userMsg.SessionID),
			zap.Int64("messageId", userMsg.ID),
			zap.String("forkAnchor", userMsg.ForkAnchor),
			zap.Error(err))
		if retryErr := transcript_repo.Message().Update(ctx, userMsg); retryErr != nil {
			logger.Ctx(ctx).Error("chat_svc.persistUserAnchor: message update failed after retry",
				zap.Int64("sessionId", userMsg.SessionID),
				zap.Int64("messageId", userMsg.ID),
				zap.String("forkAnchor", userMsg.ForkAnchor),
				zap.Error(retryErr))
			return fmt.Errorf("persist user anchor: %w", retryErr)
		}
	}
	return nil
}

func (s *chatSvc) runTurn(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
	userMsg, assistantMsg *chat_entity.Message,
	stream string,
	forkAnchor string,
	compact bool,
	prepared *preparedTurnRun,
	extras turnExtras,
) {
	startedAt := time.Now()
	// compact 与自动接续不经 emitTurnStarted,在这里开轮(用户发起的轮已开过,幂等):
	// 这一轮的行已落库,此后的切换 notice 扣到它收口之后(见 peer_notice_hold.go)。
	// 正常收口早已在 finalize / failTurn / abortTurnBeforeStream 里关过,退出时再关一次
	// 是空操作;它兜的是 panic(调用方 gogo.WithIgnorePanic 吞掉后应用照常跑)—— 否则这
	// 一格永远开着,这条会话之后的切换 notice 一条都发不出去。
	if s.peerTurnOpened(sess.ID, stream) {
		// compact 不经 emitTurnStarted,开轮帧在这里补;用户发起的轮已在那边发过。
		s.publishPeerTurnStarted(sess.ID)
	}
	defer s.peerTurnSettled(context.WithoutCancel(ctx), sess.ID, stream)
	extras.seat.Restart(prepared != nil && prepared.engine != nil)

	if prepared == nil {
		var err error
		prepared, err = s.prepareTurnRun(ctx, sess, a, be, prov, userMsg, assistantMsg, forkAnchor, compact, false)
		if err != nil {
			s.abandonOwed(context.WithoutCancel(ctx), be, sess.ID, err)
			if errors.Is(err, errTurnAbortedBeforeStream) {
				s.abortTurnBeforeStreamWithOrigin(ctx, sess, a, userMsg, assistantMsg, stream, extras.eventOrigin)
				return
			}
			s.failTurnWithOrigin(ctx, sess, a, userMsg, assistantMsg, stream, err, extras.eventOrigin)
			return
		}
	}
	if extras.issueKickoff != "" {
		if ok, _ := CanBackendRunAgrctl(be); ok {
			prepared.req.SystemPrompt = appendIssueKickoff(prepared.req.SystemPrompt, extras.issueKickoff)
		}
	}
	defer prepared.releaseResources()
	t := &turnRun{
		svc:          s,
		sess:         sess,
		a:            a,
		be:           be,
		prov:         prov,
		userMsg:      userMsg,
		assistantMsg: assistantMsg,
		stream:       stream,
		compact:      compact,
		extras:       extras,
		runner:       prepared.runner,
		events:       prepared.events,
		result:       prepared.result,
		req:          prepared.req,
		engine:       prepared.engine,
		// 累加器在这一轮对工具审批可见(activeTurns.Store)之前就位:runner 已经起跑,
		// 审批卡可能在 attachRuntime 还没走完时就打进来,它要落进的正是这一只。
		acc: turn.New(),
	}
	defer t.markOver()
	// 远端执行:实时那一路是**预览帧**,它不在 prepared.events 上(那条流是本轮的
	// 转录来源),要另开一条通道接住并呈现,见 preview_stream.go。
	if prepared.previews != nil {
		t.previews = prepared.previews
	} else if _, isRemote := prepared.runner.(*remote.Runtime); isRemote {
		previews, unregister := s.registerPreviewStream(sess.ID)
		defer unregister()
		t.previews = previews
	}
	// 登记本 turn,供工具审批(BeginToolApproval)把审批卡落进这一轮的转录。stream 在
	// SteerConsumed 分段时不变(同 turn 一个流名),Store 一次即可;收尾时只清自己 ——
	// 自动接续在同一会话上递归跑下一轮,那一轮的登记不归这一层删。
	live, releaseLive := s.openLiveStream(sess.ID, stream, assistantMsg.ID)
	defer releaseLive()
	t.live = live
	s.activeTurns.Store(sess.ID, t)
	defer s.activeTurns.CompareAndDelete(sess.ID, t)
	defer s.dropLiveContextWindow(sess.ID)
	t.attachRuntime(ctx)
	defer t.releaseProcessHold()
	t.initSegment(startedAt)
	if t.engine != nil {
		t.userRow = durableUserRow{claimed: true, messageID: userMsg.ID, msg: userMsg}
	}
	t.consumeEvents(ctx)
	t.finalize(ctx)
}

func (s *chatSvc) persistProviderSessionID(ctx context.Context, sess *chat_entity.Session, providerSessionID, reason string) {
	sid := strings.TrimSpace(providerSessionID)
	if sess == nil || sid == "" || sid == sess.ProviderSessionID {
		return
	}
	sess.SetProviderSession(sid)
	if err := chat_repo.Session().Update(context.WithoutCancel(ctx), sess); err != nil {
		logger.Ctx(ctx).Warn("chat_svc: persist provider_session_id failed",
			zap.Int64("sessionId", sess.ID),
			zap.String("providerSessionID", sid),
			zap.String("reason", reason),
			zap.Error(err))
	}
}

func eventShowsProgressAfterError(ev agentruntime.Event) bool {
	switch ev.(type) {
	case agentruntime.TextDelta,
		agentruntime.ThinkingDelta,
		agentruntime.ToolCall,
		agentruntime.ToolResult,
		agentruntime.UserAskRequest,
		agentruntime.UserAskResolved,
		agentruntime.ToolPermissionRequest,
		agentruntime.ToolPermissionResolved,
		agentruntime.SubagentStarted,
		agentruntime.SubagentProgress,
		agentruntime.SubagentDone,
		agentruntime.SubagentModel,
		agentruntime.Retry,
		agentruntime.PlanUpdated,
		agentruntime.CompactBoundary,
		agentruntime.SteerConsumed:
		return true
	default:
		return false
	}
}

// shouldCheckpointAssistantAfterEvent 转调共用的那一份(transcript.ShouldCheckpointAfter):
// 「哪一帧之后 checkpoint」在两个宿主上必须是同一个判断,agentred 的 fanout 调的就是它。
func shouldCheckpointAssistantAfterEvent(ev agentruntime.Event) bool {
	return transcript.ShouldCheckpointAfter(ev)
}

// persistAutoContinueTurn 把 turn 结束时 DrainPending 取到的排队消息合并成一条
// user msg + 一条空 assistant msg，落 DB 并构造 StreamSteerConsumed 事件。
// 调用方负责 emit 事件并调 runTurn 跑下一轮。compact 为 true 时这一批是压缩命令:
// 与手动压缩同形,只落 assistant 那一行。
//
// previousAssistant 是刚收尾的 assistant（已 Update 过）；payload 里把它放在
// PreviousAssistantMessage —— 前端 applySteerConsumed 会把它定位到现有位置，
// 然后在它后面插入新的 user + assistant。
//
// stream 是沿用的流名;为空 = 前面没有可接的轮次,按新落的 assistant 行起名,payload 是会话级
// 流上的开轮事件。新的两行一落库,接续的这一轮就在跑(切换 notice 从此扣到它收口
// 之后);落库之后再失败时,调用方负责把它收掉。
//
// saved 在两行落库之后、发给对端之前调。
func (s *chatSvc) persistAutoContinueTurn(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	previousAssistant *chat_entity.Message,
	model string,
	stream string,
	pending []agentruntime.ConsumedSteer,
	compact bool,
	saved func(),
) (*chat_entity.Message, *chat_entity.Message, *ChatStreamEvent, error) {
	pending = s.withQueuedDetails(sess.ID, pending)
	var newUser *chat_entity.Message
	if !compact {
		var err error
		if newUser, err = s.deliveredUserMessage(sess, be, pending); err != nil {
			return nil, nil, nil, err
		}
	}
	newAssistant := &chat_entity.Message{
		SessionID:         sess.ID,
		DeviceFingerprint: be.DeviceFingerprint,
		Role:              "assistant",
		BlocksJSON:        "[]",
		Model:             model,
	}

	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		nextSeq, err := transcript_repo.Message().NextSeq(txCtx, sess.ID)
		if err != nil {
			return err
		}
		if newUser != nil {
			newUser.Seq = nextSeq
			if err := transcript_repo.Message().Create(txCtx, newUser); err != nil {
				return err
			}
			nextSeq++
		}
		newAssistant.Seq = nextSeq
		if err := transcript_repo.Message().Create(txCtx, newAssistant); err != nil {
			return err
		}
		sess.LastMessageAt = time.Now().UnixMilli()
		return chat_repo.Session().Update(txCtx, sess)
	}); err != nil {
		return nil, nil, nil, fmt.Errorf("persist auto-continue: %w", err)
	}
	saved()

	payload := &ChatStreamEvent{
		Kind:                     StreamSteerConsumed,
		QueuedIDs:                consumedSteerIDs(pending),
		PreviousAssistantMessage: chatMessageForEvent(sess, previousAssistant),
		AssistantMessage:         chatMessageForEvent(sess, newAssistant),
	}
	if stream == "" {
		stream = StreamName(sess.ID, newAssistant.ID)
		payload.Kind, payload.Stream, payload.PreviousAssistantMessage = StreamAutonomousStarted, stream, nil
	}
	s.peerTurnOpened(sess.ID, stream)
	if newUser == nil {
		return nil, newAssistant, payload, nil
	}

	// 接续轮插进来的 user 消息也在此刻取号,理由同 persistConsumedSteers。
	_, _ = s.publishPeerMessageFrames(ctx, sess.ID, newUser, true)

	userEvent, err := toChatMessage(newUser)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encode auto-continue user msg: %w", err)
	}
	userEvent.SessionID = sess.ID
	// R17: 合并多条残留 steers 成一条 user msg 时,取第一条非空来源(来源应一致;
	// 不一致时按先到者标,保持极简)。本机/未知保持空。
	for _, st := range pending {
		if st.SourcePeer != "" || st.SourceName != "" {
			userEvent.SourceDevice = st.SourcePeer
			userEvent.SourceDeviceName = st.SourceName
			break
		}
	}

	payload.UserMessages = []ChatMessage{userEvent}
	return newUser, newAssistant, payload, nil
}

// deliveredUserMessage 是 mergedSteerUserMessage 加上外部展示来源(取第一条非空的)。
func (s *chatSvc) deliveredUserMessage(
	sess *chat_entity.Session, be *engine_profile_entity.Backend, steers []agentruntime.ConsumedSteer,
) (*chat_entity.Message, error) {
	msg, err := mergedSteerUserMessage(sess, be, steers)
	if err != nil {
		return nil, err
	}
	var chosen *agentruntime.TurnOrigin
	for _, steer := range steers {
		if origin := s.queuedDisplayOrigin(sess.ID, steer.QueuedID); origin != nil && chosen == nil {
			chosen = origin
		}
	}
	return msg, persistUserOrigin(msg, chosen)
}

// mergedSteerUserMessage 把一批排队消息合并成一条还没落库的 user 消息,来源标识与注记各取第一条
// 非空的,各条带的 SurfaceReply 全部留下。
func mergedSteerUserMessage(
	sess *chat_entity.Session, be *engine_profile_entity.Backend, pending []agentruntime.ConsumedSteer,
) (*chat_entity.Message, error) {
	merged := agentruntime.ConsumedSteer{Text: joinSteerTexts(pending)}
	for _, st := range pending {
		merged.Blocks = append(merged.Blocks, steerAttachments(st)...)
		if merged.SourcePeer == "" {
			merged.SourcePeer, merged.SourceName = st.SourcePeer, st.SourceName
		}
		merged.SurfaceReplies = append(merged.SurfaceReplies, st.SurfaceReplies...)
		if merged.Note == "" {
			merged.Note = st.Note
		}
	}
	return steerUserMessage(sess, be, merged, nil)
}

// steerAttachments 交回一条排队消息里文字以外的内容块;文字以 Text 为准。
func steerAttachments(st agentruntime.ConsumedSteer) []blocks.ContentBlock {
	var out []blocks.ContentBlock
	for _, b := range st.Blocks {
		switch b.(type) {
		case blocks.TextBlock, *blocks.TextBlock:
		default:
			out = append(out, b)
		}
	}
	return out
}

// joinSteerTexts 把多条排队消息合并成一段（用 "\n\n" 分隔，模型常见的段落分隔
// 习惯；3 条以上也保持可读）。只有图片的不占段落。
func joinSteerTexts(steers []agentruntime.ConsumedSteer) string {
	texts := make([]string, 0, len(steers))
	for _, st := range steers {
		if st.Text != "" {
			texts = append(texts, st.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

func (s *chatSvc) persistConsumedSteers(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	current *chat_entity.Message,
	acc *turn.Accumulator,
	segmentStart time.Time,
	model string,
	steers []agentruntime.ConsumedSteer,
	turnCtx *turn.TurnContext,
) (*chat_entity.Message, *ChatStreamEvent, error) {
	steers = s.withQueuedDetails(sess.ID, nonEmptyConsumedSteers(steers))
	if len(steers) == 0 {
		return nil, nil, nil
	}

	// 收口这一段只写相对已落库版本变了的块。写集合在事务提交之后才提交:事务回滚时块行
	// 并没有落,下一次(轮末那一发)仍要交出它们。
	cp, err := prepareAssistantFinal(current, acc, acc.Finalize())
	if err != nil {
		return nil, nil, fmt.Errorf("persist consumed steer: %w", err)
	}
	current.DurationMs = int(time.Since(segmentStart).Milliseconds())
	current.FirstTokenMs = turnCtx.FirstTokenMs()
	turnCtx.PauseGeneration()
	current.TokensPerSec = turnCtx.TokensPerSec(current.CompletionTokens)

	var userMsgs []*chat_entity.Message
	nextAssistant := &chat_entity.Message{
		SessionID:         sess.ID,
		DeviceFingerprint: be.DeviceFingerprint,
		Role:              "assistant",
		BlocksJSON:        "[]",
		Model:             model,
	}

	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := upsertCheckpoint(txCtx, current, cp); err != nil {
			return err
		}
		nextSeq, err := transcript_repo.Message().NextSeq(txCtx, sess.ID)
		if err != nil {
			return err
		}
		if userMsgs, err = s.createSteerRows(txCtx, sess, be, nextSeq, steers); err != nil {
			return err
		}
		nextAssistant.Seq = nextSeq + len(userMsgs)
		if err := transcript_repo.Message().Create(txCtx, nextAssistant); err != nil {
			return err
		}
		sess.LastMessageAt = time.Now().UnixMilli()
		return chat_repo.Session().Update(txCtx, sess)
	}); err != nil {
		return nil, nil, fmt.Errorf("persist consumed steer: %w", err)
	}
	acc.CommitCheckpoint(cp)
	s.takeSteers(sess.ID, steers)

	// 分段落地:收口的 assistant 与插进来的 user 都已落库,按转录顺序依次取号 ——
	// 编号顺序就是补齐的重放顺序,晚一步取号的那条会排到整段之后。
	_, _ = s.publishPeerMessageFrames(ctx, sess.ID, current, true)
	for _, msg := range userMsgs {
		_, _ = s.publishPeerMessageFrames(ctx, sess.ID, msg, true)
	}

	return nextAssistant, &ChatStreamEvent{
		Kind:                     StreamSteerConsumed,
		QueuedIDs:                consumedSteerIDs(steers),
		PreviousAssistantMessage: chatMessageForEvent(sess, current),
		UserMessages:             chatMessagesForEvent(sess, userMsgs),
		AssistantMessage:         chatMessageForEvent(sess, nextAssistant),
	}, nil
}

func nonEmptyConsumedSteers(steers []agentruntime.ConsumedSteer) []agentruntime.ConsumedSteer {
	if len(steers) == 0 {
		return nil
	}
	out := make([]agentruntime.ConsumedSteer, 0, len(steers))
	for _, steer := range steers {
		if steer.Text == "" && len(steer.Blocks) == 0 {
			continue
		}
		out = append(out, steer)
	}
	return out
}

func consumedSteerIDs(steers []agentruntime.ConsumedSteer) []string {
	ids := make([]string, 0, len(steers))
	for _, steer := range steers {
		if steer.QueuedID != "" {
			ids = append(ids, steer.QueuedID)
		}
	}
	return ids
}

func chatMessageForEvent(sess *chat_entity.Session, msg *chat_entity.Message) *ChatMessage {
	if msg == nil {
		return nil
	}
	final, err := toChatMessage(msg)
	if err != nil {
		return nil
	}
	if sess != nil {
		final.SessionID = sess.ID
	}
	return &final
}

type trylockMutex struct{ mu sync.Mutex }

// mentionXMLRe 匹配 @ 提及序列化进消息正文的 XML 标签,捕获其可读 label。
var mentionXMLRe = regexp.MustCompile(`<(agent|project|device)\b[^>]*>([\s\S]*?)</(?:agent|project|device)>`)

// ── helpers ──────────────────────────────────────────────────────────────────

// ── RemoteRuntime cache (Pool-backed) ────────────────────────────────────────
//
// 缓存本体已迁到 chat_svc/remotepool,接线见 remote_pool.go;这里只留 selectRunner ——
// 「本地注册表还是远端租约」这条分叉是 turn 侧的选择,不属于池。

// selectRunner 选取本地 / 远端 runner 并把它包装成统一接口。
//
//   - be.IsLocal() → agentruntime.RuntimeFor 注册表里的全局 runner;
//   - be.IsRemote() → borrowRemoteRuntime 拿/起 device-shared 的 *remote.Runtime。
//
// 同一 sessionID 多次调用对远端 cache 是 idempotent (set 语义),Steer / Abort /
// SetPermissionMode 这些 mid-turn 操作可以放心调,不会把 refcount 拉高。
// 调用方无需(也禁止)调 releaseRemoteRuntime —— 释放由 runTurn 的 defer 统一负责。
// 在 Stop / Enqueue / SetPermissionMode 这些 mid-turn 操作里 defer release 会
// 导致提前 release lease,把后续 turn 弄炸。
func (s *chatSvc) selectRunner(ctx context.Context, be *engine_profile_entity.Backend, sessionID int64) (agentruntime.Runtime, error) {
	if be == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	// 指向本机的档（DeviceID == 本机指纹）就是本地 CLI / 内置 runtime，不走远端
	// borrow——R14 把自己排到第一之后，派发到「自己」必须在本机跑起来。
	if !backendTargetsRemote(be) {
		r := agentruntime.RuntimeFor(engine_profile_entity.BackendType(be.Type))
		if r == nil {
			return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
		}
		return r, nil
	}
	return s.borrowRemoteRuntime(ctx, be, sessionID)
}

// probeRunner 取 runner 只为看它能不能用、有什么能力，不起轮：远端占一个不属于任何会话的引用，
// 不碰会话行，用完即还。err 为
// nil 时调用方用完必须调 release。
func (s *chatSvc) probeRunner(
	ctx context.Context, be *engine_profile_entity.Backend,
) (agentruntime.Runtime, func(), error) {
	if backendTargetsRemote(be) {
		return s.holdRemoteRuntime(ctx, be)
	}
	runner, err := s.selectRunner(ctx, be, 0)
	return runner, func() {}, err
}
