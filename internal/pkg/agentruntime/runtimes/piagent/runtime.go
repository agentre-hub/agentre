package piagent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/shellloc"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

var defaultRuntime = NewWithPool(agentruntime.DefaultCLISessionPool())

func init() {
	agentruntime.RegisterRuntime(engine_profile_entity.TypePiAgent, defaultRuntime)
}

type activeSession struct {
	// rt / sessionID / prepared / preempt 与 stream / interrupter 登记前写定,之后只读。
	rt          *Runtime
	sessionID   int64
	prepared    *preparedRun
	preempt     *agentruntime.TurnPreempt
	stream      steerStream
	interrupter interruptable
	// steers 见 steer.go。
	steers steering

	mu             sync.Mutex
	abortRequested bool
	// compact 标记这一轮是压缩:期间的插话不送进 pi。登记前写定,之后只读。
	compact bool
	// reportedModel 是 pi 这一轮在 usage 帧上报的模型(不含占位),轮末记进 CLI 模型账。
	reportedModel string
	// turnToken 本会话当前活跃轮的 per-turn token(决策 1):每轮入口递增,值随
	// RunResult 暴露给 chat_svc。Abort(turnToken!=0) 只在该 token 仍是当前活跃轮时
	// 才中断,否则 stale no-op。piagent 只有用户轮,被中断轮类型恒为 userTurn。
	turnToken atomic.Uint64
}

type Runtime struct {
	mu     sync.Mutex
	active map[int64]*activeSession
	// queryModels 是短命查询进程的测试缝，不接入会话池。
	queryModels func(context.Context, *pkgpi.Client) (pkgpi.ModelCatalog, error)
	prepared    map[int64]*preparedRun
	// held 按会话扣着留给下一轮的排队消息（见 steer.go），与 active/prepared
	// 同受 mu 保护：判「有没有在飞的一轮」与扣下消息必须原子。
	held *agentruntime.NextTurnSteers
	// steerWait 见 defaultSteerWait。
	steerWait time.Duration
	// pool 让 RPC 会话跨轮活着。pi 的启动参数(--session/--append-system-prompt/
	// --model/--thinking/--extension)在 spawn 时烤死且逐轮不变,每轮重起付的是进程
	// 启动 + 扩展加载的钱,买到的是一模一样的东西。
	pool *agentruntime.CLISessionPool

	// modelLocks 按会话串行化 SetCLIModel 与开轮（见 modelLock）。
	modelLocks sync.Map
	// modelFailures 按会话留着模型应用失败的原文，进程被清扫后 pill 仍读得到。
	modelFailures sync.Map
	cliModelMu    sync.Mutex
	cliRecords    map[int64]*piCLIRecord

	// locations 按会话给工具事件标上所在目录(Pi 没有结构化位置信号,从 bash 命令文本识别)。
	locations shellloc.Registry

	// exitWatches 让池里每个 RPC 进程只挂一个退出等待者(进程跨轮复用,见 evictIfExited)。
	exitWatches agentruntime.ExitWatches
}

type PreparedRun interface {
	Start(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error)
	Close(context.Context) error
}

type RunPreparer interface {
	PrepareRun(context.Context, agentruntime.RunRequest) (PreparedRun, error)
}

// PreparedRunIdentity is the optional pre-prompt identity boundary implemented
// by Pi prepared runs. Callers can persist the validated native session before
// Start transmits the prompt without widening the generic runtime contract.
type PreparedRunIdentity interface {
	PreparedRun
	ProviderSessionID() string
}

type preparedRun struct {
	runtime           *Runtime
	req               agentruntime.RunRequest
	sess              sessionHandle
	poolKey           string
	prepared          preparedTurnStream
	cwd               string
	modelID           string
	providerSessionID string

	startMu sync.Mutex
	started bool
	closed  bool
	close   sync.Once

	// begun 在这一轮登记进 active 之后、或确定开不起来时关闭。
	begun     chan struct{}
	beginOnce sync.Once
	// settled：这一轮已经收场,held 里剩下的归宿定了;discarded:没有正常结束,不再替它收
	// 排队消息。都由 Runtime.mu 保护。
	settled, discarded bool
}

func NewWithPool(pool *agentruntime.CLISessionPool) *Runtime {
	if pool == nil {
		pool = agentruntime.NewCLISessionPool(agentruntime.DefaultCLISessionIdleCap)
	}
	return &Runtime{
		active:     map[int64]*activeSession{},
		prepared:   map[int64]*preparedRun{},
		held:       agentruntime.NewNextTurnSteers(engine_profile_entity.TypePiAgent),
		steerWait:  defaultSteerWait,
		pool:       pool,
		cliRecords: map[int64]*piCLIRecord{},
		// Pi 的 bash 工具每条命令都在会话工作目录新起一个进程:cd 只作用于它所在的那次调用。
		locations: shellloc.Registry{Fresh: true},
	}
}

// sessionKey 把 chat session ID 翻成池键;形状由 agentruntime 统一决定。
func sessionKey(id int64) string {
	return agentruntime.SessionPoolKey(engine_profile_entity.TypePiAgent, id)
}

// launchIdentity 拼出「这个 RPC 进程是拿什么参数起来的」:model / thinking /
// system prompt / 供应商 / cwd / 挂上的 MCP server 全是 --model、--thinking、
// --append-system-prompt、--extension 这类命令行参数,进程起来之后改不了 —— 任一项
// 变了就只能重开一个,否则这一轮跑的是拿旧参数起来的进程。
//
// 比对与「未记录即已变」的判定都交给 CLISessionPool.GetWithIdentity(三个后端共用同
// 一条规则,各自只决定自己的字段集),身份随条目一起消失,不另开旁路表(池自行淘汰条目
// 时不回调本包,旁路表只增不减)。分隔符用 \x00:这些字段里 system
// prompt 是自由文本,用它才不会与内容串味。
func launchIdentity(req agentruntime.RunRequest, cwd string) string {
	thinking := ""
	if req.Backend != nil {
		thinking = req.Backend.ReasoningEffort
	}
	// 绑了供应商时 --model 是网关模型、只能随启动参数换,进身份;CLI 登录态的模型靠
	// set_model 热切换(决策 6),不进身份——换模型不逐出进程,spawn 仍按会话选择下发 --model。
	// 同理，绑定模型的仅文本能力写进 --extension 与 AGENTRE_PI_PROVIDERS，切了必须重起进程。
	model := ""
	textOnly := ""
	if req.EffectiveProviderKey() != "" {
		model = piModelFallback(req)
		if req.Effective != nil && req.Effective.TextOnly {
			textOnly = "text-only"
		}
	}
	names := make([]string, 0, len(req.MCPServers))
	for _, srv := range req.MCPServers {
		names = append(names, srv.Name)
	}
	sort.Strings(names)
	return strings.Join([]string{
		model,
		textOnly,
		thinking,
		req.SystemPrompt,
		req.EffectiveProviderKey(),
		cwd,
		strings.Join(names, ","),
		strconv.Itoa(boundContextWindow(req)),
	}, "\x00")
}

// boundContextWindow 是写进 Pi 的模型配置的上下文窗口。只有绑了供应商的会话才由 Agentre 给,
// 否则为 0。
func boundContextWindow(req agentruntime.RunRequest) int {
	if req.Effective == nil || req.EffectiveProviderKey() == "" {
		return 0
	}
	return req.Effective.ContextWindow
}

// acquireSession 拿到这条会话的常驻 RPC 会话,必要时重开。返回的池键为空表示这一轮
// 不进池(没有会话 id 的临时轮),由调用方自己收尾。
func (r *Runtime) acquireSession(req agentruntime.RunRequest, env map[string]string, cwd string) (sessionHandle, string, error) {
	if req.SessionID <= 0 {
		sess, err := sessionFactory(req, env, cwd)
		return sess, "", err
	}
	key := sessionKey(req.SessionID)
	identity := launchIdentity(req, cwd)
	// 启动身份变了(含池里那条从没记过身份)由池当场驱逐,见 GetWithIdentity。
	if v, ok := r.pool.GetWithIdentity(key, identity); ok {
		sess := v.(sessionHandle)
		if req.ProviderSessionID != "" && req.ProviderSessionID != sess.ID() {
			// 会话被换到了另一条原生 session(重生 / 外部改绑):池里那个进程是用
			// --session 钉在旧的那条上的,复用它等于往错的会话里写。
			r.pool.Remove(key)
		} else {
			return sess, key, nil
		}
	}
	sess, err := sessionFactory(req, env, cwd)
	if err != nil {
		return nil, "", err
	}
	r.pool.PutWithIdentity(key, identity, sess)
	return sess, key, nil
}

// returnUnstarted 归还一条取出后没能开轮的会话;上一代还登记着时会话归它用,不动。判断与
// 归还在同一把锁里,见 registerPrepared。
func (r *Runtime) returnUnstarted(sessionID int64, poolKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if poolKey != "" && r.prepared[sessionID] == nil {
		r.pool.MarkIdle(poolKey)
	}
}

func (r *Runtime) Capabilities() capability.Capabilities {
	return capability.Capabilities{
		Set: map[capability.Capability]bool{
			capability.CapSteer:               true,
			capability.CapAbort:               true,
			capability.CapImageInput:          true,
			capability.CapCompact:             true,
			capability.CapReportContextWindow: true,
			capability.CapForkSession:         true,
			capability.CapMCPTools:            true,
			// 留给下一轮的排队消息扣在 agentre 这边，轮末交回（见 steer.go）。
			capability.CapDrainSteer: true,
			// 某一条此刻撤不撤得回来见 SteerReceipt.Cancellable。
			capability.CapCancelSteer: true,
			// 力度经 --thinking 下发。
			capability.CapReasoningEffort: true,
			// 会话里能跑 agrctl 的记忆命令,带完整记忆段落。
			capability.CapMemory:                   true,
			capability.CapPluginSkillsSystemPrompt: true,
		},
	}
}

func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	prepared, err := r.PrepareRun(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	return prepared.Start(ctx)
}

func (r *Runtime) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (PreparedRun, error) {
	prepared, err := r.prepareRun(ctx, req)
	if err != nil {
		r.dropUnstarted(req.SessionID)
		return nil, err
	}
	return prepared, nil
}

// dropUnstarted 在一轮没能登记就失败时丢掉还扣着的消息:没有人会再来取,不能留给以后的某一轮。
func (r *Runtime) dropUnstarted(sessionID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prepared[sessionID] == nil {
		r.held.Forget(sessionID)
	}
}

func (r *Runtime) prepareRun(ctx context.Context, req agentruntime.RunRequest) (PreparedRun, error) {
	if req.Backend == nil {
		return nil, fmt.Errorf("agentruntime/runtimes/piagent: nil backend")
	}
	cwd := req.Cwd
	if cwd == "" {
		var err error
		cwd, err = agentruntime.ResolveAgentCwd(req.AgentID, req.AgentSyncID)
		if err != nil {
			return nil, err
		}
	}
	env, err := agentruntime.BuildPiAgentEnv(req.Backend, agentruntime.CLIDeps{
		Ctl: req.CtlCredentials(), Session: req.ConversationID,
	})
	if err != nil {
		logger.Ctx(ctx).Error("piagent runtime: BuildPiAgentEnv failed", zap.Int64("sessionID", req.SessionID), zap.Error(err))
		return nil, err
	}
	// 绑定供应商：APIKey 空视为配置错误（消息只含 provider key，不含密钥）；Pi 自己只拿会话
	// 网关 token 与网关地址（真实 key 只在网关里），没有网关同样是配置错误、不 spawn。
	// Effective 在 CLI 登录态也会以 Mode=native 的非 nil 配置下发，因此必须按
	// ProviderKey 判断是否真的绑定了 Agentre Provider，不能把非 nil 等同于已绑定。
	if effective := req.Effective; effective != nil {
		if providerKey := strings.TrimSpace(effective.ProviderKey); providerKey != "" {
			if strings.TrimSpace(effective.APIKey) == "" {
				return nil, fmt.Errorf("piagent runtime: provider %q has empty APIKey", providerKey)
			}
			env, err = agentruntime.BuildPiAgentProviderEnv(env, effective, agentruntime.CLIDeps{Token: req.GatewayToken, GatewayURL: req.GatewayURL})
			if err != nil {
				return nil, err
			}
		}
	}
	if req.SessionID > 0 {
		// 切换与开轮互斥:登记 prepared 之后 SetCLIModel 才会看到「轮中」。
		lk := r.modelLock(req.SessionID)
		lk.Lock()
		defer lk.Unlock()
	}
	modelID := piResultModelPlaceholder(req)
	var prepared *preparedRun
	for prepared == nil {
		sess, poolKey, err := r.acquireSession(req, env, cwd)
		if err != nil {
			r.noteCLIModelFailure(req, err)
			logger.Ctx(ctx).Error("piagent runtime: session factory failed", zap.Int64("sessionID", req.SessionID), zap.String("cwd", cwd), providerKeyField(req), zap.Error(err))
			return nil, err
		}
		if err := r.applyPendingCLIModel(ctx, req, sess); err != nil {
			// 进程本身没坏(还在旧模型上),留在池里;这一轮不开始。
			r.modelFailures.Store(req.SessionID, err.Error())
			r.returnUnstarted(req.SessionID, poolKey)
			return nil, err
		}
		candidate := &preparedRun{
			runtime:           r,
			req:               req,
			sess:              sess,
			poolKey:           poolKey,
			cwd:               cwd,
			modelID:           modelID,
			providerSessionID: strings.TrimSpace(sess.ID()),
			begun:             make(chan struct{}),
		}
		// 登记不上说明会话在取出之后被上一代的收尾或释放摘出了池(池会关掉它),另取一个。
		if r.registerPrepared(req.SessionID, candidate) {
			prepared = candidate
		}
	}
	if !req.Compact {
		if preparer, ok := prepared.sess.(turnStreamPreparer); ok {
			preparedStream, err := preparer.PrepareStreamTurn(
				ctx,
				req.UserText,
				req.CollaborationMode,
				extractImages(req.UserBlocks),
				turnSpec{forkAnchor: req.ForkAnchor, forkSession: req.ForkSession},
			)
			if err != nil {
				r.noteCLIModelFailure(req, err)
				_ = prepared.Close(context.Background())
				return nil, mapSessionError(err)
			}
			if !prepared.attachStream(preparedStream) {
				return nil, errPreparedRunClosed
			}
			prepared.providerSessionID = strings.TrimSpace(preparedStream.SessionID())
			if prepared.providerSessionID == "" {
				_ = prepared.Close(context.Background())
				return nil, errors.New("piagent runtime: prepared stream returned empty provider session id")
			}
		}
	}
	r.modelFailures.Delete(req.SessionID)
	return prepared, nil
}

// noteCLIModelFailure 会话选了 CLI 模型、进程却没能开出这一轮时,把原文留给 pill 的失效态
// (与 claudecode 同形:选择尚未被成功应用)。
func (r *Runtime) noteCLIModelFailure(req agentruntime.RunRequest, err error) {
	if req.SessionID > 0 && req.CLIModelMode != "" && req.EffectiveProviderKey() == "" {
		r.modelFailures.Store(req.SessionID, err.Error())
	}
}

// errPreparedRunClosed 表示这一轮在开始之前就被收掉了(会话被删除 / 宿主关机)。
var errPreparedRunClosed = errors.New("piagent runtime: prepared run closed")

// attachStream 把准备好的流交给这一轮。登记之后这一轮随时可能被别的 goroutine 收掉:收尾
// 没看到的流由这里收掉,并返回 false。
func (p *preparedRun) attachStream(prepared preparedTurnStream) bool {
	p.startMu.Lock()
	closed := p.closed
	if !closed {
		p.prepared = prepared
	}
	p.startMu.Unlock()
	if closed {
		_ = prepared.Close(context.Background())
	}
	return !closed
}

func (p *preparedRun) ProviderSessionID() string {
	if p == nil {
		return ""
	}
	return p.providerSessionID
}

func (p *preparedRun) Start(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	p.startMu.Lock()
	if p.closed {
		p.startMu.Unlock()
		return nil, nil, errPreparedRunClosed
	}
	if p.started {
		p.startMu.Unlock()
		return nil, nil, errors.New("piagent runtime: prepared run already started")
	}
	p.started = true
	p.startMu.Unlock()

	// 先登记这一轮的流再发 prompt:进程在这一轮里退出时,宿主要等这一轮交完。
	var exit *agentruntime.ProcessExitSource
	if reporter, ok := p.sess.(processExitReporter); ok {
		exit = reporter.ProcessExit()
	}
	closeTurn := exit.Open(agentruntime.ProcessStreamTurns)
	var (
		s   stream
		err error
	)
	switch {
	case p.req.Compact:
		s, err = p.sess.Compact(ctx)
	case p.prepared != nil:
		s, err = p.prepared.Start(ctx)
	default:
		s, err = p.sess.StreamTurn(
			ctx,
			p.req.UserText,
			p.req.CollaborationMode,
			extractImages(p.req.UserBlocks),
			turnSpec{forkAnchor: p.req.ForkAnchor, forkSession: p.req.ForkSession},
		)
	}
	if err != nil {
		closeTurn()
		_ = p.Close(context.Background())
		return nil, nil, mapSessionError(err)
	}
	if exit == nil {
		// 进程在这一轮开流时才起来(没有预先准备的那条路):这时才拿得到它的记录。
		if reporter, ok := p.sess.(processExitReporter); ok {
			exit = reporter.ProcessExit()
			closeTurn = exit.Open(agentruntime.ProcessStreamTurns)
		}
	}
	if exit != nil && p.poolKey != "" {
		rt, sessionID, poolKey, sess := p.runtime, p.req.SessionID, p.poolKey, p.sess
		rt.exitWatches.Arm(exit.Exited(), func() { rt.evictIfExited(sessionID, poolKey, sess) })
	}
	active := &activeSession{
		rt: p.runtime, sessionID: p.req.SessionID, prepared: p, preempt: agentruntime.NewTurnPreempt(),
		stream: p.sess.ActiveStream(), interrupter: p.sess.ActiveInterruptor(), compact: p.req.Compact,
		steers: newSteering(),
	}
	p.runtime.register(p.req.SessionID, active)
	p.markBegun()

	out := make(chan agentruntime.Event, 32)
	providerSessionID := p.providerSessionID
	if providerSessionID == "" {
		providerSessionID = strings.TrimSpace(p.sess.ID())
	}
	result := &agentruntime.RunResult{ProviderSessionID: providerSessionID, Model: p.modelID, TurnToken: active.turnToken.Add(1)}
	if exit != nil {
		result.ProcessID = exit.ProcessID()
		result.ProcessExit = exit
	}
	logFields := make([]zap.Field, 0, 7)
	logFields = append(logFields,
		zap.Int64("sessionId", p.req.SessionID),
		zap.Int64("agentId", p.req.AgentID),
		zap.String("cwd", p.cwd),
		zap.String("providerSessionId", result.ProviderSessionID),
		zap.String("model", result.Model),
		zap.Bool("compact", p.req.Compact),
	)
	logFields = append(logFields, providerKeyField(p.req))
	logger.Ctx(ctx).Info("piagent.Runtime: turn started", logFields...)

	go func() {
		defer closeTurn()
		defer close(out)
		defer p.runtime.unregister(p.req.SessionID, active)
		defer func() { p.release(result, active) }()
		drainStream(ctx, p.req, p.runtime.locations.For(p.req.SessionID, p.cwd), s, out, result, active)
	}()
	return out, result, nil
}

func (p *preparedRun) markBegun() {
	p.beginOnce.Do(func() {
		if p.begun != nil {
			close(p.begun)
		}
	})
}

// release 收尾一轮:干净结束的轮把 RPC 会话还给池留给下一轮,其余一律连会话一起收掉。
//
// 保守是刻意的 —— 取消 / 中断 / 出错之后进程处在什么状态无从判断,复用它就是把上一轮
// 的残留带进下一轮。异常路径因此退化成每轮一个进程,复用只发生在
// 完全正常的那条路上。
func (p *preparedRun) release(result *agentruntime.RunResult, active *activeSession) {
	if p.poolKey != "" && p.reusable(result, active) {
		if active != nil {
			active.mu.Lock()
			reported := active.reportedModel
			active.mu.Unlock()
			p.runtime.noteTurnModel(p.req.SessionID, p.sess, reported)
		}
		p.closeTurn(context.Background())
		return
	}
	_ = p.Close(context.Background())
}

// reusable 判定这一轮是否干净结束。
func (p *preparedRun) reusable(result *agentruntime.RunResult, active *activeSession) bool {
	if result == nil || result.StopErr != nil {
		return false
	}
	if active == nil {
		return true
	}
	active.rt.mu.Lock()
	tainted := active.steers.tainted
	active.rt.mu.Unlock()
	return !tainted && !active.wasAbortRequested()
}

// closeTurn 只收这一轮:关掉本轮的 stream,注销 prepared 登记并把 RPC 会话还给池。
func (p *preparedRun) closeTurn(ctx context.Context) {
	p.startMu.Lock()
	p.closed = true
	p.startMu.Unlock()
	p.close.Do(func() {
		if p.prepared != nil {
			_ = p.prepared.Close(ctx)
		}
		p.runtime.unregisterPrepared(p.req.SessionID, p, p.runtime.pool.MarkIdle)
		p.runtime.evictIfExited(p.req.SessionID, p.poolKey, p.sess)
	})
}

func (p *preparedRun) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.startMu.Lock()
	p.closed = true
	p.startMu.Unlock()
	p.markBegun()
	var closeErr error
	p.close.Do(func() {
		if p.prepared != nil {
			closeErr = p.prepared.Close(ctx)
		}
		// 归属守卫:一条会话上可能有一代已经被更新的一代顶掉(重连 / 抢跑),而池里那个
		// 条目此刻属于**新的**那一代。陈旧的收尾只收自己那一轮的 stream,绝不能把还在
		// 用的会话连同它的 RPC 进程和 MCP 配置一起收掉。
		// 注销的同时把条目从池里摘掉,免得下一轮捡到一个正在被收尾的会话。池自己也会关它
		// (带「优雅关闭 → 超时硬杀」的升级),但那是异步的。
		if !p.runtime.unregisterPrepared(p.req.SessionID, p, p.runtime.pool.Remove) {
			return
		}
		// 同步再关一次:失败路径要的是确定性的收尾,调用方返回时进程就该没了。
		// Close 是幂等的。
		if err := p.sess.Close(ctx); closeErr == nil && err != nil {
			closeErr = err
		}
	})
	return closeErr
}

func (r *Runtime) Abort(ctx context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	r.mu.Lock()
	a := r.active[sessionID]
	if a != nil && turnToken != 0 && a.turnToken.Load() != turnToken {
		r.mu.Unlock()
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}
	// 停止连同还扣着的排队消息一起丢:留着的话,下一轮收尾会替用户把它们跑起来。这一轮
	// 还在准备(尚未登记成活跃轮)时也一样 —— 压缩从准备阶段就开始扣消息。
	r.held.Withdraw(sessionID, "")
	if a == nil || a.interrupter == nil {
		if p := r.prepared[sessionID]; a == nil && p.hasBegun() {
			p.discarded = true // 正在收场:没读到的也不再留给下一轮
		}
		r.mu.Unlock()
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	before := a.steers.stopped
	a.steers.stopped = true
	r.mu.Unlock()
	a.setAbortRequested(true)
	if err := a.interrupter.Interrupt(ctx); err != nil {
		a.setAbortRequested(false)
		r.mu.Lock()
		a.steers.stopped = before
		r.mu.Unlock()
		return agentruntime.AbortOutcome{}, err
	}
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

func (p *preparedRun) hasBegun() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.begun:
		return true
	default:
		return false
	}
}

func (r *Runtime) register(sessionID int64, a *activeSession) {
	if sessionID <= 0 {
		return
	}
	r.mu.Lock()
	r.active[sessionID] = a
	r.mu.Unlock()
}

func (r *Runtime) unregister(sessionID int64, owner *activeSession) {
	if sessionID <= 0 || owner == nil {
		return
	}
	r.mu.Lock()
	if r.active[sessionID] == owner {
		delete(r.active, sessionID)
	}
	r.mu.Unlock()
}

// CloseSession 放掉某条会话此刻在飞的那一轮的 RPC 进程。会话被删除时由释放广播调到
// (agentruntime.CloseSessionEverywhere):会话都没了,这个进程再也不会有人用。
func (r *Runtime) CloseSession(ctx context.Context, sessionID int64) {
	if sessionID <= 0 {
		return
	}
	r.forgetCLIModel(sessionID)
	r.locations.Forget(sessionID)
	r.mu.Lock()
	owner := r.prepared[sessionID]
	r.held.Forget(sessionID)
	r.mu.Unlock()
	if owner != nil {
		if err := owner.Close(ctx); err != nil {
			logger.Ctx(ctx).Warn("piagent runtime: close session failed",
				zap.Int64("sessionID", sessionID), zap.Error(err))
		}
		return
	}
	// 没有在飞的轮时,这条会话的 RPC 会话正闲置在池里 —— 会话都被删了,它再也不会被
	// 谁用到。
	r.pool.Remove(sessionKey(sessionID))
}

// CloseAllSessions 收掉此刻在飞的每一轮的 RPC 进程,宿主关机时调。
//
// pi 的进程不进 CLISessionPool(每轮一个,轮末就关),所以宿主那两条只扫池的收尾路径
// 都够不着它:确认退出时正在跑的一轮,收尾靠的是 Start 那个 goroutine 里的 defer
// Close —— 宿主进程先它一步退出,而 pi 自带进程组、不会被连坐,留下的就是孤儿。
func (r *Runtime) CloseAllSessions(ctx context.Context) {
	r.modelFailures.Clear()
	r.cliModelMu.Lock()
	clear(r.cliRecords)
	r.cliModelMu.Unlock()
	r.mu.Lock()
	r.held.Clear()
	owners := make([]*preparedRun, 0, len(r.prepared))
	for _, owner := range r.prepared {
		owners = append(owners, owner)
	}
	r.mu.Unlock()
	for _, owner := range owners {
		if err := owner.Close(ctx); err != nil {
			logger.Ctx(ctx).Warn("piagent runtime: close session failed on shutdown", zap.Error(err))
		}
	}
}

// registerPrepared 让这一代成为会话的属主,前提是它手上的会话仍在池里;不在则不登记并返回
// false。这里与 unregisterPrepared 都在 r.mu 下改池的状态:注销与归还(或摘除)是一步,
// 上一代的收尾要么整个在登记之前,要么发现自己已不是属主。
func (r *Runtime) registerPrepared(sessionID int64, owner *preparedRun) bool {
	if sessionID <= 0 || owner == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if owner.poolKey != "" && !r.pool.Claim(owner.poolKey, owner.sess) {
		return false
	}
	r.prepared[sessionID] = owner
	r.held.EndHandoff(sessionID)
	return true
}

// unregisterPrepared 在这一代仍是属主时注销它,并用 settle 归还或摘除它的池条目。
func (r *Runtime) unregisterPrepared(sessionID int64, owner *preparedRun, settle func(poolKey string)) bool {
	if sessionID <= 0 || owner == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prepared[sessionID] != owner {
		return false
	}
	delete(r.prepared, sessionID)
	if !owner.settled {
		r.held.Forget(sessionID) // 这一轮没跑起来,理由同 dropUnstarted
	}
	if owner.poolKey != "" {
		settle(owner.poolKey)
	}
	return true
}

// evictIfExited 在 sess 的 RPC 进程已退出、且这条会话没有一轮占着它时,把它从池里摘掉。
// 空闲时退出的进程留在池里,下一次切换模型会写进已关闭的 stdin、下一轮则在死进程上失败,
// 白白失败一次;摘掉后前者得到 ErrNoActiveTurn、后者另起新进程。有一轮占着时不动:那一轮
// 的收尾自己会处理,而关掉会话会打断它。退出信号与每一轮的收尾都会调到这里。池键下已是
// 别的会话(新进程顶替了旧的)时 RemoveIf 不动。
func (r *Runtime) evictIfExited(sessionID int64, poolKey string, sess sessionHandle) {
	if poolKey == "" || r.turnInFlight(sessionID) {
		return
	}
	reporter, ok := sess.(processExitReporter)
	if !ok {
		return
	}
	exit := reporter.ProcessExit()
	if exit == nil {
		return
	}
	select {
	case <-exit.Exited():
		r.pool.RemoveIf(poolKey, sess)
	default:
	}
}

func (a *activeSession) setAbortRequested(requested bool) {
	a.mu.Lock()
	a.abortRequested = requested
	a.mu.Unlock()
}

func (a *activeSession) wasAbortRequested() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.abortRequested
}

func drainStream(ctx context.Context, req agentruntime.RunRequest, loc *shellloc.Tracker, s stream, out chan<- agentruntime.Event, result *agentruntime.RunResult, active *activeSession) {
	var usage *provider.Usage
	var stopErr error
	trackers := make(map[string]*subagentTracker)
	// 子代理的进度帧每次都带着全部消息,这里记着本轮报过哪些。
	reportedUsage := make(map[string]bool)
	echoed := false // 本轮已经说过「Pi 没有自己的窗口」
	// 实时流这一侧的 sink 就是"塞进 out";通道由 runtime 的读方并发消费,阻塞发送
	// 在这里是背压而不是死锁。闭包提到循环外,免得每条事件各造一个。
	stamper := newLocationStamper(loc)
	emitEvent := func(ev agentruntime.Event) { out <- stamper.stamp(ev) }
	for s.Next() {
		raw := s.Event()
		if raw.Kind == pkgpi.EventUserMessage {
			// Pi 把 steer 注入回显成 user message；认得出是哪一条才算读到。
			if steer, ok := active.readSteer(ctx, raw.QueuedID); ok {
				out <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{steer}}
			}
			continue
		}
		if passed := boundContextWindow(req); passed > 0 && raw.ContextWindow == passed {
			// Pi 报回来的就是写进它配置的那个,不是它自己的数字(见 ContextWindowUpdated)。
			if !echoed || result.ContextWindow > 0 {
				out <- agentruntime.ContextWindowUpdated{Model: req.EffectiveModelID()}
			}
			echoed, raw.ContextWindow, result.ContextWindow = true, 0, 0
		}
		contextWindowChanged := raw.ContextWindow > 0 && raw.ContextWindow != result.ContextWindow
		if contextWindowChanged {
			// Usage snapshots also carry the authoritative Pi window so it survives
			// a missing/failed round-end stats refresh and is persisted by chat_svc.
			result.ContextWindow = raw.ContextWindow
		}
		if raw.Kind == pkgpi.EventContextWindow && !contextWindowChanged {
			// Context window 未变化时不重复向前端 emit patch。
			raw.ContextWindow = 0
		}
		if raw.Kind == pkgpi.EventDone {
			// pkg/piagent 用 EventDone 标记底层流终止；runtime 在 loop 结束后统一
			// emit agentruntime.Done，避免向 chat_svc 重复发送 message_end。
			continue
		}
		if entries := subagentUsage(raw, reportedUsage); len(entries) > 0 {
			out <- agentruntime.UsageReported{Entries: entries}
		}
		if handleSubagentToolEvent(raw, emitEvent, trackers) {
			continue
		}
		if raw.Model != "" {
			// Pi 在 usage 帧上报真实模型 id；piagent 不绑 provider，靠这里把模型回
			// 吐给 chat_svc（result.Model → assistantMsg.Model）。上下文窗口只采用
			// Pi RPC get_state / get_session_stats 返回值，避免自定义 provider 复用
			// 公共模型名时被 Agentre catalog 的同名模型元数据错误覆盖。
			// 绑 provider 时上报值带 "agentre-<key>/" 前缀，剥掉后再吐给 chat_svc，
			// 让 transcript 的 model 字段是面向用户的原始模型 id（见 piUserModelID）。
			result.Model = piUserModelID(req, raw.Model)
			if active != nil {
				active.mu.Lock()
				active.reportedModel = result.Model
				active.mu.Unlock()
			}
		}
		events, u, err := translate(raw)
		for _, ev := range events {
			out <- stamper.stamp(ev)
		}
		if u != nil {
			usage = u
		}
		if err != nil {
			stopErr = err
		}
	}
	if anchorStream, ok := s.(userAnchorStream); ok {
		result.UserAnchor = anchorStream.UserAnchor()
	}
	if err := s.Err(); err != nil && stopErr == nil {
		stopErr = err
	}
	if active != nil && active.wasAbortRequested() {
		stopErr = agentruntime.ErrAborted
	}
	if usage != nil {
		result.Usage = usage
	}
	stopErr = mapSessionError(stopErr)
	result.StopErr = stopErr
	// 收场方式要在交出终局事件之前定下来:停给重发的一轮不算出错。
	active.settle(ctx, result)
	if stopErr != nil {
		if result.Preempted || errors.Is(stopErr, agentruntime.ErrAborted) || pkgpi.IsProcessExit(stopErr) {
			// Pi 的子代理跑在它自己的进程里:进程退出后没结束的运行不会再有结果,
			// 和用户中断一样记为已停止。
			finalizeAbortedSubagents(out, trackers)
		} else {
			finalizeIncompleteSubagents(out, trackers, true)
		}
	}
	if result.StopErr != nil {
		logPiFailureDiagnostics(ctx, req, s)
		logger.Ctx(ctx).Warn("piagent.drainStream: turn failed", piTurnLogFields(req, result, stopErr)...)
		out <- agentruntime.ErrorEvent{Err: stopErr}
		return
	}
	finalizeIncompleteSubagents(out, trackers, false)
	logger.Ctx(ctx).Info("piagent.Runtime: turn completed", piTurnLogFields(req, result, nil)...)
	out <- agentruntime.Done{}
}

func finalizeAbortedSubagents(out chan<- agentruntime.Event, trackers map[string]*subagentTracker) {
	finalizeTrackedSubagents(out, trackers, func(tracker *subagentTracker) bool {
		return tracker.abort()
	})
}

func finalizeIncompleteSubagents(out chan<- agentruntime.Event, trackers map[string]*subagentTracker, turnFailed bool) {
	finalizeTrackedSubagents(out, trackers, func(tracker *subagentTracker) bool {
		return tracker.finishIncomplete(turnFailed)
	})
}

func finalizeTrackedSubagents(out chan<- agentruntime.Event, trackers map[string]*subagentTracker, finalize func(*subagentTracker) bool) {
	toolCallIDs := make([]string, 0, len(trackers))
	for toolCallID := range trackers {
		toolCallIDs = append(toolCallIDs, toolCallID)
	}
	sort.Strings(toolCallIDs)
	for _, toolCallID := range toolCallIDs {
		tracker := trackers[toolCallID]
		if finalize(tracker) {
			out <- agentruntime.SubagentProgress{ToolCallID: toolCallID, Info: tracker.info()}
		}
		out <- agentruntime.SubagentDone{ToolCallID: toolCallID, Info: tracker.info()}
		delete(trackers, toolCallID)
	}
}

// handleSubagentToolEvent 把一条工具事件按子代理语义展开,展开出来的事件逐条交给
// emit。**收件方是一个 sink 而不是通道**:这里推的条数没有上限(consumeFinal 会把
// 子代理的每条内部消息各翻成一到两条事件,十几次工具调用是常态),而调用方未必有
// 并发消费者 —— 磁盘转录回放就是单线程边推边落的,给它一个有限容量的通道等于给
// 它设一个"推满就永久卡住"的上限。实时流那一侧自己把 sink 写成"塞进通道"。
func handleSubagentToolEvent(raw pkgpi.Event, emit func(agentruntime.Event), trackers map[string]*subagentTracker) bool {
	switch raw.Kind {
	case pkgpi.EventPreToolUse:
		tracker, spawn := defaultSubagentSelector.selectCandidate(raw.Tool.Name, raw.Tool.ID, raw.Tool.Input)
		call := agentruntime.ToolCall{
			ID: raw.Tool.ID, Name: raw.Tool.Name, Input: raw.Tool.Input,
			Canonical: recognizeCanonical(raw.Tool.Name, raw.Tool.Input),
		}
		if tracker != nil {
			call.Canonical = *spawn
			trackers[raw.Tool.ID] = tracker
		}
		emit(call)
		if tracker != nil {
			emit(agentruntime.SubagentStarted{ToolCallID: raw.Tool.ID, Info: tracker.info()})
		}
		return true
	case pkgpi.EventToolUseUpdate:
		tracker := trackers[raw.Tool.ID]
		if tracker == nil {
			return true
		}
		events, changed := tracker.consumeUpdate(raw.Tool.PartialResult)
		for _, event := range events {
			emit(event)
		}
		if changed {
			emit(agentruntime.SubagentProgress{ToolCallID: raw.Tool.ID, Info: tracker.info()})
		}
		return true
	case pkgpi.EventPostToolUse:
		tracker := trackers[raw.Tool.ID]
		if tracker == nil {
			return false
		}
		events, changed := tracker.consumeFinal(raw.Tool.Details, raw.Tool.IsError, raw.Tool.Content)
		for _, event := range events {
			emit(event)
		}
		if changed {
			emit(agentruntime.SubagentProgress{ToolCallID: raw.Tool.ID, Info: tracker.info()})
		}
		emit(agentruntime.SubagentDone{ToolCallID: raw.Tool.ID, Info: tracker.info()})
		delete(trackers, raw.Tool.ID)
		emit(agentruntime.ToolResult{ToolCallID: raw.Tool.ID, Content: raw.Tool.Content, IsError: raw.Tool.IsError})
		return true
	default:
		return false
	}
}

func mapSessionError(err error) error {
	if err == nil || !errors.Is(err, pkgpi.ErrSessionNotFound) {
		return err
	}
	return fmt.Errorf("%w: %w", agentruntime.ErrSessionNotFound, err)
}

type diagnosticsStream interface {
	Diagnostics() pkgpi.StreamDiagnostics
}

func logPiFailureDiagnostics(ctx context.Context, req agentruntime.RunRequest, s stream) {
	ds, ok := s.(diagnosticsStream)
	if !ok {
		return
	}
	d := ds.Diagnostics()
	if d.FinalErrorEventType == "" && d.FinalErrorStopReason == "" && d.FinalErrorFrame == "" {
		return
	}
	fields := []zap.Field{
		zap.Int64("sessionID", req.SessionID),
		zap.Int64("agentID", req.AgentID),
		zap.Bool("compact", req.Compact),
	}
	if d.FinalErrorEventType != "" {
		fields = append(fields, zap.String("piEventType", d.FinalErrorEventType))
	}
	if d.FinalErrorStopReason != "" {
		fields = append(fields, zap.String("piStopReason", d.FinalErrorStopReason))
	}
	// pkg/piagent 已把最终错误帧脱敏,这里只报体量,不复制内容。
	if d.FinalErrorFrame != "" {
		fields = append(fields, zap.Int("piFinalErrorFrameBytes", len(d.FinalErrorFrame)))
	}
	logger.Ctx(ctx).Debug("piagent.logPiFailureDiagnostics: turn failed diagnostics", fields...)
}

func providerKeyField(req agentruntime.RunRequest) zap.Field {
	if req.Effective != nil {
		return zap.String("providerKey", req.Effective.ProviderKey)
	}
	return zap.Skip()
}

func piTurnLogFields(req agentruntime.RunRequest, result *agentruntime.RunResult, err error) []zap.Field {
	fields := []zap.Field{
		zap.Int64("sessionID", req.SessionID),
		zap.Int64("agentID", req.AgentID),
		zap.Bool("compact", req.Compact),
	}
	fields = append(fields, providerKeyField(req))
	if result != nil {
		fields = append(fields,
			zap.String("providerSessionID", result.ProviderSessionID),
			zap.Int("contextWindow", result.ContextWindow),
		)
		if result.Usage != nil {
			fields = append(fields,
				zap.Int("promptTokens", result.Usage.PromptTokens),
				zap.Int("completionTokens", result.Usage.CompletionTokens),
				zap.Int("cachedTokens", result.Usage.CachedTokens),
				zap.Int("cacheCreationTokens", result.Usage.CacheCreationTokens),
				zap.Int("totalInputTokens", result.Usage.PromptTokens+result.Usage.CachedTokens+result.Usage.CacheCreationTokens),
			)
		}
	}
	if err != nil {
		fields = append(fields,
			zap.String("errorClass", fmt.Sprintf("%T", err)),
			zap.Int("errorBytes", len(err.Error())),
		)
	}
	return fields
}
