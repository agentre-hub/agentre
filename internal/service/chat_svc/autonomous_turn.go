package chat_svc

import (
	"context"
	"sync/atomic"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

// turnWatcher 是一个消费方。turns 只有远端会话的才记:它在收哪条流。
type turnWatcher struct {
	turns <-chan agentruntime.AutonomousTurn
	done  chan struct{}
}

// replaceRemoteWatcher 把 watcher 登记为 turns 的消费方;turns 已经有人在收时 ok 为假。
//
// 远端会话的流会随断线收场、重连后换成新的一条,而旧的消费方可能还在把最后一轮落库。新的不能因此不接
// (补齐放出来的内容就没人收了),只是等旧的收完(after)再开始,落库的先后不乱。
func (s *chatSvc) replaceRemoteWatcher(
	key processWatcherKey, watcher *turnWatcher, turns <-chan agentruntime.AutonomousTurn,
) (after <-chan struct{}, ok bool) {
	watcher.turns = turns
	for {
		loaded, exists := s.autoWatchers.LoadOrStore(key, watcher)
		if !exists {
			return nil, true
		}
		prev := loaded.(*turnWatcher)
		if prev.turns == turns {
			return nil, false
		}
		if s.autoWatchers.CompareAndSwap(key, prev, watcher) {
			return prev.done, true
		}
	}
}

// startAutonomousWatcher 为某 claudecode 会话上的进程 pid 惰性启动一个 watcher goroutine,
// 订阅 runtime 的「自主续轮」(CLI 在 run_in_background 任务完成后**自主**跑的一轮),
// 逐轮落成纯 assistant 轮。每个进程只起一个(autoWatchers 按会话 + 进程去重):新进程可能在
// 旧进程收尾时就起来了,两个进程的流都要有人消费。底层 AutonomousTurns channel 在子进程
// evict / CloseSession 时 close,watcher 随之退出并清去重位。
//
// 订阅必须在这里同步做完、不能挪进 goroutine:runtime 按会话交出「此刻这条会话的进程」的流,
// 拖到 Run 交回之后才订,会话可能已换成新进程 —— pid 这个 watcher 就挂在新进程的流上,直到
// 新进程退出才放手,旧进程退出时的任务收尾被它拖住。
//
// 并发约束(关键):watcher 在 driveAutonomousTurn 里 **绝不持 chat 会话锁** drain。
// 否则与 pkg/claudecode.Session 常驻 reader 死锁 —— evOut 不被 drain → Session 活跃
// 槽位不释放 → 用户 turn 卡在 Session.turnMu 上(且它持着 chat 锁)→ watcher 永远拿
// 不到锁。自主轮与用户 turn 的串行由底层 Session 单活跃槽位天然保证(FIFO);跨 turn
// 的 session 行写按 last-write-wins,极少数重叠(用户在自主轮进行中又发消息)靠
// 前端 StreamDone→reloadSession 收敛。
//
// 引擎为排队消息开的那一轮(at.Queued 非空)是用户的一轮,要占会话:接在刚结束的一轮后面,或在自己的
// goroutine 里跑,都不在这里等(takeQueuedTurn)。
func (s *chatSvc) startAutonomousWatcher(sessionID int64, pid agentruntime.ProcessID, be *engine_profile_entity.Backend, src agentruntime.AutonomousTurnSource) {
	if sessionID <= 0 || be == nil || src == nil {
		return
	}
	key := processWatcherKey{sessionID: sessionID, pid: pid}
	watcher := &turnWatcher{done: make(chan struct{})}
	var after <-chan struct{}
	if rt, ok := src.(*remote.Runtime); ok {
		if after, ok = s.replaceRemoteWatcher(key, watcher, rt.AutonomousTurns(sessionID)); !ok {
			return
		}
	} else if _, loaded := s.autoWatchers.LoadOrStore(key, watcher); loaded {
		return
	}
	beCopy := *be
	// 这个进程退出时的任务收尾要等这里把它的自主续轮都处理完。
	release := s.holdProcess(sessionID, pid)
	turns := watcher.turns
	if turns == nil {
		turns = src.AutonomousTurns(sessionID)
	}
	unwatch := s.turnHandover.Watch(sessionID)
	runner, _ := src.(agentruntime.Runtime)
	go func() {
		defer release()
		defer close(watcher.done)
		defer s.autoWatchers.CompareAndDelete(key, watcher)
		defer unwatch()
		if after != nil {
			<-after
		}
		for at := range turns {
			if len(at.Queued) > 0 && runner != nil {
				s.takeQueuedTurn(&queuedTurn{
					svc: s, sessionID: sessionID, be: &beCopy, runner: runner, at: at,
					releaseProcess: s.holdProcess(sessionID, at.ProcessID),
				})
				continue
			}
			s.driveAutonomousTurn(context.Background(), sessionID, &beCopy, at)
		}
	}()
}

// driveAutonomousTurn 把一轮自主续轮落成 **纯 assistant 消息(无 user 行)**:
//  1. 加载 session(取最新状态);
//  2. 事务建 assistant 消息(seq 续在末尾)+ 翻 running(补齐轮推迟到第一次有内容,见
//     autonomousTurnRun.opensLazily);
//  3. 经会话级旁路 emit StreamAutonomousStarted —— per-turn 流只有用户 Send 才有入口,
//     自主轮没有,所以把 stream 名 + 新 assistant 行推给前端,让它插入并 openStream;
//  4. 用 dispatcher drain at.Events(实时 stream chunk / tool / plan ...);
//  5. 收尾:落 blocks + usage/model、翻 idle、emit StreamDone。
//
// R18 例外:浏览器在一条**空闲**会话上「开新一轮」跑起的一轮,daemon 在事件流开头注入
// 一条 user_message 标记(带发起方设备身份)。它不是自主轮 —— 它在桌面端必须落成
// **一行用户消息 + 一行 assistant**,用户消息带来源标识;若把标记当普通事件跳过,
// 这一轮就会退化成「没有提问的回复」,与真·自主续轮在界面上同形。标记从事件流开头
// 剥出(先读首条),事务里先建 user 行再建 assistant 行,emit 时随 StreamAutonomousStarted
// 一起推给前端。
//
// 任何一步加载/落库失败 → log + 把 at.Events 抽干(别让 Session reader 阻塞)+ 返回。
func (s *chatSvc) driveAutonomousTurn(ctx context.Context, sessionID int64, be *engine_profile_entity.Backend, at agentruntime.AutonomousTurn) {
	defer s.hostedQueueConfirmed(sessionID)
	defer s.enterAutonomousTurn(sessionID)()
	defer s.takeSteers(sessionID, at.Queued) // 引擎读走了它们,这一轮落不成行也不能再排着
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil || sess == nil {
		logger.Ctx(ctx).Warn("chat_svc: driveAutonomousTurn load session failed; draining events",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		s.drainKeepingUsage(ctx, sessionID, be, at.ProcessID, at.Events, nil)
		return
	}
	if s.refuseAutonomousTurnWhileShuttingDown(ctx, sess, be, at) {
		return
	}

	// 远端执行:实时那一路是**预览帧**,它不在 at.Events 上(那条流是本轮的转录
	// 来源),要另开一条通道接住并呈现,见 preview_stream.go。登记必须赶在读首条
	// 事件之前:预览帧与持久帧走同一条读循环,晚一步登记就会漏掉开头那几个 token。
	var previews <-chan agentruntime.Event
	if recordedRemoteDevice(sess, s.ownFingerprint) != "" {
		ch, unregister := s.registerPreviewStream(sessionID)
		defer unregister()
		previews = ch
	}

	// 先读首条事件:是一条用户消息的开头就把它剥出来,在事务里先落一行 user 消息(它的附件随后
	// 单独到,见 durableUserRow)。用量上报不是这一轮的内容,当场记账、接着读。
	usage := s.processTurnUsage(sess, be, at.ProcessID, nil)
	// 回答排队消息的一轮在本机执行时开头就在 at.Queued 里,不必等引擎的第一条事件。
	var first agentruntime.Event
	hasFirst := false
	var early []agentruntime.Event
	if previews != nil || len(at.Queued) == 0 {
		for {
			first, hasFirst = <-at.Events
			if !hasFirst {
				break
			}
			if len(at.Queued) > 0 && precedesOpening(first) {
				early = append(early, first)
			} else if !usage.take(ctx, first) {
				break
			}
		}
	}
	var prelude *agentruntime.ConsumedSteer
	if hasFirst {
		if um, ok := transcript.DurableUserMessage(first); ok {
			prelude = &um
		}
	}

	opening, queuedIDs := at.Queued, consumedSteerIDs(at.Queued)
	switch {
	case prelude != nil:
		if len(at.Queued) > 0 {
			prelude.QueuedID = at.Queued[0].QueuedID // 展示来源记在编号上
		}
		opening = []agentruntime.ConsumedSteer{*prelude}
		if len(queuedIDs) == 0 {
			// 重连补齐的一轮:开轮帧丢了,那几条排队消息由正文认出来。
			queuedIDs = s.settleMatched(sessionID, prelude.Text)
		}
	case previews != nil:
		opening = withoutBlocks(opening) // 图片以宿主的持久帧为准
	}

	t := &autonomousTurnRun{
		opening:   opening,
		queuedIDs: queuedIDs,

		eventOrigin: s.queuedEventOrigin(sessionID, at.Queued),

		svc:       s,
		sessionID: sessionID,
		be:        be,
		at:        at,
		sess:      sess,
		usage:     usage,
		early:     early,
		first:     first,
		hasFirst:  hasFirst,
		prelude:   prelude,
		previews:  previews,
		acc:       turn.New(),
	}
	defer func() {
		if t.releaseLive != nil {
			t.releaseLive()
		}
	}()
	t.lazy = t.opensLazily(ctx)
	t.unopened = t.lazy
	if !t.lazy && !t.open(ctx) {
		return
	}
	defer s.dropLiveContextWindow(sessionID)
	t.consumeEvents(ctx)
	t.finalize(ctx)
}

// refuseAutonomousTurnWhileShuttingDown 在退出应用的收尾开始后不开本机 CLI 自己起的这一轮:
// 不落行、不翻 running、前端不收到开轮,事件流抽干(别让 CLI 的读循环卡住)。触发它的那条
// 任务完成通知是收尾之前就到了的事实,照常写进派遣卡。交回 true 表示已经拒掉。
//
// 远端会话(agentred 执行)不拒:那一轮是 agentred 自己的,桌面端只是记录者 —— 远端读循环
// 交来这些帧时游标已经推进,拒收就永远丢掉了它的转录。
func (s *chatSvc) refuseAutonomousTurnWhileShuttingDown(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, at agentruntime.AutonomousTurn,
) bool {
	if recordedRemoteDevice(sess, s.ownFingerprint) != "" || agentruntime.AdmitTurn() == nil {
		return false
	}
	logger.Ctx(ctx).Info("chat_svc: autonomous turn not opened; app is shutting down",
		zap.Int64("sessionId", sess.ID), zap.String("trigger", at.Trigger))
	t := &autonomousTurnRun{svc: s, sessionID: sess.ID, be: be, at: at, sess: sess, completedRef: completedTaskRef(at)}
	t.settleCompletedTask(ctx)
	s.processTurnUsage(sess, be, at.ProcessID, nil).drain(ctx, at.Events)
	return true
}

// failAutonomousTurnPersist 处理"新建 assistant 消息的事务最终失败"这一分支
// (design decisions 6/7/9 + spec"自主续轮落库失败时的可观察结果"),依次产出四个
// 互相独立的可观察结果:
//  1. 会话翻 error 并持久化。失败的是消息写入事务;会话状态写入是独立一次写,
//     允许其独立成功。若这次写也失败,记录日志后继续后续步骤,不再重试
//     (应用层重试已被本轮决策 1 拒绝,重试属于驱动层 busy handler 的职责)。
//  2. 经会话级流(AutonomousStreamName)推一条错误事件,不依赖数据库就能让前端
//     看到这一轮出错;文案复用既有 mapTurnError,与用户发起的轮次一致。
//  3. 主动中断 CLI 当前这一轮,让子进程解除等待(与 Stop 遗孤路径共用
//     chat.go 的 requestRuntimeAbort)。selectRunner / Abort 失败
//     (含子进程已消失,即 ErrNoActiveTurn)只记日志,不影响前两步已产生的结果。
//     **必须异步发出**:Abort → Session.Interrupt 写完 control_request 后要阻塞等
//     CLI 的 control_response,而那条回执只能由常驻 readLoop 派发,readLoop 又停在
//     feed(at.ch <- ev) 上等本轮事件被消费 —— 也就是等第 4 步。同步调用会让 3 和 4
//     互相等着,watcher goroutine 永久卡死(ctx 是 context.Background(),没有
//     deadline),比修复前的静默丢弃更糟:连事件流都不再被抽干。异步发出后第 4 步
//     得以进行,回执随之到达,中断真正完成 —— 这正是 Hard invariant 说的
//     「在 drain 之外**或以非阻塞方式进行**」。
//  4. Hard invariant:抽干 at.Events —— 出口 channel 无人 drain 会导致 Session 活跃
//     槽位不释放,后续用户 turn 全部卡死。排在 1-3 发起之后。
//
// 四步互相独立,任何一步失败都不影响其余步骤,也不 panic、不阻塞 watcher goroutine
// (spec:「失败处置本身不得抛出或阻塞 watcher goroutine」)。
func (s *chatSvc) failAutonomousTurnPersist(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	persistErr error,
	usage *turnUsage,
	events <-chan agentruntime.Event,
	turnToken uint64,
) {
	sessionID := sess.ID
	// 1. 会话翻 error 并持久化;这次写失败只记日志,不重试。
	sess.AgentStatus = "error"
	sess.NeedsAttention = false
	if err := chat_repo.Session().Update(ctx, sess); err != nil {
		logger.Ctx(ctx).Error("chat_svc.failAutonomousTurnPersist: session status persist failed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
	}

	// 2. 经会话级流推错误事件,不依赖数据库;文案复用 mapTurnError。
	mappedErr := s.mapTurnError(ctx, sess, be, persistErr)
	s.emitter.Emit(ctx, AutonomousStreamName(sessionID), ChatStreamEvent{
		Kind:  StreamError,
		Error: mappedErr.Error(),
	})

	// 3. 主动中断 CLI 当前这一轮 —— 异步发出,让第 4 步的抽干得以进行(见函数注释:
	// 中断要等的回执反过来依赖抽干)。走与 Stop 遗孤路径同一个 requestRuntimeAbort:
	// selectRunner / Abort 失败(含子进程已消失)在那里只记日志,不影响前两步已经产
	// 生的结果,这里的布尔判据也就无人可报,直接丢弃。
	//
	// turnToken 携带本轮的身份(决策 1):异步中断到达时若这一轮仍是当前活跃轮就中断,
	// 否则 stale no-op —— drain 完成后即使新轮已起,迟到的中断也不会杀掉新轮。
	go func() { _, _ = s.requestRuntimeAbort(ctx, be, sessionID, turnToken) }()

	// 4. Hard invariant:抽干事件 channel,别让 Session reader 阻塞。内容丢了,花掉的 token 照记。
	usage.drain(ctx, events)
}

// enterAutonomousTurn 登记「这个会话此刻有一轮自主续轮在跑」，交回撤销函数。按计数登记：
// 同一会话的两轮自主续轮理论上不会重叠，但计数让撤销与登记一一对应，不会被另一轮提前清掉。
func (s *chatSvc) enterAutonomousTurn(sessionID int64) func() {
	v, _ := s.autoTurnsInFlight.LoadOrStore(sessionID, new(int32))
	n := v.(*int32)
	atomic.AddInt32(n, 1)
	return func() {
		if atomic.AddInt32(n, -1) <= 0 {
			s.autoTurnsInFlight.CompareAndDelete(sessionID, n)
		}
	}
}

// autonomousTurnInFlight 报告这个会话此刻是否有一轮自主续轮在跑。
func (s *chatSvc) autonomousTurnInFlight(sessionID int64) bool {
	v, ok := s.autoTurnsInFlight.Load(sessionID)
	return ok && atomic.LoadInt32(v.(*int32)) > 0
}

// processWatcherKey 是一个进程在一条会话上的流订阅(pid 为 0:runner 不报进程身份,
// 一条会话只有一个)。
type processWatcherKey struct {
	sessionID int64
	pid       agentruntime.ProcessID
}
