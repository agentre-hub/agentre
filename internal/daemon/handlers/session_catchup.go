// Package handlers — session_catchup.go 实现断连重连的补齐族 RPC:会话清单 / 增量
// 拉取 / 待决策查询 / 显式接管。它是客户端重连后的第一站。
//
// 与 runtime.go 的三条区别决定了它为什么是**独立的一族**而不是 RuntimeHandlers 的
// 几个新方法:
//
//  1. 它是 daemon 级的,不随连接生灭。RuntimeHandlers 是 per-connection 构造的,它的
//     内存会话表在重连后是空的 —— 补齐要是按那张表解会话,重连的客户端就永远拿不到
//     自己的会话,而重连正是这一族存在的全部理由。这里一律按持久化的会话行解。
//  2. 它只读存储 + 只读实时状态,不启动、不推进、不中止任何一轮执行。唯一的例外是
//     显式接管,而接管改的是「通知推给谁」,不是会话本身(且由 daemon.go 在受理后
//     执行,见 MethodSessionAttach 的注册)。
//  3. 默认范围是调用方自己的对端。可选 origin 对端只在 daemon 已登录且调用方
//     auth.account 的账号等于 daemon 账号时放宽；配对身份绝不能点名别人的会话。
package handlers

import (
	"context"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/connection"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// SessionCatchupDeps 是 SessionCatchupHandlers 的显式构造入参。
type SessionCatchupDeps struct {
	// Sessions 读会话行(身份 / 元数据 / 生命周期)。
	Sessions SessionQueryPort
	// DurableFrames 读持久帧(增量拉取与最新 seq)。
	DurableFrames DurableFrameReaderPort
	// RuntimeFor 解 backend 类型 → 本进程里那个 runtime 单例,用来问它此刻有哪些
	// 阻塞中的 waiter。留空取 agentruntime.RuntimeFor。
	RuntimeFor func(engine_profile_entity.BackendType) agentruntime.Runtime
	// LoggedInAccountID returns the daemon account allowed to name another peer.
	LoggedInAccountID func() string
	// PendingApprovals lists the open ctl / org approval cards of one conversation
	// (CtlSessions.PendingApprovals). nil = this host raises none.
	PendingApprovals func(conversationID string) []PendingApproval
	// SessionOrigins 批量查询一组会话由哪个应用或插件发起；nil 时摘要的 Origin 留空。
	// 查询失败时记录日志并留空，绝不令清单 RPC 失败。
	SessionOrigins func(ctx context.Context, conversationIDs []string) (map[string]*agentrewire.TurnOrigin, error)
	// Work 是 Daemon 级的后台工作账;nil = 摘要不带后台工作。
	Work *SessionWork
	// Queue 是 Daemon 级的排队消息;nil = 摘要不带条数。
	Queue *SessionQueue
}

// SessionCatchupHandlers 实现补齐族的四个 RPC。无状态:它的全部事实要么在存储里,
// 要么在 backend runtime 的内存里。
type SessionCatchupHandlers struct {
	deps SessionCatchupDeps
}

// NewSessionCatchupHandlers 组装补齐族 handler。
func NewSessionCatchupHandlers(deps SessionCatchupDeps) *SessionCatchupHandlers {
	if deps.RuntimeFor == nil {
		deps.RuntimeFor = agentruntime.RuntimeFor
	}
	return &SessionCatchupHandlers{deps: deps}
}

// List 返回这台 daemon 上的会话。调用方自己的对端永远在范围内;daemon 已登录且
// 调用方账号等于 daemon 账号时走 ListAll 把全部对端的会话一并列出(账号可见性)。
//
// keyword 非空时按标题的大小写不敏感子串收窄,conversationIDs 非空时收窄到点名的
// 那几条对话,两者都原样下推给存储。它们是**收窄**而不是另一条查询:对端限定与账号
// 可见性的判据一个字不变,两支都收同一份条件。
//
// 每条会话的「最新 seq」取自帧编号台账(见 DurableFrameReaderPort.LatestSeqs),且只对
// **这一页**求(要求 8)。会话一帧持久帧都还没有时报 0。「是否正在等待输入」现算,见
// waitingForInput。标题 / Agent 同步标识 /
// provider_session_id(R7 + 决策 8)原样回传;行上这几格为空时如实留空。
func (h *SessionCatchupHandlers) List(ctx context.Context, request *agentrewire.SessionListRequest) (*agentrewire.SessionListResponse, error) {
	peer := peerFingerprint(ctx)
	accountWide := hasLoggedInAccount(ctx, h.deps.LoggedInAccountID)
	limit := wire.ClampSessionListLimit(int(request.GetLimit()))
	offset, err := wire.DecodeSessionListCursor(request.GetCursor())
	if err != nil {
		// 坏游标是调用方参数错了。默默从头开始会让翻到一半的调用方重新收到前几条,
		// 在它那边表现为「会话被复制了」。
		return nil, rpcerror.ErrInvalidParams
	}
	if len(request.GetConversationIds()) > wire.SessionListMaxIDs {
		// 报错而不是截断:截断少给的那条,在调用方那里读起来是「这条对话不在这台机器
		// 上了」—— 它会据此把一条还活着的会话当成已消失。分批是调用方的事,名单在它手上。
		return nil, rpcerror.ErrInvalidParams
	}
	// 同一份条件喂给清单与它的 COUNT:两者收的必须一个字不差,否则「查看全部 N」
	// 下面挂着的是另一批行。
	filter := SessionListFilter{Keyword: request.GetKeyword(), ConversationIDs: request.GetConversationIds()}
	var (
		rows  []SessionRecord
		total int64
	)
	if accountWide {
		allSessions, ok := h.deps.Sessions.(interface {
			ListAll(ctx context.Context, filter SessionListFilter, offset, limit int) ([]SessionRecord, error)
			CountAll(ctx context.Context, filter SessionListFilter) (int64, error)
		})
		if !ok {
			return nil, fmt.Errorf("list all sessions: account visibility is not wired")
		}
		rows, err = allSessions.ListAll(ctx, filter, offset, limit)
		if err == nil && limit > 0 {
			total, err = allSessions.CountAll(ctx, filter)
		}
	} else {
		rows, err = h.deps.Sessions.List(ctx, peer, filter, offset, limit)
		if err == nil && limit > 0 {
			total, err = h.deps.Sessions.Count(ctx, peer, filter)
		}
	}
	if err != nil {
		// 报错而不是回一份空清单:空清单与「这台 daemon 上没有你的会话」无法区分,
		// 客户端会据此把还活着的会话当成已消失。
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	// 不分页时整份就在手里,数它即可 —— 再发一条 COUNT 是白读一遍库。
	if limit <= 0 {
		total = int64(offset + len(rows))
	}
	// 两个分支统一走 LatestSeqs、只带这一页 rows(要求 8):此前 accountWide 分支在
	// 下面的循环里逐行现叫 LatestSeq,是「按页」与「按对端全表」之外的第三种代价 ——
	// 条数与本页大小成正比没错,但仍是 N 次调用而不是一次。
	latest, err := h.deps.DurableFrames.LatestSeqs(ctx, rows)
	if err != nil {
		return nil, fmt.Errorf("read latest seq: %w", err)
	}
	var origins map[string]*agentrewire.TurnOrigin
	if h.deps.SessionOrigins != nil && len(rows) > 0 {
		cids := make([]string, 0, len(rows))
		for _, row := range rows {
			if conversationid.Validate(row.PeerSessionID) == nil {
				cids = append(cids, row.PeerSessionID)
			}
		}
		if len(cids) > 0 {
			var originErr error
			origins, originErr = h.deps.SessionOrigins(ctx, cids)
			if originErr != nil {
				logger.Ctx(ctx).Warn("handlers.SessionCatchupHandlers.List: lookup session origins failed", zap.Error(originErr))
				origins = nil
			}
		}
	}
	out := &agentrewire.SessionListResponse{
		Sessions: make([]*agentrewire.SessionSummary, 0, len(rows)),
	}
	for _, row := range rows {
		conversationID := row.PeerSessionID
		if conversationid.Validate(conversationID) != nil {
			// 身份列存的不是一条对话 uuid,说明这一行不是本协议写的。跳过而不是整份
			// 清单失败 —— 一条坏行不该让客户端连自己的会话都看不到。
			continue
		}
		latestSeq := latest[row.PeerSessionID]
		summary := &agentrewire.SessionSummary{
			ConversationId:    conversationID,
			AgentId:           row.AgentID,
			Title:             row.Title,
			AgentSyncId:       row.AgentSyncID,
			ProjectSyncId:     row.ProjectSyncID,
			ProviderSessionId: row.ProviderSessionID,
			Cwd:               row.Cwd,
			BackendType:       row.BackendType,
			LifecycleState:    row.LifecycleState,
			WaitingForInput:   h.waitingForInput(ctx, row, conversationID),
			LatestSeq:         latestSeq,
			LastMessageAt:     row.LastMessageAt,
			ProviderKey:       row.ProviderKey,
			ModelKey:          row.ModelKey,
			ReasoningEffort:   row.ReasoningEffort,
			CliModelMode:      row.CLIModelMode,
			CliModel:          row.CLIModel,
			Origin:            origins[conversationID],
			QueuedMessages:    int32(h.deps.Queue.Count(conversationID)), // #nosec G115 -- 一条会话排着的消息数
		}
		if c := h.deps.Work.Of(conversationID); c.Any() {
			summary.BackgroundWork = &agentrewire.BackgroundWork{Agents: int32(c.Agents), Commands: int32(c.Commands)}
		}
		// Origin 只标在**别的对端**发起的那些会话上。空 origin 的语义是
		// ResolveSessionPeer 的入口约定 ——「省略 = 调用方自己的对端」—— 而清单是客户端
		// 学 origin 的唯一来源:它会把这里交出的值原样带回此后每一次 attach / pull /
		// 控制请求。把调用方自己的指纹写进来,它就会在**配对鉴权**的连接上也点名一个
		// origin,而配对身份点名任何 origin 都被 ResolveSessionPeer 拒掉;桌面端同时握
		// 着两条路径(直连有配对令牌时走 auth.connect,中转恒走 auth.account,谁先到谁
		// 胜),路径一切换就连自己的会话都补不齐 —— 规格的硬不变量正是「路径切换不得使
		// 事件游标失效」。
		if accountWide && row.PeerFingerprint != peer {
			summary.PeerFingerprint = string(row.PeerFingerprint)
		}
		out.Sessions = append(out.Sessions, summary)
	}
	out.Total = total
	// 游标按**读到的行数**推进而不是按交出去的条数:上面跳过的坏行仍然占着存储里的
	// 一个位置,按条数推进会让下一页把它后面那条重新读一遍。
	if limit > 0 && int64(offset+len(rows)) < total {
		out.HasMore = true
		out.Cursor = wire.EncodeSessionListCursor(offset + len(rows))
	}
	return out, nil
}

// runningCountCeiling 是数「在跑几条」时一次最多取回几行。
//
// 有上界不是精度上的妥协:一台机器同时跑几百轮在物理上不成立,而无界的取回正是这条
// RPC 要消灭的东西。真撞到上界时报的是上界,读作「多到不必再精确」。
const runningCountCeiling = 200

// Counts 交出这台机器此刻的三个数:一共多少条、在跑几条、几条在等用户。
//
// 它与 List 分开,是因为调用方(设备卡片)要的从来不是清单 —— 拿 list 数这三个数,
// 得先把整台机器的摘要搬过线,而那正是设备页变卡的原因。
//
// 范围与 List 同一条判据:默认是调用方自己的对端,daemon 已登录且账号相同时放宽到
// 全部对端。「在等用户」是**实时**判断(backend 有没有阻塞中的 waiter),只在运行中
// 的那几条上问 —— 别的状态不可能有活的 waiter。
func (h *SessionCatchupHandlers) Counts(ctx context.Context) (*agentrewire.SessionCountsResponse, error) {
	peer := peerFingerprint(ctx)
	accountWide := hasLoggedInAccount(ctx, h.deps.LoggedInAccountID)

	var (
		out     = &agentrewire.SessionCountsResponse{}
		running []SessionRecord
		err     error
	)
	if accountWide {
		wide, ok := h.deps.Sessions.(interface {
			CountAll(ctx context.Context, filter SessionListFilter) (int64, error)
			ListAllByLifecycle(ctx context.Context, state string, limit int) ([]SessionRecord, error)
		})
		if !ok {
			return nil, fmt.Errorf("count all sessions: account visibility is not wired")
		}
		out.Total, err = wide.CountAll(ctx, SessionListFilter{})
		if err == nil {
			running, err = wide.ListAllByLifecycle(ctx, wire.SessionLifecycleRunning, runningCountCeiling)
		}
	} else {
		out.Total, err = h.deps.Sessions.Count(ctx, peer, SessionListFilter{})
		if err == nil {
			running, err = h.deps.Sessions.ListByLifecycle(ctx, peer, wire.SessionLifecycleRunning, runningCountCeiling)
		}
	}
	if err != nil {
		// 报错而不是回三个 0:0 与「数不出来」在卡片上长得一模一样。
		return nil, fmt.Errorf("count sessions: %w", err)
	}

	out.Running = int64(len(running))
	// 主对话那一轮结束、AI 还在后台干活的会话也算在跑。
	midTurn := make(map[string]bool, len(running))
	for _, row := range running {
		midTurn[row.PeerSessionID] = true
	}
	scope := &peer
	if accountWide {
		scope = nil
	}
	for _, id := range h.deps.Work.withAgents(scope) {
		if !midTurn[id] {
			out.Running++
		}
	}
	for _, row := range running {
		if h.waitingForInput(ctx, row, row.PeerSessionID) {
			out.Waiting++
		}
	}
	return out, nil
}

// Pull 按游标取回该会话其后的通知(seq 升序),并一并交出该会话现存最老的 seq。
// The optional origin peer is resolved at the account gate before it reaches
// the composite session key; omitted origin remains the caller's own peer.
//
// 现存最老的 seq 每页都报:转录本身不回收(规格 2026-08-18 决策 8),但库可能被从
// 外部恢复或截断,客户端的游标于是落在一段已经不存在的区间里。
// 不报下界,它拉到的每一页第一条都比 游标+1 大,只能当成跳号丢弃并再拉一次同一页 ——
// 游标永远推不动,此后连实时通知也全被判成跳号,会话没有错误、没有跳号地冻住。
// 读不出下界不让整页拉取失败:内容比下界重要,客户端按 0(=不知道)处理即可。
func (h *SessionCatchupHandlers) Pull(ctx context.Context, request *agentrewire.SessionPullRequest) (*agentrewire.SessionPullResponse, error) {
	peer, err := ResolveSessionPeer(ctx, devicefp.Initiator(request.GetPeerFingerprint()), h.deps.LoggedInAccountID)
	if err != nil {
		return nil, err
	}
	if err := ErrInvalidConversationID(request.GetConversationId()); err != nil {
		return nil, err
	}
	sid := request.GetConversationId()
	// 下界先读:两次读之间老前缀随时可能消失(库被从外部恢复或截断)。先读页、后读下界,
	// 下界就会涨到页里那些行**之上** —— 客户端拿它复位游标(复位跑在重放之前),这一整页
	// 已经拿到手的行会被当成重复全部丢掉,一段本来读得到的转录凭空消失。反过来先读下界
	// 只会偏小,偏小最多让客户端少复位一次,拉下一页时自然拿到新的下界。
	oldest, err := h.deps.DurableFrames.OldestSeq(ctx, peer, sid)
	if err != nil {
		oldest = 0
	}
	rows, hasMore, err := h.deps.DurableFrames.ListSince(ctx, peer, sid, request.GetCursor(), clampPullLimit(int(request.GetLimit())))
	if err != nil {
		return nil, fmt.Errorf("pull notifications: %w", err)
	}
	// 空页保持游标不变:回退到 0 会让客户端把整段转录重放一遍。
	out := &agentrewire.SessionPullResponse{Cursor: request.GetCursor(), HasMore: hasMore, OldestSeq: oldest}
	out.Notifications = make([]*agentrewire.DurableNotification, 0, len(rows))
	for _, row := range rows {
		// 行上交出的就是这一帧的 protobuf 通知:盖上序号直接转交。盖不上(空通知 / 没有
		// 载荷)整页报错 —— 交出一个没有内容的号,客户端会把游标推过它,那一帧就永久缺失了。
		if !protowire.SetNotificationSeq(row.Notification, row.Seq) {
			return nil, fmt.Errorf("durable notification seq %d has no payload", row.Seq)
		}
		out.Notifications = append(out.Notifications, &agentrewire.DurableNotification{
			Seq:     row.Seq,
			Payload: row.Notification,
			// 报不出时刻的对端交出 0,这里照样转交 0:「不知道」不能在中途被补成当下。
			Createtime: row.Createtime,
		})
		out.Cursor = row.Seq
	}
	return out, nil
}

// PendingWaiters 返回该会话此刻仍在阻塞的全部待决策(R7)。
//
// 快照来自 daemon 内存里的 waiter,不来自数据库;会话行只用来解「这条会话是不是调用方
// 的、跑的是哪个 backend」。不属于调用方的会话、未实现审批协议的 backend,都回空列表
// 而不是报错 —— 两者都是正常情况,报错会让客户端误判为故障。
func (h *SessionCatchupHandlers) PendingWaiters(ctx context.Context, request *agentrewire.SessionPendingWaitersRequest) (*agentrewire.SessionPendingWaitersResponse, error) {
	row, err := h.findSession(ctx, request.GetConversationId(), devicefp.Initiator(request.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return &agentrewire.SessionPendingWaitersResponse{}, nil
	}
	out := protowire.WaiterSnapshotToProto(h.pendingWaiters(ctx, *row, request.GetConversationId()))
	if h.deps.PendingApprovals != nil && row.LifecycleState != wire.SessionLifecycleInterrupted {
		for _, a := range h.deps.PendingApprovals(request.GetConversationId()) {
			out.Approvals = append(out.Approvals, &agentrewire.PendingApproval{
				RequestId: a.RequestID, Kind: a.Kind, Title: a.Title, Summary: a.Summary, Createtime: a.CreatedAt,
			})
		}
	}
	return out, nil
}

// Attach 是显式接管的受理侧:校验这条会话确实是调用方的、且还接得回去,然后交回它
// 接着补齐要用的生命周期状态、backend 类型与此刻的最新 seq。
//
// 把推送目标真正改到这条连接上的动作在 daemon.go 的注册处,且只在本方法**成功返回
// 之后**执行 —— 被拒的接管不得改变任何东西。
func (h *SessionCatchupHandlers) Attach(ctx context.Context, request *agentrewire.SessionAttachRequest) (*agentrewire.SessionAttachResponse, error) {
	row, err := h.findSession(ctx, request.GetConversationId(), devicefp.Initiator(request.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	if row == nil {
		// 接管会改变通知的推送目标,允许接管别人的(或不存在的)会话等于把别人的事件流
		// 引到自己的连接上。
		return nil, agentruntime.ErrSessionNotFound
	}
	if row.LifecycleState == wire.SessionLifecycleInterrupted {
		// R10「不可续跑」:那一轮的子进程随上一个 daemon 进程消亡了,接回实时流等于让
		// 客户端对着一条永远不会再产出任何东西的会话无限期等下去。历史仍可 Pull。
		return nil, agentruntime.ErrNoActiveTurn
	}
	latest, err := h.deps.DurableFrames.LatestSeq(ctx, row.PeerFingerprint, row.PeerSessionID)
	if err != nil {
		return nil, fmt.Errorf("read latest seq: %w", err)
	}
	return &agentrewire.SessionAttachResponse{
		ConversationId: request.GetConversationId(),
		BackendType:    row.BackendType,
		LifecycleState: row.LifecycleState,
		LatestSeq:      latest,
	}, nil
}

// findSession resolves an omitted origin to the caller's own peer, or an
// authorized claimed-account origin to that peer's row. Every per-session
// catch-up operation passes through this boundary.
func (h *SessionCatchupHandlers) findSession(ctx context.Context, conversationID string, originPeer devicefp.Initiator) (*SessionRecord, error) {
	if err := ErrInvalidConversationID(conversationID); err != nil {
		return nil, err
	}
	peer, err := ResolveSessionPeer(ctx, originPeer, h.deps.LoggedInAccountID)
	if err != nil {
		return nil, err
	}
	row, err := h.deps.Sessions.Find(ctx, peer, conversationID)
	if err != nil {
		return nil, fmt.Errorf("find session: %w", err)
	}
	return row, nil
}

// ResolveSessionPeer selects the caller's own peer for an omitted origin. A
// named origin is an account-level capability: pairing alone never grants it,
// and a personal token holds it for reads only — its chat and approve reach just
// the sessions recorded under its own fingerprint (auth.RequireOwnSession).
func ResolveSessionPeer(ctx context.Context, originPeer devicefp.Initiator, loggedInAccountID func() string) (devicefp.Initiator, error) {
	ownPeer := peerFingerprint(ctx)
	if originPeer == "" {
		return ownPeer, nil
	}
	if !hasLoggedInAccount(ctx, loggedInAccountID) {
		return "", rpcerror.ErrUnauthorized
	}
	if err := auth.RequireOwnSession(ctx, string(originPeer)); err != nil {
		return "", err
	}
	return originPeer, nil
}

// RequireLoggedInAccount 是「调用方连接以本机登录的那个账号鉴权」这道闸(控制台):没
// 登录、账号不符、或只是配对过的对端一律 ErrUnauthorized。
func RequireLoggedInAccount(loggedInAccountID func() string) func(context.Context) error {
	return func(ctx context.Context) error {
		if !hasLoggedInAccount(ctx, loggedInAccountID) {
			return rpcerror.ErrUnauthorized
		}
		return nil
	}
}

func hasLoggedInAccount(ctx context.Context, loggedInAccountID func() string) bool {
	if loggedInAccountID == nil {
		return false
	}
	accountID := loggedInAccountID()
	if accountID == "" {
		return false
	}
	if c := connection.FromContext(ctx); c != nil {
		auth := c.Auth()
		return auth.AccountID != "" && auth.AccountID == accountID
	}
	return false
}

// waitingForInput 现算「这条会话是不是正在等用户操作」:问 backend 此刻有没有阻塞中的
// waiter(R11)。它永远不落库 —— 落库的等待标志会活过 daemon 重启,变成一个没人能回答
// 的问题(那一轮的子进程已经不在了)。
func (h *SessionCatchupHandlers) waitingForInput(ctx context.Context, row SessionRecord, conversationID string) bool {
	snap := h.pendingWaiters(ctx, row, conversationID)
	return len(snap.ToolPermissions) > 0 || len(snap.AskUserQuestions) > 0
}

// pendingWaiters 问该会话的 backend 要一份 waiter 快照。backend 没注册、或没实现审批
// 协议时回零值 —— 未实现者返回空列表而非报错是 R7 明写的。
//
// 问的是**折算过的进程内会话键**(runtimeSessionID):backend 的 waiter 表是进程内一份、
// 只按 int64 索引,而线上的身份是一个 uuid。
//
// 中断态会话一律不问 backend:那一轮的子进程随上一个 daemon 进程消亡了(R10),它不可能
// 还有活的 waiter,任何答案都只会是别人的。
func (h *SessionCatchupHandlers) pendingWaiters(ctx context.Context, row SessionRecord, conversationID string) agentruntime.WaiterSnapshot {
	if row.LifecycleState == wire.SessionLifecycleInterrupted {
		return agentruntime.WaiterSnapshot{}
	}
	rt := h.deps.RuntimeFor(engine_profile_entity.BackendType(row.BackendType))
	if rt == nil {
		return agentruntime.WaiterSnapshot{}
	}
	lister, ok := rt.(agentruntime.WaiterLister)
	if !ok {
		return agentruntime.WaiterSnapshot{}
	}
	return lister.PendingWaiters(ctx, runtimeSessionID(conversationID))
}

// clampPullLimit 把客户端报的单页条数收进 daemon 的上限。
func clampPullLimit(limit int) int {
	if limit <= 0 {
		return wire.DefaultSessionPullLimit
	}
	if limit > wire.MaxSessionPullLimit {
		return wire.MaxSessionPullLimit
	}
	return limit
}
