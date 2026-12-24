package claudecode

import (
	"context"
	"errors"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// main_turn.go:主线一轮从登记到收场,对排着的消息意味着什么。

// openUserTurn 登记用户的一轮;用户的话写进 stdin 之后调 userTurnWritten。
func (r *Runtime) openUserTurn(sessionID int64, a *claudeActive) *mainTurn {
	turn := newMainTurn(false)
	turn.starting = true
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	a.inTurn.Store(true)
	a.turns = append(a.turns, turn)
	r.held.EndHandoff(sessionID)
	return turn
}

func (r *Runtime) userTurnWritten(ctx context.Context, sessionID int64, a *claudeActive, turn *mainTurn) {
	r.steerMu.Lock()
	turn.starting = false
	r.steerMu.Unlock()
	r.flushWaiting(ctx, sessionID, a)
}

// dropUserTurn 撤销一轮没能开起来的登记;期间收下的消息随它一起作废,由宿主交还给用户。
func (r *Runtime) dropUserTurn(sessionID int64, a *claudeActive, turn *mainTurn) {
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	a.inTurn.Store(false)
	a.removeTurnLocked(turn)
	a.waiting = nil
	a.countUnread()
	r.held.Forget(sessionID)
}

// forgetHeld 丢掉一条会话还扣着的消息:没有人会再来取,不能留给以后的某一轮。
func (r *Runtime) forgetHeld(sessionID int64) {
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	r.held.Forget(sessionID)
}

func (a *claudeActive) removeTurnLocked(turn *mainTurn) {
	a.turns = slices.DeleteFunc(a.turns, func(t *mainTurn) bool { return t == turn })
}

// openOwnTurn 登记 CLI 自己开的一轮,交回它从队列里取出、用来开这一轮的消息。登记先于把这一轮交给
// 宿主:会话一显示为在跑,用户就能插话。
func (r *Runtime) openOwnTurn(sessionID int64, a *claudeActive, at *claudecode.AutoTurn) (*mainTurn, []agentruntime.ConsumedSteer) {
	turn := newMainTurn(true)
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	turn.overrun = slices.ContainsFunc(at.QueuedUUIDs, func(uuid string) bool { return slices.Contains(a.overrun, uuid) })
	if a.nowPending != "" {
		turn.yielding = !slices.Contains(at.QueuedUUIDs, a.nowPending)
		a.nowPending = ""
	}
	a.enterOutOfBand()
	a.turns = append(a.turns, turn)
	return turn, r.consumeLocked(sessionID, a, turn, at.QueuedUUIDs)
}

// consumeLocked 凭回执划掉 turn 读到的几条,每条只交出一次。
func (r *Runtime) consumeLocked(sessionID int64, a *claudeActive, turn *mainTurn, uuids []string) []agentruntime.ConsumedSteer {
	turn.uuids = append(turn.uuids, uuids...)
	ledger := a.ledger()
	var out []agentruntime.ConsumedSteer
	for _, uuid := range uuids {
		id, known := a.queued[uuid]
		delete(a.queued, uuid)
		if !known {
			continue
		}
		if st, ok := ledger.Consume(sessionID, id); ok {
			out = append(out, st)
		}
	}
	a.countUnread()
	return out
}

// turnWatch 把主线一轮的事件流里与排队消息有关的那几帧接到 Runtime 上。
type turnWatch struct {
	rt        *Runtime
	sessionID int64
	a         *claudeActive
	turn      *mainTurn
}

// observe 在一帧翻译之前调。交回要补进事件流的事件,以及这一帧要不要瞒下。
func (w *turnWatch) observe(ev claudecode.Event) (extra []agentruntime.Event, hide bool) {
	if w == nil {
		return nil, false
	}
	r, a, turn := w.rt, w.a, w.turn
	ctx := context.Background() // 停下的一轮同样要把账收拾完
	switch {
	case ev.Kind == claudecode.EventInit:
		features := featuresOf(a.handle)
		r.steerMu.Lock()
		a.features, r.lastSeen = &features, &features
		r.steerMu.Unlock()
		r.flushWaiting(ctx, w.sessionID, a)
	case ev.Kind == claudecode.EventQueuedMessageConsumed:
		r.steerMu.Lock()
		steers := r.consumeLocked(w.sessionID, a, turn, []string{ev.MessageUUID})
		r.steerMu.Unlock()
		if len(steers) > 0 {
			extra = append(extra, agentruntime.SteerConsumed{Steers: steers})
		}
	case ev.Kind == claudecode.EventError:
		hide = w.onError(ctx)
	case claudeEventShowsProgressAfterError(ev.Kind):
		r.steerMu.Lock()
		recovered := turn.failing
		turn.failing = false
		r.steerMu.Unlock()
		if recovered {
			r.flushWaiting(ctx, w.sessionID, a)
		}
	}
	return extra, hide
}

// onError 趁 CLI 还没收尾,把排着的消息撤回来扣着。出错的一轮一收尾,CLI 一毫秒之内就会取走下一条
// 另开一轮(实测 2.1.357),等到收尾才撤就晚了。这一轮若又接着跑下去,再按原顺序交回去。
//
// 为「立即」让路的一轮不算故障,交回 true 让这条错误不进事件流:宿主见到它会把这一轮算作失败。
func (w *turnWatch) onError(ctx context.Context) (hide bool) {
	r, a := w.rt, w.a
	a.opMu.Lock()
	defer a.opMu.Unlock()
	r.steerMu.Lock()
	yielding := w.turn.yielding && !w.turn.stopped
	hide = yielding || (w.turn.overrun && !w.turn.stopped)
	if yielding { // 排着的正该接着运行
		r.steerMu.Unlock()
		return hide
	}
	pending := a.ledger().Unread(w.sessionID)
	w.turn.failing = true
	r.steerMu.Unlock()

	removed, err := r.withdrawSent(ctx, w.sessionID, a, "")
	if err != nil {
		logger.Ctx(ctx).Warn("claudecode.Runtime: withdraw after an error failed",
			zap.Int64("sessionId", w.sessionID), zap.Error(err))
	}
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	back := slices.DeleteFunc(pending, func(req agentruntime.SteerRequest) bool { return !slices.Contains(removed, req.QueuedID) })
	a.waiting = append(back, a.waiting...)
	a.countUnread()
	return hide
}

// closeMainTurn 摘掉一轮并定下它怎么收场(见 agentruntime.TurnPreempt.Settle),在关事件流之前调。
//
// 没有正常结束的一轮带走所有还没读到的消息,宿主据此把它们交还给用户;交回的是读到了、宿主却没
// 收到回执的几条,调用方要补报。正常结束的,没赶上的留在 CLI 里,由它自己另开一轮。
func (r *Runtime) closeMainTurn(ctx context.Context, sessionID int64, a *claudeActive, turn *mainTurn, result *agentruntime.RunResult) []agentruntime.ConsumedSteer {
	abandoned := ctx.Err() != nil
	ctx = context.WithoutCancel(ctx)
	a.opMu.Lock()
	defer a.opMu.Unlock()
	// 停止的回执带着被清掉的编号:等它记完账,下面才分得清读到了没有。
	a.stopMu.Lock()
	r.steerMu.Lock()
	a.stopMu.Unlock()
	a.removeTurnLocked(turn)
	if turn.own {
		a.leaveOutOfBand()
	} else {
		a.inTurn.Store(false)
	}
	stopped := turn.stopped || abandoned
	yielded := turn.yielding && !stopped
	overrun := turn.overrun
	r.steerMu.Unlock()

	// 让路的一轮 CLI 照样给出 result(Usage 随它来);没等到的是 CLI 中途没了。
	if !turn.preempt.Settle(result, stopped) && yielded && result.StopErr != nil && result.Usage != nil {
		result.Preempted, result.StopErr = true, nil
	}
	// 自己开的一轮没有宿主替它记着停止:停止到时它哪怕刚好答完也要这么报,排着的已经随停止清掉了,
	// 宿主不能再等下一轮。
	if (overrun && !stopped && result.StopErr != nil) || (turn.own && stopped && a.handle.ExitErr() == nil) {
		result.StopErr = agentruntime.ErrAborted
	}
	if result.StopErr == nil && !stopped {
		r.settleWaiting(ctx, sessionID, a)
		return nil
	}
	return r.abandonQueued(ctx, sessionID, a, abandoned)
}

// settleWaiting 在一轮正常结束时给还扣着的消息找去处。
func (r *Runtime) settleWaiting(ctx context.Context, sessionID int64, a *claudeActive) {
	r.steerMu.Lock()
	if a.features == nil {
		// CLI 到收尾都没报过自己支持什么:它没有理由再报,交给共用队列。
		for _, req := range a.waiting {
			r.held.Hold(sessionID, req)
		}
		a.waiting = nil
		a.countUnread()
	}
	r.steerMu.Unlock()
	r.flushWaitingOp(ctx, sessionID, a)
}

// abandonQueued 让排着的消息都不再运行。abandoned:宿主取消了这一轮的 context,之后的事件(包括
// 送达回执)都没有送到它手上。调用方持 opMu。
func (r *Runtime) abandonQueued(ctx context.Context, sessionID int64, a *claudeActive, abandoned bool) []agentruntime.ConsumedSteer {
	var read []agentruntime.ConsumedSteer
	r.steerMu.Lock()
	a.waiting = nil
	r.held.Withdraw(sessionID, "")
	if abandoned {
		unread := a.handle.UnconsumedQueued()
		for _, req := range a.ledger().Unread(sessionID) {
			if uuid := a.uuidOfLocked(req.QueuedID); uuid != "" && !slices.Contains(unread, uuid) {
				a.forgetSentLocked(sessionID, req.QueuedID)
				st := req.Consumed()
				st.Note = agentruntime.SteerNoteSentBeforeStop
				read = append(read, st)
			}
		}
	}
	a.countUnread()
	r.steerMu.Unlock()

	if _, err := r.withdrawSent(ctx, sessionID, a, ""); err != nil {
		// 只有进程退出或 CLI 拒答会走到这里;前者 AutonomousTurns 随即关闭,宿主据此知道它们没有下落。
		logger.Ctx(ctx).Warn("claudecode.Runtime: withdraw queued messages failed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
	}
	r.stopOverrun(ctx, sessionID, a)
	return read
}

// stopOverrun 在撤回输给了 CLI 时停下它已经开起来的那一轮。读走的消息已经进了对话,所以仍照实
// 作为那一轮的开头交给宿主(AutonomousTurn.Queued),只是那一轮到此为止。
func (r *Runtime) stopOverrun(ctx context.Context, sessionID int64, a *claudeActive) {
	r.steerMu.Lock()
	overrun := len(a.ledger().Unread(sessionID)) > 0
	for _, req := range a.ledger().Unread(sessionID) {
		if uuid := a.uuidOfLocked(req.QueuedID); uuid != "" {
			a.overrun = append(a.overrun, uuid)
		}
	}
	for _, t := range a.turns { // 已经交给宿主了
		if t.own && !t.stopped && len(t.uuids) > 0 {
			t.overrun, overrun = true, true
		}
	}
	r.steerMu.Unlock()
	if !overrun {
		return
	}
	logger.Ctx(ctx).Warn("claudecode.Runtime: the CLI opened a queued turn after the previous one did not end normally; stopping it",
		zap.Int64("sessionId", sessionID))
	if err := r.interruptCLI(ctx, sessionID, a, false); err != nil && !errors.Is(err, claudecode.ErrInterruptPending) {
		logger.Ctx(ctx).Warn("claudecode.Runtime: stop the queued turn failed", zap.Int64("sessionId", sessionID), zap.Error(err))
	}
}

// unfinishedErr 说明一轮为什么没等到 CLI 的 result 就断了。
func (a *claudeActive) unfinishedErr() error {
	if err := a.handle.ExitErr(); err != nil {
		return err
	}
	return errors.New("agentruntime/runtimes/claudecode: the Claude process ended without finishing the turn")
}

func (r *Runtime) stoppedByUser(turn *mainTurn) bool {
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	return turn.stopped
}

// userAnchor 尽力从 CLI 的转录里找出这一轮的提问前面那条回复(RunResult.UserAnchor);text 为空 =
// 这一轮全由排队消息开头,只按编号找。
//
// 走反向扫描而不是整文件解析:它跑在关事件流**之前**,chat_svc 的 `for ev := range events` 要等
// 它结束才能收尾,所以它的耗时是每轮实打实的尾部空转。anchor 永远在文件末尾附近,实测真实的
// 70MB 转录上整文件解析 618ms/17MB,反向扫描 7.9ms/1.1MB。
func (r *Runtime) userAnchor(a *claudeActive, turn *mainTurn, providerSessionID, text string) string {
	root := projectsRoot()
	if root == "" || providerSessionID == "" {
		return ""
	}
	r.steerMu.Lock()
	uuids := slices.Clone(turn.uuids)
	r.steerMu.Unlock()
	if text == "" && len(uuids) == 0 {
		return ""
	}
	anchor, err := claudecode.FindUserAnchorInSessionJSONLForCwd(root, a.cwd, providerSessionID, text, uuids...)
	if err != nil {
		return ""
	}
	return anchor
}

// interruptCLI 中断 CLI 此刻在跑的一轮,并清空它的队列。byUser:用户点的停止,在册的几轮都按停止
// 收场 —— 排在后面、CLI 还没读到的用户轮也一并被清掉了。
//
// 只持 stopMu:停止不能排在一次等回执的撤回后面。
func (r *Runtime) interruptCLI(ctx context.Context, sessionID int64, a *claudeActive, byUser bool) error {
	a.stopMu.Lock()
	defer a.stopMu.Unlock()
	r.steerMu.Lock()
	if byUser {
		for _, t := range a.turns {
			t.stopped = true
		}
	}
	queue := a.features != nil && a.features.queue
	r.steerMu.Unlock()
	if !queue {
		return a.handle.Interrupt(ctx)
	}
	uuids, err := a.handle.InterruptAll(ctx)
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	for _, uuid := range uuids {
		if id := a.queued[uuid]; id != "" {
			a.forgetSentLocked(sessionID, id)
		}
	}
	return err
}
