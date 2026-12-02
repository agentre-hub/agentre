package chat_svc

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

const (
	drainingProcess agentruntime.ProcessID = 1
	freshProcess    agentruntime.ProcessID = 2
)

// processSources 是同一会话上先后两个 claude 进程的流:每次订阅交出当前进程的通道,
// 测试自己决定它何时关闭(进程退出)。
type processSources struct {
	mu           sync.Mutex
	autos        []chan agentruntime.AutonomousTurn
	activitySubs []chan agentruntime.SubagentActivity
}

func (p *processSources) AutonomousTurns(int64) <-chan agentruntime.AutonomousTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := make(chan agentruntime.AutonomousTurn)
	p.autos = append(p.autos, ch)
	return ch
}

func (p *processSources) SubagentActivity(int64) <-chan agentruntime.SubagentActivity {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := make(chan agentruntime.SubagentActivity)
	p.activitySubs = append(p.activitySubs, ch)
	return ch
}

func (p *processSources) subscriptions() (autos, activities int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.autos), len(p.activitySubs)
}

func (p *processSources) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ch := range p.autos {
		close(ch)
	}
	for _, ch := range p.activitySubs {
		close(ch)
	}
	p.autos, p.activitySubs = nil, nil
}

func TestWatchers_ANewProcessIsConsumedWhileTheOldOneDrains(t *testing.T) {
	Convey("Given the old claude process's streams are still being consumed for a session", t, func() {
		s := &chatSvc{}
		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}}
		src := &processSources{}
		defer src.closeAll()
		s.startAutonomousWatcher(9, drainingProcess, be, src)
		s.startSubagentActivityWatcher(9, drainingProcess, be, src)
		So(eventually(func() bool { a, b := src.subscriptions(); return a == 1 && b == 1 }), ShouldBeTrue)

		Convey("When a later turn of the same process attaches again, Then nothing is subscribed twice", func() {
			s.startAutonomousWatcher(9, drainingProcess, be, src)
			s.startSubagentActivityWatcher(9, drainingProcess, be, src)
			time.Sleep(20 * time.Millisecond)
			a, b := src.subscriptions()
			So(a, ShouldEqual, 1)
			So(b, ShouldEqual, 1)
		})

		Convey("When a new process starts for the session, Then its streams are consumed too", func() {
			s.startAutonomousWatcher(9, freshProcess, be, src)
			s.startSubagentActivityWatcher(9, freshProcess, be, src)
			So(eventually(func() bool { a, b := src.subscriptions(); return a == 2 && b == 2 }), ShouldBeTrue)
		})
	})
}

func bgRunningIDs(s *chatSvc, sessionID int64) []string {
	v, ok := s.bgRunning.Load(sessionID)
	if !ok {
		return nil
	}
	set := v.(*bgRunningSet)
	set.mu.Lock()
	defer set.mu.Unlock()
	var out []string
	for id := range set.ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func runningBackgroundAgent(toolCallID string) []cagoblocks.ContentBlock {
	return []cagoblocks.ContentBlock{
		&cagoblocks.ToolUseBlock{ID: toolCallID, Input: map[string]any{"run_in_background": true}},
		&blocks.SubagentStateBlock{ParentToolCallID: toolCallID, TaskID: "task-" + toolCallID, Kind: "local_agent", Status: "running"},
	}
}

func TestBgRunning_TheOldProcessCannotClearTheNewOnesBackgroundState(t *testing.T) {
	Convey("Given background tasks of the old process and of a new process in one session", t, func() {
		ctx := context.Background()
		s := &chatSvc{emitter: &captureEmitter{}}
		sess := &chat_entity.Session{ID: 9, AgentStatus: "idle"}
		s.reconcileBgRunningOnFinalize(ctx, sess, runningBackgroundAgent("tu-old"), "stream", drainingProcess)
		s.reconcileBgRunningOnFinalize(ctx, sess, runningBackgroundAgent("tu-new"), "stream", freshProcess)
		So(bgRunningIDs(s, 9), ShouldResemble, []string{"tu-new", "tu-old"})

		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}}
		src := &processSources{}
		s.startSubagentActivityWatcher(9, drainingProcess, be, src)
		So(eventually(func() bool { _, b := src.subscriptions(); return b == 1 }), ShouldBeTrue)

		Convey("When the old process exits and its activity stream closes", func() {
			src.closeAll()
			So(eventually(func() bool { return len(bgRunningIDs(s, 9)) == 1 }), ShouldBeTrue)

			Convey("Then only the old process's task leaves the background-running set", func() {
				So(bgRunningIDs(s, 9), ShouldResemble, []string{"tu-new"})
				So(s.bgRunningActive(9), ShouldBeTrue)
			})
		})

		Convey("When the new process re-invokes the old process's task and then the old process exits", func() {
			s.reconcileBgRunningOnFinalize(ctx, sess, runningBackgroundAgent("tu-old"), "stream", freshProcess)
			src.closeAll()
			So(eventually(func() bool {
				_, watching := s.subagentActivityWatchers.Load(processWatcherKey{sessionID: 9, pid: drainingProcess})
				return !watching
			}), ShouldBeTrue)

			Convey("Then both tasks stay running", func() {
				So(bgRunningIDs(s, 9), ShouldResemble, []string{"tu-new", "tu-old"})
			})
		})
	})
}
