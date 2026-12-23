// Package openclaw implements the AgentRE runtime backed exclusively by the
// OpenClaw Gateway WebSocket RPC protocol. It never invokes OpenClaw through
// ACP, HTTP, CLI, or an embedded process.
package openclaw

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
)

// ConfigResolver 把这一轮的后端视图（引擎配置摊成的那份）解成 Gateway 连接配置：地址取自
// 它，设备本地的 token 按它的同步身份找槽位。交的是视图本身而不是一个 ID —— 视图不是
// 哪张表的一行，没有可查的 ID。
type ConfigResolver interface {
	ResolveOpenClawConfig(ctx context.Context, backend *engine_profile_entity.Backend) (openclawgateway.Config, error)
}

type ConfigResolverFunc func(context.Context, *engine_profile_entity.Backend) (openclawgateway.Config, error)

func (f ConfigResolverFunc) ResolveOpenClawConfig(ctx context.Context, backend *engine_profile_entity.Backend) (openclawgateway.Config, error) {
	return f(ctx, backend)
}

type Runtime struct {
	resolverMu sync.RWMutex
	resolver   ConfigResolver

	// mu 护着下面几张表:「有没有在跑的一轮」与收下一条消息必须是同一次判定。
	mu     sync.RWMutex
	active map[int64]*activeTurn
	// starting 是正在连接网关、还没登记进 active 的会话。
	starting map[int64]bool
	// held 是扣在 agentre 这边、留给下一轮的消息;sent 是交给网关、还没说读到的(见 steer.go)。
	held *agentruntime.NextTurnSteers
	sent *agentruntime.SteerLedger
	// links 是每条会话的网关连接,autoTurns 是宿主对网关自己那几轮的订阅(见 link.go)。
	links     map[int64]*link
	autoTurns map[int64]*orderedpipe.Pipe[agentruntime.AutonomousTurn]
	// turnSeq 会话无关的轮计数器:每轮 Run 入口递增一次,赋给 activeTurn.turnToken,
	// 值随 RunResult 暴露给 chat_svc。openclaw 每会话同时至多一轮(register 会拒绝
	// 重入),token 用于区分「调用方想中断的那一轮」与「当前活跃轮」:旧轮已结束、
	// 新轮已起时带旧 token 的 abort 是 stale no-op(决策 1)。
	turnSeq atomic.Uint64
	// spend 按会话 id 存 *sessionSpend(见 history_usage.go)。
	spend sync.Map
}

var defaultRuntime = New(nil)

func init() {
	agentruntime.RegisterRuntime(engine_profile_entity.TypeOpenClaw, defaultRuntime)
}

func RegisterConfigResolver(resolver ConfigResolver) {
	defaultRuntime.SetConfigResolver(resolver)
}

func New(resolver ConfigResolver) *Runtime {
	return &Runtime{
		resolver: resolver, active: make(map[int64]*activeTurn), starting: make(map[int64]bool),
		links: make(map[int64]*link), autoTurns: make(map[int64]*orderedpipe.Pipe[agentruntime.AutonomousTurn]),
		held: agentruntime.NewNextTurnSteers(engine_profile_entity.TypeOpenClaw), sent: agentruntime.NewSteerLedger(),
	}
}

func (r *Runtime) SetConfigResolver(resolver ConfigResolver) {
	r.resolverMu.Lock()
	r.resolver = resolver
	r.resolverMu.Unlock()
}

func (r *Runtime) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:         true,
		capability.CapExecApproval:  true,
		capability.CapAnswerUserAsk: true,
		// 运行中的消息插进当前 run,或扣到轮末(见 steer.go)。
		capability.CapSteer:       true,
		capability.CapCancelSteer: true,
		capability.CapDrainSteer:  true,
		// 命令转到后台、跑完之后,网关自己开一轮处理结果(见 link.go)。
		capability.CapAutonomousTurn: true,
		// 只有 chat.send 开的轮次收图片;别的到开轮时才知道,那时明确报错。
		capability.CapImageInput: true,
	}}
}

func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if req.Backend == nil || !req.Backend.IsOpenClaw() {
		return nil, nil, fmt.Errorf("openclaw runtime: OpenClaw backend is required")
	}
	if req.SessionID <= 0 {
		return nil, nil, fmt.Errorf("openclaw runtime: chat session ID is required")
	}
	if !r.beginStart(req.SessionID) {
		return nil, nil, errAlreadyActive
	}
	events, result, err := r.start(ctx, req)
	if err != nil {
		r.abandonStart(req.SessionID)
		return nil, nil, err
	}
	return events, result, nil
}

var errAlreadyActive = errors.New("openclaw runtime: session already has an active turn")

// start 连上网关、提交这一轮的输入并登记它。
func (r *Runtime) start(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	// 本地 runtime 只收得到本机网关的档：指向本机指纹的档（R13 认领后本地 backend 的
	// DeviceID == 本机指纹）在这里不是「远端」，而另一台机器的 OpenClaw 档在
	// resolveBackend 就已拒绝、也到不了本地 runtime。是否拿得到远端 secret 由
	// config resolver 定夺（远端档的 resolver 会回 ErrOpenClawRemoteSecretUnavailable），
	// 这里不再用 DeviceID 非空当「远端」拦——那会把本机档误杀。
	// 已有网关会话的会话带着持久化的 key 续上,存的是什么值就原样用什么。新会话的 key
	// 来自这条对话的全局身份:引擎配置 id 与会话 id 都是本地
	// 编号,两台桌面端会重号,不能拿来命名网关会话。
	sessionKey := strings.TrimSpace(req.ProviderSessionID)
	if sessionKey == "" {
		conversationID := strings.TrimSpace(req.ConversationID)
		if conversationID == "" {
			return nil, nil, fmt.Errorf("openclaw runtime: conversation id is required to create a session key")
		}
		sessionKey = "agentre:" + conversationID
	}
	r.resolverMu.RLock()
	resolver := r.resolver
	r.resolverMu.RUnlock()
	if resolver == nil {
		return nil, nil, fmt.Errorf("openclaw runtime: config resolver is unavailable")
	}
	config, err := resolver.ResolveOpenClawConfig(ctx, req.Backend)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(config.URL) == "" {
		config.URL = req.Backend.OpenClawGatewayURL
	}
	agentID := strings.TrimSpace(req.Backend.OpenClawAgentID)
	l, err := r.connect(ctx, req.SessionID, config, sessionKey, agentID)
	if err != nil {
		return nil, nil, err
	}
	events, result, err := l.submit(ctx, req)
	if errors.Is(err, openclawgateway.ErrDisconnected) && ctx.Err() == nil {
		// 连接断了，这一轮的消息还没发出去：换一条连接再开一次，只这一次。
		logger.Ctx(ctx).Warn("openclaw.Runtime.start: connection lost before the message was sent; starting on a new one",
			zap.Int64("sessionId", req.SessionID), zap.Error(err))
		if err = l.dial(ctx); err == nil {
			events, result, err = l.submit(ctx, req)
		}
	}
	if err != nil {
		// 还等着网关的 run 时,连接接着守。
		go l.carryOn()
		if ctx.Err() != nil {
			return nil, nil, agentruntime.ErrAborted
		}
		return nil, nil, err
	}
	return events, result, nil
}

// connect 交出这一轮用的连接:会话还留着的接着用,没有就新连一条。
func (r *Runtime) connect(ctx context.Context, sessionID int64, config openclawgateway.Config, sessionKey, agentID string) (*link, error) {
	l, err := r.claim(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if l != nil && (l.ctx.Err() != nil || !l.serves(config, sessionKey, agentID)) {
		l.release()
		l = nil
	}
	switch {
	case l == nil:
		l = r.newLink(sessionID, config)
		l.sessionKey, l.requestedKey, l.agentID = sessionKey, sessionKey, agentID
		if err = l.dial(ctx); err != nil {
			l.cancel()
		}
	case !l.client.Connected():
		// 断着的连接要等退避才重连,用户的一轮不等它。
		if err = l.dial(ctx); err != nil {
			go l.carryOn()
		}
	}
	switch {
	case err == nil:
		return l, nil
	case ctx.Err() != nil:
		// 用户在握手期间点了停止 —— 是中止不是故障。
		return nil, agentruntime.ErrAborted
	}
	return nil, err
}

// submit 提交这一轮的输入并登记它。出错时这一轮没有开起来；错误是 ErrDisconnected 时消息确定没有
// 发出去。发出去之后才断线的不算出错：网关可能已经收下，这一轮照常等它的结果。
func (l *link) submit(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r, client := l.runtime, l.client
	modelOverride := ""
	if hasGrantedScope(l.hello.Auth.Scopes, "operator.admin") {
		modelOverride = strings.TrimSpace(req.Backend.OpenClawDefaultModel)
	}
	// 开轮对账是尽力而为:待审批本来也会通过 exec.approval.requested 事件到达,而
	// exec.approval.list 在真实网关上只对创建该审批的连接/管理员可见,拿不到属常态。
	// 早期版本把这里当致命错误,结果用户在这一次 RPC 往返期间点停止 → ctx cancel →
	// 整轮以「故障」收场,会话卡死在 running。ctx 被取消要明确回 ErrAborted。
	initialApprovals, listErr := listExecApprovals(ctx, client)
	if listErr != nil {
		if ctx.Err() != nil {
			return nil, nil, agentruntime.ErrAborted
		}
		if errors.Is(listErr, openclawgateway.ErrDisconnected) {
			return nil, nil, listErr
		}
		initialApprovals = nil
	}

	runID := uuid.NewString()
	// 开轮默认走 chat.send:网关只在这条路径上把「发起该轮的设备」记成审批 reviewer
	// (server 侧 ApprovalReviewerDeviceId),agent 方法不绑 —— 用 agent 起轮，本设备
	// 就看不到自己这一轮触发的 exec 审批,工具调用会一直挂着等一个永远看不见的决策。
	// 唯一的例外是 admin 下发 model override:chat.send 没有 model 参数,而 admin
	// 连接本来就能看见全部审批,不依赖 reviewer 绑定。
	// chat.send 起的轮次不会广播 agent/chat 事件 —— 网关只发给
	// sessions.messages.subscribe 的订阅者。订阅不了就只能退回 agent(它广播),
	// 宁可丢掉审批可见性也不能让整轮没有流式输出。
	useChatSend := modelOverride == "" && l.has(chatSendMethod) && l.has(sessionSubscribeMethod)
	attachments := imageAttachments(req.UserBlocks)
	if !useChatSend && len(attachments) > 0 {
		return nil, nil, i18n.NewError(ctx, code.EngineProfileTypeUnsupported)
	}
	l.keyCanonical = l.keyCanonical || strings.TrimSpace(req.ProviderSessionID) != ""
	if useChatSend && !l.subscribed {
		if err := l.subscribe(ctx); err != nil {
			return nil, nil, fmt.Errorf("openclaw runtime: subscribe session messages: %w", err)
		}
	}
	queueMode := ""
	if l.owed > 0 {
		// 网关随时可能为后台命令开 run。不点名的话,消息会被并进那个 run,回答算到它头上,这一轮
		// 只收到一条空回执。
		queueMode = queueModeFollowup
	}
	turnMethod := "chat.send"
	var turnParams any = chatSendRequest{
		QueueMode:      queueMode,
		Message:        req.UserText,
		AgentID:        l.agentID,
		SessionKey:     l.sessionKey,
		IdempotencyKey: runID,
		Attachments:    attachments,
	}
	if !useChatSend {
		turnMethod = "agent"
		turnParams = struct {
			Message        string `json:"message"`
			AgentID        string `json:"agentId,omitempty"`
			Model          string `json:"model,omitempty"`
			SessionKey     string `json:"sessionKey"`
			Deliver        bool   `json:"deliver"`
			IdempotencyKey string `json:"idempotencyKey"`
		}{
			Message:        req.UserText,
			AgentID:        l.agentID,
			Model:          modelOverride,
			SessionKey:     l.sessionKey,
			Deliver:        false,
			IdempotencyKey: runID,
		}
	}
	// 账本要认出哪些消息是这一轮新写的,得赶在提交之前读:快的 run 提交完就可能已经写了。
	// 接着用的连接从上一轮记到的地方接着记。
	if l.mark == nil && l.has(chatHistoryMethod) {
		l.mark = historyBaseline(ctx, client, l.sessionKey)
	}
	var ack struct {
		RunID      string `json:"runId"`
		Status     string `json:"status"`
		SessionKey string `json:"sessionKey"`
	}
	l.known[runID] = true
	callErr := client.Call(ctx, turnMethod, turnParams, &ack)
	if callErr == nil && strings.TrimSpace(ack.RunID) != "" {
		runID = strings.TrimSpace(ack.RunID)
	}
	// chat.send 只回 {runId,status};规范化后的 key 来自订阅应答,agent 则回在 ack 里。
	if callErr == nil && strings.TrimSpace(ack.SessionKey) != "" {
		l.sessionKey, l.keyCanonical = strings.TrimSpace(ack.SessionKey), true
	}
	if errors.Is(callErr, openclawgateway.ErrNotSent) || callErr != nil &&
		!errors.Is(callErr, openclawgateway.ErrDisconnected) && !errors.Is(callErr, context.DeadlineExceeded) {
		return nil, nil, callErr
	}

	// 开轮前记下会话记录作基线 —— 收轮补 usage 时据此判断记录是否已刷新、里面的数字是不是
	// 这一轮写的。
	if l.has(sessionDescribeMethod) {
		record := describeSession(ctx, client, l.sessionKey)
		l.row = baselineOf(record)
		l.counted(record)
	}

	active := l.newTurn(ctx, runID)
	active.result.Model = modelOverride
	active.viaChatSend = useChatSend
	active.initialApprovals = initialApprovals
	if !r.register(active) {
		return nil, nil, errAlreadyActive
	}
	go func() {
		active.consume()
		l.carryOn()
	}()
	return active.out, active.result, nil
}

func hasGrantedScope(scopes []string, required string) bool {
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
}

func (r *Runtime) ResolveExecApproval(ctx context.Context, sessionID int64, approvalID, decision string) (agentruntime.ExecApprovalResolution, error) {
	r.mu.RLock()
	active := r.active[sessionID]
	r.mu.RUnlock()
	if active == nil {
		return agentruntime.ExecApprovalResolution{}, agentruntime.ErrNoActiveTurn
	}
	return active.resolveApproval(ctx, approvalID, decision)
}

func (r *Runtime) Abort(ctx context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	r.mu.Lock()
	active := r.active[sessionID]
	stale := active != nil && turnToken != 0 && active.turnToken != turnToken
	switch {
	case active == nil:
		// 轮次可能刚为一条「立即」让路而先结束:停止同样作废还没取走的消息。
		r.held.Withdraw(sessionID, "")
	case !stale:
		// 与 closeTurn 摘掉这一轮互斥:要么它按用户停止收场,要么上面那支作废消息。
		active.aborted = true
	}
	r.mu.Unlock()
	if active == nil {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	if stale {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}
	if err := active.abort(ctx); err != nil {
		return agentruntime.AbortOutcome{}, err
	}
	if active.own {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindAutonomous}, nil
	}
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

// beginStart 记下一条会话开始起轮;它已经有用户的一轮时返回 false。网关自己的那一轮不算:用户的
// 排在它后面(见 claim)。
func (r *Runtime) beginStart(sessionID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if active := r.active[sessionID]; active != nil && !active.own || r.starting[sessionID] {
		return false
	}
	r.starting[sessionID] = true
	return true
}

// abandonStart 收掉没起来的一轮:没有人会来取这期间排进来的消息,不能留给以后的某一轮。
func (r *Runtime) abandonStart(sessionID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.starting, sessionID)
	r.held.Forget(sessionID)
}

func (r *Runtime) register(active *activeTurn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[active.sessionID] != nil {
		return false
	}
	delete(r.starting, active.sessionID)
	r.active[active.sessionID] = active
	r.links[active.sessionID] = active.link
	r.held.EndHandoff(active.sessionID)
	return true
}

// beginClose 从此不再把消息交给网关:它的 run 已经结束。收场期间到达的扣下来,随下一轮发出。
func (r *Runtime) beginClose(active *activeTurn) {
	r.mu.Lock()
	active.closing = true
	r.mu.Unlock()
}

// closeTurn 摘掉这一轮并定下它怎么收场(见 agentruntime.TurnPreempt.Settle);没有正常结束的
// 一轮连同还扣着的消息一起作废,由宿主交还给用户。
func (r *Runtime) closeTurn(active *activeTurn) {
	r.mu.Lock()
	if r.active[active.sessionID] == active {
		delete(r.active, active.sessionID)
	}
	r.sent.Forget(active.sessionID)
	userStopped := active.aborted || active.ctx.Err() != nil
	// 网关那一轮出错时用户的下一轮正排着:扣着的消息归它。
	keepHeld := active.own && !userStopped && r.starting[active.sessionID]
	r.mu.Unlock()
	active.preempt.Settle(active.result, userStopped)
	if active.result.StopErr == nil && !userStopped || keepHeld {
		return
	}
	r.mu.Lock()
	r.held.Withdraw(active.sessionID, "")
	r.mu.Unlock()
}
