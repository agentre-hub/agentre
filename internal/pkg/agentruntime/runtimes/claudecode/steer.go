package claudecode

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/idgen"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

var (
	_ agentruntime.Steerer          = (*Runtime)(nil)
	_ agentruntime.SteerModeChanger = (*Runtime)(nil)
	_ agentruntime.SteerCanceler    = (*Runtime)(nil)
	_ agentruntime.SteerDrainer     = (*Runtime)(nil)
	_ agentruntime.DeliveryProfiler = (*Runtime)(nil)
)

// 运行中的消息交给 CLI 自己的队列:插入当前轮 = next,完成后发送 = later,立即 = now。哪一条被读走、
// CLI 为哪几条另开了一轮,都由它按编号报告(pkg/claudecode/queue.go)。
//
// 一条收下的消息任何时候只在一处:
//   - claudeActive.sent:已交给 CLI,还没有回执;
//   - claudeActive.waiting:CLI 此刻收不得(见 canEnqueueLocked),等能收了按原顺序交出去;
//   - Runtime.held:CLI 没有内置队列,由共用的轮末队列留给下一轮。
//
// 锁:Runtime.steerMu 护着上面三处与在飞的轮次,不在持有它时调 CLI 或会话池;claudeActive.opMu
// 让一条会话上「交出 / 撤回 / 改送达方式 / 一轮收场」逐件进行,先后因此不乱,停止不取它。

// capCancelQueued 是 init 里「中断时可以一并清空队列」的能力名:少了它,停止之后排着的消息会自己
// 跑起来,所以拿它当「内置队列可用」的判据。
const capCancelQueued = "interrupt_cancel_queued_v1"

// nowKeepsCommandsSince 起「立即」把正在跑的命令转到后台,更早的版本会中止它。
const nowKeepsCommandsSince = "2.1.286"

// cliFeatures 是一个 CLI 能怎么收运行中的消息。
type cliFeatures struct {
	queue bool
	// nowKeepsCommands:「立即」不中止正在跑的命令。
	nowKeepsCommands bool
}

// newestCLI 是还没有任何 CLI 报过时的假定:用户装的多半是新版本。
var newestCLI = cliFeatures{queue: true, nowKeepsCommands: true}

func (f cliFeatures) profile() agentruntime.DeliveryProfile {
	if !f.queue {
		return agentruntime.DeliveryProfile{
			Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
		}
	}
	return agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
		NowKeepsCommands: f.nowKeepsCommands,
		WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}
}

// featuresOf 读出一个 CLI 在 init 里的自述。
func featuresOf(handle ccSessionHandle) cliFeatures {
	queue := handle.Supports(capCancelQueued)
	return cliFeatures{queue: queue, nowKeepsCommands: queue && versionAtLeast(handle.CLIVersion(), nowKeepsCommandsSince)}
}

// versionAtLeast 按数字逐段比较 x.y.z;读不懂的版本当作不够新。
func versionAtLeast(version, floor string) bool {
	number, _, _ := strings.Cut(strings.TrimSpace(version), "-")
	have, want := strings.Split(number, "."), strings.Split(floor, ".")
	if len(have) < len(want) {
		return false
	}
	for i := range want {
		h, err := strconv.Atoi(have[i])
		if err != nil {
			return false
		}
		if w, _ := strconv.Atoi(want[i]); h != w {
			return h > w
		}
	}
	return true
}

// mainTurn 是主线上的一轮:用户轮,或 CLI 自己开的一轮。字段由 Runtime.steerMu 护着。
type mainTurn struct {
	preempt *agentruntime.TurnPreempt
	// own:CLI 自己开的一轮。它与排在后面的用户轮同时在册时,在跑的是它。
	own bool
	// starting:用户的话还没写进 stdin。此刻交出去的消息会抢在它前面。
	starting bool
	// stopped:用户停了它。
	stopped bool
	// yielding:正为一条「立即」停下它,随之而来的错误不是故障。
	yielding bool
	// failing:它报了错,还没说明是不是到此为止。
	failing bool
	// overrun:上一轮没有正常结束,CLI 却已经取走消息开了它;它已被停下。
	overrun bool
	// uuids 是它读到的排队消息的编号,认它在 CLI 转录里的位置用。
	uuids []string
}

func newMainTurn(own bool) *mainTurn {
	return &mainTurn{preempt: agentruntime.NewTurnPreempt(), own: own}
}

// activeOf 取会话此刻的进程;没有为 nil。
func (r *Runtime) activeOf(sessionID int64) *claudeActive {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return nil
	}
	a, _ := v.(*claudeActive)
	return a
}

// DeliveryProfile 实现 agentruntime.DeliveryProfiler。会话的 CLI 还没报过(或会话还没有进程)时,
// 按最近一个报过的 CLI 答:它们通常是同一个。
//
// 这时收下的消息先扣着,等 init 到了再定去处,应下的话仍然算数:插不进当前轮的会作为下一轮发出,
// 「立即」会停下当前轮。
func (r *Runtime) DeliveryProfile(sessionID int64) agentruntime.DeliveryProfile {
	a := r.activeOf(sessionID)
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	return r.featuresLocked(a).profile()
}

func (r *Runtime) featuresLocked(a *claudeActive) cliFeatures {
	switch {
	case a != nil && a.features != nil:
		return *a.features
	case r.lastSeen != nil:
		return *r.lastSeen
	}
	return newestCLI
}

var nowReceipt = agentruntime.SteerReceipt{
	Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true,
}

func isCompact(text string) bool {
	return agentruntime.IsCompactCommand(string(engine_profile_entity.TypeClaudeCode), text)
}

// queuedReceipt 是一条交给(或将要交给)CLI 队列的消息的回执。/compact 要自己占一轮,不能「立即」。
func queuedReceipt(req agentruntime.SteerRequest) agentruntime.SteerReceipt {
	switch req.Mode {
	case agentruntime.DeliverNow:
		return nowReceipt
	case agentruntime.DeliverInsert:
		return agentruntime.SteerReceipt{Mode: req.Mode, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true}
	}
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: !isCompact(req.Text),
	}
}

// heldReceipt 是一条扣在共用队列里的消息的回执。
func heldReceipt(turn *mainTurn, req agentruntime.SteerRequest) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		CanSendNow: turn.stoppable() && !isCompact(req.Text),
	}
}

func (t *mainTurn) stoppable() bool { return t != nil && !t.stopped }

// queuePriority 把送达方式翻成 CLI 的优先级。
func queuePriority(mode agentruntime.DeliveryMode) claudecode.QueuePriority {
	switch mode {
	case agentruntime.DeliverNow:
		return claudecode.PriorityNow
	case agentruntime.DeliverInsert:
		return claudecode.PriorityNext
	}
	return claudecode.PriorityLater
}

// Steer 实现 agentruntime.Steerer。
//
// 「有没有在跑的一轮」看的是 CLI 主线:用户轮与自主续轮都算,后台 subagent 活动轮不算 —— 主线
// 空闲时该起新的一轮,插进子 agent 的上下文会被它的工具循环吞掉(sess-2974)。自主续轮期间若答
// 「没有」,调用方会往忙着的 CLI 里再写一轮,那一轮一帧都等不到(sess-3321)。一轮已经结束、CLI 还要为
// 排着的消息另开一轮的空档里也收:那几条说明它马上就忙。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	a := r.activeOf(sessionID)
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	if req.Mode = mode; isCompact(req.Text) {
		req.Mode = agentruntime.DeliverAfterTurn
	}
	if a == nil {
		return r.steerWithoutProcess(sessionID, req)
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	r.flushWaitingOp(context.WithoutCancel(ctx), sessionID, a) // CLI 可能刚收得下:后到的不能越过它们

	r.steerMu.Lock()
	switch {
	case !a.takesMessagesLocked() && !r.held.HandedOff(sessionID):
		r.steerMu.Unlock()
		return agentruntime.SteerReceipt{}, agentruntime.ErrNoActiveTurn
	case a.features != nil && !a.features.queue:
		r.steerMu.Unlock()
		return r.hold(ctx, sessionID, a, req)
	}
	if req.Mode == agentruntime.DeliverInsert && a.compactAheadLocked(sessionID, "") {
		req.Mode = agentruntime.DeliverAfterTurn // 排在 /compact 后面的要等它压缩完
	}
	r.steerMu.Unlock()
	return r.enqueueOrWait(ctx, sessionID, a, req)
}

// steerWithoutProcess 收下「刚交出一批残留、下一轮还没开」空档里到的消息:旧进程可能已经退出。
func (r *Runtime) steerWithoutProcess(sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	if !r.held.HandedOff(sessionID) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrNoActiveTurn
	}
	req.Mode = agentruntime.DeliverAfterTurn
	r.held.Hold(sessionID, req)
	return heldReceipt(nil, req), nil
}

// takesMessagesLocked 报告此刻收不收得下消息。
func (a *claudeActive) takesMessagesLocked() bool {
	return a.mainThreadBusy() || len(a.waiting) > 0 || len(a.queued) > 0
}

// canEnqueueLocked 报告此刻能不能把消息交给 CLI。不能的几种:还不知道它有没有队列;用户的话还没
// 写进去(消息会抢在它前面);用户停了这一轮(交进去会在停止之后自己跑);或者这一轮正在报错,
// 交进去的会在它收尾的瞬间被取走。
func (a *claudeActive) canEnqueueLocked() bool {
	return a.features != nil && a.features.queue &&
		!slices.ContainsFunc(a.turns, func(t *mainTurn) bool { return t.starting || t.stopped || t.failing })
}

// waitLocked 把一条放进等待的那几条里:「立即」的排在其余的前面。
func (a *claudeActive) waitLocked(req agentruntime.SteerRequest) {
	at := len(a.waiting)
	if req.Mode == agentruntime.DeliverNow {
		if i := slices.IndexFunc(a.waiting, func(w agentruntime.SteerRequest) bool { return w.Mode != agentruntime.DeliverNow }); i >= 0 {
			at = i
		}
	}
	a.waiting = slices.Insert(a.waiting, at, req)
	a.countUnread()
}

// compactAheadLocked 报告有没有 /compact 排在 queuedID 前面;空 = 排在末尾的一条。
func (a *claudeActive) compactAheadLocked(sessionID int64, queuedID string) bool {
	for _, req := range slices.Concat(a.ledger().Unread(sessionID), a.waiting) {
		if req.QueuedID == queuedID {
			return false
		}
		if isCompact(req.Text) {
			return true
		}
	}
	return false
}

// runningTurnLocked 是主线上在跑的那一轮。
func (a *claudeActive) runningTurnLocked() *mainTurn {
	for _, t := range a.turns {
		if t.own {
			return t
		}
	}
	if len(a.turns) > 0 {
		return a.turns[0]
	}
	return nil
}

// ledger 是交给这个进程、还没有回执的消息。按需建:测试直接拼 claudeActive。
func (a *claudeActive) ledger() *agentruntime.SteerLedger {
	if a.sent == nil {
		a.sent, a.queued = agentruntime.NewSteerLedger(), map[string]string{}
	}
	return a.sent
}

// uuidOfLocked 交回一条消息在 CLI 那边的编号;没交出去的为空。
func (a *claudeActive) uuidOfLocked(queuedID string) string {
	for uuid, id := range a.queued {
		if id == queuedID {
			return uuid
		}
	}
	return ""
}

// forgetSentLocked 划掉一条已经有下落的消息。
func (a *claudeActive) forgetSentLocked(sessionID int64, queuedID string) {
	delete(a.queued, a.uuidOfLocked(queuedID))
	a.ledger().Withdraw(sessionID, queuedID)
	a.countUnread()
}

// errCLINotReady:CLI 此刻收不得消息,见 canEnqueueLocked。
var errCLINotReady = errors.New("agentruntime/runtimes/claudecode: the CLI cannot take messages right now")

// enqueueOrWait 把一条消息交给 CLI;它此刻收不得、或前面还有等着的,就一起等。调用方持 opMu。
func (r *Runtime) enqueueOrWait(ctx context.Context, sessionID int64, a *claudeActive, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.steerMu.Lock()
	behind := len(a.waiting) > 0
	r.steerMu.Unlock()
	if !behind {
		receipt, err := r.enqueue(ctx, sessionID, a, req)
		if !errors.Is(err, errCLINotReady) {
			return receipt, err
		}
	}
	r.steerMu.Lock()
	a.waitLocked(req)
	r.steerMu.Unlock()
	return queuedReceipt(req), nil
}

// enqueue 把一条消息交给 CLI 的队列;返回错误 = 没有交出去。调用方持 opMu。
//
// 判定与写入都在 stopMu 里:落在停止之后的一条,CLI 会当成新的一轮跑起来。
func (r *Runtime) enqueue(ctx context.Context, sessionID int64, a *claudeActive, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	uuid := idgen.New()
	a.stopMu.Lock()
	defer a.stopMu.Unlock()
	r.steerMu.Lock()
	if !a.canEnqueueLocked() {
		r.steerMu.Unlock()
		return agentruntime.SteerReceipt{}, errCLINotReady
	}
	a.ledger().Add(sessionID, req) // 回执可能比 Enqueue 返回还早
	a.queued[uuid] = req.QueuedID
	undo := func() {}
	if req.Mode == agentruntime.DeliverNow {
		undo = a.yieldToNowLocked(uuid)
	}
	a.countUnread()
	r.steerMu.Unlock()

	err := a.handle.Enqueue(ctx, uuid, req.Text, extractImages(req.Blocks), queuePriority(req.Mode))
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	if err != nil {
		undo()
		a.forgetSentLocked(sessionID, req.QueuedID)
		return agentruntime.SteerReceipt{}, err
	}
	logger.Ctx(ctx).Debug("claudecode.Runtime.enqueue: message handed to the CLI queue",
		zap.Int64("sessionId", sessionID), zap.String("queuedId", req.QueuedID),
		zap.String("uuid", uuid), zap.String("mode", string(req.Mode)))
	if !a.ledger().Sent(sessionID, req.QueuedID) {
		return agentruntime.SteerReceipt{Mode: req.Mode, State: agentruntime.SteerSent}, nil // 已经读走了
	}
	return queuedReceipt(req), nil
}

// yieldToNowLocked 记下在跑的一轮是在为「立即」让路:更早的 CLI 会中止正在跑的命令,被打断的一轮以
// 错误收尾,那不是故障。CLI 自己开的一轮要晚一步才报上来,在那之前记在 nowPending 里。
func (a *claudeActive) yieldToNowLocked(uuid string) (undo func()) {
	if a.features == nil || a.features.nowKeepsCommands {
		return func() {}
	}
	if turn := a.runningTurnLocked(); turn != nil {
		before := turn.yielding
		turn.yielding = true
		return func() { turn.yielding = before }
	}
	a.nowPending = uuid
	return func() { a.nowPending = "" }
}

// flushWaiting 在 CLI 收得下时把等着的消息按顺序交出去;它没有队列就转进共用队列。
func (r *Runtime) flushWaiting(ctx context.Context, sessionID int64, a *claudeActive) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	r.flushWaitingOp(ctx, sessionID, a)
}

func (r *Runtime) flushWaitingOp(ctx context.Context, sessionID int64, a *claudeActive) {
	r.steerMu.Lock()
	place := r.enqueue
	if a.features != nil && !a.features.queue {
		place = r.hold
	}
	reqs := slices.Clone(a.waiting)
	r.steerMu.Unlock()
	for _, req := range reqs {
		if _, err := place(ctx, sessionID, a, req); err != nil {
			// 留着它和后面的:这一轮收场时要么交出去,要么一起交还。
			if !errors.Is(err, errCLINotReady) {
				logger.Ctx(ctx).Warn("claudecode.Runtime.flushWaiting: cannot hand messages to the CLI",
					zap.Int64("sessionId", sessionID), zap.String("queuedId", req.QueuedID), zap.Error(err))
			}
			return
		}
		r.steerMu.Lock()
		a.waiting = slices.DeleteFunc(a.waiting, func(w agentruntime.SteerRequest) bool { return w.QueuedID == req.QueuedID })
		a.countUnread()
		r.steerMu.Unlock()
	}
}

// hold 把一条消息扣进共用队列;「立即」的随即停下当前这一轮。调用方持 opMu。
func (r *Runtime) hold(ctx context.Context, sessionID int64, a *claudeActive, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	receipt := nowReceipt
	err := r.stopAndResend(ctx, sessionID, a, func(turn *mainTurn) (stop bool, undo func(), err error) {
		if req.Mode == agentruntime.DeliverNow && turn.stoppable() {
			r.held.HoldNow(sessionID, req)
			return true, func() { r.held.Withdraw(sessionID, req.QueuedID) }, nil
		}
		req.Mode = agentruntime.DeliverAfterTurn
		r.held.Hold(sessionID, req)
		receipt = heldReceipt(turn, req)
		return false, nil, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	return receipt, nil
}

// stopAndResend 把 agentruntime.StopAndResend 接到这个 runtime 上:place 在 steerMu 里执行,turn 是
// 在跑的那一轮(没有为 nil);交回 stop=true 才停下它。
func (r *Runtime) stopAndResend(ctx context.Context, sessionID int64, a *claudeActive, place func(turn *mainTurn) (stop bool, undo func(), err error)) error {
	return agentruntime.StopAndResend(&r.steerMu, func() (*agentruntime.TurnPreempt, func(), error) {
		turn := a.runningTurnLocked()
		stop, undo, err := place(turn)
		if err != nil || !stop {
			return nil, nil, err
		}
		yielding := turn.yielding
		turn.yielding = true
		return turn.preempt, func() { undo(); turn.yielding = yielding }, nil
	}, func() error {
		logger.Ctx(ctx).Info("claudecode.Runtime: stopping the turn to send a queued message", zap.Int64("sessionId", sessionID))
		if err := a.handle.Interrupt(ctx); err != nil && !errors.Is(err, claudecode.ErrInterruptPending) {
			return err
		}
		return nil
	})
}

// ChangeSteerMode 实现 agentruntime.SteerModeChanger。CLI 的队列改不了一条消息的优先级,所以撤回来
// 再用新编号送进去;期间已经读走的照实说没有这一条,它的回执另外到。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	a := r.activeOf(sessionID)
	if a == nil {
		return r.changeHeld(ctx, sessionID, nil, queuedID, mode)
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	r.flushWaitingOp(context.WithoutCancel(ctx), sessionID, a)

	r.steerMu.Lock()
	req, _, sent := a.ledger().Find(sessionID, queuedID)
	at := slices.IndexFunc(a.waiting, func(w agentruntime.SteerRequest) bool { return w.QueuedID == queuedID })
	if !sent && at < 0 {
		r.steerMu.Unlock()
		return r.changeHeld(ctx, sessionID, a, queuedID, mode)
	}
	if !sent {
		req = a.waiting[at]
	}
	switch turn := a.runningTurnLocked(); {
	case req.Mode == mode:
		r.steerMu.Unlock()
		return queuedReceipt(req), nil
	case isCompact(req.Text),
		req.Mode == agentruntime.DeliverNow, // 已经为它让当前轮停下,收不回去
		turn != nil && turn.stopped,
		mode == agentruntime.DeliverInsert && a.compactAheadLocked(sessionID, queuedID):
		r.steerMu.Unlock()
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	req.Mode = mode
	if !sent {
		a.waiting = slices.Delete(a.waiting, at, at+1)
		a.waitLocked(req)
		r.steerMu.Unlock()
		return queuedReceipt(req), nil
	}
	uuid := a.uuidOfLocked(queuedID)
	r.steerMu.Unlock()

	if ok, err := a.handle.CancelQueued(context.WithoutCancel(ctx), uuid); err != nil {
		return agentruntime.SteerReceipt{}, err
	} else if !ok {
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	}
	r.steerMu.Lock()
	a.forgetSentLocked(sessionID, queuedID)
	r.steerMu.Unlock()
	return r.enqueueOrWait(context.WithoutCancel(ctx), sessionID, a, req)
}

// changeHeld 给扣在共用队列里的一条改送达方式。
func (r *Runtime) changeHeld(ctx context.Context, sessionID int64, a *claudeActive, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	r.steerMu.Lock()
	req, held := r.held.Find(sessionID, queuedID)
	r.steerMu.Unlock()
	if !held {
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	}
	if mode == req.Mode && mode == agentruntime.DeliverNow {
		return nowReceipt, nil
	}
	if a == nil {
		if mode == req.Mode {
			return heldReceipt(nil, req), nil
		}
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	receipt := nowReceipt
	err := r.stopAndResend(ctx, sessionID, a, func(turn *mainTurn) (stop bool, undo func(), err error) {
		if mode == req.Mode {
			receipt = heldReceipt(turn, req)
			return false, nil, nil
		}
		if mode != agentruntime.DeliverNow || isCompact(req.Text) || !turn.stoppable() {
			return false, nil, agentruntime.ErrUnsupported
		}
		undo, ok := r.held.Promote(sessionID, queuedID)
		if !ok {
			return false, nil, agentruntime.ErrSteerNotFound
		}
		return true, undo, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	return receipt, nil
}

// CancelSteer 实现 agentruntime.SteerCanceler;空 queuedID = 全部。交给 CLI 的只有它确认撤回才算,
// 没确认的已经读走,回执照常到。
func (r *Runtime) CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error) {
	removed := []string{}
	if a := r.activeOf(sessionID); a != nil {
		a.opMu.Lock()
		defer a.opMu.Unlock()
		var err error
		if removed, err = r.withdrawSent(ctx, sessionID, a, queuedID); err != nil {
			return removed, err
		}
		r.steerMu.Lock()
		a.waiting = slices.DeleteFunc(a.waiting, func(w agentruntime.SteerRequest) bool {
			match := queuedID == "" || w.QueuedID == queuedID
			if match {
				removed = append(removed, w.QueuedID)
			}
			return match
		})
		a.countUnread()
		r.steerMu.Unlock()
	}
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	held, ok := r.held.Withdraw(sessionID, queuedID)
	if !ok && len(removed) == 0 {
		return nil, agentruntime.ErrSteerNotFound
	}
	return append(removed, held...), nil
}

// withdrawSent 从 CLI 的队列里撤回一条(空 queuedID = 全部),交回确认撤掉的。先撤 CLI 接下来最先
// 会取的:一轮收尾时要抢在它前面。调用方持 opMu。
//
// 等回执不随 ctx 作罢:撤没撤成只有它说了算,半途放手的一条既不能说还在、也不能说没了。进程退出
// 会让它立刻返回。
func (r *Runtime) withdrawSent(ctx context.Context, sessionID int64, a *claudeActive, queuedID string) ([]string, error) {
	type sent struct{ id, uuid string }
	var targets []sent
	r.steerMu.Lock()
	reqs := a.ledger().Unread(sessionID)
	slices.SortStableFunc(reqs, func(x, y agentruntime.SteerRequest) int { return cmp.Compare(takeOrder(x.Mode), takeOrder(y.Mode)) })
	for _, req := range reqs {
		if queuedID == "" || req.QueuedID == queuedID {
			targets = append(targets, sent{req.QueuedID, a.uuidOfLocked(req.QueuedID)})
		}
	}
	r.steerMu.Unlock()

	removed := []string{}
	for _, t := range targets {
		ok, err := a.handle.CancelQueued(context.WithoutCancel(ctx), t.uuid)
		if err != nil {
			return removed, err
		}
		if !ok {
			continue
		}
		r.steerMu.Lock()
		a.forgetSentLocked(sessionID, t.id)
		r.steerMu.Unlock()
		removed = append(removed, t.id)
	}
	return removed, nil
}

// takeOrder 是 CLI 取消息的次序。
func takeOrder(mode agentruntime.DeliveryMode) int {
	return slices.Index([]agentruntime.DeliveryMode{agentruntime.DeliverNow, agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn}, mode)
}

// DrainPending 实现 agentruntime.SteerDrainer:交回共用队列里的下一批。CLI 有内置队列时这里是空的,
// 没赶上的由它自己另开一轮(AutonomousTurn.Queued)。
//
// 主线上正跑着自主续轮时一条都不取:调用方会拿它起新一轮,而往正在跑轮的 CLI 里写 user 帧会被并进
// 当前那一轮(sess-3321)。留给那一轮收尾之后再取。
func (r *Runtime) DrainPending(ctx context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	a := r.activeOf(sessionID)
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	if a != nil && a.mainThreadOutOfBand.Load() > 0 {
		return nil
	}
	out := r.held.Take(sessionID)
	if len(out) > 0 {
		logger.Ctx(ctx).Debug("claudecode.Runtime.DrainPending: messages handed back for the next turn",
			zap.Int64("sessionId", sessionID), zap.Int("count", len(out)))
	}
	return out
}
