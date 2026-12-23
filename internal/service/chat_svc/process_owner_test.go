package chat_svc

import (
	"context"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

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
		s.startSubagentActivityWatcher(9, drainingProcess, be, src, nil)
		So(eventually(func() bool { a, b := src.subscriptions(); return a == 1 && b == 1 }), ShouldBeTrue)

		Convey("When a later turn of the same process attaches again, Then nothing is subscribed twice", func() {
			s.startAutonomousWatcher(9, drainingProcess, be, src)
			s.startSubagentActivityWatcher(9, drainingProcess, be, src, nil)
			time.Sleep(20 * time.Millisecond)
			a, b := src.subscriptions()
			So(a, ShouldEqual, 1)
			So(b, ShouldEqual, 1)
		})

		Convey("When a new process starts for the session, Then its streams are consumed too", func() {
			s.startAutonomousWatcher(9, freshProcess, be, src)
			s.startSubagentActivityWatcher(9, freshProcess, be, src, nil)
			So(eventually(func() bool { a, b := src.subscriptions(); return a == 2 && b == 2 }), ShouldBeTrue)
		})
	})
}

func bgRunningIDs(s *chatSvc, sessionID int64) []string {
	v, ok := s.backgroundWork.Load(sessionID)
	if !ok {
		return nil
	}
	work := v.(*sessionWork)
	work.mu.Lock()
	defer work.mu.Unlock()
	var out []string
	for id := range work.cards {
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
		_, sessRepo, rec, s := setupProcessExitTest(t)
		sess := &chat_entity.Session{ID: 9, AgentStatus: "idle"}
		sessRepo.EXPECT().Find(gomock.Any(), int64(9)).Return(sess, nil).AnyTimes()
		s.reconcileBgRunningOnFinalize(ctx, sess, runningBackgroundAgent("tu-old"), "stream", drainingProcess)
		s.reconcileBgRunningOnFinalize(ctx, sess, runningBackgroundAgent("tu-new"), "stream", freshProcess)
		So(bgRunningIDs(s, 9), ShouldResemble, []string{"tu-new", "tu-old"})

		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}}
		src := &processSources{}
		s.startSubagentActivityWatcher(9, drainingProcess, be, src, nil)
		So(eventually(func() bool { _, b := src.subscriptions(); return b == 1 }), ShouldBeTrue)

		Convey("When the old process exits and its activity stream closes", func() {
			src.closeAll()
			So(eventually(func() bool { return len(bgRunningIDs(s, 9)) == 1 }), ShouldBeTrue)

			Convey("Then only the old process's task leaves the background-running set", func() {
				So(bgRunningIDs(s, 9), ShouldResemble, []string{"tu-new"})
				So(s.bgRunningActive(9), ShouldBeTrue)
			})

			Convey("Then the open UI is told the session still runs in the background", func() {
				So(eventually(func() bool { _, ok := rec.sessionBgRunning(9); return ok }), ShouldBeTrue)
				bg, _ := rec.sessionBgRunning(9)
				So(bg, ShouldBeTrue)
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

// switchingSources 是一条会话的流:每次订阅交出「此刻这条会话的进程」的通道,像 runtime 那样
// 按会话取。不在登记 watcher 的那个 goroutine 上的订阅(即拖进 watcher 协程里才做的订阅)
// 被按住,直到这一轮的 Run 已交回、会话换成了新进程才放行 —— 把那段竞态窗口钉死。
type switchingSources struct {
	attacher uint64
	switched chan struct{}

	mu      sync.Mutex
	current agentruntime.ProcessID
	autos   map[agentruntime.ProcessID]chan agentruntime.AutonomousTurn
	acts    map[agentruntime.ProcessID]chan agentruntime.SubagentActivity
	exited  map[agentruntime.ProcessID]bool
}

func newSwitchingSources(current agentruntime.ProcessID) *switchingSources {
	return &switchingSources{
		attacher: goroutineID(),
		switched: make(chan struct{}),
		current:  current,
		autos:    map[agentruntime.ProcessID]chan agentruntime.AutonomousTurn{},
		acts:     map[agentruntime.ProcessID]chan agentruntime.SubagentActivity{},
		exited:   map[agentruntime.ProcessID]bool{},
	}
}

func (p *switchingSources) holdDeferredSubscription() {
	if goroutineID() != p.attacher {
		<-p.switched
	}
}

func (p *switchingSources) AutonomousTurns(int64) <-chan agentruntime.AutonomousTurn {
	p.holdDeferredSubscription()
	p.mu.Lock()
	defer p.mu.Unlock()
	ch, ok := p.autos[p.current]
	if !ok {
		ch = make(chan agentruntime.AutonomousTurn)
		if p.exited[p.current] {
			close(ch)
		}
		p.autos[p.current] = ch
	}
	return ch
}

func (p *switchingSources) SubagentActivity(int64) <-chan agentruntime.SubagentActivity {
	p.holdDeferredSubscription()
	p.mu.Lock()
	defer p.mu.Unlock()
	ch, ok := p.acts[p.current]
	if !ok {
		ch = make(chan agentruntime.SubagentActivity)
		if p.exited[p.current] {
			close(ch)
		}
		p.acts[p.current] = ch
	}
	return ch
}

// switchTo:这一轮的 Run 已交回,会话随即换成了新进程 pid。
func (p *switchingSources) switchTo(pid agentruntime.ProcessID) {
	p.mu.Lock()
	p.current = pid
	p.mu.Unlock()
	close(p.switched)
}

// exit:进程 pid 退出,它的流随之关闭。
func (p *switchingSources) exit(pid agentruntime.ProcessID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exited[pid] {
		return
	}
	p.exited[pid] = true
	if ch, ok := p.autos[pid]; ok {
		close(ch)
	}
	if ch, ok := p.acts[pid]; ok {
		close(ch)
	}
}

// goroutineID 取当前 goroutine 的编号(runtime.Stack 首行 "goroutine N [...")。解不出时直接
// panic:交回 0 会让所有订阅都被当成同一个 goroutine 上的,用例就再也拦不住拖进协程的订阅。
func goroutineID() uint64 {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	fields := strings.Fields(strings.TrimPrefix(string(buf), "goroutine "))
	if len(fields) == 0 {
		panic("goroutineID: unexpected runtime.Stack header: " + string(buf))
	}
	id, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || id == 0 {
		panic("goroutineID: unexpected runtime.Stack header: " + string(buf))
	}
	return id
}

func TestWatchers_TheOldProcessKeepsItsOwnStreamsWhenTheSessionSwitchesRightAfterRun(t *testing.T) {
	Convey("Given a turn of the old claude process attached its watchers", t, func() {
		s := &chatSvc{}
		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}}
		src := newSwitchingSources(drainingProcess)
		defer src.exit(freshProcess)
		s.startAutonomousWatcher(9, drainingProcess, be, src)
		s.startSubagentActivityWatcher(9, drainingProcess, be, src, nil)

		Convey("When Run has returned, the session switches to a new process, and then the old process exits", func() {
			src.switchTo(freshProcess)
			src.exit(drainingProcess)

			Convey("Then the old process's watchers end with it, without waiting for the new process", func() {
				key := processWatcherKey{sessionID: 9, pid: drainingProcess}
				So(eventually(func() bool {
					src.mu.Lock()
					defer src.mu.Unlock()
					_, auto := src.autos[drainingProcess]
					_, activity := src.acts[drainingProcess]
					return auto && activity
				}), ShouldBeTrue)
				src.mu.Lock()
				_, autoOnNew := src.autos[freshProcess]
				_, activityOnNew := src.acts[freshProcess]
				src.mu.Unlock()
				So(autoOnNew, ShouldBeFalse)
				So(activityOnNew, ShouldBeFalse)
				So(eventually(func() bool {
					_, auto := s.autoWatchers.Load(key)
					_, activity := s.subagentActivityWatchers.Load(key)
					return !auto && !activity
				}), ShouldBeTrue)
			})
		})
	})
}
