package handlers_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// workRig 是 exitRig 加上「引擎报后台工作」的一路:observers 按进程留住 handler 登记的观察者,
// 登记时立刻交出该进程的当前值(与 backgroundworktest 的约定一致)。
type workRig struct {
	*exitRig
	work      *handlers.SessionWork
	now       map[agentruntime.ProcessID]bgwork.Counts
	observers map[agentruntime.ProcessID]func(agentruntime.BackgroundWork)
}

func newWorkRig(t *testing.T) *workRig {
	t.Helper()
	r := &workRig{exitRig: newExitRig(t),
		now:       map[agentruntime.ProcessID]bgwork.Counts{},
		observers: map[agentruntime.ProcessID]func(agentruntime.BackgroundWork){}}
	r.work = &handlers.SessionWork{NotifyFor: r.notif.notifierFor}
	r.deps.Work = r.work
	r.h = handlers.NewRuntimeHandlers(r.deps)
	r.rt.workFn = func(_ int64, onChange func(agentruntime.BackgroundWork)) bool {
		r.mu.Lock()
		pid := r.current.exit.ProcessID()
		r.observers[pid] = onChange
		now := r.now[pid]
		r.mu.Unlock()
		onChange(agentruntime.BackgroundWork{ProcessID: pid, Counts: now})
		return true
	}
	return r
}

// report 让进程 p 报出它此刻的后台工作。
func (r *workRig) report(p *exitProc, c bgwork.Counts) {
	r.mu.Lock()
	pid := p.exit.ProcessID()
	r.now[pid] = c
	fn := r.observers[pid]
	r.mu.Unlock()
	if fn != nil {
		fn(agentruntime.BackgroundWork{ProcessID: pid, Counts: c})
	}
}

// pushed 是推出去的后台工作依次带的值。
func (r *workRig) pushed() []wire.BackgroundWork {
	var out []wire.BackgroundWork
	for _, f := range r.notif.snapshot() {
		if frame, ok := f.params.(*wire.BackgroundWorkFrame); ok {
			out = append(out, frame.Work)
		}
	}
	return out
}

func (r *workRig) awaitPushed(t *testing.T, want ...wire.BackgroundWork) {
	t.Helper()
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want, r.pushed()) }, 2*time.Second, 5*time.Millisecond,
		"pushed %+v, want %+v", r.pushed(), want)
}

// Given 主对话那一轮里派出了还没结束的子代理 When 这一轮收口
// Then 后台工作先于终态帧推出去:对端收到终态帧时已经知道 AI 还在干活,不会当成结束。
func TestSessionWork_WhenATurnEndsWithAnAgentStillWorking_ThenTheCountIsPushedBeforeTheTurnEnds(t *testing.T) {
	r := newWorkRig(t)
	p := r.newProc()
	r.report(p, bgwork.Counts{Agents: 1})

	r.run(t, p, agentruntime.Done{})

	methods := make([]string, 0)
	for _, f := range r.notif.snapshot() {
		if f.method == wire.NotifyBackgroundWork || f.method == wire.NotifyRunResultDone {
			methods = append(methods, f.method)
		}
	}
	assert.Equal(t, []string{wire.NotifyBackgroundWork, wire.NotifyRunResultDone}, methods)
	assert.Equal(t, []wire.BackgroundWork{{Agents: 1}}, r.pushed())
	assert.Equal(t, bgwork.Counts{Agents: 1}, r.work.Of(convID(exitConv)))
}

// Given 轮次已经结束 When 后台工作变化
// Then 每次都推完整的当前值,值没变就不推;全部结束时推一次零。
func TestSessionWork_WhenWorkChangesBetweenTurns_ThenEveryNewValueIsPushedOnce(t *testing.T) {
	r := newWorkRig(t)
	p := r.newProc()
	r.run(t, p, agentruntime.Done{})
	require.Empty(t, r.pushed(), "没有后台工作的一轮不推")

	r.report(p, bgwork.Counts{Agents: 1, Commands: 2})
	r.awaitPushed(t, wire.BackgroundWork{Agents: 1, Commands: 2})
	r.report(p, bgwork.Counts{Agents: 1, Commands: 2})
	r.report(p, bgwork.Counts{})
	r.awaitPushed(t, wire.BackgroundWork{Agents: 1, Commands: 2}, wire.BackgroundWork{})
	assert.False(t, r.work.Of(convID(exitConv)).Any())
}

// Given 同一会话先后有两个进程 When 旧进程退出(报零)
// Then 新进程的工作照旧算着 —— 各进程互不覆盖,推出去的是合计。
func TestSessionWork_WhenAnOldProcessExits_ThenTheNewProcessKeepsItsWork(t *testing.T) {
	r := newWorkRig(t)
	old, next := r.newProc(), r.newProc()
	r.report(old, bgwork.Counts{Commands: 1})
	r.run(t, old, agentruntime.Done{})
	r.report(next, bgwork.Counts{Agents: 1})
	r.run(t, next, agentruntime.Done{})
	r.awaitPushed(t, wire.BackgroundWork{Commands: 1}, wire.BackgroundWork{Agents: 1, Commands: 1})

	r.report(old, bgwork.Counts{})

	r.awaitPushed(t, wire.BackgroundWork{Commands: 1}, wire.BackgroundWork{Agents: 1, Commands: 1}, wire.BackgroundWork{Agents: 1})
}

// Given 对端离线期间后台工作结束了 When 它重新接管这条会话
// Then 当前值(哪怕是零)重发一遍:通知不补发,不重发的话对端手里的旧值再没有机会纠正。
func TestSessionWork_WhenAPeerAttaches_ThenTheCurrentValueIsSentEvenWhenNothingIsRunning(t *testing.T) {
	r := newWorkRig(t)
	p := r.newProc()
	r.run(t, p, agentruntime.Done{})

	r.work.SendCurrent(devicefp.Initiator(""), convID(exitConv))
	r.awaitPushed(t, wire.BackgroundWork{})
	r.report(p, bgwork.Counts{Agents: 2})
	r.awaitPushed(t, wire.BackgroundWork{}, wire.BackgroundWork{Agents: 2})
	r.work.SendCurrent(devicefp.Initiator(""), convID(exitConv))
	r.awaitPushed(t, wire.BackgroundWork{}, wire.BackgroundWork{Agents: 2}, wire.BackgroundWork{Agents: 2})
}

func workCatchup(t *testing.T, work *handlers.SessionWork) (*mock_handlers.MockSessionQueryPort, *mock_handlers.MockDurableFrameReaderPort, *handlers.SessionCatchupHandlers) {
	t.Helper()
	ctrl := gomock.NewController(t)
	sessions := mock_handlers.NewMockSessionQueryPort(ctrl)
	durable := mock_handlers.NewMockDurableFrameReaderPort(ctrl)
	return sessions, durable, handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions: sessions, DurableFrames: durable, Work: work,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return bareRT{} },
	})
}

// Given 一条闲置会话还有后台工作 When 对端要清单
// Then 摘要带上现算的计数;没有后台工作的会话这一格留空。
func TestSessionCatchup_List_CarriesLiveBackgroundWork(t *testing.T) {
	r := newWorkRig(t)
	p := r.newProc()
	r.report(p, bgwork.Counts{Agents: 1, Commands: 1})
	r.run(t, p, agentruntime.Done{})
	sessions, durable, h := workCatchup(t, r.work)
	sessions.EXPECT().List(gomock.Any(), gomock.Any(), gomock.Any(), 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(exitConv), LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(7), LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(context.Background(), &agentrewire.SessionListRequest{})

	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)
	assert.Equal(t, int32(1), got.Sessions[0].GetBackgroundWork().GetAgents())
	assert.Equal(t, int32(1), got.Sessions[0].GetBackgroundWork().GetCommands())
	assert.Nil(t, got.Sessions[1].BackgroundWork)
}

// Given 一条闲置会话还有子代理在跑,另一条只剩命令 When 数「在跑几条」
// Then 前者算、后者不算;已经在跑一轮的会话不重复数。
func TestSessionCatchup_Counts_RunningIncludesSessionsWhoseAgentsStillWork(t *testing.T) {
	for _, tc := range []struct {
		name  string
		work  bgwork.Counts
		state []handlers.SessionRecord
		want  int64
	}{
		{"agent still working", bgwork.Counts{Agents: 1}, nil, 1},
		{"only a command left", bgwork.Counts{Commands: 1}, nil, 0},
		{"already mid-turn", bgwork.Counts{Agents: 1}, []handlers.SessionRecord{{PeerSessionID: convID(exitConv)}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newWorkRig(t)
			p := r.newProc()
			r.report(p, tc.work)
			r.run(t, p, agentruntime.Done{})
			sessions, _, h := workCatchup(t, r.work)
			sessions.EXPECT().Count(gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(9), nil)
			sessions.EXPECT().ListByLifecycle(gomock.Any(), gomock.Any(), wire.SessionLifecycleRunning, gomock.Any()).Return(tc.state, nil)

			got, err := h.Counts(context.Background())

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Running)
		})
	}
}
