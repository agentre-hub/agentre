package handlers_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// hintRT 是会报会话提示、能改名与起标题的 fullRT。hints 按进程给:每个进程一条流。
type hintRT struct {
	*fullRT
	current func() agentruntime.ProcessID
	streams map[agentruntime.ProcessID]chan agentruntime.SessionHint
	subs    map[agentruntime.ProcessID]int

	renames []agentruntime.RenameSessionRequest
	titles  []agentruntime.GenerateTitleRequest
	title   string
	err     error
}

func (r *hintRT) SessionHints(int64) <-chan agentruntime.SessionHint {
	pid := r.current()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs[pid]++
	return r.streamLocked(pid)
}

func (r *hintRT) streamLocked(pid agentruntime.ProcessID) chan agentruntime.SessionHint {
	if r.streams[pid] == nil {
		r.streams[pid] = make(chan agentruntime.SessionHint, 4)
	}
	return r.streams[pid]
}

func (r *hintRT) report(p *exitProc, h agentruntime.SessionHint) {
	r.mu.Lock()
	ch := r.streamLocked(p.exit.ProcessID())
	r.mu.Unlock()
	ch <- h
}

func (r *hintRT) subscriptions(p *exitProc) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.subs[p.exit.ProcessID()]
}

func (r *hintRT) RenameSession(_ context.Context, req agentruntime.RenameSessionRequest) error {
	r.renames = append(r.renames, req)
	return r.err
}

func (r *hintRT) GenerateSessionTitle(_ context.Context, req agentruntime.GenerateTitleRequest) (string, error) {
	r.titles = append(r.titles, req)
	return r.title, r.err
}

func newHintRig(t *testing.T) (*exitRig, *hintRT) {
	t.Helper()
	r := newExitRig(t)
	rt := &hintRT{fullRT: r.rt,
		streams: map[agentruntime.ProcessID]chan agentruntime.SessionHint{},
		subs:    map[agentruntime.ProcessID]int{},
		current: func() agentruntime.ProcessID {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.current.exit.ProcessID()
		}}
	r.deps.RuntimeFor = func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt }
	r.h = handlers.NewRuntimeHandlers(r.deps)
	t.Cleanup(func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		for _, ch := range rt.streams {
			close(ch)
		}
	})
	return r, rt
}

func pushedHints(r *exitRig) []wire.SessionHintFrame {
	var out []wire.SessionHintFrame
	for _, f := range r.notif.snapshot() {
		if frame, ok := f.params.(*wire.SessionHintFrame); ok {
			out = append(out, *frame)
		}
	}
	return out
}

// Given 同一个 CLI 进程连跑两轮、之后换了新进程 When 两个进程先后报出输入预测与改名
// Then 每条都推给对端恰好一次:每个进程只订阅一次,新进程的流也有人收。
func TestSessionHints_WhenTheCLIReportsThem_ThenEachIsPushedToThePeerOnce(t *testing.T) {
	r, rt := newHintRig(t)
	first := r.newProc()
	r.run(t, first, agentruntime.Done{})
	r.run(t, first, agentruntime.Done{})
	assert.Equal(t, 1, rt.subscriptions(first))

	rt.report(first, agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: "跑一下测试"})
	want := []wire.SessionHintFrame{
		{ConversationID: convID(exitConv), PromptSuggestion: "跑一下测试"},
		{ConversationID: convID(exitConv), Title: "登录页白屏排查"},
	}
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want[:1], pushedHints(r)) }, 2*time.Second, 5*time.Millisecond)

	second := r.newProc()
	r.run(t, second, agentruntime.Done{})
	rt.report(second, agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: "登录页白屏排查"})
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want, pushedHints(r)) }, 2*time.Second, 5*time.Millisecond)
}

// Given 接管了一条会话 When 桌面端改名、请它起标题
// Then 交给这条会话的 CLI,它的回答与拒绝原样交回;没接管的会话、不支持的引擎各报各的错。
func TestSessionTitleRPCs_WhenTheSessionIsAttached_ThenTheyReachItsCLI(t *testing.T) {
	type titleRPCs interface {
		RenameSession(context.Context, *agentrewire.RuntimeRenameSessionRequest) (*agentrewire.Empty, error)
		GenerateSessionTitle(context.Context, *agentrewire.RuntimeGenerateSessionTitleRequest) (*agentrewire.RuntimeGenerateSessionTitleResponse, error)
	}
	rt := &hintRT{fullRT: &fullRT{}, title: "登录页白屏排查"}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	rpcs, ok := any(h).(titleRPCs)
	require.True(t, ok, "agentred must answer the session title RPCs")
	h.Adopt(ctx, convID(8), engine_profile_entity.TypeClaudeCode)
	rid := handlers.RuntimeSessionKey(convID(8))

	_, err := rpcs.RenameSession(ctx, &agentrewire.RuntimeRenameSessionRequest{ConversationId: convID(8), Title: "新名字"})
	require.NoError(t, err)
	assert.Equal(t, []agentruntime.RenameSessionRequest{{SessionID: rid, Title: "新名字"}}, rt.renames)

	resp, err := rpcs.GenerateSessionTitle(ctx, &agentrewire.RuntimeGenerateSessionTitleRequest{ConversationId: convID(8), Description: "User: 看看"})
	require.NoError(t, err)
	assert.Equal(t, "登录页白屏排查", resp.GetTitle())
	assert.Equal(t, []agentruntime.GenerateTitleRequest{{SessionID: rid, Description: "User: 看看"}}, rt.titles)

	rt.err = errors.New("rejected")
	_, err = rpcs.GenerateSessionTitle(ctx, &agentrewire.RuntimeGenerateSessionTitleRequest{ConversationId: convID(8)})
	require.ErrorIs(t, err, rt.err)
	_, err = rpcs.RenameSession(ctx, &agentrewire.RuntimeRenameSessionRequest{ConversationId: convID(99), Title: "x"})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)

	ctx, _, _, _, plain := setupRuntimeTest(t, &fullRT{})
	plain.Adopt(ctx, convID(8), engine_profile_entity.TypeClaudeCode)
	_, err = any(plain).(titleRPCs).GenerateSessionTitle(ctx, &agentrewire.RuntimeGenerateSessionTitleRequest{ConversationId: convID(8)})
	require.ErrorIs(t, err, agentruntime.ErrUnsupported)
}
