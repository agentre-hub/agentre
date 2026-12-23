package remote

import (
	"context"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

// 远程会话的后台工作(规格 2026-12-22「远程会话」)。执行端交来的总是一条会话的合计,这里只留
// 最近一次的值:通知推来的、清单里的、断线彻底连不上时的零。

// remoteWork 是一条会话最近一次的后台工作。
type remoteWork struct {
	// notifyMu 让「改值 + 通知」成为一步,观察者收到的次序与改动一致。先于 Runtime.workMu 取。
	notifyMu sync.Mutex

	// 以下由 Runtime.workMu 保护。
	now      bgwork.Counts
	pushes   uint64 // 收到过几条通知,见 applyListedWork
	observer func(agentruntime.BackgroundWork)
}

// ObserveBackgroundWork 实现 agentruntime.BackgroundWorkSource。进程身份恒为 0:合计由执行端做。
func (r *Runtime) ObserveBackgroundWork(sessionID int64, onChange func(agentruntime.BackgroundWork)) bool {
	// 与 AutonomousTurns 同理:先登记对话身份,推上来的通知才翻得回这个 sessionID。
	r.conversationID(sessionID)
	w := r.workFor(sessionID)
	w.notifyMu.Lock()
	defer w.notifyMu.Unlock()
	r.workMu.Lock()
	w.observer = onChange
	now := w.now
	r.workMu.Unlock()
	onChange(agentruntime.BackgroundWork{Counts: now})
	return true
}

func (r *Runtime) workFor(sid int64) *remoteWork {
	r.workMu.Lock()
	defer r.workMu.Unlock()
	w := r.works[sid]
	if w == nil {
		w = &remoteWork{}
		if r.works == nil {
			r.works = map[int64]*remoteWork{}
		}
		r.works[sid] = w
	}
	return w
}

func (r *Runtime) handleBackgroundWork(ctx context.Context, params any) (any, error) {
	frame, ok := notificationFrameOf[wire.BackgroundWorkFrame](ctx, "remote.handleBackgroundWork", params)
	if !ok {
		return nil, nil
	}
	if sid := r.localSessionID(frame.ConversationID); sid != 0 {
		r.changeBackgroundWork(sid, frame.Work.Counts(), func(w *remoteWork) bool { w.pushes++; return true })
	}
	return nil, nil
}

func (r *Runtime) setBackgroundWork(sid int64, now bgwork.Counts) {
	r.changeBackgroundWork(sid, now, func(*remoteWork) bool { return true })
}

// changeBackgroundWork 在 accept 认可时换上新值,值真的变了才通知观察者。
func (r *Runtime) changeBackgroundWork(sid int64, now bgwork.Counts, accept func(*remoteWork) bool) {
	w := r.workFor(sid)
	w.notifyMu.Lock()
	defer w.notifyMu.Unlock()
	r.workMu.Lock()
	changed := accept(w) && w.now != now
	if changed {
		w.now = now
	}
	observer := w.observer
	r.workMu.Unlock()
	if changed && observer != nil {
		observer(agentruntime.BackgroundWork{Counts: now})
	}
}

// workPushes 记下此刻每条会话收到过几条通知,在问清单之前取。
func (r *Runtime) workPushes(sids []int64) map[int64]uint64 {
	r.workMu.Lock()
	defer r.workMu.Unlock()
	out := make(map[int64]uint64, len(sids))
	for _, sid := range sids {
		if w := r.works[sid]; w != nil {
			out[sid] = w.pushes
		}
	}
	return out
}

// applyListedWork 用清单里的值;问清单期间又推来过通知的以通知为准,清单是更早的一眼。
func (r *Runtime) applyListedWork(sid int64, listed bgwork.Counts, pushesBefore uint64) {
	r.changeBackgroundWork(sid, listed, func(w *remoteWork) bool { return w.pushes == pushesBefore })
}

func (r *Runtime) hasBackgroundWork(sid int64) bool {
	r.workMu.Lock()
	defer r.workMu.Unlock()
	w := r.works[sid]
	return w != nil && w.now.Any()
}

// sessionsWithBackgroundWork 列出主对话之外还有工作在跑的会话。
func (r *Runtime) sessionsWithBackgroundWork() []int64 {
	r.workMu.Lock()
	defer r.workMu.Unlock()
	var out []int64
	for sid, w := range r.works {
		if w.now.Any() {
			out = append(out, sid)
		}
	}
	return out
}
