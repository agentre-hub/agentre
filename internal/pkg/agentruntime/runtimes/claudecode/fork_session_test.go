package claudecode

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/cago-frame/agents/provider"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// TestCCResumePlanFor_ForkAndPureResume 锁住「分叉」与「纯 resume」这条唯一判定的语义
// (spec 2026-12-04 决策 9 / 硬约束:分叉绝不能改写原会话)。
//
// 计划的三格同时决定 (a) CLI argv 的 --resume / --resume-session-at / --fork-session,
// (b) 子进程是接在原会话上纯 resume 还是拿一个新的 isolation uuid。分叉请求只要落进
// pureResume,分支这一轮就会追加进**原会话** —— 这正是要防的。
func TestCCResumePlanFor_ForkAndPureResume(t *testing.T) {
	Convey("Given 一个已经有 provider 会话的对话", t, func() {
		base := agentruntime.RunRequest{ProviderSessionID: "sess-old"}

		Convey("When ForkSession + 锚点(分叉点在原会话中间), Then 带锚点的分叉", func() {
			req := base
			req.ForkSession = true
			req.ForkAnchor = "anchor-1"
			plan := ccResumePlanFor(req)
			So(plan.Resume, ShouldEqual, "sess-old")
			So(plan.ResumeSessionAt, ShouldEqual, "anchor-1")
			So(plan.ForkSession, ShouldBeTrue)
			So(plan.pureResume(), ShouldBeFalse)
		})

		Convey("When ForkSession 无锚点(分叉点=原会话末尾), Then 纯 fork 不复位锚点", func() {
			req := base
			req.ForkSession = true
			plan := ccResumePlanFor(req)
			So(plan.Resume, ShouldEqual, "sess-old")
			So(plan.ResumeSessionAt, ShouldBeBlank)
			So(plan.ForkSession, ShouldBeTrue)
			So(plan.pureResume(), ShouldBeFalse)
		})

		Convey("When 只有 ForkAnchor(既有「重新生成」路径), Then 行为不变", func() {
			req := base
			req.ForkAnchor = "anchor-1"
			plan := ccResumePlanFor(req)
			So(plan.Resume, ShouldEqual, "sess-old")
			So(plan.ResumeSessionAt, ShouldEqual, "anchor-1")
			So(plan.ForkSession, ShouldBeTrue)
			So(plan.pureResume(), ShouldBeFalse)
		})

		Convey("When 既不 ForkSession 也无锚点, Then 纯 resume 不变", func() {
			plan := ccResumePlanFor(base)
			So(plan.Resume, ShouldEqual, "sess-old")
			So(plan.ResumeSessionAt, ShouldBeBlank)
			So(plan.ForkSession, ShouldBeFalse)
			So(plan.pureResume(), ShouldBeTrue)
		})
	})

	Convey("Given 还没有 provider 会话(全新对话)", t, func() {
		Convey("Then 计划为空且不是纯 resume", func() {
			plan := ccResumePlanFor(agentruntime.RunRequest{})
			So(plan.Resume, ShouldBeBlank)
			So(plan.ForkSession, ShouldBeFalse)
			So(plan.pureResume(), ShouldBeFalse)
		})
	})
}

// TestRun_ForkSessionDoesNotReuseCachedProcess 锁住:分支对话首轮即使同属一个 chat
// session,也绝不能复用原会话那个常驻 CLI 子进程 —— 那个进程的 stdin 接在原会话上,
// 写进去等于改写原会话。分叉必须evict 并新起一个带 isolation uuid 的进程。
func TestRun_ForkSessionDoesNotReuseCachedProcess(t *testing.T) {
	Convey("Given 同一 chat session 已有原会话的常驻子进程", t, func() {
		var (
			spawnCount int32
			uuids      []string
			forkFlags  []bool
		)
		restore := SetSessionFactoryForTest(func(spec ccLaunchSpec) (ccSessionHandle, error) {
			atomic.AddInt32(&spawnCount, 1)
			uuids = append(uuids, spec.SessionUUID)
			forkFlags = append(forkFlags, spec.Req.ForkSession)
			return &fakeCCHandle{
				id: spec.Req.ProviderSessionID,
				stream: &eventCCStream{events: []claudecode.Event{
					{Kind: claudecode.EventUsage, Usage: provider.Usage{PromptTokens: 1}},
					{Kind: claudecode.EventDone},
				}},
			}, nil
		})
		defer restore()

		r := New()
		run := func(fork bool, anchor string) {
			events, _, err := r.Run(context.Background(), agentruntime.RunRequest{
				Backend: &engine_profile_entity.Backend{
					EngineProfile: engine_profile_entity.EngineProfile{
						Type: string(engine_profile_entity.TypeClaudeCode),
					},
				},
				SessionID:         311,
				ProviderSessionID: "sess-old",
				ForkAnchor:        anchor,
				ForkSession:       fork,
				Cwd:               t.TempDir(),
				UserText:          "hi",
			})
			So(err, ShouldBeNil)
			for range events { //nolint:revive // drain
			}
		}

		Convey("When 首轮是纯 resume, Then 复用原会话(不新起进程)", func() {
			run(false, "")
			run(false, "")
			So(atomic.LoadInt32(&spawnCount), ShouldEqual, 1)
		})

		Convey("When 接着来一轮 ForkSession, Then 原进程被逐出并新起隔离进程", func() {
			run(false, "")
			run(true, "")
			So(atomic.LoadInt32(&spawnCount), ShouldEqual, 2)
			// 纯 resume 用原会话 id 当 inbox key,不传 --session-id;分叉必须拿新 uuid。
			So(uuids[0], ShouldBeBlank)
			So(uuids[1], ShouldNotBeBlank)
			So(uuids[1], ShouldNotEqual, "sess-old")
			So(forkFlags, ShouldResemble, []bool{false, true})
		})
	})
}

// TestRun_ForkSessionReportsForkedSessionID 锁住:分叉这一轮回吐的是 CLI 新建的
// provider 会话 id,不是源会话 id —— 分支对话此后的续聊、重新生成都指着新会话。
func TestRun_ForkSessionReportsForkedSessionID(t *testing.T) {
	Convey("Given 分叉 spawn 的子进程在首帧报出新会话 id", t, func() {
		restore := SetSessionFactoryForTest(func(spec ccLaunchSpec) (ccSessionHandle, error) {
			return &fakeCCHandle{
				id: spec.Req.ProviderSessionID,
				stream: &eventCCStream{
					sessionID: "sess-forked",
					events: []claudecode.Event{
						{Kind: claudecode.EventInit, SessionID: "sess-forked"},
						{Kind: claudecode.EventUsage, Usage: provider.Usage{PromptTokens: 1}},
						{Kind: claudecode.EventDone, SessionID: "sess-forked"},
					},
				},
			}, nil
		})
		defer restore()

		events, result, err := New().Run(context.Background(), agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypeClaudeCode),
				},
			},
			SessionID:         313,
			ProviderSessionID: "sess-old",
			ForkSession:       true,
			ForkAnchor:        "anchor-1",
			Cwd:               t.TempDir(),
			UserText:          "branch first turn",
		})
		So(err, ShouldBeNil)
		for range events { //nolint:revive // drain
		}

		Convey("Then RunResult 报的是新派生出来的 sid", func() {
			So(result.ProviderSessionID, ShouldEqual, "sess-forked")
		})
	})
}

// TestCCLaunchSessionID_ForkReportsTheNewSession 锁住:分叉起的子进程从一开始就接在新会话
// (--fork-session 配的 --session-id)上,不是源会话。这个进程会常驻给分支后面几轮复用,
// 每一轮起步都把它当 provider 会话报出去(chat_svc 在 runner-start 就落库、agentred 记进
// 自家会话行)—— 报成源会话 id,分支就指回原对话,下一次续聊写进原对话的 CLI 会话。
func TestCCLaunchSessionID_ForkReportsTheNewSession(t *testing.T) {
	Convey("Given 分叉起进程:请求里是源会话,--session-id 是新会话", t, func() {
		spec := ccLaunchSpec{
			Req:         agentruntime.RunRequest{ProviderSessionID: "sess-source", ForkSession: true},
			SessionUUID: "sess-forked",
		}
		Convey("Then 进程报的是新会话", func() {
			So(ccLaunchSessionID(spec), ShouldEqual, "sess-forked")
		})
	})
	Convey("Given 重新生成(带锚点分叉)", t, func() {
		spec := ccLaunchSpec{
			Req:         agentruntime.RunRequest{ProviderSessionID: "sess-old", ForkAnchor: "uuid-1"},
			SessionUUID: "sess-regen",
		}
		Convey("Then 同样报新会话", func() {
			So(ccLaunchSessionID(spec), ShouldEqual, "sess-regen")
		})
	})
	Convey("Given 纯 resume(不传 --session-id)", t, func() {
		spec := ccLaunchSpec{Req: agentruntime.RunRequest{ProviderSessionID: "sess-old"}}
		Convey("Then 报的就是续写的那个会话", func() {
			So(ccLaunchSessionID(spec), ShouldEqual, "sess-old")
		})
	})
	Convey("Given 全新会话", t, func() {
		spec := ccLaunchSpec{SessionUUID: "sess-new"}
		Convey("Then 报 --session-id", func() {
			So(ccLaunchSessionID(spec), ShouldEqual, "sess-new")
		})
	})
}
