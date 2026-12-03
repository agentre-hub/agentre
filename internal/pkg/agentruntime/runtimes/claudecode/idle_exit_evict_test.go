package claudecode

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
	"github.com/cago-frame/agents/provider"
	. "github.com/smartystreets/goconvey/convey"
)

func idleRunRequest(t *testing.T, sessionID int64) agentruntime.RunRequest {
	return agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}},
		SessionID: sessionID, Cwd: t.TempDir(), UserText: "hi",
	}
}

func finishedTurnHandle(id string) *fakeCCHandle {
	return &fakeCCHandle{
		id:                   id,
		exited:               make(chan struct{}),
		setPermissionModeErr: errors.New("write |1: file already closed"),
		stream: &eventCCStream{events: []claudecode.Event{
			{Kind: claudecode.EventUsage, Usage: provider.Usage{PromptTokens: 1}},
			{Kind: claudecode.EventDone},
		}},
	}
}

func drainRun(t *testing.T, r *Runtime, req agentruntime.RunRequest) {
	events, _, err := r.Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	for range events { //nolint:revive // drain
	}
}

func TestRuntime_IdleProcessExit_LeavesPool(t *testing.T) {
	Convey("空闲的会话进程在两轮之间退出(kill -9)", t, func() {
		h := finishedTurnHandle("idle-killed")
		restore := SetSessionFactoryForTest(func(ccLaunchSpec) (ccSessionHandle, error) { return h, nil })
		defer restore()
		r := New()
		drainRun(t, r, idleRunRequest(t, 79))
		So(r.cache.Len(), ShouldEqual, 1)

		h.exitErr = errors.New("signal: killed")
		close(h.exited)

		Convey("池里的条目随进程退出离开,下发权限模式拿到 ErrNoActiveTurn", func() {
			So(eventuallyTrue(func() bool { return r.cache.Len() == 0 }), ShouldBeTrue)
			err := r.SetPermissionMode(context.Background(), 79, "bypassPermissions")
			So(errors.Is(err, agentruntime.ErrNoActiveTurn), ShouldBeTrue)
		})
	})

	Convey("同一个键下已经换成新进程,旧进程退出不能把新进程逐出", t, func() {
		oldH := finishedTurnHandle("old")
		newH := finishedTurnHandle("new")
		handles := []*fakeCCHandle{oldH, newH}
		restore := SetSessionFactoryForTest(func(ccLaunchSpec) (ccSessionHandle, error) {
			h := handles[0]
			handles = handles[1:]
			return h, nil
		})
		defer restore()
		r := New()
		req := idleRunRequest(t, 80)
		drainRun(t, r, req)
		// 换身份 → 池当场驱逐旧进程并起新进程。
		req.Backend.ReasoningEffort = "high"
		drainRun(t, r, req)
		So(newHandleInPool(r, 80), ShouldEqual, "new")

		oldH.exitErr = errors.New("signal: killed")
		close(oldH.exited)
		time.Sleep(50 * time.Millisecond)

		So(newHandleInPool(r, 80), ShouldEqual, "new")
	})
}

func newHandleInPool(r *Runtime, sessionID int64) string {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return ""
	}
	return v.(*claudeActive).handle.ID()
}

func eventuallyTrue(f func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return f()
}
