// Package claudecode 是 Anthropic Claude Code CLI 的 agent runtime,emit sealed
// agentruntime.Event。本包 init() 时把 *Runtime 注册到 agentruntime.RuntimeFor。
package claudecode

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/idgen"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// defaultRuntime 是包级单例,init() 时登记到 agentruntime.RuntimeFor 注册表。
var defaultRuntime = NewWithPool(agentruntime.DefaultCLISessionPool())

func init() {
	agentruntime.RegisterRuntime(engine_profile_entity.TypeClaudeCode, defaultRuntime)
}

// Default 返回包级默认 *Runtime,供 bootstrap 注入 SteerInbox / app shutdown
// 调 CloseAllSessions / chat_svc 删 session 调 CloseSession 等。
func Default() *Runtime { return defaultRuntime }

// sessionCacheCap = 8:与顶层 claudecode.go.claudeSessionCacheCap 一致。
const sessionCacheCap = 8

// Runtime claudecode runtime 实现。
type Runtime struct {
	// queryModels 是短命查询进程的测试缝，不接入会话池。
	queryModels func(context.Context, *claudecode.Client) (claudecode.ModelCatalog, error)
	// modelFailures 保留尚未建出进程时的模型应用错误，供会话失效态读取。
	modelFailures sync.Map

	// spawnLocks 按 session key 分桶串行化 acquireSession 的 get-or-spawn,只防同一
	// session 并发首轮 double-spawn。
	//
	// **绝不能退回单把全局锁**:acquireSession 在锁内做阻塞子进程操作(spawn + 同步
	// SetPermissionMode);某个 session 的 CLI 启动期挂起(实测:带 --mcp-config 的子轮
	// 卡在 MCP 初始化)会一直占着全局锁 → 其它**所有** session 的 turn 全
	// 堵在 acquireSession 的锁上,整个 claudecode runtime 宕掉(单聊不输出/停不掉/再发
	// 报 in-flight)。回归见 TestRun_BlockedSpawnDoesNotWedgeOtherSessions。
	//
	// 锁条目按 key 惰性创建后不回收:每个 session key 一把 *sync.Mutex(指针大小),
	// 数量随会话量有界增长,内存可忽略;删除会与并发 LoadOrStore 产生「同一 key 两把锁」
	// 的 double-spawn 竞态,故不做。
	spawnLocks sync.Map // key(string) → *sync.Mutex
	cache      *agentruntime.CLISessionPool
	steer      *httpgateway.SteerInbox
	hookLocs   *httpgateway.HookLocations
	// hookCLIPath 是注册进 PostToolUse hook 的可执行文件路径;bootstrap 注入
	// <AppDataDir>/bin/agrctl。为空时回落 os.Executable()(供 agentred 守护进程——它自带
	// claudecode 子命令)。见 hookBin。
	hookCLIPath string
}

// spawnLockFor 返回某 session key 专属的 get-or-spawn 锁(惰性创建)。
func (r *Runtime) spawnLockFor(key string) *sync.Mutex {
	v, _ := r.spawnLocks.LoadOrStore(key, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// New 默认 8 上限 LRU。
func New() *Runtime {
	return NewWithCap(sessionCacheCap)
}

// NewWithCap 仅供测试覆盖 LRU 触发场景(capacity=2 之类)。
func NewWithCap(capacity int) *Runtime {
	return NewWithPool(agentruntime.NewCLISessionPool(capacity))
}

func NewWithPool(pool *agentruntime.CLISessionPool) *Runtime {
	if pool == nil {
		pool = agentruntime.NewCLISessionPool(sessionCacheCap)
	}
	return &Runtime{cache: pool}
}

// SetSteerInbox 由 bootstrap 在 gateway.Start() 后注入。
func (r *Runtime) SetSteerInbox(ib *httpgateway.SteerInbox) { r.steer = ib }

// sessionKey 把 chat session ID 翻成池键。形状由 agentruntime 统一决定 —— 池是
// 进程级单例,claudecode 与 codex 共用同一个实例,裸会话 id 会让两个后端上的同号
// 会话互相顶掉。
func sessionKey(id int64) string {
	return agentruntime.SessionPoolKey(engine_profile_entity.TypeClaudeCode, id)
}

// Capabilities 返回 claudecode runtime 的能力矩阵 + permission mode 元数据。
func (r *Runtime) Capabilities() capability.Capabilities {
	return capability.Capabilities{
		Set: map[capability.Capability]bool{
			capability.CapSteer:       true,
			capability.CapCancelSteer: true,
			capability.CapDrainSteer:  true,
			capability.CapAbort:       true,
			// 停单个后台任务/子 agent(run_in_background)—— 实现 BackgroundTaskStopper,
			// 下发 control_request{stop_task};前端据此在后台任务面板/AgentSpawn 卡片显示停止按钮。
			capability.CapStopBackgroundTask: true,
			capability.CapSetPermission:      true,
			capability.CapAnswerUserAsk:      true,
			capability.CapToolPermission:     true,
			capability.CapForkSession:        true,
			// Claude Code 协议本身不报窗口;init 帧到了就报用户在 CLI 自己的设置里定下的
			// 那个,没有时只报模型,由宿主去查(见 ownContextWindow)。
			capability.CapReportContextWindow: true,
			// user frame 携带 base64 image content block(CLI stream-json 原生支持);
			// extractImages 从 RunRequest.UserBlocks 抽 inline 图片经 handle.Stream 透传。
			capability.CapImageInput: true,
			// RunRequest.MCPServers 注入支持:claudecode CLI 接受 --mcp-config 传入
			// 额外 MCP tool 服务器;org/subagent/hook 工具注入消费此 cap。
			capability.CapMCPTools: true,
			// CLI 在 run_in_background Bash 任务完成后自主跑续轮;实现 AutonomousTurnSource。
			capability.CapAutonomousTurn: true,
			// 接受 RunRequest.EnabledPlugins,spawn 时渲进 --settings 的 enabledPlugins。
			capability.CapSkills: true,
			// 力度经 --effort 下发(pkg/claudecode/args.go),spawn 时烤进子进程。
			capability.CapReasoningEffort: true,
			// 会话里能跑 agrctl 的记忆命令,带完整记忆段落。
			capability.CapMemory:                   true,
			capability.CapPromptSuggestion:         true,
			capability.CapGenerateTitle:            true,
			capability.CapRenameSession:            true,
			capability.CapPluginSkillsSystemPrompt: true,
		},
		PermissionModeMeta: capability.PermissionModeMeta{
			AllowedModes:         []string{"default", "acceptEdits", "plan", "bypassPermissions"},
			DefaultMode:          "acceptEdits",
			SwitchableDuringTurn: true,
			Order:                []string{"default", "acceptEdits", "plan", "bypassPermissions"},
			// 空串 = chat_svc 不显式落库,pkg/claudecode args.go:86 再兜底成 acceptEdits。
			LaunchDefaultMode: "",
		},
	}
}

// Steer 把 (queuedID, text) 投入到当前 turn 对应的 claude session UUID 的
// SteerInbox。语义同顶层 claudecode.go.Steer。
//
// 活跃判据是 mainThreadBusy —— 「CLI 主线此刻正在跑一轮」,用户轮(inTurn)与自主
// 续轮都算。插话只有插进主线那一轮才有意义:CLI 在跑轮时 PostToolUse hook 照常在
// 工具边界 drain inbox,排队消息进得去。主线空闲(含只有后台 subagent 活动轮在流)
// 时返 ErrNoActiveTurn,让调用方去正正经经起一轮。
//
// 曾经只认 inTurn(sess-3321):自主续轮期间的 Enqueue 被判成「无轮可插」,前端据此
// 按「turn 已结束」回退成普通 Send,往一个正在跑轮的 CLI 里写 user 帧;CLI 把它并进
// 当前那一轮而不单独起 init/result,于是 agentre 登记的 user 轮一帧都等不到,空转到
// startup 看门狗超时杀掉健康子进程,界面留下一串空 assistant 气泡,回答却全堆在自主
// 轮那条消息里。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, queuedID, text string) error {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return agentruntime.ErrNoActiveTurn
	}
	a := v.(*claudeActive)
	if !a.mainThreadBusy() {
		return agentruntime.ErrNoActiveTurn
	}
	if r.steer == nil {
		return errors.New("agentruntime/runtimes/claudecode: steer inbox not configured")
	}
	if agentruntime.IsCompactCommand(string(engine_profile_entity.TypeClaudeCode), text) {
		// hook 只会把文字塞给模型,执行不了命令:压缩要自己占一轮,排在它后面的等它压完。
		r.steer.PushSolo(a.sessionUUID, queuedID, text)
	} else {
		r.steer.Push(a.sessionUUID, queuedID, text)
	}
	// 诊断 steer 投递路径: 消息 push 进 inbox 的 key(inboxKey)。要和
	// httpgateway.serveHookInbox 的 sid 完全一致, hook 才能在工具边界 drain 到。
	// 不一致 → mid-turn 永远 drain 不到 → 只能等 turn 末 DrainPending。
	logger.Ctx(ctx).Debug("claudecode runtime: steer enqueued to inbox",
		zap.Int64("sessionID", sessionID),
		zap.String("inboxKey", a.sessionUUID),
		zap.String("queuedID", queuedID))
	return nil
}

// CancelSteer 撤回一条尚未被 hook 拉走的排队消息。语义同顶层 CancelSteer。
func (r *Runtime) CancelSteer(_ context.Context, sessionID int64, queuedID string) ([]string, error) {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return nil, agentruntime.ErrNoActiveTurn
	}
	a := v.(*claudeActive)
	if r.steer == nil || a.sessionUUID == "" {
		return nil, agentruntime.ErrNoActiveTurn
	}
	if queuedID == "" {
		// 撤回不是消费：不能走 Drain，它会把这批广播给 Run 的订阅方，被记成「AI 已取走」。
		items := r.steer.WithdrawAll(a.sessionUUID)
		out := make([]string, 0, len(items))
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out, nil
	}
	if r.steer.Remove(a.sessionUUID, queuedID) {
		return []string{queuedID}, nil
	}
	return nil, agentruntime.ErrSteerNotFound
}

// markIdle Run() 的 drain 完成后调用:清除 inTurn 标记。语义同顶层 markIdle。
func (r *Runtime) markIdle(sessionID int64) {
	if sessionID <= 0 {
		return
	}
	key := sessionKey(sessionID)
	v, ok := r.cache.Get(key)
	if ok {
		a := v.(*claudeActive)
		a.inTurn.Store(false)
		a.evictIfExited()
	}
	r.cache.MarkIdle(key)
}

// DrainPending 取走未消费的排队消息里的下一批,返非空时把 inTurn 重新置为 true
// (关 markIdle→acquireSession 之间的 race 窗口)。语义同顶层 DrainPending。
//
// 主线上正跑着自主续轮时一条都不取:调用方会拿它起新一轮,而往正在跑轮的 CLI 里写
// user 帧会被并进当前那一轮(sess-3321)。留在 inbox 里,由那一轮的 hook 或它的收尾取走。
func (r *Runtime) DrainPending(ctx context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	if sessionID <= 0 || r.steer == nil {
		return nil
	}
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return nil
	}
	a := v.(*claudeActive)
	if a.sessionUUID == "" {
		return nil
	}
	if a.mainThreadOutOfBand.Load() > 0 {
		return nil
	}
	out := consumedSteersFromInbox(r.steer.TakeNextTurn(a.sessionUUID))
	if len(out) > 0 {
		a.inTurn.Store(true)
		// 诊断 steer "等整轮才发出去" 的烟枪: 走到这里 = 消息整轮都没被 PostToolUse
		// hook drain 到(纯文字轮 / 子 agent 期 / 末工具之后发), 直到 turn 收尾才被
		// 扫出来当下一轮 prompt。count>0 出现一次 = 用户体感的那次"延迟"。
		logger.Ctx(ctx).Debug("claudecode runtime: steer drained at TURN END (was not delivered mid-turn)",
			zap.Int64("sessionID", sessionID),
			zap.String("inboxKey", a.sessionUUID),
			zap.Int("count", len(out)))
	}
	return out
}

// Abort 软中断当前 turn。语义同顶层 Abort:「中断该会话当前活跃的那一轮」——
// 活跃轮既包括用户轮(inTurn)也包括带外轮(outOfBandActive:自主续轮 / 后台
// subagent 活动轮独占帧流期间 inTurn 仍是 false)。两者都不活跃时才是真的
// 无轮可中断,返回 ErrNoActiveTurn。
//
// turnToken 语义(决策 1):0 = 中断当前活跃轮(等价旧行为);非 0 = 仅当该轮仍是
// 当前活跃轮时才中断,否则 stale no-op、不触碰其它轮。成功中断时上报被中断轮的
// 类型(curTurnKind)。
func (r *Runtime) Abort(ctx context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, agentruntime.ErrNoActiveTurn
	}
	a := v.(*claudeActive)
	if !a.inTurn.Load() && !a.outOfBandActive() {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, agentruntime.ErrNoActiveTurn
	}
	if turnToken != 0 && a.curTurnToken.Load() != turnToken {
		// stale:该轮已不是当前活跃轮,no-op,不触碰任何其它轮。
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}
	if r.steer != nil && a.sessionUUID != "" {
		// 停止是撤回,不是消费:不能走 Drain,理由同 CancelSteer。
		_ = r.steer.WithdrawAll(a.sessionUUID)
	}
	if a.handle != nil {
		if err := a.handle.Interrupt(ctx); err != nil {
			if errors.Is(err, claudecode.ErrInterruptPending) {
				// 中断已下发、ack 异步到（CLI 卡在别的处理上，interruptAckBound 内没回执）。
				// **不** Close、**不** 逐出缓存 —— 帧已写、在途，readLoop 追平后 CLI 会
				// 发 result 帧让本轮自然收尾。只有真错误（写帧失败 / session closed /
				// CLI 拒绝）才走下方 Close+evict 兜底。
				return agentruntime.AbortOutcome{TurnKind: a.currentTurnKind()}, nil
			}
			_ = a.handle.Close(ctx)
			r.cache.Remove(sessionKey(sessionID))
			return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, err
		}
	}
	return agentruntime.AbortOutcome{TurnKind: a.currentTurnKind()}, nil
}

// StopBackgroundTask 实现 BackgroundTaskStopper：停掉某个后台任务/子 agent(按 CLI
// task_id)。与 Abort 不同,**不校验 inTurn** —— 后台任务在 turn 结束后仍存活,只要
// 子进程还在 LRU 缓存里(还没 evict)就下发 control_request{stop_task}。子进程已 evict
// (任务随之消失)→ ErrNoActiveTurn,由 chat_svc 当「任务已不在」处理。
func (r *Runtime) StopBackgroundTask(ctx context.Context, sessionID int64, taskID string) error {
	// 先判进程在不在:调用方靠 ErrNoActiveTurn 知道「agent 已不在」,没有 task_id 的卡
	// 也要能得到这个答案;空 taskID 只在进程还活着时才算参数错。
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return agentruntime.ErrNoActiveTurn
	}
	a := v.(*claudeActive)
	if a.handle == nil {
		return agentruntime.ErrNoActiveTurn
	}
	if taskID == "" {
		return fmt.Errorf("agentruntime/runtimes/claudecode: empty taskID")
	}
	return a.handle.StopTask(ctx, taskID)
}

// ResolveBackgroundTask 实现 agentruntime.BackgroundTaskResolver:把派遣卡的 tool_use id
// 反查成本 runner 能停的 CLI task_id。绑定来自 CLI 的 system{subtype:"task_started"} 帧,
// 由**活着的那个子进程**持有 —— 因此这里也不校验 inTurn(后台任务跨 turn 存活),只要子进程
// 还在 LRU 缓存里就能答。
//
// 子进程已 evict / 从没报过这个 tool_use → ErrBackgroundTaskUnknown,由 chat_svc 退回
// 持久化的 subagent_state overlay 再判一次;绝不返回空 task_id 让调用方拿去下发 stop。
func (r *Runtime) ResolveBackgroundTask(_ context.Context, sessionID int64, toolUseID string) (string, error) {
	if toolUseID == "" {
		return "", agentruntime.ErrBackgroundTaskUnknown
	}
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return "", agentruntime.ErrBackgroundTaskUnknown
	}
	a := v.(*claudeActive)
	if a.handle == nil {
		return "", agentruntime.ErrBackgroundTaskUnknown
	}
	taskID, known := a.handle.BackgroundTaskID(toolUseID)
	if !known || taskID == "" {
		return "", agentruntime.ErrBackgroundTaskUnknown
	}
	return taskID, nil
}

// SetPermissionMode 实现 PermissionModeSetter。语义同顶层 SetPermissionMode。
//
// CLI 切换成功后必须同步 active.permissionMode 快照:CLI 的空闲 status 回显帧被
// demux reader 丢弃(pkg/claudecode session.go canStartUserTurn),复用进程的下一轮
// 也不重发 mode —— 不写这里,快照会停留在 spawn 时的值,handleControlRequest 的
// bypassPermissions 短路就会吞掉本应弹审批的 control_request。
func (r *Runtime) SetPermissionMode(ctx context.Context, sessionID int64, mode string) error {
	if sessionID <= 0 {
		return fmt.Errorf("agentruntime/runtimes/claudecode: invalid sessionID %d", sessionID)
	}
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return agentruntime.ErrNoActiveTurn
	}
	a := v.(*claudeActive)
	if a.handle == nil {
		return agentruntime.ErrNoActiveTurn
	}
	if err := a.handle.SetPermissionMode(ctx, mode); err != nil {
		return err
	}
	a.setPermissionModeSnapshot(mode)
	return nil
}

// CloseSession 显式释放某个 chat session 的常驻进程。
func (r *Runtime) CloseSession(_ context.Context, sessionID int64) {
	if sessionID <= 0 {
		return
	}
	r.modelFailures.Delete(sessionID)
	r.cache.Remove(sessionKey(sessionID))
}

// CloseAllSessions app shutdown 时调,关掉所有常驻 claude 子进程。
func (r *Runtime) CloseAllSessions(_ context.Context) {
	r.modelFailures.Clear()
	r.cache.RemoveAll()
}

// Run 启动一轮 claudecode CLI 发送。语义同顶层 claudecode.go.Run,emit 类型
// 从 RuntimeEvent 改为 sealed agentruntime.Event。
func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if req.Backend == nil {
		return nil, nil, fmt.Errorf("agentruntime/runtimes/claudecode: nil backend")
	}

	a, launchMode, err := r.acquireSession(ctx, req)
	if err != nil {
		if req.CLIModelMode != "" {
			r.modelFailures.Store(req.SessionID, err.Error())
		}
		logger.Ctx(ctx).Error("claudecode.Runtime: acquireSession failed",
			zap.Int64("sessionId", req.SessionID),
			zap.Int64("agentId", req.AgentID),
			zap.String("cwd", req.Cwd),
			zap.Error(err))
		return nil, nil, mapSessionError(err)
	}
	r.modelFailures.Delete(req.SessionID)
	logger.Ctx(ctx).Info("claudecode.Runtime: turn started",
		zap.Int64("sessionId", req.SessionID),
		zap.String("launchPermissionMode", launchMode),
		zap.String("providerSessionId", a.handle.ID()),
		zap.String("cwd", req.Cwd), zap.Int("userTextBytes", len(req.UserText)))

	// 先登记这一轮的流再写 prompt:进程在这一轮里退出时,宿主要等这一轮交完。
	closeTurn := a.exit.Open(agentruntime.ProcessStreamTurns)
	stream, err := a.handle.Stream(ctx, req.UserText, extractImages(req.UserBlocks))
	if err != nil {
		closeTurn()
		logger.Ctx(ctx).Error("claudecode.Runtime: handleStream failed",
			zap.Int64("sessionId", req.SessionID),
			zap.String("providerSessionId", a.handle.ID()),
			zap.Error(err))
		a.inTurn.Store(false)
		if req.SessionID > 0 {
			r.cache.Remove(sessionKey(req.SessionID))
		} else {
			_ = a.Close(context.Background())
		}
		return nil, nil, mapSessionError(err)
	}

	out := make(chan agentruntime.Event, 32)
	token := a.nextTurnToken(agentruntime.TurnKindUser)
	result := &agentruntime.RunResult{
		ProviderSessionID:    a.handle.ID(),
		LaunchPermissionMode: launchMode,
		TurnToken:            token,
		ProcessID:            a.pid,
		ProcessExit:          a.exit,
	}

	go func() {
		defer closeTurn()
		var (
			steerDrain  <-chan []httpgateway.SteerItem
			cancelDrain func()
			steerDone   = make(chan struct{})
		)
		if r.steer != nil && a.sessionUUID != "" {
			steerDrain, cancelDrain = r.steer.SubscribeDrain(a.sessionUUID)
		}
		if steerDrain != nil {
			go func() {
				defer close(steerDone)
				for items := range steerDrain {
					if len(items) == 0 {
						continue
					}
					out <- agentruntime.SteerConsumed{Steers: consumedSteersFromInbox(items)}
				}
			}()
		} else {
			close(steerDone)
		}

		drainStream(stream, out, result, a)
		if cancelDrain != nil {
			cancelDrain()
		}
		<-steerDone
		if sid := stream.SessionID(); sid != "" {
			result.ProviderSessionID = sid
		}
		// 子进程已经退出 → 池里那条 handle 必死,逐出它。判据只看「子进程死没死」,
		// 与这一轮怎么收尾无关:死了的 handle 对池没有任何复用价值,留着只会让后续的
		// SetPermissionMode / Steer 写进已关闭的 stdin。
		//
		// 不能并进下面的 0-frame 兜底(sess-4051):那个复合条件要求 ctx.Err() == nil,
		// 用户点过停止的轮永远走不到,死 handle 于是留在池里直到 15 分钟的闲置清扫 ——
		// 这期间前端每次发送前下发权限模式都会报错,消息在到 chat_svc 之前就被挡掉,
		// 用户看到的是「发不出去」且没有任何出口。
		if req.SessionID > 0 && a.handle.ExitErr() != nil {
			r.cache.Remove(sessionKey(req.SessionID))
		}
		// 0-frame 兜底:CLI spawn 起来但立刻退出。语义同顶层 Run。
		if result.Usage == nil && result.StopErr == nil && ctx.Err() == nil {
			if exitErr := a.handle.ExitErr(); exitErr != nil {
				result.StopErr = exitErr
			} else {
				result.StopErr = errors.New("agentruntime/runtimes/claudecode: subprocess produced no events (likely exited on startup)")
			}
			logger.Ctx(ctx).Warn("claudecode runtime: subprocess produced no events",
				zap.Int64("sessionID", req.SessionID),
				zap.String("providerSessionID", result.ProviderSessionID),
				zap.Error(result.StopErr))
			if req.SessionID > 0 {
				r.cache.Remove(sessionKey(req.SessionID))
			}
		}
		// CLI 在首个模型报告之前就拒绝首轮时，同样属于尚未成功应用的选择。
		if req.CLIModelMode != "" && req.EffectiveProviderKey() == "" && result.Model == "" && result.StopErr != nil && ctx.Err() == nil {
			r.modelFailures.Store(req.SessionID, result.StopErr.Error())
		}
		result.StopErr = mapSessionError(result.StopErr)
		// 最佳努力地从 JSONL 抽 UserAnchor。
		//
		// 走反向扫描而不是整文件解析:这段跑在 close(out) **之前**,chat_svc 的
		// `for ev := range events` 要等它结束才能收尾,所以它的耗时是每轮实打实的
		// 尾部空转。anchor 永远在文件末尾附近,实测真实的 70MB 转录上整文件解析
		// 618ms/17MB,反向扫描 7.9ms/1.1MB。
		if root := projectsRoot(); root != "" && result.ProviderSessionID != "" {
			// cwd 与启动 CLI 时一致（空则同样按 Agent 解析），用来直达 CLI 的项目目录，免于遍历 root。
			cwd := req.Cwd
			if cwd == "" {
				cwd, _ = agentruntime.ResolveAgentCwd(req.AgentID, req.AgentSyncID)
			}
			if anchor, err := claudecode.FindUserAnchorInSessionJSONLForCwd(root, cwd, result.ProviderSessionID, req.UserText); err == nil {
				result.UserAnchor = anchor
			}
		}
		// 生命周期边界:turn 收尾。结构化打 model / usage 让排查
		// 「provider 没识别 / usage 抽空了」这类 third-party provider 接入问题
		// 不用再起 raw dump (--include-partial-messages stream_event 那次踩坑)。
		logTurnDone(ctx, req, result)
		r.markIdle(req.SessionID)
		close(out)
	}()
	return out, result, nil
}

// mapSessionError 在 claudecode 的「要恢复 / 派生的会话已不存在」上叠加
// agentruntime.ErrSessionNotFound,原错误留在链上(与 piagent / codex 的 mapSessionError
// 同一口径)。本机的 chat_svc 两个哨兵都认,但 agentred 上的这一轮经 remotewire 过线时
// 只有 agentruntime 的哨兵换得到领域码 —— 不叠,远端的分支派生失败与会话过期都只剩原文。
func mapSessionError(err error) error {
	if err == nil || !errors.Is(err, claudecode.ErrSessionNotFound) || errors.Is(err, agentruntime.ErrSessionNotFound) {
		return err
	}
	return fmt.Errorf("%w: %w", agentruntime.ErrSessionNotFound, err)
}

// logTurnDone 把一轮 claudecode turn 收尾时拿到的关键状态结构化写日志。
// usage 不直接 spread 是因为 *provider.Usage 可能 nil (0-frame 兜底分支);
// 这里把每个字段单独抽出来打,grep 时不需要展开嵌套对象。
func logTurnDone(ctx context.Context, req agentruntime.RunRequest, result *agentruntime.RunResult) {
	fields := []zap.Field{
		zap.Int64("sessionId", req.SessionID),
		zap.String("providerSessionId", result.ProviderSessionID),
		zap.String("model", result.Model),
	}
	if result.Usage != nil {
		fields = append(fields,
			zap.Int("promptTokens", result.Usage.PromptTokens),
			zap.Int("completionTokens", result.Usage.CompletionTokens),
			zap.Int("cachedTokens", result.Usage.CachedTokens),
			zap.Int("cacheCreationTokens", result.Usage.CacheCreationTokens),
		)
	} else {
		fields = append(fields, zap.Bool("usageNil", true))
	}
	if result.StopErr != nil {
		fields = append(fields, zap.Error(result.StopErr))
		logger.Ctx(ctx).Warn("claudecode.Runtime: turn completed with stopErr", fields...)
		return
	}
	logger.Ctx(ctx).Info("claudecode.Runtime: turn completed", fields...)
}

func consumedSteersFromInbox(items []httpgateway.SteerItem) []agentruntime.ConsumedSteer {
	if len(items) == 0 {
		return nil
	}
	out := make([]agentruntime.ConsumedSteer, 0, len(items))
	for _, it := range items {
		out = append(out, agentruntime.ConsumedSteer{QueuedID: it.ID, Text: it.Text})
	}
	return out
}

// acquireSession 拿到 chat session 对应的常驻 claude handle,必要时 spawn 新
// 进程。返回 (active, launchMode, err):launchMode 是本次实际下发给 CLI 的
// --permission-mode 值,Run() 写回 RunResult.LaunchPermissionMode,由 chat_svc
// 在主进程侧落库到 session.PermissionModeAtLaunch。
//
// 历史:旧实现直接调 chat_repo.Session().UpdatePermissionModeAtLaunch 写库,
// 在 agentred daemon 进程(不 bootstrap cago/chat_repo)里会 nil panic。
func (r *Runtime) acquireSession(ctx context.Context, req agentruntime.RunRequest) (*claudeActive, string, error) {
	// 按 session key 加锁(非全局):同一 session 的并发首轮串行化避免 double-spawn,
	// 不同 session 互不阻塞 —— 一个 session 卡在 spawn / SetPermissionMode 不会拖垮
	// 其它 session。CLISessionPool 自身按 key 线程安全,无需额外全局互斥。
	key := sessionKey(req.SessionID)
	lk := r.spawnLockFor(key)
	lk.Lock()
	defer lk.Unlock()

	identity := launchIdentity(req)
	plan := ccResumePlanFor(req)

	var cur *claudeActive
	if req.SessionID > 0 {
		// 身份不一致(含池里那条从没记过身份)由池当场驱逐:比对规则与另两个后端同源,
		// 见 CLISessionPool.GetWithIdentity。
		if v, ok := r.cache.GetWithIdentity(key, identity); ok {
			cur = v.(*claudeActive)
		}
	}

	// 分叉（带锚点的「重新生成」、或 ForkSession 的分支首轮）必须逐出原会话的常驻进程：
	// 它的 stdin 接在原 provider 会话上，复用等于把这一轮写进原会话（spec 2026-12-04
	// 的硬约束）。即使分叉点就在原会话末尾（无锚点）也不能纯 resume。
	if plan.ForkSession && cur != nil {
		r.cache.Remove(key)
		cur = nil
	}

	if cur != nil {
		if req.EffectiveProviderKey() == "" && cur.cliModel != claudeEffectiveModel(req) {
			if err := setActiveCLIModel(ctx, cur, claudeEffectiveModel(req)); err != nil {
				cur.modelMu.Lock()
				cur.modelState.Error = err.Error()
				cur.modelMu.Unlock()
				// 这一轮没能开始:会话(连同 inTurn 标记)还回去。
				r.markIdle(req.SessionID)
				return nil, "", err
			}
		}
		// 复用现有 CLI 子进程:不重新 spawn,因此本轮没有新的 --permission-mode
		// 下发。回吐当前缓存的 mode 让 chat_svc 写库幂等(值不变即 noop)。
		cur.inTurn.Store(true)
		return cur, cur.permissionModeSnapshot(), nil
	}

	isolationUUID := idgen.New()
	bin, err := r.hookBin()
	if err != nil {
		return nil, "", fmt.Errorf("agentruntime/runtimes/claudecode: resolve executable path: %w", err)
	}
	settingsJSON, err := buildHookSettingsJSONString(bin)
	if err != nil {
		return nil, "", fmt.Errorf("agentruntime/runtimes/claudecode: build hook settings: %w", err)
	}
	settingsJSON = buildSkillsSettings(req.EnabledPlugins, settingsJSON)
	settingsJSON = buildAutoMemorySettings(req.DisableNativeAutoMemory, settingsJSON)

	pureResume := plan.pureResume()
	var cliSessionUUID, inboxKey string
	if pureResume {
		cliSessionUUID = ""
		inboxKey = req.ProviderSessionID
	} else {
		cliSessionUUID = isolationUUID
		inboxKey = isolationUUID
	}

	cwd := req.Cwd
	if cwd == "" {
		cwd, err = agentruntime.ResolveAgentCwd(req.AgentID, req.AgentSyncID)
		if err != nil {
			return nil, "", err
		}
	}
	env, err := agentruntime.BuildClaudeCodeEnv(req.Backend, agentruntime.CLIDeps{
		Token: req.GatewayToken, GatewayURL: req.GatewayURL, ProviderKey: req.EffectiveProviderKey(),
		ContextWindow: effectiveContextWindow(req), Ctl: req.CtlCredentials(),
		Session: req.ConversationID,
	})
	if err != nil {
		return nil, "", err
	}
	handle, err := ccSessionFactory(ccLaunchSpec{
		Req:                   req,
		Env:                   env,
		Cwd:                   cwd,
		Settings:              settingsJSON,
		SessionUUID:           cliSessionUUID,
		PermissionMode:        req.PermissionMode,
		DefaultPermissionMode: req.Backend.DefaultPermissionMode,
	})
	if err != nil {
		return nil, "", err
	}
	resolvedLaunchMode := resolveLaunchMode(req.PermissionMode, req.Backend.DefaultPermissionMode)
	// stored mode != launch mode 时(目前唯一触发条件: backendDefault=bypass +
	// req.PermissionMode != bypass, 见 resolveLaunchMode 注释), spawn 完成的瞬间
	// 发一次 control_request set_permission_mode 把 CLI 校准到 stored mode 一
	// 让前端 pill 看到的 mode 和 CLI 实际行为一致。失败仅记 warn 不阻 spawn ——
	// launch mode (bypass) 已是最宽松, 用户可以在 pill 上手动重试切换。
	//
	// 必须在 cache.Put + drainStream goroutine 启动前调用同步 SetPermissionMode:
	// 校准结果直赋 claudeActive.permissionMode 初值(发布前,无需 modeMu),发布后
	// 的更新一律走 setPermissionModeSnapshot。
	runtimeMode := resolvedLaunchMode
	if req.PermissionMode != "" && req.PermissionMode != resolvedLaunchMode {
		if err := handle.SetPermissionMode(ctx, req.PermissionMode); err != nil {
			logger.Ctx(ctx).Warn("claudecode runtime: spawn-after SetPermissionMode failed",
				zap.Int64("sessionID", req.SessionID),
				zap.String("launchMode", resolvedLaunchMode),
				zap.String("storedMode", req.PermissionMode),
				zap.Error(err))
		} else {
			runtimeMode = req.PermissionMode
		}
	}
	pid := agentruntime.NewProcessID()
	cur = &claudeActive{
		pid:            pid,
		exit:           watchProcessExit(pid, handle.Exited()),
		sessionUUID:    inboxKey,
		handle:         handle,
		steer:          r.steer,
		hookLocs:       r.hookLocs,
		pool:           r.cache,
		poolKey:        key,
		permissionMode: runtimeMode,
		cliModel:       claudeEffectiveModel(req),
		modelState:     agentruntime.CLIModelState{Active: true, AppliedValue: claudeEffectiveModel(req)},
		contextWindow:  ownContextWindow(req, env, cwd),
		tasks:          newTaskAggregator(),
	}
	if req.SessionID > 0 {
		r.cache.PutWithIdentity(key, identity, cur)
		if exited := handle.Exited(); exited != nil {
			active := cur
			go func() {
				<-exited
				active.evictIfExited()
			}()
		}
	}
	cur.inTurn.Store(true)
	return cur, resolvedLaunchMode, nil
}

// watchProcessExit 给身份为 pid 的进程建一份终局记录,并在 exited 关闭(进程被回收)时报告
// 退出。exited 为 nil 时没有进程可等,记录永远不报退出。
func watchProcessExit(pid agentruntime.ProcessID, exited <-chan struct{}) *agentruntime.ProcessExitSource {
	src := agentruntime.NewProcessExitSource(pid)
	if exited != nil {
		go func() {
			<-exited
			src.MarkExited()
		}()
	}
	return src
}

// launchIdentity 拼出 claudecode 的启动身份:--effort、--model(effectiveModel)、
// 稳定 ModelKey、effectiveProviderKey 与上下文窗口(CLAUDE_CODE_MAX_CONTEXT_TOKENS)都是 spawn 时一次性下发、运行时改不掉的参数
// (ANTHROPIC_BASE_URL/AUTH_TOKEN 是启动期 env),而 CLI 子进程会被池跨轮复用 ——
// 任何一项变了就必须重开一个,否则这一轮跑的是拿旧参数起来的进程:换了供应商仍打旧
// 的、换了模型仍是旧模型(spec 2026-08-10 决策 4)。ModelKey 单列一项,因为两行不同的
// 稳定模型可以解析到同一个上游 ModelID。
//
// 比对交给 CLISessionPool.GetWithIdentity —— 三个后端共用同一条规则,各自只决定自己
// 的字段集。分隔符用 \x00:这些字段都是标识串,不会含 NUL,拼接不会互相串味。
func launchIdentity(req agentruntime.RunRequest) string {
	model := ""
	if req.EffectiveProviderKey() != "" {
		model = claudeEffectiveModel(req)
	}
	return strings.Join([]string{
		req.Backend.ReasoningEffort,
		model,
		effectiveModelKey(req),
		req.EffectiveProviderKey(),
		strconv.Itoa(effectiveContextWindow(req)),
	}, "\x00")
}

func effectiveContextWindow(req agentruntime.RunRequest) int {
	if req.Effective == nil {
		return 0
	}
	return req.Effective.ContextWindow
}

// ownContextWindow 是 CLI 这次启动按自己的设置压缩的窗口,与 Agentre 下发的无关;0 = 没有。
//
//   - env_json 里写了 CLAUDE_CODE_MAX_CONTEXT_TOKENS 的,CLI 拿到的就是它(覆盖下发的);
//   - 供应商模型上填了窗口的以填的为准,不看 CLI 的设置;
//   - 其余看设置里的 autoCompactWindow。同时下发了从模型资料查到的窗口时 CLI 取两者中小的,
//     设置不更小就不起作用。
//
// 下发的那个数字不在此列:它由宿主解析,展示时宿主照同一份结果取(见 ContextWindowUpdated)。
func ownContextWindow(req agentruntime.RunRequest, env map[string]string, cwd string) int {
	passed := effectiveContextWindow(req)
	final, err := strconv.Atoi(strings.TrimSpace(env[agentruntime.ClaudeCodeMaxContextTokensEnv]))
	if err != nil || final <= 0 {
		return settingsAutoCompactWindow(env, cwd)
	}
	if final != passed {
		return final
	}
	if !req.Effective.ContextWindowFollowsCatalog {
		return 0
	}
	if own := settingsAutoCompactWindow(env, cwd); own < passed {
		return own
	}
	return 0
}

func effectiveModelKey(req agentruntime.RunRequest) string {
	if req.Effective == nil {
		return ""
	}
	return strings.TrimSpace(req.Effective.ModelKey)
}

// drainStream 把 claudecode.Event 翻成 sealed agentruntime.Event;同步累 usage
// / stopErr;control_request 走 handleControlRequest 分派。
//
// 额外:active.tasks 聚合 TaskCreate / TaskUpdate 增量为 canonical.PlanUpdate
// 完整快照(TodoWrite 已经在 translator 里直接出 EventPlanUpdated),emit 顺序
// 是"先翻译完原始 event,再吐 PlanUpdated 快照",保证前端看到的 plan 更新
// 永远在对应 tool_use / tool_result 之后(消费方的 mutation order 不被打破)。
// out 的存活期就是本函数的执行期:attach/detach 圈在这里,user turn / 自主续轮 /
// 后台 subagent 活动轮三条路径自动一致 —— 异步应答(SubmitAnswer /
// SubmitToolPermission)据此判断该轮通道是否还能写。调用方在本函数返回后才
// close(out),detach 已先摘除,不会向已关闭 channel 写入。
func drainStream(stream ccStream, out chan<- agentruntime.Event, result *agentruntime.RunResult, active *claudeActive) {
	if active != nil {
		active.attachOut(out)
		defer active.detachOut(out)
	}
	for stream.Next() {
		ev := stream.Event()
		if active != nil && ev.Model != "" &&
			(ev.Kind == claudecode.EventInit || ev.Kind == claudecode.EventDone || ev.Kind == claudecode.EventModelFallback) {
			active.modelMu.Lock()
			active.modelState.ModelID = ev.Model
			active.modelState.Error = ""
			active.modelMu.Unlock()
		}
		if result.StopErr != nil && claudeEventShowsProgressAfterError(ev.Kind) {
			result.StopErr = nil
		}
		if ev.Kind == claudecode.EventControlRequest && ev.ControlRequest != nil && active != nil {
			handleControlRequest(ev.ControlRequest, active, out)
			continue
		}
		// 同步 in-process mode 快照 —— ExitPlanMode 批准后 CLI 会自切 mode,
		// handleControlRequest 里的 bypassPermissions 短路判断要看新值。
		if ev.Kind == claudecode.EventPermissionModeChanged && ev.PermissionMode != "" && active != nil {
			active.setPermissionModeSnapshot(ev.PermissionMode)
		}
		translated, usage, stopErr := translate(ev)
		if active != nil {
			translated = active.stampLocation(ev, translated)
		}
		// 中途自动换了模型,上下文长度也要按换过去的那个重取。
		if (ev.Kind == claudecode.EventInit || ev.Kind == claudecode.EventModelFallback) &&
			active != nil && (active.contextWindow > 0 || ev.Model != "") {
			translated = append(translated, agentruntime.ContextWindowUpdated{Tokens: active.contextWindow, Model: ev.Model})
		}
		for _, t := range translated {
			// 报给客户端的窗口同时留在本轮结果上。事件那一路在 agentred 做宿主时
			// 只走**预览帧**(handlers/runtime.go 的 Preview:true):不带号、不入库、
			// 不参与补齐,浏览器一刷新就没了。终态帧是这条路上唯一带号的载体,
			// 而它本来就有这一格 —— 两边必须是同一个数,否则控制台底栏那条进度条
			// 只在「恰好收到过那一帧」的窗口里有分母。
			if cw, ok := t.(agentruntime.ContextWindowUpdated); ok && cw.Tokens > 0 {
				result.ContextWindow = cw.Tokens
			}
			out <- t
		}
		if active != nil && active.tasks != nil {
			switch ev.Kind {
			case claudecode.EventPreToolUse:
				emitSnapshot(out, active.tasks.observePreToolUse(ev))
			case claudecode.EventPostToolUse:
				emitSnapshot(out, active.tasks.observePostToolUse(ev))
			}
		}
		if usage != nil {
			result.Usage = usage
		}
		if stopErr != nil {
			result.StopErr = stopErr
		}
		if ev.Kind == claudecode.EventDone && ev.Model != "" {
			result.Model = ev.Model
		}
	}
}

func claudeEventShowsProgressAfterError(kind claudecode.EventKind) bool {
	switch kind {
	case claudecode.EventTextDelta,
		claudecode.EventThinkingDelta,
		claudecode.EventPreToolUse,
		claudecode.EventPostToolUse,
		claudecode.EventTaskStarted,
		claudecode.EventTaskProgress,
		claudecode.EventTaskNotification,
		claudecode.EventRetry,
		claudecode.EventCompactBoundary,
		claudecode.EventControlRequest,
		claudecode.EventSubagentModel:
		return true
	default:
		return false
	}
}
