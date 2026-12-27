// Package wire 定义 agentre ↔ agentred RPC 协议的参数 / 结果 / 通知帧。
// daemon handlers 和 client *remote.Runtime 共享同一组类型,避免两边手抄 Protobuf shape 时漂移。
//
// 命名约定:
//   - 与 agentruntime.Runtime + 子接口一一对应的方法都在 "runtime.*" 命名空间下。
//     不属于「跑一轮」的方法另开自己的命名空间(如 "skills.*" 是这台机器上装了
//     什么技能包,与任何一轮执行无关),免得 runtime.* 变成一个什么都往里塞的箩筐。
//   - 字段名一律 lowerCamelCase。
//   - 错误码 -32010..-32014 是 agentruntime 标准 sentinel 的稳定 wire 值;
//     ToRPCError / FromRPCError 双向翻译,让 errors.Is(err, agentruntime.ErrXxx)
//     在客户端继续工作。数值本身与那张全族段位表都住在共享 module 的
//     pkg/wire/rpcerror,本包只留别名。
package wire

import (
	"encoding/json"
	"errors"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/turnstate"
)

// ── RPC method names ────────────────────────────────────────────────────────

// Method 常量是 daemon registry.Register 与客户端 c.Call 的唯一来源。
const (
	MethodCapabilities       = "runtime.capabilities"
	MethodRun                = "runtime.run"
	MethodSteer              = "runtime.steer"
	MethodCancelSteer        = "runtime.cancelSteer"
	MethodAbort              = "runtime.abort"
	MethodStopBackgroundTask = "runtime.stopBackgroundTask"
	MethodSetPermissionMode  = "runtime.setPermissionMode"
	MethodSetCLIModel        = "runtime.setCLIModel"
	MethodSetSessionCLIModel = "runtime.setSessionCLIModel"
	// MethodRenameSession / MethodGenerateSessionTitle 交给会话仍活着的 CLI 进程:改它的
	// 会话名、请它起一个短标题。
	MethodRenameSession        = "runtime.renameSession"
	MethodGenerateSessionTitle = "runtime.generateSessionTitle"
	MethodSetModelTarget       = "runtime.setModelTarget"
	// MethodSetSessionReasoningEffort 改这条会话钉的思考力度,与 setModelTarget 同族:
	// 都是「改这条会话下一轮的 spawn 参数」,不影响正在跑的那一轮。
	MethodSetSessionReasoningEffort = "runtime.setSessionReasoningEffort"
	MethodSubmitAnswer              = "runtime.submitAnswer"
	MethodSubmitToolPermission      = "runtime.submitToolPermission"
	MethodGetGoal                   = "runtime.goal.get"
	MethodSetGoal                   = "runtime.goal.set"
	MethodClearGoal                 = "runtime.goal.clear"

	// MethodToolApprovalAnswer 答一张挂起的 tool_approval 卡(agent 内置写工具的审批:
	// org / ctl / hook …),按 (对话, requestId) 指代,对所有 toolKey 通用。它与
	// submitToolPermission 不是一回事:那一条答 CLI 自己发起的权限请求,这一条答宿主上
	// 工具服务挂起的写操作。不在 runtime.* 下,因为挂起它的不是 runtime。
	MethodToolApprovalAnswer = "toolApproval.answer"

	// 断连重连的补齐族。客户端重连后的三步是 list → attach → pull(→ pendingWaiters),
	// 每一步都限定在调用方自己的对端范围内(R16),对端身份取自那条连接的鉴权状态,
	// 不由参数携带 —— 参数里的对端标识等于让任何已配对设备点名读别人的会话。
	MethodSessionList = "runtime.session.list"
	// MethodSessionCounts 只问三个数:这台机器上有多少条、多少条正在跑、多少条在等
	// 用户。它与 list 分开,是因为调用方(设备卡片)要的从来不是清单 —— 拿 list 数出
	// 这三个数,就得先把整台机器的摘要搬过线。
	MethodSessionCounts         = "runtime.session.counts"
	MethodSessionPull           = "runtime.session.pull"
	MethodSessionPendingWaiters = "runtime.session.pendingWaiters"
	// MethodSessionAttach 是**显式接管**:客户端声明「这条会话此后由我消费」,daemon
	// 受理后才把该会话的通知推送目标改到这条连接上。
	//
	// 它必须独立存在,不能并进 list / pull:list 只是看一眼有哪些会话(看一眼不该改变
	// 任何东西),pull 是只读补齐(它在补齐**完成前**就改推送目标才对,不然补齐期间的
	// 实时通知会只落库不推送)。今天 daemon 侧的认领是隐式的 —— 任何被受理的 runtime.*
	// 都会把流指向发起它的那条连接,哪怕那条连接根本不打算消费它。补齐族不走这条隐式
	// 路径,所以重连的客户端需要一个不含副作用的入口明说这件事。
	MethodSessionAttach = "runtime.session.attach"

	// MethodSessionDelete 删掉这一端上的那条会话:agentred 上是会话行与它的整段通知
	// 日志,桌面端上是**那台电脑自己那条对话本体**。两种端一视同仁地受理它 —— 会话
	// 在哪台机器上执行,删除就在哪台机器上生效。
	//
	MethodSessionDelete = "runtime.session.delete"

	// MethodSkillsCatalog 列出**这台机器上**某一类运行时的技能目录:已装包(含全局
	// 启用态)并上 agentre 的推荐包,逐行标注这个成员授权了没有。它替掉浏览器控制台里
	// 「手打 skill id」——浏览器此前没有任何办法知道那台机器上到底装了什么。
	//
	// 它**不在** runtime.* 下:技能装在机器上,与任何一轮执行无关,问它不需要、也不该
	// 需要一条会话。
	//
	// 授权集由**调用方随请求带上**(SkillCatalogParams.Authorized),而不是执行端自己去
	// 查:技能授权是成员的设置,存在组织架构库里,agentred 上没有那个库 —— 让它猜等于
	// 让它拿别的成员的、或者干脆拿空授权来答。谁掌握这份授权谁就得说出来。
	MethodSkillsCatalog = "skills.catalog"

	// MethodSkillsCommands 列出**这台机器上**某一类运行时此刻叫得动的 skill 命令。
	//
	// 它与 skills.catalog 是两件事,不是同一件事的两种粒度:catalog 答的是**可配置的
	// plugin 包**(组织架构页拿它画那张授权表),commands 答的是**输入框里打得出来的
	// 名字** —— 后者除了包里的 skill,还含 CLI 自己解析的 user / project / system
	// skill(`~/.claude/skills`、`<cwd>/.claude/skills`)。那一半不是包、配不了、也不
	// 该出现在授权表里,但它恰恰是日常打得最多的那一半。
	//
	// 少了这个方法,远端档的 skill 命令就只剩包里那一半:桌面端对远端档如此(它的
	// 本机发现器看不到对面机器上的目录),浏览器控制台更是一条都列不出。
	//
	// 授权集同样由调用方带上,理由与 skills.catalog 逐字相同(组织架构库不在执行端)。
	// Cwd 也由调用方带:项目级 skill 要靠它才解析得出,而「这一轮在哪个目录跑」是
	// 会话的事实,执行端不该去猜。
	MethodSkillsCommands = "skills.commands"

	// MethodProjectSetLocalPath / MethodProjectClearLocalPath 配置**这台机器上**某个
	// 项目的本机路径（规格 agentre-server 2026-08-21「桌面端的项目路径也能从 web 配」）。
	//
	// 它们同样**不在** runtime.* 下,理由与 skills.catalog 同一条:项目落在机器上,
	// 与任何一轮执行无关。
	//
	// **为什么必须由这台机器自己写**:桌面端的本机路径不参与同步,只按 30 秒内容指纹
	// 单向上报给 server(整份快照替换)。server 往那份快照里直写一行,这台机器下一次
	// 上报就把它冲掉——所以浏览器要改它,只能经中转喊到这里来。agentred 不同,它的
	// 路径是账号级同步对象,server 直写即可,那条路不经过这两个方法。
	//
	// 项目按**同步标识**指代,不按本地自增 id:后者是各端私有的,而载荷里不出现任何
	// 一端的本地 id 是同步协议本来就写死的边界(见 internal/pkg/syncwire 包注释)。
	MethodProjectSetLocalPath   = "project.setLocalPath"
	MethodProjectClearLocalPath = "project.clearLocalPath"

	// daemon → client 通知。
	NotifyEvent         = "runtime.event"
	NotifyRunResultDone = "runtime.runResultDone"

	// NotifyTurnStarted 是「客户端要的这一轮开始了」。
	//
	// 自主续轮那一路一直有开始通知,客户端发起的这一路此前没有,而缺的这一半是看得
	// 见的:不是自己发起这一轮的订阅者 —— 账号镜像、第二台桌面端、手机 —— 无从知道
	// 这条会话回到了 running。它只看得到轮次**结束**(NotifyRunResultDone),于是整轮
	// 里都把这条对话显示成闲着,等它跑完了才承认它刚才忙过。
	NotifyTurnStarted = "runtime.turnStarted"

	// NotifyBackgroundWork 报一条会话主对话之外还在跑的工作,每次都是完整的当前值。它是
	// 实时状态而不是转录:不带 seq,也不随补齐重放。
	NotifyBackgroundWork = "runtime.backgroundWork"

	// NotifyMessageQueue 报一条会话此刻排队中与未发送的消息,每次都是完整的一份。与后台工作
	// 一样是实时状态:不带 seq,不落库,不随补齐重放;里面有用户写的正文,不进日志。
	NotifyMessageQueue = "runtime.messageQueue"

	// NotifySessionHint 转发 CLI 在轮次之间报出的提示(下一句输入预测、会话改名)。与后台工作
	// 一样是实时状态:不带 seq,不随补齐重放,丢了就丢了。
	NotifySessionHint = "runtime.sessionHint"

	// MethodMCPProxy 是 daemon → client 的反向请求(request/response):daemon 上的 CLI
	// 子进程访问内置工具 MCP(org/subagent/group/workflow)时,这些 /mcp/* handler 的真身
	// 在 desktop。daemon 把 CLI 打到本地的 HTTP 请求原样隧道回 desktop 执行,应答原路返回,
	// 修「remote 不支持内置工具(URL 是 desktop 的 127.0.0.1)」。鉴权靠 Header 里 desktop
	// 轮起手时签的 MCP token(随 RunRequest.MCPServers 下发),在 desktop 侧校验。
	MethodMCPProxy = "runtime.mcpProxy"

	// 自主续轮(AutonomousTurnSource):backend 自发跑的一轮,daemon 转发给 client。
	// 一轮 = Started → Event* → Done(同一 sessionID,串行,无重叠);Event 复用
	// EventFrame、Done 复用 RunResultDoneFrame,只是走各自的 notify 方法区分归属
	// (普通 Run 流 vs 自主续轮流),sessionID 仍负责会话路由。
	NotifyAutonomousTurnStarted = "runtime.autonomousTurn.started"
	NotifyAutonomousTurnEvent   = "runtime.autonomousTurn.event"
	NotifyAutonomousTurnDone    = "runtime.autonomousTurn.done"
)

// ── Error codes ─────────────────────────────────────────────────────────────

const (
	ErrCodeNoActiveTurn    = rpcerror.CodeRuntimeNoActiveTurn
	ErrCodeSteerNotFound   = rpcerror.CodeRuntimeSteerNotFound
	ErrCodeUnsupported     = rpcerror.CodeRuntimeUnsupported
	ErrCodeAborted         = rpcerror.CodeRuntimeAborted
	ErrCodeSessionNotFound = rpcerror.CodeRuntimeSessionNotFound
	// ErrCodeSessionRunning:会话正在跑一轮,runtime.run 被拒(见 ErrSessionRunning)。
	ErrCodeSessionRunning = rpcerror.CodeRuntimeSessionRunning
	// ErrCodeEngineProfileUnavailable:只点名引擎配置的请求在这台设备上解不出它
	// (见 ErrEngineProfileUnavailable)。执行端拒绝这一轮,不按默认设置跑。
	ErrCodeEngineProfileUnavailable = rpcerror.CodeRuntimeEngineProfileUnavailable
	// ErrCodeSessionProcessNotOwned:要结束的进程已不属于这条会话(见 agentruntime.ErrSessionProcessNotOwned)。
	ErrCodeSessionProcessNotOwned = rpcerror.CodeSessionProcessNotOwned
	// ErrCodePeerExecutionUnavailable:会话钉住的执行目标(agentred)当前不可用。
	//
	// 与上面五个不同,它**不进 SentinelFromCode**:那张表翻的是 daemon 回给
	// remote 客户端的 agentruntime sentinel,而这一条是桌面端 peer 回给浏览器的,
	// 两条链路不同。放这里的唯一理由是让它跟着 wire 一起生成给 TS ——
	// 浏览器要靠它把「执行目标不可用」(停用写入 + 状态横幅)与普通拒绝区分开,
	// 此前是在 agentre-server 里手抄的一个魔数,改了这边不会有任何地方变红。
	//
	// 应答里同时带类型化 data(accepted / historyAvailable / executionUnavailable)。
	ErrCodePeerExecutionUnavailable = rpcerror.CodeRuntimePeerExecutionUnavailable
	// ErrCodeOutcomeUnknown:桌面端转交的插话、改送达方式、撤回或领取没有等到 agentred 的应答,不知道
	// 那边收没收到。与上一条同理不进 SentinelFromCode。
	ErrCodeOutcomeUnknown = rpcerror.CodeRuntimeOutcomeUnknown

	// project.* 的三个码。段位由 pkg/wire/rpcerror 统一划,那里的守卫扫得到全部
	// 方法族 —— 同一条连接上跑着好几个族,码段重叠会让客户端把别人的失败认成自己的。
	//
	// ErrCodeProjectNotSynced:这台机器上没有这个同步标识的项目。它与「写失败了」
	// **必须分得开**——项目可以先在 web 上建出来,那一刻目标机器可能还没拉到这一行,
	// 等一会儿就好;折进通用失败会让用户去查权限和磁盘。
	ErrCodeProjectNotSynced    = rpcerror.CodeProjectNotSynced
	ErrCodeProjectInvalidPath  = rpcerror.CodeProjectInvalidPath
	ErrCodeProjectPathNotFound = rpcerror.CodeProjectPathNotFound
)

// ErrSessionRunning 是「这条会话正在跑一轮」:agentred 拒绝在它上面再开一轮
// (runtime.run),任何对端来都一样。它是这条协议自己的 sentinel,不对应任何
// agentruntime 的错误 —— 「一条会话同时只有一轮」是执行端对所有对端的承诺,本机
// runtime 那一层没有这个概念。要往当前这一轮里加话走 runtime.steer。
var ErrSessionRunning = errors.New("runtime: conversation is running a turn")

// ErrEngineProfileUnavailable 是「这台设备上没有这一轮要的引擎配置」:请求只点名了
// 配置(同步身份 + 运行时类型),而设备这一侧既没有当前账号快照里的那一份,也没有一条
// 已钉住它的会话所保留的最后副本。执行端必须拒绝这一轮,绝不能退回运行时自己的默认
// 设置 —— 那会把一份只读的 Codex 会话放宽成 CLI 配置里的 workspace-write。
var ErrEngineProfileUnavailable = errors.New("runtime: engine profile is unavailable on this device")

// ToRPCError 把 agentruntime 的 sentinel 包成 *rpcerror.Error,daemon 端返回。
// 非 sentinel 错误返 nil,调用方应自己包装(ErrInternal 之类)。
func ToRPCError(err error) *rpcerror.Error {
	if code, ok := CodeForSentinel(err); ok {
		return &rpcerror.Error{Code: int32(code), Message: err.Error()}
	}
	return nil
}

// FromRPCError 反向把 *rpcerror.Error 翻成对应的 agentruntime sentinel。
// 未知 code 返原 err。
func FromRPCError(err error) error {
	var rpcErr *rpcerror.Error
	if !errors.As(err, &rpcErr) {
		return err
	}
	if sent := SentinelFromCode(int(rpcErr.Code)); sent != nil {
		return sent
	}
	return err
}

// SentinelFromCode 把 wire error code 直接翻成 agentruntime sentinel,无匹配
// 返 nil。客户端只拿到 (code, message) 二元组(走 RunResultDoneFrame 而非
// *rpcerror.Error)时调它,免去人工合成 *rpcerror.Error 再走 FromRPCError
// 的绕远路。
func SentinelFromCode(code int) error {
	switch code {
	case ErrCodeNoActiveTurn:
		return agentruntime.ErrNoActiveTurn
	case ErrCodeSteerNotFound:
		return agentruntime.ErrSteerNotFound
	case ErrCodeUnsupported:
		return agentruntime.ErrUnsupported
	case ErrCodeAborted:
		return agentruntime.ErrAborted
	case ErrCodeSessionNotFound:
		return agentruntime.ErrSessionNotFound
	case ErrCodeSessionProcessNotOwned:
		return agentruntime.ErrSessionProcessNotOwned
	case ErrCodeSessionRunning:
		return ErrSessionRunning
	case ErrCodeEngineProfileUnavailable:
		return ErrEngineProfileUnavailable
	}
	return nil
}

// CodeForSentinel 把 agentruntime sentinel 翻成 wire error code;非 sentinel
// 返 (0, false)。ToRPCError 的核心,也方便 daemon 端调用方按需自己组帧。
func CodeForSentinel(err error) (int, bool) {
	switch {
	case errors.Is(err, agentruntime.ErrNoActiveTurn):
		return ErrCodeNoActiveTurn, true
	case errors.Is(err, agentruntime.ErrSteerNotFound):
		return ErrCodeSteerNotFound, true
	case errors.Is(err, agentruntime.ErrUnsupported):
		return ErrCodeUnsupported, true
	case errors.Is(err, agentruntime.ErrAborted):
		return ErrCodeAborted, true
	case errors.Is(err, agentruntime.ErrSessionNotFound):
		return ErrCodeSessionNotFound, true
	case errors.Is(err, agentruntime.ErrSessionProcessNotOwned):
		return ErrCodeSessionProcessNotOwned, true
	case errors.Is(err, ErrSessionRunning):
		return ErrCodeSessionRunning, true
	case errors.Is(err, ErrEngineProfileUnavailable):
		return ErrCodeEngineProfileUnavailable, true
	}
	return 0, false
}

// ── RPC types ───────────────────────────────────────────────────────────────

// ModelSummary describes a single model configured for a daemon provider.
// Non-sensitive：只含稳定 key / 实际 model id / 展示名 / 启用态，绝不含凭证。
type ModelSummary struct {
	Key     string `json:"key"`
	ModelID string `json:"modelId"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
}

// ProviderSummary describes a single LLM provider configured in the daemon
// state. Returned by health.ping so desktop watcher can render sync status.
// 只含非敏感字段：Provider/Model 的稳定 key + 展示名 + 实际 model id；
// APIKey / BaseURL 永不进这条目录（凭证执行侧本地化）。
type ProviderSummary struct {
	Key             string         `json:"key"`
	Name            string         `json:"name"`
	Type            string         `json:"type"`
	DefaultModelKey string         `json:"defaultModelKey,omitempty"`
	Models          []ModelSummary `json:"models,omitempty"`
}

// OK 大部分 mutating 方法不需要返回值,统一返这个空 struct 表示成功。
// 是「成功无 payload」。
type OK struct{}

// PeerSessionControlResult reports that another endpoint won the race to answer
// a pending ask or tool permission. The zero value means this answer was the
// one that took effect.
type PeerSessionControlResult struct {
	AlreadyHandled bool `json:"alreadyHandled,omitempty"`
}

type GoalParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	AgentID         int64              `json:"agentId,omitempty"`
	// AgentSyncID 与 RunParams.AgentSyncID 同形同义：对端在 cwd 为空时按它命名兜底
	// 工作目录。有它就不发 AgentID —— 那是发起端的本地自增主键，跨机会撞号。
	AgentSyncID       string          `json:"agentSyncId,omitempty"`
	ProviderSessionID string          `json:"providerSessionId"`
	Backend           json.RawMessage `json:"backend,omitempty"`
	Cwd               string          `json:"cwd,omitempty"`
	Objective         *string         `json:"objective,omitempty"`
	Status            *string         `json:"status,omitempty"`
	TokenBudget       *int            `json:"tokenBudget,omitempty"`
	// LLMProviderKey / LLMModelKey 与 RunParams 同形（决策 11）：goal 与 turn 共用
	// 同一个 CLI 会话池，两边解析不一致会让启动期比对键反复翻转。daemon 按这组
	// key 从自家目录解析，wire 永不携带 APIKey / BaseURL / Provider 行正文。
	LLMProviderKey string `json:"llmProviderKey,omitempty"`
	LLMModelKey    string `json:"llmModelKey,omitempty"`
}

type GoalResult struct {
	Goal *agentruntime.Goal `json:"goal,omitempty"`
}

type GoalClearResult struct {
	Cleared bool `json:"cleared"`
}

// CapabilitiesParams 按 BackendType 查 daemon 端 runtime 的能力矩阵。
type CapabilitiesParams struct {
	BackendType string `json:"backendType"`
	// ConversationID 非空时 CapabilitiesResult.Delivery 按这条会话答;执行端此刻不认识它,
	// 就按这个后端通常的情况答。
	ConversationID string `json:"conversationId,omitempty"`
}

// CapabilitiesResult 直接透传 capability.Capabilities — 含 Set 映射 + PermissionModeMeta。
type CapabilitiesResult struct {
	Capabilities capability.Capabilities `json:"capabilities"`
	// Delivery 是运行中发的消息能用哪些送达方式。
	Delivery agentruntime.DeliveryProfile `json:"delivery"`
}

// HistoryMessageWire 是 agentruntime.HistoryMessage 的 wire 镜像。blocks 字段
// 走 blocks.StoredBlock(已经是 discriminated envelope)。
type HistoryMessageWire struct {
	Role   string               `json:"role"`
	Blocks []blocks.StoredBlock `json:"blocks,omitempty"`
}

// RunParams 是 runtime.run 的请求体。镜像 agentruntime.RunRequest 跨进程需要的
// 字段子集。Backend 用 json.RawMessage 透传,避免 wire 层硬依赖 entity 内部结构。
//
// 故意没有 Provider / GatewayURL / GatewayToken:
//   - Provider 含明文 APIKey,desktop 不该每个 turn 越线漂移到远端 daemon;
//   - GatewayURL/Token 来自 desktop 本机 127.0.0.1,在 daemon 主机上根本拨不到。
//
// daemon 端 handlers/runtime.go 在 Run 入口处自己用 ProviderLookup + 自家
// Gateway 解出这三者,desktop 端 chat_svc.runTurn 检 be.IsRemote() 后也不再填。
type RunParams struct {
	Backend        json.RawMessage `json:"backend"`
	AgentID        int64           `json:"agentId"`
	ConversationID string          `json:"conversationId"`
	// PeerFingerprint 点名这一轮要落在**哪个对端**名下的那条会话上(R9)。会话键是
	// (发起端指纹, 会话 id),而清单(SessionSummary.PeerFingerprint)是客户端学 origin
	// 的唯一来源;省略 = 调用方自己的对端,与控制族(attach / pull / abort / submit)
	// 同一条 ResolveSessionPeer 约定 —— 点名别人的 origin 是账号级能力,配对身份点名
	// 一律被拒。不点名地给别人的会话开新一轮,会在调用方名下另建一条同号会话:上下文
	// (决策 8 的 provider_session_id)续不上,事件也落到另一条会话的转录里,发起端与
	// 它的其余订阅者一条都收不到(R6 / R18 的前提)。
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	Cwd             string             `json:"cwd,omitempty"`
	// Title 是该会话此刻的标题(R7)。桌面端每轮携带当前值,daemon 幂等覆盖;调用方
	// 不带这一格时保持空串。改名后最多滞后一轮生效。
	Title string `json:"title,omitempty"`
	// AgentSyncID 是该会话所属 Agent 的账号级同步标识(块 1,决策 3 的 ULID,不是本地
	// 自增 agent_id)。会话列表按它解析 Agent 名与头像(R5)。
	AgentSyncID string `json:"agentSyncId,omitempty"`
	// ProjectSyncID 是该会话所属项目的账号级同步标识。它与 AgentSyncID 同批携带、
	// 由 daemon 幂等覆盖。
	//
	// 之所以要发起端报而不是让服务端从 cwd 推:日活跃统计按项目分组,而那条通道只
	// 上行计数、不上行任何路径 —— 推不出来。空串 = 这一轮不属于任何项目,不是
	// 「未知待推导」。
	ProjectSyncID     string `json:"projectSyncId,omitempty"`
	SystemPrompt      string `json:"systemPrompt,omitempty"`
	ProviderSessionID string `json:"providerSessionId,omitempty"`
	// FreshSession 声明这一轮**必须起全新会话**:即使 daemon 在自家落库里存了这条会话
	// 的 provider_session_id,也不许续(挂账修复,2026-08-11)。决策 8 之后「空
	// ProviderSessionID」的语义被重载成「用落库那份续话」,而 regenerate 与 provider 会话
	// 失效恢复这两条路径的空字段本意是「全新」—— 两者在 wire 上不可区分,daemon 拿旧 id
	// 顶掉:regenerate 退化成续旧上下文、gone 恢复永远撞同一个失效 id。本字段是那个
	// 「全新」意图的显式出口。三种取值:ProviderSessionID 非空 = resume;空 +
	// FreshSession=false(缺省)= 决策 8 续话(daemon 续落库那份);空 + FreshSession=true
	// = 全新,忽略落库。浏览器续话不置它;桌面端在本地 sess.ProviderSessionID 为空时置它。
	FreshSession bool                 `json:"freshSession,omitempty"`
	UserText     string               `json:"userText,omitempty"`
	UserBlocks   []blocks.StoredBlock `json:"userBlocks,omitempty"`
	History      []HistoryMessageWire `json:"history,omitempty"`
	Compact      bool                 `json:"compact,omitempty"`
	ForkAnchor   string               `json:"forkAnchor,omitempty"`
	// ForkSession = true 时这一轮从 ProviderSessionID 派生出一个**新的 provider 会话**，
	// 原会话不得被改写（与 agentruntime.RunRequest.ForkSession 同一语义）：ProviderSessionID
	// 在这一轮是**来源**会话，ForkAnchor 是分叉点，空 = 整段。只在分支对话的首轮置位；
	// 忽略这一格的执行端会把这一轮续写进原会话，所以协议版本随之抬升。
	ForkSession       bool   `json:"forkSession,omitempty"`
	PermissionMode    string `json:"permissionMode,omitempty"`
	CollaborationMode string `json:"collaborationMode,omitempty"`
	// MCPServers 注入给 runtime 的 MCP tool server（org/subagent/hook 工具等）。漏传会让
	// 远程后端的 launch-time MCP 注入失效，故必须随 wire 过线。
	MCPServers []agentruntime.MCPServerSpec `json:"mcpServers,omitempty"`
	// EnabledPlugins 注入给 runtime 的 per-agent plugin/skill-pack 覆盖。漏传会让
	// 远程 CapSkills 后端展示可配置但实际继承全局配置。
	EnabledPlugins map[string]bool `json:"enabledPlugins,omitempty"`
	// LLMProviderKey 是 desktop 端关联的 provider stable key（UUID）。
	// daemon 用它做 ProviderLookup（FindByKey），不需要 desktop 越线传 APIKey。
	// 决策 9 后它携带 effectiveProviderKey（会话 provider_key 优先），daemon 自解。
	LLMProviderKey string `json:"llmProviderKey,omitempty"`
	// LLMModelKey 是执行侧目标的稳定 ModelKey（决策 11）：空 = provider-default
	// （daemon 解析该 Provider 当前默认模型），非空 = fixed-model（daemon 精确解析
	// 该模型，缺失或停用一律严格拒绝，绝不静默降级为默认模型）。
	LLMModelKey string `json:"llmModelKey,omitempty"`
	// ContextWindow 是桌面端给这一轮的供应商模型解析出的上下文窗口（用户填的，否则取自桌面端
	// 当前的模型资料）。执行端以它为准，用量条的上限与 CLI 自动压缩用的才是同一个数。0 = 没有
	// 绑供应商、桌面端不知道、或不是桌面端发起，由执行端照同一规则用自己的资料解析。
	ContextWindow int `json:"contextWindow,omitempty"`
	// ReasoningEffort 是本轮的**有效**思考力度(会话覆盖 > 后端配置,由发起端的那一个
	// 边界函数合成),与 LLMProviderKey / LLMModelKey 同形单列过线。
	//
	// 它不塞进 Backend 负载:浏览器端派发时送出的负载只有一个 {type} 空壳,力度在那条
	// 路径上恒为空(spec 2026-09-01 决策 4)。
	//
	// 空串在这里是「调用方什么都没说」,**不是**「用户选了默认档」:执行侧取值时
	// run 参数非空优先、为空回落 backend 负载里的力度(硬不变量 6)。留空的是没有会话级
	// 覆盖的轮次,以及尚未接线该字段的浏览器派发。会话真的改回「跟随后端配置」时,
	// 发起端合成出来的仍是后端配置那个值,两者不冲突。
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// CLIModelMode/CLIModel 原样承载会话三态；空值表示跟随 Agent，不补后端默认。
	CLIModelMode string `json:"cliModelMode,omitempty"`
	CLIModel     string `json:"cliModel,omitempty"`
	// SourceDevice / SourceDeviceName 是「开新一轮」发起方的设备身份（R18/R19）。
	// 浏览器**每轮**随 runtime.run 声明自己的设备指纹与显示名（如「Chrome · macOS」）：
	// 握手（auth.account）只带指纹、不带显示名，而 R19 要的是「人能认出的名字」，所以
	// 名字走这里而不是握手。宿主据此把来源盖进**用户那一行**（transcript.StampUserMessageSource），
	// 它随该行的持久帧投影给同一条会话的其余订阅者，转录里因此看得出「这句话是谁发的」，
	// 补齐重放出来的那一份也一样。桌面端自己发消息不传这两个字段 → 不盖来源，单端界面
	// 零变化（R17 既有承诺不变）。
	SourceDevice     devicefp.Initiator `json:"sourceDevice,omitempty"`
	SourceDeviceName string             `json:"sourceDeviceName,omitempty"`
	// OriginatorServerURL / OriginatorAccountID 是发起这一轮的桌面端此刻登录的服务器与账号,
	// 没登录时两格都空。执行端登录着就由它自己上报这一轮的用量,除非这里报出的是另一个账号;
	// 那时与执行端没登录时一样,由发起方代报。直连配对的连接上没有账号身份,所以要随请求带。只用来选谁上报,不是授权依据。
	OriginatorServerURL string `json:"originatorServerUrl,omitempty"`
	OriginatorAccountID string `json:"originatorAccountId,omitempty"`
	// DesktopCtlToken / DesktopSessionID 是发起这一轮的桌面端签给本会话的 agrctl
	// 会话级 token(绑定 (agent, 桌面会话),用桌面进程级密钥签)与它绑定的桌面本地
	// 会话 id(spec 2026-09-22「Routing and approval」会话级 token)。两者成对:
	// token 为空时 id 为 0。agentred 不验它,只在它的 ctl 代理把 agrctl 调用经同一条
	// 连接转回拥有会话的桌面端时带上,由桌面端校验;空 = 这一轮不是会签 ctl token
	// 的桌面端发的(浏览器/控制台派发),会话在 agrctl 路由上不归桌面端。
	// token 是密钥:永远不进日志。
	DesktopCtlToken  string `json:"desktopCtlToken,omitempty"`
	DesktopSessionID int64  `json:"desktopSessionId,omitempty"`
	// EngineProfileID 点名这一轮跑在哪份引擎配置上（spec 2026-11-25 决策 10：会话钉住的那份）。
	// 非零时 Backend 就是这份配置摊成的后端视图（设置是本轮的有效值，带着目标设备上这种运行时
	// 的 CLI 路径），线上据此另带一份不含设备的引擎配置与单列的 CLI 路径；0 = 这一轮只有
	// Backend（浏览器派发、钉在旧后端行上的会话）。
	EngineProfileID int64 `json:"engineProfileId,omitempty"`
	// EngineProfileSyncID 是桌面端派到另一台桌面端的新会话点名的「这次改用」引擎配置的账号级
	// 同步身份（两台机器的本地 ID 不同，只有同步身份能对上）。接收方复核自己对「成员 + 这份
	// 配置 + 项目」通过派发后照此钉住执行，绝不重挑；空 = 成员生效的那份。
	EngineProfileSyncID string `json:"engineProfileSyncId,omitempty"`
	// Origin 标记本轮由哪个应用或插件回调发起；nil 表示用户本人直接发起。
	Origin *agentruntime.TurnOrigin `json:"origin,omitempty"`
	// SurfaceReplies 说明这条消息回答的是哪几段由界面插件显示的内容。
	SurfaceReplies []agentruntime.SurfaceReply `json:"surfaceReplies,omitempty"`
}

// MCPProxyRequest 是 daemon→desktop 隧道里一次 MCP HTTP 请求的封装。daemon 把 CLI 子进程
// 打到 daemon 本地 /mcp/* 的请求原样装包发回 desktop;desktop 用本机真 gateway 重放。
// MCP-over-HTTP 是纯请求/应答(server→client SSE 被 handler 405 掉),所以单帧封装即可。
type MCPProxyRequest struct {
	Path    string              `json:"path"`              // 如 /mcp/org/
	Method  string              `json:"method"`            // HTTP 方法(POST/GET/...)
	Headers map[string][]string `json:"headers,omitempty"` // 含 Authorization: Bearer <token>
	Body    []byte              `json:"body,omitempty"`    // MCP JSON-RPC HTTP body
}

// MCPProxyResponse 是 desktop 重放 MCPProxyRequest 后的 HTTP 应答封装。
type MCPProxyResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

// RunAck 是 runtime.run 的同步返回,只回 echo 客户端传的 sessionID 供它确认。
// 真实 events 走 NotifyEvent 异步推;终态 RunResult 走 NotifyRunResultDone。
//
// ProviderSessionID 是 runtime 在事件流开始前已经确认的 provider 原生
// Session 身份（当前由 Pi Agent 使用），让 desktop 可在流结束前持久化。
//
// LaunchPermissionMode 是 daemon 端 runtime spawn CLI 子进程实际下发的
// --permission-mode 值(claudecode 专用)。同步随 ack 回来,客户端立即写入
// RunResult.LaunchPermissionMode,让 chat_svc 在主进程侧持久化到
// session.PermissionModeAtLaunch。空串 = runtime 未指定(其它 backend / 复
// 用现有 CLI 进程)。
//
// ProviderFallbackKey 是决策 9 的回退信号:wire 带 effectiveProviderKey(会话
// provider_key 优先),daemon 自解时该 key 缺失/非 active → 回退 agent 绑定(或 CLI
// 登录态)执行,并把被回退的 key 放进此字段回传。非空时桌面端据此追加一条持久
// notice(与本地 Q3 一致);空串 = 未回退。
type RunAck struct {
	ConversationID       string `json:"conversationId"`
	ProviderSessionID    string `json:"providerSessionId,omitempty"`
	LaunchPermissionMode string `json:"launchPermissionMode,omitempty"`
	ProviderFallbackKey  string `json:"providerFallbackKey,omitempty"`
	// UserMessageSeq 是本轮用户消息的**最高持久帧号**。发起方据它把游标推进到
	// 「我已经持有的内容」,补齐于是不再把这条它自己写下的用户消息交回来
	// (spec 2026-09-07 决策 1)。一条用户消息可能不止一个块,所以是最高的那个号。
	//
	// 0 = 宿主没给:拒绝该轮、落库前失败,或对端是不认这一格的旧构建。发起方此时
	// 不推进游标 —— 行为退回本轮之前,而不是推进到一个它并不持有的位置。
	UserMessageSeq int64 `json:"userMessageSeq,omitempty"`
	// UserMessageMinSeq 是同一条用户消息的**最低持久帧号**。带附件的一条用户消息占
	// 不止一帧,只有最高号时闸门(「号正好接在游标之后才推进」)再也不成立 —— 带附件
	// 的那一轮于是退回补齐重放自己提问的老毛病。发起方拿这一格比闸门、拿
	// UserMessageSeq 定落点(spec 2026-09-07-host-transcript-user-input 决策 4)。
	//
	// 只占一帧时它等于 UserMessageSeq。0 与 UserMessageSeq 的 0 同一条处置:不推进。
	UserMessageMinSeq int64 `json:"userMessageMinSeq,omitempty"`
}

// SteerParams 等同 agentruntime.Steerer.Steer 的入参;ChangeMode 时等同
// agentruntime.SteerModeChanger.ChangeSteerMode 的入参。
type SteerParams struct {
	ConversationID  string                      `json:"conversationId"`
	PeerFingerprint devicefp.Initiator          `json:"peerFingerprint,omitempty"`
	QueuedID        string                      `json:"queuedId,omitempty"`
	Text            string                      `json:"text"`
	SurfaceReplies  []agentruntime.SurfaceReply `json:"surfaceReplies,omitempty"`
	// UserBlocks 是这条消息的附件,约定同 RunParams.UserBlocks(可以含着与 Text 同字的文本块)。
	UserBlocks []blocks.StoredBlock `json:"userBlocks,omitempty"`
	// Mode 空 = 执行端按这条会话的能力选。
	Mode agentruntime.DeliveryMode `json:"mode,omitempty"`
	// ChangeMode 把已经排着的 QueuedID 改成 Mode,而不是发一条新消息;内容字段不看。
	ChangeMode bool `json:"changeMode,omitempty"`
	// SourceDevice / SourceDeviceName / Origin 是真正提交这条消息的一方,由转交它的一端填;都空
	// 就是这条连接的对端自己。
	SourceDevice     devicefp.Initiator       `json:"sourceDevice,omitempty"`
	SourceDeviceName string                   `json:"sourceDeviceName,omitempty"`
	Origin           *agentruntime.TurnOrigin `json:"origin,omitempty"`
}

// SteerResult 把这条插话在**执行端**的句柄交回调用方。
//
// QueuedID 就是调用方传来的那个号,没传时由执行端生成;MessageQueueFrame 与 SteerConsumed 里认的都
// 是它。
//
// 其余几格是引擎的回执,含义见 agentruntime.SteerReceipt。
type SteerResult struct {
	QueuedID    string                    `json:"queuedId,omitempty"`
	Mode        agentruntime.DeliveryMode `json:"mode,omitempty"`
	State       agentruntime.SteerState   `json:"state,omitempty"`
	Cancellable bool                      `json:"cancellable,omitempty"`
	CanSendNow  bool                      `json:"canSendNow,omitempty"`
	// QueueRevision 见 agentrewire.RuntimeSteerResponse.queue_revision。
	QueueRevision uint64 `json:"queueRevision,omitempty"`
}

// CancelSteerParams 等同 agentruntime.SteerCanceler.CancelSteer 的入参。
type CancelSteerParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	QueuedID        string             `json:"queuedId,omitempty"`
}

// CancelSteerResult 返已撤销的 queuedID 列表(空 queuedID 表示「清空所有未消费」,
// daemon 据此返若干 id)。
type CancelSteerResult struct {
	Removed []string `json:"removed,omitempty"`
}

// AbortParams 等同 agentruntime.Aborter.Abort 的入参。
// TurnToken 语义同 agentruntime:0 = 中断当前活跃轮;非 0 = 仅当该轮仍是当前活跃轮才中断。
type AbortParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	TurnToken       uint64             `json:"turnToken,omitempty"`
}

// AbortResult 是 MethodAbort 的应答,携带被中断轮的类型(agentruntime.AbortOutcome.TurnKind)。
type AbortResult struct {
	TurnKind agentruntime.TurnKind `json:"turnKind"`
	// Undelivered 是这一次停止让多少条排队的消息没有送到。
	Undelivered int `json:"undelivered,omitempty"`
}

// StopBackgroundTaskParams 等同 agentruntime.BackgroundTaskStopper.StopBackgroundTask 的入参。
type StopBackgroundTaskParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	TaskID          string             `json:"taskId"`
}

// SetCLIModelParams 切换已附着进程，空值回到 CLI 默认。
type SetCLIModelParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	Value           string             `json:"value"`
}

// SetSessionCLIModelParams 保存会话三态；空 mode/value 也是要写入的重置。
type SetSessionCLIModelParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	Mode            string             `json:"mode"`
	Value           string             `json:"value"`
}

// SetPermissionModeParams 等同 agentruntime.PermissionModeSetter.SetPermissionMode 的入参。
type SetPermissionModeParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	Mode            string             `json:"mode"`
}

// SetModelTargetParams 改这条会话钉的 LLM ModelTarget,语义等同桌面端的
// chat_svc.SetChatSessionModelTarget:
//   - ProviderKey 空 + ModelKey 空 = 改回「跟随 Agent 绑定」(CLI 后端即回到自身
//     登录态)。这是一个**要写下去的值**,不是「不改」—— 用户从固定模型改回跟随
//     绑定时不清空,就等于这次改动没发生;
//   - ProviderKey 非空 + ModelKey 空 = 该供应商当前的默认模型;
//   - 两者都非空 = 固定模型。
//
// 新目标自**下一轮**生效,正在跑的那一轮不受影响。会话不存在时报错而不是折成
// 成功:那会让调用方以为下一轮会用新模型,而实际上一行都没写。
type SetModelTargetParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	ProviderKey     string             `json:"providerKey,omitempty"`
	ModelKey        string             `json:"modelKey,omitempty"`
}

// SetSessionReasoningEffortParams 改这条会话钉的思考力度,语义与 SetModelTargetParams
// 逐条对齐:
//   - ReasoningEffort 空串 = 改回「跟随后端配置」。这是一个**要写下去的值**,不是
//     「不改」—— 用户从固定档改回跟随配置时不清空,就等于这次改动没发生;
//   - 非空 = 六档词表里的那一档(low / medium / high / xhigh / max)。
//
// 新档位自**下一轮**生效,正在跑的那一轮不受影响。会话不存在时报错而不是折成成功:
// 那会让调用方以为下一轮会用新档位,而实际上一行都没写。
type SetSessionReasoningEffortParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	ReasoningEffort string             `json:"reasoningEffort,omitempty"`
}

// SubmitAnswerParams 等同 agentruntime.AskAnswerSink.SubmitAnswer 的入参。
type SubmitAnswerParams struct {
	ConversationID  string                     `json:"conversationId"`
	PeerFingerprint devicefp.Initiator         `json:"peerFingerprint,omitempty"`
	RequestID       string                     `json:"requestId"`
	Questions       []agentruntime.AskQuestion `json:"questions,omitempty"`
	Answers         []agentruntime.AskAnswer   `json:"answers,omitempty"`
	Skipped         bool                       `json:"skipped,omitempty"`
}

// SubmitToolPermissionParams 等同 agentruntime.ToolPermissionSink.SubmitToolPermission 的入参。
type SubmitToolPermissionParams struct {
	ConversationID     string             `json:"conversationId"`
	PeerFingerprint    devicefp.Initiator `json:"peerFingerprint,omitempty"`
	RequestID          string             `json:"requestId"`
	Allow              bool               `json:"allow"`
	AlwaysAllowSession bool               `json:"alwaysAllowSession,omitempty"`
	DenyReason         string             `json:"denyReason,omitempty"`
}

// ── 断连重连的补齐族 ────────────────────────────────────────────────────────

// 会话在 daemon 上的生命周期取值:running(一轮执行中)→ idle(轮正常结束,等下一轮)
// 或 failed(轮故障收场,同样等下一轮)→ 可再次 running;任一状态遇 daemon 重启
// → interrupted。
//
// interrupted 是这条链的终点:那一轮的子进程随上一个 daemon 进程消亡了,会话的历史
// 仍可拉取,但接不回实时流(MethodSessionAttach 拒绝它),对它提交决策按 R8 返回成功
// 且无副作用。
//
// failed 与 interrupted 是**两件事**,不能合并成一个值:
//
//   - failed 说的是「上一轮的结局是错误」。会话本身完好 —— 接得回实时流、发得出
//     下一轮,再跑一轮就回到 running。它是一个**关于上一轮**的事实,不是一道闸。
//   - interrupted 说的是「这条会话此刻接不上」,是自锁的。
//
// 合并的代价是硬的:消费方对 interrupted 的既定纪律是**不去 attach**(agentred 的
// session_catchup、桌面端的 remote/catchup、控制台的 relayClient 都按这一条写),
// 所以拿 interrupted 表达「跑挂了」就等于让一条跑挂一次的会话再也接不上实时流。
// 桌面端此前正是这么映射的(chat_svc 的 peerSessionLifecycle),这一档就是它的出路。
//
// 老消费方不认识 failed:它们的 switch 落进 default,按「不认识的状态」如实显示原文
// ——这是刻意的,好过把它冒充成 idle 让失败静默消失。
//
// 「正在等待输入」**不在**这条链上:它是 running 之上的一层实时叠加,由 daemon 在
// 应答时现算(SessionSummary.WaitingForInput),永不落库 —— 落库的等待标志会活过
// daemon 重启,变成一个没人能回答的问题(R11)。
const (
	SessionLifecycleRunning     = "running"
	SessionLifecycleIdle        = "idle"
	SessionLifecycleFailed      = "failed"
	SessionLifecycleInterrupted = "interrupted"
)

// IsTurnFailure 回答「这一轮算不算**故障**收场」。
//
// 判据本身住在共享 module 的 pkg/wire/turnstate 里 —— agentre-server 的账号镜像与
// 浏览器那一侧要的是同一句话,而它们够不着本仓库的 internal/。这一层只把本地帧摊成
// 它认的两格。
func IsTurnFailure(f RunResultDoneFrame) bool {
	return turnstate.IsFailure(f.StopErrMsg, f.StopErrCode)
}

// 单次增量拉取的条数:客户端不指定时用 Default,指定值超过 Max 时按 Max 截断。上限
// 是硬的 —— 一条跑了很久的会话日志有几万行,一次全塞进一帧 WS 会把连接顶爆,而客户端
// 靠 SessionPullResult.HasMore 翻页本来就能拉平。
const (
	DefaultSessionPullLimit = 200
	MaxSessionPullLimit     = 1000
)

// TurnOrigin 标记一条会话由哪个应用或插件发起。
type TurnOrigin struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Person string `json:"person,omitempty"`
}

// SessionSummary 是会话清单里的一条:标识 + 生命周期状态 + 是否正在等待输入 + 最新 seq。
//
// LatestSeq 是 daemon 帧编号台账里该会话的末尾,客户端拿它与自己
// 存的游标一比就知道断连期间落下了多少条。
type SessionSummary struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	AgentID         int64              `json:"agentId,omitempty"`
	// Title / AgentSyncID / ProviderSessionID 是 R7 + 决策 8 的新列:会话标题、所属
	// Agent 的账号级同步标识、以及续话要用的 provider 原生会话身份。三者每轮由调用
	// 方携带、幂等覆盖,所以还没跑过第一轮的会话这几格就是空的(标题由首条消息派生)。
	// 缺这些字段时如实留空(空串,不猜、不填占位名)。
	Title             string `json:"title,omitempty"`
	AgentSyncID       string `json:"agentSyncId,omitempty"`
	ProviderSessionID string `json:"providerSessionId,omitempty"`
	// Cwd 是会话目录,**应答方这台机器上**的路径。agentred 报落库的那一列;桌面端按此刻的
	// 项目本机路径现算,只报在自己这台上执行、目录存在的会话,其余留空。
	Cwd string `json:"cwd,omitempty"`
	// ProjectSyncID 是这条会话所属项目的**账号级同步标识**,由**桌面端**交出。
	//
	// 这一维在两种执行端上不是同一件事:agentred 的会话靠 cwd,账号那边拿 (指纹, cwd)
	// 去比它给每台机器配的项目路径就判得出归属;桌面端的本机路径不流动、只存在账号的
	// 上报组里,压根不在那份名单中,拿它的 cwd 去比恒配不上,每一条对话都会落进「随手
	// 对话」。真正流动的事实是项目同步标识本身,所以它自己说出来。
	//
	// 交出的是同步标识而不是本地自增主键:那是账号里跨机通用的那个名字。项目还没
	// 认领同步标识时(未登录期间建的行,R12a 之前)如实留空 —— 拿本地主键凑一个,
	// 账号那边会照它建出一个永远配不上真项目的组。自由会话同样留空。
	ProjectSyncID   string `json:"projectSyncId,omitempty"`
	BackendType     string `json:"backendType,omitempty"`
	LifecycleState  string `json:"lifecycleState"`
	WaitingForInput bool   `json:"waitingForInput,omitempty"`
	LatestSeq       int64  `json:"latestSeq"`
	// LastMessageAt 是这条会话最后一次活动的时刻(Unix 毫秒),取自 daemon_sessions 的
	// last_message_at —— 每轮起手幂等覆盖时一并推进。会话清单要显示「最后活动时间」
	// (R5),而它的唯一真相源在执行端这台机器上。还没记过活动时间的会话报 0,由
	// 客户端如实表达为「未知」而不是猜一个时刻。
	LastMessageAt int64 `json:"lastMessageAt,omitempty"`
	// ProviderKey / ModelKey 是这条会话**自己**钉的 LLM ModelTarget,与桌面端
	// chat_sessions.provider_key / model_key 逐字同义(chat_entity/session.go):
	//   - 两者皆空 = 跟随 Agent 绑定(inherit-agent),每轮从 agent 的后端绑定解析;
	//   - ProviderKey 非空 + ModelKey 空 = 该供应商当前的默认模型;
	//   - 两者都非空 = 固定模型。
	//
	// 空**是一个有含义的取值**:它表示这条对话跟随 Agent 绑定。
	ProviderKey string `json:"providerKey,omitempty"`
	ModelKey    string `json:"modelKey,omitempty"`
	// ReasoningEffort 是这条会话在执行端记下的思考力度(六档词表,空 = 跟随后端配置)。
	// 与上面两格一样**只供显示**:执行路径的力度取自 RunParams.ReasoningEffort,不读
	// 这一列。老执行端不发这个字段,解出来是空串。
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// CLIModelMode/CLIModel 是执行端记下的会话选择，供镜像原样保存。
	CLIModelMode string `json:"cliModelMode,omitempty"`
	CLIModel     string `json:"cliModel,omitempty"`
	// CarrierFingerprint 是实际执行这条会话的 agentred 的承载者指纹。只有桌面端上报
	// 远端执行的会话时才填;本机执行的会话留空。
	CarrierFingerprint devicefp.Carrier `json:"carrierFingerprint,omitempty"`
	// Origin 标记发起这条会话的应用或插件；nil 表示由人直接发起。
	Origin *TurnOrigin `json:"origin,omitempty"`
	// BackgroundWork 是主对话之外还在跑的工作,与 WaitingForInput 一样应答时现算、永不落库。
	// nil = 没有。
	BackgroundWork *BackgroundWork `json:"backgroundWork,omitempty"`
	// QueuedMessages 是排队中与未发送的消息合计几条(见 MessageQueueFrame),同样应答时现算。
	QueuedMessages int `json:"queuedMessages,omitempty"`
}

// SessionListParams 是 MethodSessionList 的请求:一页会话。
//
// 三个字段都可以缺省,缺省即「整份、从头、不收窄」—— 不传这几个字段要的就是这个形态。
type SessionListParams struct {
	// Keyword 按标题的大小写不敏感子串收窄(宿主可以再宽一格,见 proto 的注释)。
	Keyword string `json:"keyword,omitempty"`
	// Cursor 上一页应答里的那个值;空 = 从最新那条开始。对调用方不透明,只经
	// EncodeSessionListCursor / DecodeSessionListCursor 进出。
	Cursor string `json:"cursor,omitempty"`
	// Limit 一页最多几条。0 = 不分页(整份),上限见 SessionListMaxLimit。
	Limit int `json:"limit,omitempty"`
	// ConversationIDs 收窄到指定的这几条对话;空 = 不收窄。调用方已经知道自己要哪
	// 几条时(详情页要一条摘要、账号要它保存过的那些),这比翻整台机器的清单去找
	// 它们便宜一个数量级。
	//
	// 超过 SessionListMaxIDs 条时对端**报错**而不是截断:少给一条,在调用方那里读起来
	// 是「这条对话不在那台机器上了」。
	ConversationIDs []string `json:"conversationIds,omitempty"`
}

// SessionListResult 是 MethodSessionList 的应答:这台 daemon 上的**一页**会话。调用方
// 自己的对端永远在范围内;daemon 已登录账号时 ListAll 会把全部对端的会话一并列出(账号
// 可见性,见 handlers/session_catchup.go 的 List),范围不再只有「调用这条连接的对端」。
type SessionListResult struct {
	Sessions []SessionSummary `json:"sessions"`
	// Cursor 交给下一次请求;空 = 这是最后一页。不分页的应答同样是空 —— 那时整份
	// 已经在手里,没有「下一页」这回事。
	Cursor string `json:"cursor,omitempty"`
	// HasMore 与 Cursor 同生共死,单独留一格是为了让调用方不必判断空串的含义。
	HasMore bool `json:"hasMore,omitempty"`
	// Total 是该 Keyword 下这台机器上的总数(不是这一页有几条):调用方拿它写
	// 「查看全部 N」。不分页时它就是这一份的条数。
	Total int64 `json:"total,omitempty"`
}

// SessionCountsResult 是 MethodSessionCounts 的应答:这台机器此刻忙不忙。
//
// Waiting 是**实时**判断(有没有阻塞中的 waiter),不是某一列的取值 —— 只有对端答得
// 出;Running 取生命周期列。两者都在 Total 之内,彼此可以重叠。
type SessionCountsResult struct {
	Total   int64 `json:"total"`
	Running int64 `json:"running"`
	Waiting int64 `json:"waiting"`
}

// SessionPullParams 是 MethodSessionPull 的请求:给定会话与起始游标,取其后的通知。
// Cursor 是**已经收到的**最后一个 seq(独占),所以首次补齐传 0。
type SessionPullParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
	Cursor          int64              `json:"cursor"`
	Limit           int                `json:"limit,omitempty"`
}

// DurableNotification 是补齐页里的一条持久帧:那条通知的原样 (method, params)。
//
// Params **不含 seq** —— seq 是这一条上另记的一格,发送时才盖上去。补齐的客户端必须
// 按 method 把 Params 解成对应的帧、把这里的 Seq 盖上去、再喂进与实时同一套 handler,
// 否则每一帧都解出 seq=0,会被「不大于游标就丢弃」的规则整段吞掉(R6)。
// Params 装的是**帧本身**(EventFrame / RunResultDoneFrame /
// AutonomousTurnStartedFrame 之一),不是它的 JSON 字节。这一页补齐从头到尾在
// Protobuf 与密封值之间走,中间摆一个 json.RawMessage 只会让每一行在服务端与
// 客户端各自多走一轮 marshal→unmarshal —— 而补齐页本身就是 Protobuf 字节
// (见 protowire.EncodeNotification),那次 JSON 连线上格式都不是。
//
// json tag 在这里不驱动序列化(下面的 MarshalJSON / UnmarshalJSON 才是),但必须
// 与 durableNotificationWire 一字不差:TS 编解码生成器读的是 tag,读不到自定义
// marshaler。TestDurableNotificationWireTagsMatchMarshaler 守住这一致性。
type DurableNotification struct {
	Seq    int64  `json:"seq"`
	Method string `json:"method"`
	Params any    `json:"params"`
	// Createtime 是这一帧在**原点**发生的时刻(Unix 毫秒),取自这一帧所在的转录行。
	// 0 = 那一端没报它,读者据此退回自己的收帧时刻,而不是把 0 当 1970。
	//
	// **没有 omitempty**:这一族结构的 json tag 就是 TS 编解码生成器读的那份契约
	// (TestDurableNotificationWireTagsMatchMarshaler 守着「tag 列表 == 实际发出的
	// 键」)。省掉零值会让「报了 0」与「这一版根本没有这个字段」在线上长得一模一样。
	Createtime int64 `json:"createtime"`
}

// durableNotificationWire 是它真正的线上形态。Params 按 Method 决定解成哪个帧,
// 所以两个方向都得自己接管。
type durableNotificationWire struct {
	Seq        int64           `json:"seq"`
	Method     string          `json:"method"`
	Params     json.RawMessage `json:"params"`
	Createtime int64           `json:"createtime"`
}

func (n DurableNotification) MarshalJSON() ([]byte, error) {
	raw := json.RawMessage("null")
	if n.Params != nil {
		encoded, err := json.Marshal(n.Params)
		if err != nil {
			return nil, err
		}
		raw = encoded
	}
	return json.Marshal(durableNotificationWire{Seq: n.Seq, Method: n.Method, Params: raw, Createtime: n.Createtime})
}

func (n *DurableNotification) UnmarshalJSON(data []byte) error {
	var w durableNotificationWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	n.Seq = w.Seq
	n.Method = w.Method
	n.Createtime = w.Createtime
	n.Params = nil
	if len(w.Params) == 0 || string(w.Params) == "null" {
		return nil
	}
	frame, err := DecodeNotificationParams(w.Method, w.Params)
	if err != nil {
		return err
	}
	n.Params = frame
	return nil
}

// DecodeNotificationParams 按 method 把一段 params 解成对应的帧。
//
// 认不出的 method **不是错误**:新版 daemon 可能加了第六类通知,而整段补齐不该
// 因此失败(补齐停在这里会让它后面每一条已知通知也一起丢掉)。这种情况返回 nil
// 帧,由调用方按「跳过这一格游标」处理。
func DecodeNotificationParams(method string, params json.RawMessage) (any, error) {
	switch method {
	case NotifyEvent, NotifyAutonomousTurnEvent:
		frame := &EventFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	case NotifyRunResultDone, NotifyAutonomousTurnDone:
		frame := &RunResultDoneFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	case NotifyAutonomousTurnStarted:
		frame := &AutonomousTurnStartedFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	case NotifyTurnStarted:
		frame := &TurnStartedFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	case NotifyBackgroundWork:
		frame := &BackgroundWorkFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	case NotifyMessageQueue:
		frame := &MessageQueueFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	case NotifySessionHint:
		frame := &SessionHintFrame{}
		if err := json.Unmarshal(params, frame); err != nil {
			return nil, err
		}
		return frame, nil
	default:
		return nil, nil
	}
}

// SessionPullResult 是一页补齐:按 seq 升序的通知、翻页用的新游标、以及是否还有更多。
// Cursor 在空页上**保持不变**(不回退到 0),否则客户端会把整段转录重放一遍。
//
// OldestSeq 是该会话此刻**现存最老的那一行**的 seq(一帧都没有时为 0)。它存在的
// 唯一理由是转录的老前缀可能不在了 —— agentred 自己不回收(规格 2026-08-18
// 决策 8),但库可能被从外部恢复或截断:
// 客户端的游标会落在那段已经不存在的区间里,补洞拉取因此
// 永远拉不到 游标+1 那一条 —— 每一页的第一条都被判成跳号丢弃,游标原地不动,此后连
// 实时通知也全被当成跳号,会话没有错误、没有跳号地冻住(与 8496c291 修的越界冻结同类)。
// 客户端据它把游标复位到 OldestSeq-1(那截尾巴是真的没有了),照 dropCursorAboveHighWater
// 的样子留一条 Warn,然后从现存最老的一行接着补。
type SessionPullResult struct {
	Notifications []DurableNotification `json:"notifications,omitempty"`
	Cursor        int64                 `json:"cursor"`
	HasMore       bool                  `json:"hasMore"`
	OldestSeq     int64                 `json:"oldestSeq,omitempty"`
}

// SessionPendingWaitersParams 是 MethodSessionPendingWaiters 的请求。
type SessionPendingWaitersParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
}

// SessionPendingWaitersResult 是某会话此刻仍在阻塞的全部待决策,载荷足以重建审批 /
// 提问卡片。两个列表都可能为空:未实现审批协议的 backend、以及不属于调用方的会话,
// 都回空列表而不是报错(R7)。
type SessionPendingWaitersResult struct {
	ToolPermissions  []agentruntime.PendingToolPermission  `json:"toolPermissions,omitempty"`
	AskUserQuestions []agentruntime.PendingAskUserQuestion `json:"askUserQuestions,omitempty"`
}

// SessionAttachParams 是 MethodSessionAttach 的请求。
type SessionAttachParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
}

// SessionAttachResult 交回客户端接着补齐需要的东西:会话此刻的生命周期状态、backend
// 类型,以及此刻的最新 seq(高水位)。
//
// 接管成功后该会话的实时通知就推给这条连接;客户端随后按自己的游标 pull 到拉平即可,
// 接管与读高水位之间落库的那几条会在同一轮 pull 里被带出来。
type SessionAttachResult struct {
	ConversationID string `json:"conversationId"`
	BackendType    string `json:"backendType,omitempty"`
	LifecycleState string `json:"lifecycleState"`
	LatestSeq      int64  `json:"latestSeq"`
}

// SessionDeleteParams 是 MethodSessionDelete 的请求。点名 PeerFingerprint 的语义与补齐族
// 完全一致:点名别人是账号级能力(见 handlers.ResolveSessionPeer)。省略时分两种:局域网
// 配对的调用方 = 调用方自己的对端;账号鉴权的调用方(server)按 conversation_id 删这条
// 对话,不论它由哪个对端发起。
// 这是本 wire 上第一个破坏性方法,越界的代价不再是「读到了不该读的」而是「删掉了
// 别人的对话」,所以放宽只给账号调用方,配对调用方的范围一点不放。
type SessionDeleteParams struct {
	ConversationID  string             `json:"conversationId"`
	PeerFingerprint devicefp.Initiator `json:"peerFingerprint,omitempty"`
}

// SessionDeleteResult 交回删除的**后置条件**:应答返回时,这一端已经没有这条会话了。
//
// 它有意不是「删了几行」:删除必须幂等 —— server 那份先删、执行端离线时留一条待办,
// 待办会重放,而且上一次可能删到一半(会话行没了、日志还剩着)。已经不在的会话回
// Deleted=false 会让调用方把它当成没删干净并永远重放下去,回错误更糟。两种端存的
// 东西也不一样(agentred 是会话行 + 日志,桌面端是 chat_sessions 与它的消息),
// 只有后置条件才是两边都答得准的同一件事。
type SessionDeleteResult struct {
	Deleted bool `json:"deleted"`
}

// ── 技能目录 ────────────────────────────────────────────────────────────────

// 发现的结果判别值(SkillCatalogResult.Discovery)。**空目录必须自带理由**:
// 「这台机器上真的一个包都没有」与「压根没问出来」对用户是两回事 —— 前者该请他去
// 装包,后者该告诉他这台机器现在答不了、已授权的仍然可以移除。此前 desktop 侧的
// 远端发现器把拨号失败软降级成空列表(engine_profile_svc.RemoteSkillDiscoverer),
// 界面上因此看不出区别;这条 wire 不重复那个错误。
const (
	// SkillDiscoveryOK 目录是问出来的,可以照它增删。
	SkillDiscoveryOK = "ok"
	// SkillDiscoveryUnavailable 这台机器此刻答不出:CLI 找不到、枚举失败。
	// 目录为空**不代表**没有包,调用方不得据此认为可添加集是空的。
	SkillDiscoveryUnavailable = "unavailable"
	// SkillDiscoveryUnsupported 这个 backend 类型没有技能这一说(builtin / piagent /
	// openclaw 都不声明 CapSkills)。与 unavailable 不同,它是**稳定**的答案:再问一次、
	// 等机器空闲了再问,结果都一样。
	SkillDiscoveryUnsupported = "unsupported"
)

// SkillAuthorization 是成员的一条技能授权(桌面端 agents.skill_grants_json 里的一项,字段名
// 逐字相同,好让调用方原样搬运)。
type SkillAuthorization struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// SkillCatalogParams 是 MethodSkillsCatalog 的请求。
//
// 请求里没有 agentId:执行端上没有组织架构库,它在那里什么都指不到。要答的范围由
// **调用方**限定:它连的这台机器 + 这里的运行时 + 它带上来的这份授权集。
type SkillCatalogParams struct {
	// BackendType 决定用哪个发现器、以及推荐包那半边取哪一张表。
	BackendType string `json:"backendType"`
	// Authorized 是这一档已经授权的包(可为空 = 一个都没授权)。它只用来给目录的每
	// 一行盖上 Enabled,不会被写到任何地方 —— 执行端不持有授权,只是照着标注。
	Authorized []SkillAuthorization `json:"authorized,omitempty"`
	// CLIPath 一般留空,由执行端自己解析本机 CLI 路径(调用方不知道对面的 claude 在哪)。
	CLIPath string `json:"cliPath,omitempty"`
}

// SkillPackSummary 是目录里的一行 —— 恰好是画一行要读的那几格(桌面端
// skillPacksToCatalog → CapabilityPicker 的 CatalogItem)。
//
// 它刻意**不是** skill_svc.SkillPackDTO 的照搬:source / recommended /
// effectiveEnabled 都是桌面端内部口径,浏览器一格也没读,搬过来只会变成两份要同步
// 的真相。
type SkillPackSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Description 是包的一句话说明。
	Description string `json:"description,omitempty"`
	// Skills 是包内的 skill 名 —— 界面用它给出条数、展开时列出内容。
	Skills []string `json:"skills,omitempty"`
	// Installed 这台机器上装了没有。没装的行只能看不能授权(要先去装),这是分组
	// 「可安装 / 可启用 / 已继承」的第一根轴。
	Installed bool `json:"installed,omitempty"`
	// Enabled 这一档显式授权了没有(= 请求里 Authorized 带的那份)。
	Enabled bool `json:"enabled,omitempty"`
	// GloballyEnabled CLI 全局启用态(claude plugin list --json 的 enabled)。三态
	// 「继承全局 / 强制开 / 强制关」里的「继承」指的就是它。
	GloballyEnabled bool `json:"globallyEnabled,omitempty"`
}

// SkillCatalogResult 是 MethodSkillsCatalog 的应答。
//
// Discovery **没有 omitempty**:它必须每次都在字节流里。可选字段缺席时解出零值,
// 而这里的零值是空串 —— 调用方就得替它猜一个含义,猜错的方向恰恰是最危险的那个
// (把「问不出来」当成「没有包」)。
type SkillCatalogResult struct {
	Packs     []SkillPackSummary `json:"packs"`
	Discovery string             `json:"discovery"`
}

// SkillCommandsParams 是 MethodSkillsCommands 的请求。
//
// 它比 SkillCatalogParams 多一格 Cwd:项目级 skill 只在那个目录下才解析得出来。
type SkillCommandsParams struct {
	// BackendType 决定用哪个发现器,以及命令的输入前缀该是 $ 还是 /(前缀由调用方加)。
	BackendType string `json:"backendType"`
	// Authorized 是这一档已经授权的包。它有两个用处:算出哪些包这一轮真的生效,
	// 以及原样交给 CLI 让它按同一份表解析 plugin skill。
	Authorized []SkillAuthorization `json:"authorized,omitempty"`
	// CLIPath 一般留空,由执行端自己解析本机 CLI 路径。
	CLIPath string `json:"cliPath,omitempty"`
	// Cwd 是这一轮的工作目录。留空 = 只解析 user / system 那两档作用域。
	Cwd string `json:"cwd,omitempty"`
}

// SkillCommand 是一条叫得动的 skill,名字**不带输入前缀** —— Codex 是 `$`,
// Claude Code / Pi 是 `/`,前缀属于输入法层面,由调用方按 backend 加。
type SkillCommand struct {
	Name string `json:"name"`
	// Description 是一句话说明,下拉里显示在名字右侧。可以为空。
	Description string `json:"description,omitempty"`
}

// SkillCommandsResult 是 MethodSkillsCommands 的应答。
//
// Discovery 与 SkillCatalogResult 同一套三态、同样**没有 omitempty**,理由也一样:
// 空清单必须自带理由,否则「这台机器此刻答不出」会被当成「这台机器没有 skill」——
// 而在输入框这个场景里,后者意味着菜单里空空如也,用户连问题出在哪都看不出来。
type SkillCommandsResult struct {
	Commands  []SkillCommand `json:"commands"`
	Discovery string         `json:"discovery"`
}

// ── Notification frames ─────────────────────────────────────────────────────

// Seq 字段的共同约定(EventFrame / RunResultDoneFrame / AutonomousTurnStartedFrame):
// 它是这条持久帧在 daemon 帧编号台账里的序号,同一会话内从 1 起单调递增、无洞。daemon 先
// 编号再推送,所以每条推出去的持久帧都带着它(R6);客户端据此判断跳号并按游标补齐。
//
// 它在 wire 上是 omitempty 的:不带序号的帧(预览帧)就不带这一格。序号从 1 起,
// 所以收到 seq 为 0 读作「这条帧没有序号」,而不是「序号是 0」。
//
// 持久帧的 payload 是**不含 seq** 的帧原样 —— seq 是另记的一格,实时推送与重连
// 补齐都在发送时才把它盖到帧上,两条路径因此投递同一份字节 + 同一个 seq。
//
// 帧分两级(spec 2026-09-05 决策 4):
//
//   - **预览帧** —— 逐片段增量(TextDelta / ThinkingDelta)与过场状态(Retry /
//     RuntimeStatus)。不带 seq、不落库、不参与游标推进与去重,丢失即丢失;它存在
//     只为「实时看得到生成过程」。EventFrame.Preview 为真。
//   - **持久帧** —— 块级帧与消息级派生帧(UsageUpdate / Done)。带 seq,参与补齐
//     与镜像。对端收到覆盖同一内容的持久帧时以持久帧为准。
//
// 级别是**显式的一格**,不是从 seq 推出来的:消费方把「seq 不大于游标」当重复丢弃,
// 而预览帧本就不带 seq —— 借 seq=0 表达级别等于把每一条预览帧送进去重路径。

// EventFrame wraps a single agentruntime.Event for delivery over NotifyEvent.
// ConversationID is transport metadata so the receiving end can route by
// conversation.
//
// Event 是**密封事件本身**,不是它的 JSON 字节。这条帧在进程内只被 protowire 读,
// 而 protowire 要的就是 Event —— 中间摆一个 json.RawMessage 的后果是每帧在两端
// 各自多走一轮 Event → JSON → Event(生产者 marshal、协议层 unmarshal 再 marshal
// 成 proto,接收端反过来再来一遍),而这条链路上根本没有第二种载荷形态需要它当
// 通用容器。
//
// 线上形态一个字节都没变:下面的 MarshalJSON / UnmarshalJSON 仍旧落
// {"conversationId":…,"event":{"kind":…},"seq":…},由各 Event 自己的 MarshalJSON 与
// agentruntime.UnmarshalEvent 负责 —— 黄金样本照常读得出来。
// json tag 在这里**不驱动序列化**(下面的 MarshalJSON / UnmarshalJSON 才是),
// 但必须与 eventFrameWire 一字不差:TS 编解码生成器读的是 tag,读不到自定义
// marshaler。两处一旦分家,生成出来的 decodeEventFrame 会去找 `ConversationID` 这样
// 根本不存在的键 —— 编译期无声,浏览器侧全线解码失败。
// TestEventFrameWireTagsMatchMarshaler 守住这一致性。
type EventFrame struct {
	ConversationID string             `json:"conversationId"`
	Event          agentruntime.Event `json:"event"`
	Seq            int64              `json:"seq,omitempty"`
	// Preview 标出这是一条**预览帧**:即时呈现用,不带 seq、不落库、不参与游标
	// 推进与去重(见上面「帧分两级」)。持久帧上不落这一格。
	Preview bool `json:"preview,omitempty"`
}

// eventFrameWire 是 EventFrame 真正的线上形态。单独一个类型而不是直接用上面那组
// tag:Event 是 interface,encoding/json 解不进去,两个方向都得自己接管。
type eventFrameWire struct {
	ConversationID string          `json:"conversationId"`
	Event          json.RawMessage `json:"event"`
	Seq            int64           `json:"seq,omitempty"`
	Preview        bool            `json:"preview,omitempty"`
}

func (f EventFrame) MarshalJSON() ([]byte, error) {
	// 空事件也要落成 "event":null 而不是省略 —— 老形态里 Event 是必填字段,
	// 省掉它会让旧解码方读到一个没有 event 的帧。
	raw := json.RawMessage("null")
	if f.Event != nil {
		encoded, err := json.Marshal(f.Event)
		if err != nil {
			return nil, err
		}
		raw = encoded
	}
	return json.Marshal(eventFrameWire{ConversationID: f.ConversationID, Event: raw, Seq: f.Seq, Preview: f.Preview})
}

func (f *EventFrame) UnmarshalJSON(data []byte) error {
	var w eventFrameWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	f.ConversationID = w.ConversationID
	f.Seq = w.Seq
	f.Preview = w.Preview
	f.Event = nil
	if len(w.Event) == 0 || string(w.Event) == "null" {
		return nil
	}
	event, err := agentruntime.UnmarshalEvent(w.Event)
	if err != nil {
		return err
	}
	f.Event = event
	return nil
}

// SetSeq 盖上该帧的持久帧序号。指针接收者:台账分配到的 seq 写回帧本身之后才推送。
func (f *EventFrame) SetSeq(seq int64) { f.Seq = seq }

// RunResultDoneFrame 在 daemon 端 events channel close 之后发一次,带完整 RunResult。
// 客户端拿到后填回 *remote.Runtime 持有的 *RunResult 指针,然后才 close 客户端的
// events channel,匹配 chat_svc 的契约(chat.go:1683-1722 在 channel close 后才读 result)。
//
// StopErrMsg / StopErrCode 用来在客户端把 RunResult.StopErr 重新 hydrate 成正确的
// sentinel(ErrAborted 等)。StopErrCode = 0 表示无 sentinel,StopErrMsg 仅作显示;
// = -32013 表示 ErrAborted;等等。
type RunResultDoneFrame struct {
	ConversationID    string     `json:"conversationId"`
	ProviderSessionID string     `json:"providerSessionId,omitempty"`
	Usage             *UsageWire `json:"usage,omitempty"`
	UserAnchor        string     `json:"userAnchor,omitempty"`
	Model             string     `json:"model,omitempty"`
	ContextWindow     int        `json:"contextWindow,omitempty"`
	TurnToken         uint64     `json:"turnToken,omitempty"`
	StopErrMsg        string     `json:"stopErrMsg,omitempty"`
	StopErrCode       int        `json:"stopErrCode,omitempty"`
	// Preempted 见 agentruntime.RunResult.Preempted:停下是为了马上发出排着的消息,不是出错。
	Preempted bool  `json:"preempted,omitempty"`
	Seq       int64 `json:"seq,omitempty"`

	// 本轮的计时,由 daemon 就着它自己扇出的那条事件流量出来(口径与映射见
	// internal/pkg/turnstats)。按帧重建转录的消费方(浏览器控制台 / peer 视图)
	// 没有第二个来源:桌面端本机会话上那三个数是 chat_svc 在 runtime 之上算完落
	// 自己库的,过不了 wire。
	//
	// DurationMs 是墙上时间、**含**工具空档;TokensPerSec 的分母只数生成段。
	DurationMs   int     `json:"durationMs,omitempty"`
	FirstTokenMs int     `json:"firstTokenMs,omitempty"`
	TokensPerSec float64 `json:"tokensPerSec,omitempty"`
}

// SetSeq 盖上该帧的持久帧序号(见 EventFrame.SetSeq)。
func (f *RunResultDoneFrame) SetSeq(seq int64) { f.Seq = seq }

// AutonomousTurnStartedFrame 在一轮自主续轮开始时由 daemon 发一次。客户端据此
// 新建一个 agentruntime.AutonomousTurn 推给 AutonomousTurns() 的消费方,并把随后
// 的 NotifyAutonomousTurnEvent(EventFrame)路由进它的 Events,直到 NotifyAutonomousTurnDone
// (RunResultDoneFrame)填回该轮 RunResult 并 close。
type AutonomousTurnStartedFrame struct {
	ConversationID string `json:"conversationId"`
	Trigger        string `json:"trigger,omitempty"`
	TurnToken      uint64 `json:"turnToken,omitempty"`
	Seq            int64  `json:"seq,omitempty"`
	// Queued 是这一轮回应的排队消息,见 agentruntime.AutonomousTurn.Queued。它们的持久形态是
	// 这一轮开头的用户行。
	Queued []agentruntime.ConsumedSteer `json:"queued,omitempty"`
}

// SetSeq 盖上该帧的持久帧序号(见 EventFrame.SetSeq)。
func (f *AutonomousTurnStartedFrame) SetSeq(seq int64) { f.Seq = seq }

// TurnStartedFrame 在客户端要的一轮开始时由 daemon 发一次,见 NotifyTurnStarted。
//
// 它只带会话身份:「开始了」本身就是全部内容,这一轮的模型 / 用量 / 计时都要到终态帧
// 才知道,而用户那句话紧接着就作为本轮第一条事件到达(fanout 的 prelude)。
type TurnStartedFrame struct {
	ConversationID string `json:"conversationId"`
	Seq            int64  `json:"seq,omitempty"`
}

// SetSeq 盖上该帧的持久帧序号(见 EventFrame.SetSeq)。
func (f *TurnStartedFrame) SetSeq(seq int64) { f.Seq = seq }

// BackgroundWorkFrame 见 NotifyBackgroundWork。
type BackgroundWorkFrame struct {
	ConversationID string         `json:"conversationId"`
	Work           BackgroundWork `json:"work"`
}

// MessageQueueFrame 见 NotifyMessageQueue。由 protowire.MessageQueueFrameOf 造,尺寸有界。
type MessageQueueFrame struct {
	ConversationID string `json:"conversationId"`
	// HostRunID 是队列所在的那个执行端进程;换了就是进程重启过,原来那份已经没有了。
	HostRunID string `json:"hostRunId"`
	// Revision 在同一个 HostRunID 内只增不减。
	Revision    uint64          `json:"revision"`
	Queued      []QueuedMessage `json:"queued,omitempty"`
	Undelivered []QueuedMessage `json:"undelivered,omitempty"`
}

// QueuedMessage 是 turnhandover.Entry 的线上形状。
type QueuedMessage struct {
	QueuedID string `json:"queuedId"`
	// Text 在 TextTruncated 时只有开头一段。
	Text              string                    `json:"text"`
	TextTruncated     bool                      `json:"textTruncated,omitempty"`
	ImageCount        int                       `json:"imageCount,omitempty"`
	SourceDevice      devicefp.Initiator        `json:"sourceDevice,omitempty"`
	SourceDeviceName  string                    `json:"sourceDeviceName,omitempty"`
	Origin            *agentruntime.TurnOrigin  `json:"origin,omitempty"`
	Mode              agentruntime.DeliveryMode `json:"mode,omitempty"`
	State             agentruntime.SteerState   `json:"state,omitempty"`
	Cancellable       bool                      `json:"cancellable,omitempty"`
	CanSendNow        bool                      `json:"canSendNow,omitempty"`
	CanSwitchMode     bool                      `json:"canSwitchMode,omitempty"`
	NowKeepsCommands  bool                      `json:"nowKeepsCommands,omitempty"`
	ImagesBlockInsert bool                      `json:"imagesBlockInsert,omitempty"`
	// SurfaceReplies 里放不下的值留空,认得出是哪一段内容的几格总在。
	SurfaceReplies []agentruntime.SurfaceReply `json:"surfaceReplies,omitempty"`
}

// SessionHintFrame 见 NotifySessionHint。两格恰有一格非空。
type SessionHintFrame struct {
	ConversationID string `json:"conversationId"`
	// PromptSuggestion 是 CLI 预测的用户下一句输入。
	PromptSuggestion string `json:"promptSuggestion,omitempty"`
	// Title 是 CLI 此刻显示的会话名;经 runtime.renameSession 写进去的也会这样报回来。
	Title string `json:"title,omitempty"`
}

// BackgroundWork 是 bgwork.Counts 的线上形状。
type BackgroundWork struct {
	// Agents 是还在干活的 AI(子代理、agrctl send 派出的任务):大于 0 时会话算在运行。
	Agents int `json:"agents,omitempty"`
	// Commands 是还开着的后台命令,不算运行。
	Commands int `json:"commands,omitempty"`
}

// BackgroundWorkOf 把计数编成会话摘要上的那一格;什么都没有时交回 nil。
func BackgroundWorkOf(c bgwork.Counts) *BackgroundWork {
	if !c.Any() {
		return nil
	}
	w := BackgroundWork(c)
	return &w
}

// Counts 解回计数;nil = 没有。
func (w *BackgroundWork) Counts() bgwork.Counts {
	if w == nil {
		return bgwork.Counts{}
	}
	return bgwork.Counts(*w)
}

// UsageWire mirrors provider.Usage with stable lowerCamelCase tags. provider.Usage
// has no JSON tags so we wrap it for wire stability(同 event_wire.go 里同名 helper)。
type UsageWire struct {
	PromptTokens        int `json:"promptTokens"`
	CompletionTokens    int `json:"completionTokens"`
	ReasoningTokens     int `json:"reasoningTokens"`
	CachedTokens        int `json:"cachedTokens"`
	CacheCreationTokens int `json:"cacheCreationTokens"`
	TotalTokens         int `json:"totalTokens"`
}

// ── project.* 本机路径 ──────────────────────────────────────────────────────

// ProjectSetLocalPathParams 指定某个项目在**这台机器上**的本机路径。
type ProjectSetLocalPathParams struct {
	ProjectSyncID string `json:"projectSyncId"`
	Path          string `json:"path"`
}

// ProjectClearLocalPathParams 把某个项目在这台机器上打回「本机未配置路径」。
//
// **机器上的目录一个字节都不动**,去掉的只是「这个项目在本机落在哪」这条记录。
type ProjectClearLocalPathParams struct {
	ProjectSyncID string `json:"projectSyncId"`
}

// ProjectLocalPathResult 是两个写方法共同的应答:生效之后的状态。
//
// 带回路径正文是刻意的:上报是 30 秒轮询,浏览器重新去 server 拉只会拿到旧快照。
// 调用方据此就地更新那一行,不必等下一轮。
type ProjectLocalPathResult struct {
	// Path 是生效后的本机路径;清除之后为空。
	Path string `json:"path"`
	// Configured 为假即这个项目在这台机器上处于「本机未配置路径」。
	Configured bool `json:"configured"`
}
