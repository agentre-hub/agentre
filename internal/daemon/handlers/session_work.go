package handlers

import (
	"context"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// SessionWork 是这台 agentred 上每条会话在主对话之外还在跑的工作(规格 2026-12-22「远程会话」),
// 只在内存里:进程没了,工作也就没了。
//
// 它必须 Daemon 级(与 AgentProcesses 同一个理由):进程活过发起它的那条连接,清单又由另一族
// handler 回答。变化时把完整的当前值推给对端;通知没有 seq、不补发,由 SendCurrent 在接管时重发。
type SessionWork struct {
	// NotifyFor 解析推送目标;nil = 只记不推。
	NotifyFor func(peerFingerprint devicefp.Initiator) NotifierPort

	mu       sync.Mutex
	sessions map[string]*sessionWork
}

// workSource 是一份工作由谁报出:一个 agent 进程,或一张 agrctl send 的卡。
type workSource struct {
	pid  agentruntime.ProcessID
	card string
}

// sessionWork 是一条会话的账。建了就不删(很小):删掉重建会让两份账各推各的,次序没有保证。
type sessionWork struct {
	peer    devicefp.Initiator
	sources map[workSource]bgwork.Counts

	// pushMu 让「读当前值 + 推」成为一步,对端收到的次序与值变化的次序一致。sent 由它保护。
	pushMu sync.Mutex
	sent   bgwork.Counts
}

// entry 交回会话的账,没有就建。调用方持 w.mu。
func (w *SessionWork) entry(peer devicefp.Initiator, conversationID string) *sessionWork {
	s := w.sessions[conversationID]
	if s == nil {
		s = &sessionWork{sources: map[workSource]bgwork.Counts{}}
		if w.sessions == nil {
			w.sessions = map[string]*sessionWork{}
		}
		w.sessions[conversationID] = s
	}
	s.peer = peer
	return s
}

// report 记下 src 此刻的工作(总是完整的当前值)。推送可能等在网络上,而调用方是读进程输出的
// goroutine,所以另起协程推;要赶在某一帧之前推出去的,用 flush。
func (w *SessionWork) report(peer devicefp.Initiator, conversationID string, src workSource, c bgwork.Counts) {
	w.mu.Lock()
	s := w.entry(peer, conversationID)
	changed := s.sources[src] != c
	if c.Any() {
		s.sources[src] = c
	} else {
		delete(s.sources, src)
	}
	w.mu.Unlock()
	if changed {
		go w.push(conversationID, s, false)
	}
}

// Of 是一条会话此刻的合计。nil 接收者 = 没接这张表。
func (w *SessionWork) Of(conversationID string) bgwork.Counts {
	if w == nil {
		return bgwork.Counts{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessions[conversationID].total()
}

// withAgents 列出还有 AI 在干活的会话;peer 为 nil 时不限对端。
func (w *SessionWork) withAgents(peer *devicefp.Initiator) []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for id, s := range w.sessions {
		if s.total().Agents > 0 && (peer == nil || s.peer == *peer) {
			out = append(out, id)
		}
	}
	return out
}

// flush 在返回之前把还没推的变化推出去。一轮的终态帧之前调它:对端收到终态时已经知道 AI 是否
// 还在干活,不会先报一次「已完成」。
func (w *SessionWork) flush(conversationID string) {
	w.mu.Lock()
	s := w.sessions[conversationID]
	w.mu.Unlock()
	if s != nil {
		w.push(conversationID, s, false)
	}
}

// SendCurrent 把当前值推给刚接管这条会话的对端,没有后台工作也推:断线期间的变化不补发,零值
// 是纠正它手里旧值的唯一机会。
func (w *SessionWork) SendCurrent(peer devicefp.Initiator, conversationID string) {
	w.mu.Lock()
	s := w.entry(peer, conversationID)
	w.mu.Unlock()
	w.push(conversationID, s, true)
}

// push 推当前值;除非 always,推过的值不重推。推送失败不重试:对端重新接管时会重发。
func (w *SessionWork) push(conversationID string, s *sessionWork, always bool) {
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	w.mu.Lock()
	peer, now := s.peer, s.total()
	w.mu.Unlock()
	if now == s.sent && !always {
		return
	}
	s.sent = now
	newSessionEmitter(context.Background(), w.NotifyFor, conversationID, peer).emit(wire.NotifyBackgroundWork, &wire.BackgroundWorkFrame{
		ConversationID: conversationID,
		Work:           wire.BackgroundWork{Agents: now.Agents, Commands: now.Commands},
	})
}

func (s *sessionWork) total() bgwork.Counts {
	var sum bgwork.Counts
	if s != nil {
		for _, c := range s.sources {
			sum = sum.Plus(c)
		}
	}
	return sum
}

// observeBackgroundWork 登记这条会话当前进程的后台工作。每一轮起跑后都登记一次:进程可能换过。
func (h *RuntimeHandlers) observeBackgroundWork(em *sessionEmitter, rt agentruntime.Runtime) {
	src, ok := rt.(agentruntime.BackgroundWorkSource)
	if !ok {
		return
	}
	src.ObserveBackgroundWork(em.rid, func(b agentruntime.BackgroundWork) {
		h.work.report(em.peer, em.conversationID, workSource{pid: b.ProcessID}, b.Counts)
	})
}
