package chat_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/mock_agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// abortRecordingRunner 是一个最小的 agentruntime.Runtime + agentruntime.Aborter
// fake,用来断言 driveAutonomousTurn 落库失败分支(结果 3)确实请求了中断,以及
// 中断失败(abortErr,含"子进程已消失"场景)不影响其余可观察结果。
//
// abortTokens 记录每次 Abort 收到的 turnToken,供断言「异步中断携带失败轮的 token」。
// turnKind 配置 Abort 返回的被中断轮类型(决策 1 的 AbortOutcome),让
// reconcileOrphanStop 的分流(自主轮 vs subagent 活动轮)可测。
type abortRecordingRunner struct {
	mu          sync.Mutex
	abortCalls  []int64
	abortTokens []uint64
	abortErr    error
	turnKind    agentruntime.TurnKind
}

func (*abortRecordingRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (*abortRecordingRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("abortRecordingRunner: Run must not be called")
}

func (r *abortRecordingRunner) Abort(_ context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.abortCalls = append(r.abortCalls, sessionID)
	r.abortTokens = append(r.abortTokens, turnToken)
	return agentruntime.AbortOutcome{TurnKind: r.turnKind}, r.abortErr
}

func (r *abortRecordingRunner) Calls() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.abortCalls...)
}

func (r *abortRecordingRunner) Tokens() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uint64(nil), r.abortTokens...)
}

// joinAbort 在**父作用域**里等本遍那个异步中断落地,再放叶子断言跑。
//
// failAutonomousTurnPersist 的中断是 fire-and-forget goroutine(同步等回执会与抽干
// 互相死等,见那里的注释),而 goconvey 为每个叶子重跑一遍父作用域、每遍各
// SwapRuntimeForTest 一个新 runner。不在每遍收干净的话,上一遍还没跑到
// selectRunner 的 goroutine 会解析到**下一遍**的 runner,把中断记到它头上 ——
// 断言随即看到 []int64{100, 100}(GOMAXPROCS=1 下稳定复现)。goroutine 一旦记下
// 调用就不再碰注册表,所以等到调用出现即等于本遍已收口。
func joinAbort(t *testing.T, runner interface{ Calls() []int64 }) {
	t.Helper()
	assert.Eventually(t, func() bool {
		return len(runner.Calls()) == 1
	}, 2*time.Second, 5*time.Millisecond, "中断应被异步下发到 runtime")
}

// autoTurnRunner 是同时实现 agentruntime.Runtime + AutonomousTurnSource 的 fake,
// 用来验证 runTurn 的挂载 type-assert(走 builtin Send 路径,比 claudecode 简单)。
type autoTurnRunner struct {
	autoCh chan agentruntime.AutonomousTurn
}

func (*autoTurnRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{
		Set: map[capability.Capability]bool{capability.CapImageInput: true},
		PermissionModeMeta: capability.PermissionModeMeta{
			AllowedModes:         []string{"default", "acceptEdits", "plan", "bypassPermissions"},
			DefaultMode:          "acceptEdits",
			SwitchableDuringTurn: true,
		},
	}
}

func (*autoTurnRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	events := make(chan agentruntime.Event, 1)
	events <- agentruntime.TextDelta{Text: "ok"}
	close(events)
	return events, &agentruntime.RunResult{ProviderSessionID: "builtin-100"}, nil
}

func (r *autoTurnRunner) AutonomousTurns(int64) <-chan agentruntime.AutonomousTurn { return r.autoCh }

// TestDriveAutonomousTurn_PersistsPureAssistantTurn 是 Phase 3 基石:一轮自主续轮
// 落成 **纯 assistant 消息(无 user 行)**,经会话级旁路通知前端 + 实时 stream +
// 收尾翻 idle。
func TestDriveAutonomousTurn_PersistsPureAssistantTurn(t *testing.T) {
	convey.Convey("自主续轮落纯 assistant 轮(无 user 行)", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		var createdRoles []string
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdRoles = append(createdRoles, msg.Role)
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		evs := make(chan agentruntime.Event, 2)
		evs <- agentruntime.TextDelta{Text: "autonomous:listing"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events: evs,
			Result: &agentruntime.RunResult{
				ProviderSessionID: "sess-abc",
				Model:             "claude-sonnet-4-6",
				Usage:             &provider.Usage{PromptTokens: 2, CompletionTokens: 2},
			},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("只建一条 assistant 消息,没有 user 行", func() {
			assert.Equal(t, []string{"assistant"}, createdRoles)
		})

		var (
			startedName    string
			startedStream  string
			startedTrigger string
			startedHasMsg  bool
			sawStarted     bool
			sawDone        bool
			chunk          string
		)
		for _, ev := range m.events {
			p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
			if !ok {
				continue
			}
			switch p.Kind {
			case chat_svc.StreamAutonomousStarted:
				sawStarted = true
				startedName = ev.Name
				startedStream = p.Stream
				startedTrigger = p.Trigger
				startedHasMsg = p.AssistantMessage != nil
			case chat_svc.StreamChunk:
				chunk += p.Delta
			case chat_svc.StreamDone:
				sawDone = true
			}
		}

		convey.Convey("emit 会话级 StreamAutonomousStarted(带 per-turn stream + 新 assistant 行)", func() {
			assert.True(t, sawStarted, "应 emit StreamAutonomousStarted")
			assert.Equal(t, chat_svc.AutonomousStreamName(100), startedName)
			assert.Equal(t, chat_svc.StreamName(100, 2001), startedStream)
			assert.Equal(t, "background_task", startedTrigger)
			assert.True(t, startedHasMsg, "应携带 AssistantMessage 供前端插入")
		})

		convey.Convey("实时 stream chunk + StreamDone", func() {
			assert.Contains(t, chunk, "autonomous:listing")
			assert.True(t, sawDone, "应 emit StreamDone")
		})

		convey.Convey("session 收尾翻 idle", func() {
			assert.Equal(t, "idle", sess.AgentStatus)
			var idleIdx, doneIdx = -1, -1
			for i, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok {
					continue
				}
				if idleIdx < 0 && p.Kind == chat_svc.StreamSessionStatus &&
					p.SessionStatus != nil && p.SessionStatus.AgentStatus == "idle" {
					idleIdx = i
				}
				if doneIdx < 0 && p.Kind == chat_svc.StreamDone {
					doneIdx = i
				}
			}
			require.GreaterOrEqual(t, idleIdx, 0, "自主轮收尾缺 session_status(idle)")
			require.GreaterOrEqual(t, doneIdx, 0, "自主轮收尾缺 StreamDone")
			assert.Less(t, idleIdx, doneIdx, "自主轮 idle 必须先于 StreamDone")
		})

		convey.Convey("per-turn 终态之后补一条应用级终态(带收尾 assistant 消息 id 与会话状态)", func() {
			endIdx, closedIdx := -1, -1
			for i, ev := range m.events {
				if ev.Name == "chat:turn-end" {
					endIdx = i
				}
				if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamClosed {
					closedIdx = i
				}
			}
			assert.Greater(t, endIdx, closedIdx, "应用级终态在 per-turn StreamClosed 之后")
			ends := turnEnds(t, m)
			require.Len(t, ends, 1)
			assert.Equal(t, "done", ends[0]["kind"])
			assert.EqualValues(t, 100, ends[0]["sessionId"])
			assert.EqualValues(t, 2001, ends[0]["launchMessageId"])
			assert.Equal(t, chat_svc.StreamName(100, 2001), ends[0]["stream"])
			assert.Equal(t, "idle", ends[0]["sessionStatus"].(map[string]any)["agentStatus"])
		})
	})
}

// TestDriveAutonomousTurn_TruncatedTurn_PersistsTerminatedNotCompleted 锁定 F3 留下的
// 线头:远端断连时 remote.Runtime 会 close 在飞自主轮的 events 并把终止理由放进
// RunResult.StopErr,而 driveAutonomousTurn 此前完全不看 StopErr —— 一条**被截断**的
// 助手消息于是以「正常跑完」的样子落库(errorText 空、会话翻 idle、emit StreamDone),
// 用户看到的是一条戛然而止却「成功」的回答,分不出这是打断还是答完了。
// TestDriveAutonomousTurn_PersistsTurnTriggerOnTheAssistantRow 钉死 sess-3797 的渲染这一半:
// 「这一轮是被什么起的」必须落到那一行 assistant 上,不能只活在实时事件里。
//
// 前端判「非用户发起」靠结构(这条 assistant 前面没有 user 消息),判得出**有没有**、判不出
// **为什么**。在 sess-3797 之前非用户发起的轮只有一种(后台任务完成续轮),分隔卡因此可以写死
// 「后台任务完成 · 自动继续」;现在多了「外部唤醒」这一种,两者结构一模一样 —— 不落库就只能
// 给外部唤醒的轮挂一句与事实不符的文案,而且刷新之后连区分的依据都没有。
func TestDriveAutonomousTurn_PersistsTurnTriggerOnTheAssistantRow(t *testing.T) {
	convey.Convey("外部唤醒的一轮把 trigger 落到 assistant 行上", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		var createdTriggers []string
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdTriggers = append(createdTriggers, msg.TurnTrigger)
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		evs := make(chan agentruntime.Event, 2)
		evs <- agentruntime.TextDelta{Text: "继续分派其余审查 agent。"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "external",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("落库的 assistant 行带着 external,刷新后仍分得清来源", func() {
			assert.Equal(t, []string{"external"}, createdTriggers)
		})
	})
}

func TestDriveAutonomousTurn_TruncatedTurn_PersistsTerminatedNotCompleted(t *testing.T) {
	convey.Convey("被打断的自主轮落成终态,而不是正常完成", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()

		var final *chat_entity.Message
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
				cp := *msg
				final = &cp
				return nil
			}).AnyTimes()

		evs := make(chan agentruntime.Event, 1)
		evs <- agentruntime.TextDelta{Text: "half a sen"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{StopErr: remote.ErrRunInterrupted},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("终止理由留在消息文案里,而不是一条空 errorText 的「成功」消息", func() {
			require.NotNil(t, final)
			assert.NotEmpty(t, final.ErrorText,
				"被截断的自主轮必须留下终态文案,否则与正常答完无法区分")
			assert.NotContains(t, final.ErrorText, "agentruntime/runtimes/remote:",
				"终态文案是给用户看的,不是 Go 哨兵字符串")
		})

		convey.Convey("会话落既有的 error 态,而不是 idle", func() {
			assert.Equal(t, "error", sess.AgentStatus)
			assert.False(t, sess.NeedsAttention)
		})

		convey.Convey("收尾 emit StreamError 而不是 StreamDone", func() {
			var sawErr, sawDone bool
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok {
					continue
				}
				switch p.Kind {
				case chat_svc.StreamError:
					sawErr = true
					assert.NotEmpty(t, p.Error)
				case chat_svc.StreamDone:
					sawDone = true
				}
			}
			assert.True(t, sawErr, "被打断的自主轮收尾必须 emit StreamError")
			assert.False(t, sawDone, "被打断的一轮不是正常完成,不得 emit StreamDone")
		})

		convey.Convey("应用级终态同样是出错,不是 done", func() {
			ends := turnEnds(t, m)
			require.Len(t, ends, 1)
			assert.Equal(t, "error", ends[0]["kind"])
			assert.Equal(t, final.ErrorText, ends[0]["error"])
			assert.Equal(t, "error", ends[0]["sessionStatus"].(map[string]any)["agentStatus"])
		})
	})
}

// TestDriveAutonomousTurn_BrowserInitiatedRound_PersistsUserMessageWithSource 是 R18 的
// 基石:浏览器在一条空闲会话上「开新一轮」跑起的一轮,daemon 在事件流开头注入一条
// user_message 标记(带发起方设备身份)。driveAutonomousTurn 据它在转录里落成
// **一行用户消息 + 一行 assistant**,用户消息带来源标识 —— 不退化成纯 assistant 轮
// (「没有提问的回复」),与真·自主续轮在界面上可区分。
func TestDriveAutonomousTurn_BrowserInitiatedRound_PersistsUserMessageWithSource(t *testing.T) {
	convey.Convey("浏览器发起的一轮落成用户消息 + assistant,用户消息带来源标识", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		var createdRoles []string
		var createdUser *chat_entity.Message
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdRoles = append(createdRoles, msg.Role)
				if msg.Role == "user" {
					cp := *msg
					createdUser = &cp
				}
				msg.ID = 2001 + int64(len(createdRoles))
				return nil
			}).Times(2)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		// 事件流开头是 daemon 注入的 user_message 标记,后面才是后端真正的事件。
		evs := make(chan agentruntime.Event, 3)
		evs <- agentruntime.UserMessageEvent{
			Text:             "浏览器发来的消息",
			SourceDevice:     "sha256:web-device",
			SourceDeviceName: "Chrome · macOS",
		}
		evs <- agentruntime.TextDelta{Text: "reply"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc", Model: "claude-sonnet-4-6"},
			Trigger: "catch_up",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("落库两条消息:先 user 后 assistant(顺序正确)", func() {
			assert.Equal(t, []string{"user", "assistant"}, createdRoles)
			if assert.NotNil(t, createdUser) {
				assert.Equal(t, "user", createdUser.Role)
				assert.Equal(t, 5, createdUser.Seq)
				assert.Contains(t, createdUser.BlocksJSON, "浏览器发来的消息")
			}
		})

		convey.Convey("来源写进了落库行:刷新 / 重开会话后经转录读路径仍读得回来", func() {
			require.NotNil(t, createdUser, "浏览器发起的一轮必须落一行 user 消息")
			// 走真实读路径(toChatMessage → transcript.UserMessageSource),而不是在 BlocksJSON
			// 里找子串:用户看到的 pill 就是这条路径投影出来的。来源只挂在实时事件上时,
			// 桌面端当场显示「来自 Chrome · macOS」,刷新之后 pill 消失,那行用户消息
			// 看起来像本机自己打的字 —— 多设备协作分不出哪句是谁在哪儿发的。
			reloaded, err := chat_svc.ToChatMessageForTest(createdUser)
			require.NoError(t, err)
			assert.Equal(t, devicefp.Initiator("sha256:web-device"), reloaded.SourceDevice,
				"来源必须落库,否则刷新后来源标识消失")
			assert.Equal(t, "Chrome · macOS", reloaded.SourceDeviceName)
		})

		var started *chat_svc.ChatStreamEvent
		for _, ev := range m.events {
			p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
			if !ok {
				continue
			}
			if p.Kind == chat_svc.StreamAutonomousStarted {
				cp := p
				started = &cp
			}
		}

		convey.Convey("StreamAutonomousStarted 携带用户消息且带来源标识(R18 守卫)", func() {
			require.NotNil(t, started, "应 emit StreamAutonomousStarted")
			require.Len(t, started.UserMessages, 1, "浏览器发起的一轮必须带 user 行,不能退化成纯 assistant 轮")
			um := started.UserMessages[0]
			assert.Equal(t, "user", um.Role)
			assert.Equal(t, devicefp.Initiator("sha256:web-device"), um.SourceDevice)
			assert.Equal(t, "Chrome · macOS", um.SourceDeviceName)
			assert.Equal(t, "浏览器发来的消息", um.Blocks[0].Text)
		})

		convey.Convey("stream chunk 落在 assistant 上(用户文本不进 assistant)", func() {
			var chunk string
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok {
					continue
				}
				if p.Kind == chat_svc.StreamChunk {
					chunk += p.Delta
				}
			}
			assert.Equal(t, "reply", chunk)
		})
	})
}

// TestDriveAutonomousTurn_BrowserInitiatedRound_NameMissing_FallsBackWithoutBlocking 是
// R19 的守卫:发起方没有声明显示名时,用户消息照常落库落地,来源标识回退由前端处理
// (sourceDeviceName 为空 → 前端回退指纹),不阻塞消息落地。
func TestDriveAutonomousTurn_BrowserInitiatedRound_NameMissing_FallsBackWithoutBlocking(t *testing.T) {
	convey.Convey("名字缺失不阻塞:仍落 user + assistant,来源设备指纹在", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		var createdRoles []string
		var createdUser *chat_entity.Message
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(7, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdRoles = append(createdRoles, msg.Role)
				if msg.Role == "user" {
					cp := *msg
					createdUser = &cp
				}
				msg.ID = 3001 + int64(len(createdRoles))
				return nil
			}).Times(2)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		evs := make(chan agentruntime.Event, 2)
		evs <- agentruntime.UserMessageEvent{Text: "继续", SourceDevice: "sha256:web-device"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "catch_up",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("名字缺失仍落 user + assistant(不阻塞落地)", func() {
			assert.Equal(t, []string{"user", "assistant"}, createdRoles)
		})

		var started *chat_svc.ChatStreamEvent
		for _, ev := range m.events {
			p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
			if !ok {
				continue
			}
			if p.Kind == chat_svc.StreamAutonomousStarted {
				cp := p
				started = &cp
			}
		}
		require.NotNil(t, started, "应 emit StreamAutonomousStarted")
		if assert.Len(t, started.UserMessages, 1) {
			assert.Equal(t, devicefp.Initiator("sha256:web-device"), started.UserMessages[0].SourceDevice)
			assert.Empty(t, started.UserMessages[0].SourceDeviceName, "名字缺失保持空,由前端回退指纹")
		}

		convey.Convey("名字缺失时落库仍带指纹,刷新后读得回来(只是没有名字)", func() {
			require.NotNil(t, createdUser)
			reloaded, err := chat_svc.ToChatMessageForTest(createdUser)
			require.NoError(t, err)
			assert.Equal(t, devicefp.Initiator("sha256:web-device"), reloaded.SourceDevice)
			assert.Empty(t, reloaded.SourceDeviceName, "名字缺失不落一个空名字字段")
		})
	})
}

// TestDriveAutonomousTurn_LocalInitiatedRound_PersistsUserMessageWithoutSource 是 R22
// 的单端零变化守卫:这一轮由本机自己发起(user_message 标记不带 SourceDevice)时,
// 落库行**逐字节不含来源字段**、转录读路径投影出的 sourceDevice 为空、实时事件里也
// 为空 —— 前端因此不渲染任何「来自 …」pill,单端使用的呈现与今天一致。
// R18/R21 那条落库写点(persistPeerMessageSource)对空 source 必须是 no-op。
func TestDriveAutonomousTurn_LocalInitiatedRound_PersistsUserMessageWithoutSource(t *testing.T) {
	convey.Convey("本机发起的一轮:落库行不带来源字段,DTO 里 sourceDevice 为空", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		var createdRoles []string
		var createdUser *chat_entity.Message
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdRoles = append(createdRoles, msg.Role)
				if msg.Role == "user" {
					cp := *msg
					createdUser = &cp
				}
				msg.ID = 4001 + int64(len(createdRoles))
				return nil
			}).Times(2)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		evs := make(chan agentruntime.Event, 2)
		evs <- agentruntime.UserMessageEvent{Text: "本机发的消息"}
		evs <- agentruntime.TextDelta{Text: "reply"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "catch_up",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("照常落 user + assistant 两行", func() {
			assert.Equal(t, []string{"user", "assistant"}, createdRoles)
		})

		convey.Convey("落库行里没有来源字段(R22:呈现与今天逐像素一致)", func() {
			require.NotNil(t, createdUser)
			assert.Contains(t, createdUser.BlocksJSON, "本机发的消息")
			assert.NotContains(t, createdUser.BlocksJSON, "sourceDevice",
				"本机发的消息不得因为经过 persistPeerMessageSource 而多出来源字段")
			assert.NotContains(t, createdUser.BlocksJSON, "sourceDeviceName")
		})

		convey.Convey("重载与实时两条读路径的 sourceDevice 都为空", func() {
			require.NotNil(t, createdUser)
			reloaded, err := chat_svc.ToChatMessageForTest(createdUser)
			require.NoError(t, err)
			assert.Empty(t, reloaded.SourceDevice)
			assert.Empty(t, reloaded.SourceDeviceName)

			var started *chat_svc.ChatStreamEvent
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if ok && p.Kind == chat_svc.StreamAutonomousStarted {
					cp := p
					started = &cp
				}
			}
			require.NotNil(t, started, "应 emit StreamAutonomousStarted")
			require.Len(t, started.UserMessages, 1)
			assert.Empty(t, started.UserMessages[0].SourceDevice, "本机发起的一轮不带来源标识")
			assert.Empty(t, started.UserMessages[0].SourceDeviceName)
		})
	})
}

// TestDriveAutonomousTurn_PersistFailure_FlipsErrorEmitsAndInterrupts 覆盖落库
// 最终失败(新建 assistant 消息的事务失败)时的四个可观察结果(design decisions
// 6/7/9 + spec"自主续轮落库失败时的可观察结果"):会话翻 error 并持久化、经会话级
// 流推错误事件(文案复用 mapTurnError,与用户发起的轮次一致)、主动中断 CLI 当前
// 这一轮、事件流仍被抽干。此前只记日志并抽干,
// 这四项全部缺失 —— 一个需要用户回答的交互帧因此把 CLI 子进程永久焊死。
func TestDriveAutonomousTurn_PersistFailure_FlipsErrorEmitsAndInterrupts(t *testing.T) {
	convey.Convey("落库最终失败:会话翻 error + 会话级错误事件 + 中断 CLI + 抽干事件", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}

		runner := &abortRecordingRunner{}
		restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
		t.Cleanup(restore)

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		persistErr := errors.New("disk I/O error")
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(0, persistErr)
		m.dbMock.ExpectRollback()

		var updatedStatus string
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
				updatedStatus = s.AgentStatus
				return nil
			}).Times(1)

		evs := make(chan agentruntime.Event, 2)
		evs <- agentruntime.TextDelta{Text: "must not be read by the dispatcher"}
		evs <- agentruntime.TextDelta{Text: "must not be read by the dispatcher either"}
		close(evs)
		at := agentruntime.AutonomousTurn{Events: evs, Trigger: "background_task", TurnToken: 7}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)
		// 中断是异步发出的(见 failAutonomousTurnPersist:同步等回执会与第 4 步的抽干
		// 互相死等),在父作用域里等它落地 —— 叶子里才拿得到确定的调用序列。
		joinAbort(t, runner)

		convey.Convey("1. 会话翻 error 并持久化(独立于失败的消息写事务,允许独立成功)", func() {
			assert.Equal(t, "error", sess.AgentStatus)
			assert.Equal(t, "error", updatedStatus, "应经独立的一次 Session().Update 落库")
		})

		convey.Convey("2. 经会话级流推错误事件,文案复用 mapTurnError(与用户发起的轮次一致)", func() {
			var sawErr bool
			var errText, name string
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok || p.Kind != chat_svc.StreamError {
					continue
				}
				sawErr = true
				errText = p.Error
				name = ev.Name
			}
			assert.True(t, sawErr, "应经会话级流 emit 一条 StreamError")
			assert.Equal(t, chat_svc.AutonomousStreamName(100), name, "必须走会话级流,不依赖数据库")
			assert.Equal(t, persistErr.Error(), errText,
				"文案应来自 mapTurnError(此处无特判分支,原样透传落库失败原因)")
		})

		convey.Convey("3. 主动中断 CLI 当前这一轮,使子进程解除等待", func() {
			assert.Equal(t, []int64{100}, runner.Calls(), "应请求中断这一轮")
			assert.Equal(t, []uint64{7}, runner.Tokens(),
				"异步中断必须携带失败轮的 per-turn token,精确寻址(决策 1)")
		})

		convey.Convey("4. Hard invariant:事件流仍被抽干,发生在前三步之后", func() {
			_, ok := <-evs
			assert.False(t, ok, "events channel 应已被抽干,不能有残留未读事件")
		})
	})
}

// TestDriveAutonomousTurn_PersistFailure_InterruptFailureDoesNotAffectOtherResults
// 覆盖 spec 明确要求的边界:"中断失败(含子进程已消失)只记日志,不影响前两步已经
// 产生的可观察结果"。用一个 Abort 返回错误的 runner 验证会话仍翻 error、会话级流
// 仍收到错误事件、事件流仍被抽干,且整个处理过程不 panic、不阻塞。
func TestDriveAutonomousTurn_PersistFailure_InterruptFailureDoesNotAffectOtherResults(t *testing.T) {
	convey.Convey("中断失败不影响会话翻 error / 会话级错误事件 / 抽干事件", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}

		runner := &abortRecordingRunner{abortErr: errors.New("subprocess already gone")}
		restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
		t.Cleanup(restore)

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		persistErr := errors.New("disk I/O error")
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(0, persistErr)
		m.dbMock.ExpectRollback()
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).Times(1)

		evs := make(chan agentruntime.Event, 1)
		evs <- agentruntime.TextDelta{Text: "must not be read by the dispatcher"}
		close(evs)
		at := agentruntime.AutonomousTurn{Events: evs, Trigger: "background_task"}

		require.NotPanics(t, func() {
			chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)
		})
		joinAbort(t, runner) // 同上:中断异步发出,父作用域里收干净再断言。

		convey.Convey("中断确实被尝试过(否则谈不上'失败')", func() {
			assert.Equal(t, []int64{100}, runner.Calls(), "应请求中断这一轮")
		})

		convey.Convey("会话仍翻 error 并持久化", func() {
			assert.Equal(t, "error", sess.AgentStatus)
		})

		convey.Convey("会话级流仍收到错误事件", func() {
			var sawErr bool
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if ok && p.Kind == chat_svc.StreamError && ev.Name == chat_svc.AutonomousStreamName(100) {
					sawErr = true
				}
			}
			assert.True(t, sawErr, "中断失败不得吞掉已经产生的错误事件")
		})

		convey.Convey("事件流仍被抽干", func() {
			_, ok := <-evs
			assert.False(t, ok, "events channel 应已被抽干,不能有残留未读事件")
		})
	})
}

// abortWaitsForDrainRunner 复刻真实 claudecode.Runtime.Abort 的**阻塞形态**:它调
// Session.Interrupt,后者把 control_request 写进 stdin 后阻塞等 CLI 的 control_response
// (pkg/claudecode/session.go:769 的 select);而那条回执只能由常驻 readLoop 派发,
// readLoop 又可能正停在 feed(at.ch <- ev) 上 —— 只有本轮事件流继续被消费,它才前进。
// 于是 Abort 的完成**依赖 drain 继续进行**。ctx 是 startAutonomousWatcher 传的
// context.Background(),没有 deadline,等不到回执就是永久等待。
//
// drained 关闭 = 本轮事件被读完(drain 已跑完);giveUp 是测试收尾兜底,免得断言失败
// 时留下一个永久阻塞的 goroutine。
type abortWaitsForDrainRunner struct {
	abortRecordingRunner
	drained <-chan struct{}
	giveUp  <-chan struct{}
}

func (r *abortWaitsForDrainRunner) Abort(ctx context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	outcome, err := r.abortRecordingRunner.Abort(ctx, sessionID, turnToken)
	select {
	case <-r.drained:
	case <-r.giveUp:
	}
	return outcome, err
}

// TestDriveAutonomousTurn_PersistFailure_InterruptDoesNotBlockWatcher 钉死 spec
// 「自主续轮落库失败时的可观察结果」的收尾约束:「失败处置本身不得抛出或**阻塞
// watcher goroutine**:startAutonomousWatcher 是每会话单 goroutine 顺序处理,一轮的
// 失败处置卡住会波及该会话所有后续自主轮」,以及 Hard invariant 的「本轮新增的失败
// 处置全部在 drain 之外**或以非阻塞方式进行**」。
//
// 中断与抽干之间有真实的循环依赖:中断要等 CLI 回执 → 回执要等 readLoop 前进 →
// readLoop 要等本轮事件被消费 → 消费就是第 4 步的抽干。把中断**同步**摆在抽干之前,
// 两者就互相等着,watcher goroutine 永久卡死 —— 比修复前的静默丢弃更糟:连事件流都
// 不再被抽干,Session 活跃槽位永不释放。真实管道只有 48 格缓冲(pkg/claudecode
// activeTurn.ch 16 + runtimes/claudecode autoturn evOut 32),事故那轮 60+ 帧足以填满。
// 中断必须以非阻塞方式发出,让抽干得以进行、回执随之到达。
func TestDriveAutonomousTurn_PersistFailure_InterruptDoesNotBlockWatcher(t *testing.T) {
	convey.Convey("Given 中断要等 CLI 回执、回执要等事件流继续被消费, When 落库失败触发失败处置, Then 处置不得卡住 watcher goroutine", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}

		giveUp := make(chan struct{})
		var giveUpOnce sync.Once
		t.Cleanup(func() { giveUpOnce.Do(func() { close(giveUp) }) })

		// 无缓冲 evs = 真实管道 48 格填满之后的形态:生产者必须等消费者读。
		evs := make(chan agentruntime.Event)
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			defer close(evs)
			for i := 0; i < 3; i++ {
				select {
				case evs <- agentruntime.TextDelta{Text: "frame produced while the turn is still live"}:
				case <-giveUp:
					return
				}
			}
		}()

		runner := &abortWaitsForDrainRunner{drained: drained, giveUp: giveUp}
		restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
		t.Cleanup(restore)

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		persistErr := errors.New("database is locked (5) (SQLITE_BUSY)")
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(0, persistErr)
		m.dbMock.ExpectRollback()
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).Times(1)

		at := agentruntime.AutonomousTurn{Events: evs, Trigger: "background_task"}

		done := make(chan struct{})
		go func() {
			defer close(done)
			chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)
		}()

		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("失败处置卡住了 watcher goroutine:中断同步等回执、回执等抽干、抽干排在中断之后 —— 死锁")
		}
		joinAbort(t, runner) // 同上:中断异步发出,父作用域里收干净再断言。

		convey.Convey("中断仍然被发出(非阻塞不等于不发)", func() {
			assert.Equal(t, []int64{100}, runner.Calls(), "异步不等于不发:中断必须真的被请求")
		})

		convey.Convey("事件流仍被抽干", func() {
			_, ok := <-evs
			assert.False(t, ok, "events channel 应已被抽干,不能有残留未读事件")
		})

		convey.Convey("会话仍翻 error 并持久化", func() {
			assert.Equal(t, "error", sess.AgentStatus)
		})
	})
}

// TestDriveAutonomousTurn_BackgroundTaskCompletionFlipsAndEmits 验证 Phase 3:
// 自主轮带 CompletedTask 时,(a) emit 的 StreamAutonomousStarted 携带 CompletedTask
// 身份(toolUseId+status),(b) 开轮后定向调 FlipSubagentStatus 把上一条消息里
// 的 subagent_state 块翻成 completed。
func TestDriveAutonomousTurn_BackgroundTaskCompletionFlipsAndEmits(t *testing.T) {
	convey.Convey("后台任务完成的自主轮回流完成 + 定向翻转", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		// 关键断言:定向翻转上一条消息里的 subagent_state（含 summary）。
		// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
		m.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(100), "tu1", gomock.Any()).Return(nil, nil)
		m.message.EXPECT().
			FlipSubagentStatus(gomock.Any(), int64(100), "tu1", "", "completed", "Background command completed").
			Return("tu1", nil).Times(1)

		evs := make(chan agentruntime.Event, 1)
		evs <- agentruntime.TextDelta{Text: "autonomous:done"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "background_task",
			CompletedTask: &agentruntime.CompletedBackgroundTask{
				ToolCallID: "tu1",
				Status:     "completed",
				Summary:    "Background command completed",
			},
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		var started *chat_svc.ChatStreamEvent
		for _, ev := range m.events {
			p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
			if !ok {
				continue
			}
			if p.Kind == chat_svc.StreamAutonomousStarted {
				cp := p
				started = &cp
			}
		}

		convey.Convey("emit 的 StreamAutonomousStarted 携带 CompletedTask 身份(含 summary)", func() {
			require.NotNil(t, started, "应 emit StreamAutonomousStarted")
			require.NotNil(t, started.CompletedTask, "应携带 CompletedTask")
			assert.Equal(t, "tu1", started.CompletedTask.ToolCallID)
			assert.Equal(t, "completed", started.CompletedTask.Status)
			assert.Equal(t, "Background command completed", started.CompletedTask.Summary)
		})
	})
}

// TestDriveAutonomousTurn_CompletionOfAResumedTask_FlipsTheOriginalCard 是 sess-4198 的回归:
// SendMessage 恢复的那一段完成时,通知带的是恢复那次的新 tool call;恢复若发生在更早的轮里,
// 库里没有挂在它上面的卡。自主轮必须把 task_id 交给仓储去找回原卡,并按原卡的 id 通知
// 界面 —— 否则原卡被恢复推回 running 后永远停在那。
func TestDriveAutonomousTurn_CompletionOfAResumedTask_FlipsTheOriginalCard(t *testing.T) {
	convey.Convey("恢复段的完成自主轮按 task_id 翻原卡并按原卡 id 镜像", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
		m.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(100), "tu-B", gomock.Any()).Return(nil, nil)
		m.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(100), "T").Return(nil, nil)
		m.message.EXPECT().
			FlipSubagentStatus(gomock.Any(), int64(100), "tu-B", "T", "completed", "报告").
			Return("tu-A", nil).Times(1)

		evs := make(chan agentruntime.Event)
		close(evs)
		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "background_task",
			CompletedTask: &agentruntime.CompletedBackgroundTask{
				ToolCallID: "tu-B", TaskID: "T", Status: "completed", Summary: "报告",
			},
		})

		var done *chat_svc.ChatStreamEvent
		for _, ev := range m.events {
			if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamSubagentDone {
				cp := p
				done = &cp
			}
		}
		require.NotNil(t, done, "应通知界面翻转那张卡")
		assert.Equal(t, "tu-A", done.ToolCallID)
	})
}

// TestDriveAutonomousTurn_TaskResumedWithinItsOwnCompletionTurn_StaysRunning 是 sess-5258 的
// 回归:子代理完成触发自主轮,主代理在**这一轮里**又用 SendMessage 把它叫起来。完成先发生、
// 恢复后发生,最后落库的必须是恢复后的 running;此前「完成」拖到收尾才写,把恢复盖掉,
// 卡片显示已完成而子代理还在跑,后台任务列表里也少了它。
func TestDriveAutonomousTurn_TaskResumedWithinItsOwnCompletionTurn_StaysRunning(t *testing.T) {
	convey.Convey("Given 子代理完成触发的自主轮,When 同一轮里它又被恢复,Then 收尾后仍是运行中", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		// 更早那条消息里的派遣卡:按仓储真正的改写规则,依调用次序就地改写。
		card := []byte(`{"parent_tool_call_id":"tu-A","task_id":"T","kind":"local_agent","status":"running"}`)
		// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
		m.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(100), "tu-A", gomock.Any()).Return(nil, nil)
		m.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(100), "T").Return(nil, nil)
		m.message.EXPECT().
			FlipSubagentStatus(gomock.Any(), int64(100), "tu-A", "T", "completed", "第一段报告").
			DoAndReturn(func(_ context.Context, _ int64, _, _, status, summary string) (string, error) {
				next, _, err := transcript_repo.FlipSubagentInBlockData(card, status, summary)
				card = next
				return "tu-A", err
			}).Times(1)
		// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
		m.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(100), "T").Return(nil, nil)
		m.message.EXPECT().
			ResumeSubagentByTaskID(gomock.Any(), int64(100), "T", "running").
			DoAndReturn(func(_ context.Context, _ int64, taskID, status string) (string, error) {
				next, _, err := transcript_repo.ResumeSubagentInBlockData(card, taskID, status)
				card = next
				return "tu-A", err
			}).Times(1)

		evs := make(chan agentruntime.Event, 3)
		evs <- agentruntime.TextDelta{Text: "报告看完了,让它接着改"}
		evs <- agentruntime.ToolCall{ID: "tu-B", Name: "SendMessage", Input: json.RawMessage(`{"to":"T"}`)}
		// 真实 task_started 帧不带 status。
		evs <- agentruntime.SubagentStarted{
			ToolCallID: "tu-B",
			Info:       agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
		}
		close(evs)
		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "background_task",
			CompletedTask: &agentruntime.CompletedBackgroundTask{
				ToolCallID: "tu-A", TaskID: "T", Status: "completed", Summary: "第一段报告",
			},
		})

		var got struct {
			Status  string `json:"status"`
			Summary string `json:"summary"`
			Resumes []struct {
				Status  string `json:"status"`
				Summary string `json:"summary"`
			} `json:"resumes"`
		}
		require.NoError(t, json.Unmarshal(card, &got))
		assert.Equal(t, "running", got.Status, "恢复发生在完成之后,卡片应停在运行中")
		assert.Empty(t, got.Summary, "恢复后还在跑,不该显示上一段的结论")
		require.Len(t, got.Resumes, 1)
		assert.Equal(t, "completed", got.Resumes[0].Status, "被恢复的那一段是正常完成的")
		assert.Equal(t, "第一段报告", got.Resumes[0].Summary)

		// 已打开的界面按会话级流的先后合并:最后一次状态同样得是运行中。
		var shown string
		var ended *chat_svc.ChatStreamEvent
		for _, ev := range m.events {
			p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
			if !ok {
				continue
			}
			if p.Kind == chat_svc.StreamSessionStatus {
				cp := p
				ended = &cp
			}
			if ev.Name == chat_svc.AutonomousStreamName(100) && p.ToolCallID == "tu-A" &&
				p.Subagent != nil && p.Subagent.Status != "" {
				shown = p.Subagent.Status
			}
		}
		assert.Equal(t, "running", shown)
		require.NotNil(t, ended)
		require.NotNil(t, ended.SessionStatus)
		assert.True(t, ended.SessionStatus.BgRunning, "会话收尾时仍有后台子代理在跑")
	})
}

// TestDriveAutonomousTurn_CancelsInFlightSubagent 验证 Fix 2:自主轮结束时仍 running
// 的 subagent_state(没等到 SubagentDone)被翻成 "canceled" 落库,镜像 Send 路径的
// MarkRunningSubagentsCancelled,避免后台任务芯片永远 spin。
func TestDriveAutonomousTurn_CancelsInFlightSubagent(t *testing.T) {
	convey.Convey("自主轮收尾把 in-flight 前台 subagent 翻成 canceled", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()

		// 捕获最终落库的 blocks_json(收尾 Update)。
		var finalBlocksJSON string
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
				finalBlocksJSON = msg.BlocksJSON
				return nil
			}).AnyTimes()

		// 事件流:起一个**前台**(同步)subagent,但没有对应 SubagentDone → 块停在
		// running。前台任务不会活过本轮,不翻就永远转。
		evs := make(chan agentruntime.Event, 3)
		evs <- agentruntime.ToolCall{
			ID:    "sub-1",
			Name:  "Agent",
			Input: json.RawMessage(`{"description":"do work","run_in_background":false}`),
		}
		evs <- agentruntime.SubagentStarted{
			ToolCallID: "sub-1",
			Info:       agentruntime.SubagentInfo{Kind: "local_agent", TaskDescription: "do work"},
		}
		evs <- agentruntime.TextDelta{Text: "working"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("in-flight 前台 subagent_state 落库为 canceled 而非 running", func() {
			require.NotEmpty(t, finalBlocksJSON, "应落库 assistant blocks")
			st := subagentStatusInBlocks(t, finalBlocksJSON, "sub-1")
			assert.Equal(t, "canceled", st)
		})
	})
}

// sess-3275:后台 subagent(Agent 工具默认后台)有权活过发起它的那一轮 —— runtime
// 随后另开旁路活动轮继续收它的帧。正常收尾把它一起翻成 canceled,会让派遣卡显示
// 「已停止」、后台任务胶囊算进「已完成」,而任务其实还在跑。
func TestDriveAutonomousTurn_KeepsBackgroundSubagentRunning(t *testing.T) {
	convey.Convey("自主轮正常收尾不动仍在跑的后台 subagent", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()

		var finalBlocksJSON string
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
				finalBlocksJSON = msg.BlocksJSON
				return nil
			}).AnyTimes()

		// 真实流:Agent 的 tool_use 先到(后台 Agent 不带 run_in_background 入参),
		// 随后 task_started;本轮内不会有 SubagentDone —— 它跑到下一轮之后。
		evs := make(chan agentruntime.Event, 3)
		evs <- agentruntime.ToolCall{
			ID:    "sub-bg",
			Name:  "Agent",
			Input: json.RawMessage(`{"description":"Wrap-up code review axis"}`),
		}
		evs <- agentruntime.SubagentStarted{
			ToolCallID: "sub-bg",
			Info:       agentruntime.SubagentInfo{Kind: "local_agent", TaskDescription: "Wrap-up code review axis"},
		}
		evs <- agentruntime.TextDelta{Text: "已派发"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("后台 subagent_state 仍落库为 running", func() {
			require.NotEmpty(t, finalBlocksJSON, "应落库 assistant blocks")
			assert.Equal(t, "running", subagentStatusInBlocks(t, finalBlocksJSON, "sub-bg"))
		})
	})
}

// 轮被截断(StopErr)不等于进程退出,这里也不知道是哪个进程:后台任务不随这一轮收尾,
// 交给进程退出时按归属处理,归属不明的留到下次启动(规格 2026-12-01「什么时候处理」)。
func TestDriveAutonomousTurn_TruncatedTurn_LeavesBackgroundSubagentRunning(t *testing.T) {
	convey.Convey("自主轮被截断时后台 subagent 不随这一轮收尾", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()

		var finalBlocksJSON string
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
				finalBlocksJSON = msg.BlocksJSON
				return nil
			}).AnyTimes()

		evs := make(chan agentruntime.Event, 2)
		evs <- agentruntime.ToolCall{
			ID:    "sub-bg",
			Name:  "Agent",
			Input: json.RawMessage(`{"description":"Wrap-up code review axis"}`),
		}
		evs <- agentruntime.SubagentStarted{
			ToolCallID: "sub-bg",
			Info:       agentruntime.SubagentInfo{Kind: "local_agent", TaskDescription: "Wrap-up code review axis"},
		}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc", StopErr: errors.New("peer disconnected")},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("后台 subagent_state 仍落库为 running", func() {
			require.NotEmpty(t, finalBlocksJSON, "应落库 assistant blocks")
			assert.Equal(t, "running", subagentStatusInBlocks(t, finalBlocksJSON, "sub-bg"))
		})
	})
}

// subagentStatusInBlocks 从 blocks_json 里取 parent_tool_call_id==toolCallID 的
// subagent_state 块的 status。
func subagentStatusInBlocks(t *testing.T, blocksJSON, toolCallID string) string {
	t.Helper()
	var stored []struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(blocksJSON), &stored))
	for _, sb := range stored {
		if sb.Type != "subagent_state" {
			continue
		}
		var data struct {
			ParentToolCallID string `json:"parent_tool_call_id"`
			Status           string `json:"status"`
		}
		require.NoError(t, json.Unmarshal(sb.Data, &data))
		if data.ParentToolCallID == toolCallID {
			return data.Status
		}
	}
	t.Fatalf("no subagent_state block for %s in %s", toolCallID, blocksJSON)
	return ""
}

// TestStartAutonomousWatcher_DedupesAndExitsOnClose 验证 watcher 生命周期:每会话
// 只起一个(去重),底层 AutonomousTurns channel close 后干净退出并清去重位。
func TestStartAutonomousWatcher_DedupesAndExitsOnClose(t *testing.T) {
	convey.Convey("watcher 每会话一个 + channel close 后退出", t, func() {
		m := setupChatTest(t)
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		src := mock_agentruntime.NewMockAutonomousTurnSource(ctrl)
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		ch := make(chan *agentruntime.AutonomousTurn) // 不带值,保持 open
		called := make(chan struct{})
		// 用 <-chan(单向)返回。Times(1) 即验证去重:第二次 start 不再订阅。
		src.EXPECT().AutonomousTurns(int64(100)).
			DoAndReturn(func(int64) <-chan agentruntime.AutonomousTurn {
				out := make(chan agentruntime.AutonomousTurn)
				go func() {
					defer close(out)
					close(called)
					for at := range ch {
						out <- *at
					}
				}()
				return out
			}).Times(1)

		chat_svc.StartAutonomousWatcherForTest(m.svc, 100, be, src)
		<-called // watcher goroutine 已订阅,去重位已占
		assert.True(t, chat_svc.IsAutonomousWatcherActiveForTest(m.svc, 100))

		// 第二次 start:被去重,不再调 AutonomousTurns(Times(1) 验证)。
		chat_svc.StartAutonomousWatcherForTest(m.svc, 100, be, src)

		close(ch) // 让底层 channel close → watcher 退出
		require.Eventually(t, func() bool {
			return !chat_svc.IsAutonomousWatcherActiveForTest(m.svc, 100)
		}, time.Second, 5*time.Millisecond, "watcher 应在 channel close 后退出并清去重位")
	})
}

// TestRunTurn_MountsAutonomousWatcher 验证 runTurn 在 runner 实现 AutonomousTurnSource
// 时(Run 完成、session 已 spawn 后)惰性挂上每会话 watcher。
func TestRunTurn_MountsAutonomousWatcher(t *testing.T) {
	convey.Convey("runTurn 惰性挂 autonomous watcher", t, func() {
		t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
		m := setupChatTest(t)
		ctx := m.ctx

		runner := &autoTurnRunner{autoCh: make(chan agentruntime.AutonomousTurn)}
		t.Cleanup(func() { close(runner.autoCh) }) // 让 watcher 在测试结束后退出,不泄漏
		restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeBuiltin, runner)
		t.Cleanup(restore)

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", Status: consts.ACTIVE}
		backend := &engine_profile_entity.EngineProfile{ID: 12, Type: string(engine_profile_entity.TypeBuiltin), LLMProviderKey: "key-11", Status: consts.ACTIVE}
		ag := &agent_entity.Agent{ID: 7, Name: "Builtin", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`}
		prov := &llm_provider_entity.LLMProvider{ReachMode: llm_provider_entity.ReachAny, ID: 11, ProviderKey: "key-11", Type: string(llm_provider_entity.TypeAnthropic), Status: consts.ACTIVE,
			Enabled: llm_provider_entity.EnabledOn, DefaultModelKey: "mk-key-11"}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil)
		m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(ag, nil)
		m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(backend, nil)
		m.provider.EXPECT().FindByKey(gomock.Any(), "key-11").Return(prov, nil).AnyTimes()
		expectProviderResolvable(m, "key-11")
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
		m.message.EXPECT().List(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(1, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				if msg.Role == "user" {
					msg.ID = 1000
				} else {
					msg.ID = 1001
				}
				return nil
			}).Times(2)
		m.dbMock.ExpectCommit()

		resp, err := m.svc.Send(ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
		require.NoError(t, err)
		chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)

		require.Eventually(t, func() bool {
			return chat_svc.IsAutonomousWatcherActiveForTest(m.svc, 100)
		}, time.Second, 5*time.Millisecond, "runTurn 应在 Run 后挂上 watcher")
	})
}

// TestDriveAutonomousTurn_SteerConsumedSegmentsTheTurn 钉死 sess-3321 的「归位」这一半:
// 自主续轮跑着的时候用户插话,CLI 的 hook 在工具边界把它 drain 走并当场作答 —— 那句
// 提问必须落成**这一轮里的一行 user 消息**,回答从新的一段 assistant 开始,和用户轮
// 里的 SteerConsumed 分段同一套语义。
//
// 不分段的话:提问一行都不落库,回答直接续在自主轮那条 assistant 后面 —— 界面上就是
// 「回答出现在提问上方」,而前端的排队 chip 因为等不到 StreamSteerConsumed 永不消失。
func TestDriveAutonomousTurn_SteerConsumedSegmentsTheTurn(t *testing.T) {
	convey.Convey("自主续轮期间被 drain 的插话落成 user 行 + 新一段 assistant", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()

		var createdRoles []string
		var createdUser *chat_entity.Message
		var nextID int64 = 2000
		// 第一个事务:自主轮自己的 assistant 行。
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()
		// 第二个事务:插话分段(收口旧 assistant + 插 user 行 + 开新 assistant)。
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil).AnyTimes()
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdRoles = append(createdRoles, msg.Role)
				if msg.Role == "user" {
					cp := *msg
					createdUser = &cp
				}
				nextID++
				msg.ID = nextID
				return nil
			}).AnyTimes()
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		evs := make(chan agentruntime.Event, 4)
		evs <- agentruntime.TextDelta{Text: "后台任务跑完了,我接着说"}
		evs <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{
			{QueuedID: "q-1", Text: "直接交付"},
		}}
		evs <- agentruntime.TextDelta{Text: "好,直接交付"}
		close(evs)
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc", Model: "claude-opus-5"},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		convey.Convey("落库三行:自主轮 assistant → 插话 user → 新一段 assistant", func() {
			assert.Equal(t, []string{"assistant", "user", "assistant"}, createdRoles)
			if assert.NotNil(t, createdUser, "插话必须落成一行 user 消息") {
				assert.Contains(t, createdUser.BlocksJSON, "直接交付")
			}
		})

		convey.Convey("emit StreamSteerConsumed,前端据此清排队 chip 并插入两行", func() {
			var consumed *chat_svc.ChatStreamEvent
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok {
					continue
				}
				if p.Kind == chat_svc.StreamSteerConsumed {
					cp := p
					consumed = &cp
				}
			}
			require.NotNil(t, consumed, "分段必须 emit StreamSteerConsumed")
			require.Len(t, consumed.UserMessages, 1)
			assert.Equal(t, "直接交付", consumed.UserMessages[0].Blocks[0].Text)
			assert.NotNil(t, consumed.AssistantMessage, "必须带上新一段 assistant")
		})

		convey.Convey("插话之后的回答落在新一段上,不再堆进自主轮那条消息", func() {
			var chunks []string
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok || p.Kind != chat_svc.StreamChunk {
					continue
				}
				chunks = append(chunks, p.Delta)
			}
			require.Len(t, chunks, 2)
			assert.Equal(t, "后台任务跑完了,我接着说", chunks[0])
			assert.Equal(t, "好,直接交付", chunks[1])
		})
	})
}

// TestDriveAutonomousTurn_RemotePreviewFramesStillRenderPerToken 守规格
// 2026-09-05「两级帧与补齐」的硬不变量 2:**自主续轮**同样是一条运行中的轮次,
// 远端宿主为它发的逐 token 增量是预览帧(agentred 在 forwardAutonomousTurn 里
// 显式打 Preview),消费方把预览帧从转录流里摘出去之后,必须仍有一条路把它呈现
// 出来 —— 否则这一轮在收口之前前端一个字都看不到:落库的正文块只在收口那一次
// 才作为持久帧发出,轮内的 checkpoint 按定义不发还在长的正文。
func TestDriveAutonomousTurn_RemotePreviewFramesStillRenderPerToken(t *testing.T) {
	convey.Convey("远端自主续轮:预览帧照旧逐 token 呈现", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		// 这条会话钉在另一台设备上,两级帧因此成立。没有配对行号(那台设备钉住时没在本机配对)
		// 也一样:在哪台由指纹认定。
		sess := &chat_entity.Session{
			ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc",
			EngineProfileID: 12, ExecDeviceFingerprint: "sha256:remote",
		}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
		m.dbMock.ExpectBegin()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).Times(1)
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.dbMock.ExpectCommit()
		var finalBlocks string
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
				finalBlocks = msg.BlocksJSON
				return nil
			}).AnyTimes()

		// 不带缓冲:第一条持久帧被收下就说明这一轮已经登记好了预览通道,此后交来的
		// 预览帧必定落在它上面,断言因此是确定的而不是靠时序碰运气。
		evs := make(chan agentruntime.Event)
		go func() {
			evs <- agentruntime.TextDelta{Text: "durable-block"}
			chat_svc.DeliverRemotePreviewForTest(m.svc, 100, agentruntime.TextDelta{Text: "live-token"})
			close(evs)
		}()
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc", Model: "claude-sonnet-4-6"},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		var chunk string
		for _, ev := range m.events {
			if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamChunk {
				chunk += p.Delta
			}
		}

		convey.Convey("预览帧呈现出去了", func() {
			assert.Contains(t, chunk, "live-token")
		})
		convey.Convey("预览帧不进转录:落库的正文只有持久帧那一份", func() {
			assert.Contains(t, finalBlocks, "durable-block")
			assert.NotContains(t, finalBlocks, "live-token")
		})
	})
}

// 补齐重放一轮时,消费方按本地状态分三路(spec 2026-09-07「补齐与本地在飞的那一轮」)。
//
// 起因:发起方派发一轮时本地已经建了一行 assistant;它断线、宿主独自跑完、它重连补齐 ——
// 若这时再建一行,一个 prompt 底下就挂两个助手回合,其中一个空白无解释。
func TestDriveAutonomousTurn_CatchUpReplay_ReusesTheLocalInFlightAssistantRow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		latest  *chat_entity.Message
		trigger string
		wantNew bool
		reason  string
	}{
		{
			name:    "本地有该轮在飞的 assistant 行:续写它",
			latest:  &chat_entity.Message{ID: 4004, SessionID: 100, Role: "assistant", Seq: 4, BlocksJSON: "[]"},
			trigger: remote.TriggerCatchUp,
			wantNew: false,
			reason:  "补齐要填上派发时建的那一行,而不是另起一行",
		},
		{
			name:    "本地那一行已定稿:不改写,按新的一轮落库",
			latest:  &chat_entity.Message{ID: 4004, SessionID: 100, Role: "assistant", Seq: 4, BlocksJSON: "[]", Model: "claude-opus-5"},
			trigger: remote.TriggerCatchUp,
			wantNew: true,
			reason:  "已经给过用户交代的记录不得被静默改写",
		},
		{
			name: "本地那一行已经落过正文:不认领,另起一行",
			latest: &chat_entity.Message{ID: 4004, SessionID: 100, Role: "assistant", Seq: 4,
				BlocksJSON: `[{"type":"text","data":{"text":"断线前已经呈现给用户的半句"}}]`},
			trigger: remote.TriggerCatchUp,
			wantNew: true,
			// 补齐重放的是**游标之后**那一截,而续写用的累加器是空的:认领这一行会让
			// checkpoint 把整份正文换成那一截,断线前已落库的块就此消失(硬不变量 1
			// 的「漏」)。派发后立刻离线那一行本来就是空的(spec 2026-09-07 问题 4 的
			// 实测:role=assistant、**无块**),判据因此收在「还没落过正文」。
			reason: "已经落过正文的那一行不得被只含尾段的重放覆盖",
		},
		{
			name:    "本地没有可续写的行:落成新的一轮",
			latest:  nil,
			trigger: remote.TriggerCatchUp,
			wantNew: true,
			reason:  "第一次挂上这条会话时补齐照旧新建",
		},
		{
			name:    "不是补齐而是真·自主续轮:照旧新建",
			latest:  &chat_entity.Message{ID: 4004, SessionID: 100, Role: "assistant", Seq: 4, BlocksJSON: "[]"},
			trigger: "background_task",
			wantNew: true,
			reason:  "自主续轮是后端自发的新一轮,不该被塞进上一轮那一行",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := setupChatTest(t)
			ctx := m.ctx
			sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
			be := &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					ID:   12,
					Type: "claudecode",
				},
			}
			m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
			m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			m.message.EXPECT().LatestAssistant(gomock.Any(), int64(100)).Return(tc.latest, nil).AnyTimes()
			m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil).AnyTimes()
			m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

			m.dbMock.ExpectBegin()
			created := 0
			m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
					created++
					msg.ID = 2001
					return nil
				}).AnyTimes()
			m.dbMock.ExpectCommit()

			evs := make(chan agentruntime.Event, 2)
			evs <- agentruntime.TextDelta{Text: "补齐重放的正文"}
			close(evs)
			chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, agentruntime.AutonomousTurn{
				Events:  evs,
				Result:  &agentruntime.RunResult{Model: "claude-opus-5"},
				Trigger: tc.trigger,
			})

			if tc.wantNew {
				assert.Equal(t, 1, created, tc.reason)
				return
			}
			// 一行都不新建 —— 既没有第二份用户消息,也没有第二个助手回合。
			assert.Zero(t, created, tc.reason)
			// 而且内容确实落进了被认领的那一行:开轮事件报的是它的 id,不是新号。
			var startedAssistantID int64
			for _, ev := range m.events {
				p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
				if !ok || p.Kind != chat_svc.StreamAutonomousStarted || p.AssistantMessage == nil {
					continue
				}
				startedAssistantID = p.AssistantMessage.ID
			}
			assert.Equal(t, int64(4004), startedAssistantID,
				"补齐要把内容续写进派发时建下的那一行,前端也该接到那一行上")
		})
	}
}

// 规格 2026-09-05 的两级帧划分:预览帧只用于即时呈现,**不得进转录**。插话此前是
// 这条规则唯一的例外 —— 它作为预览帧到达,却在消费方这里落了库(新建 user +
// assistant 两行)。宿主那一侧同时也把这段插话落进了自己的转录并发持久帧,同一段
// 内容于是被写两遍(spec 2026-09-07-host-transcript-user-input 问题 3 / 决策 2)。
//
// chip 仍要在预览帧到达的这一刻清掉:它是呈现,不是转录。
func TestDriveAutonomousTurn_PreviewSteerConsumedRendersButDoesNotPersist(t *testing.T) {
	convey.Convey("预览帧上的插话只清 chip,不产生消息行", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{
			ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc",
			ExecDeviceID: 3, ExecDeviceFingerprint: "sha256:remote",
		}
		be := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}

		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
		// 两个事务都配成**会成功**:自主轮自己那条 assistant,以及分段那一次。
		// 分段事务必须可用 —— 否则去掉预览守卫时 persistConsumedSteers 会因为
		// 缺 mock 而失败返回,一行也不建,「不落库」那条断言于是两种情况下都成立,
		// 盖住了它本该发现的缺陷。
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil).AnyTimes()
		var createdRoles []string
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				createdRoles = append(createdRoles, msg.Role)
				msg.ID = 2001 + int64(len(createdRoles))
				return nil
			}).AnyTimes()
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		evs := make(chan agentruntime.Event)
		go func() {
			evs <- agentruntime.TextDelta{Text: "durable-block"}
			chat_svc.DeliverRemotePreviewForTest(m.svc, 100, agentruntime.SteerConsumed{
				Steers: []agentruntime.ConsumedSteer{{QueuedID: "q-1", Text: "插一句"}},
			})
			close(evs)
		}()
		at := agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "sess-abc", Model: "claude-sonnet-4-6"},
			Trigger: "background_task",
		}

		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, at)

		var consumed *chat_svc.ChatStreamEvent
		for _, ev := range m.events {
			if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamSteerConsumed {
				cp := p
				consumed = &cp
			}
		}

		convey.Convey("一行消息都不新建:落库归宿主发来的持久帧", func() {
			assert.Equal(t, []string{"assistant"}, createdRoles,
				"只该有自主轮自己那条 assistant —— 插话行由持久帧带来,不在这里落")
		})
		convey.Convey("chip 照旧清掉,且不带任何消息行", func() {
			require.NotNil(t, consumed, "预览帧上的插话仍要 emit StreamSteerConsumed 清 chip")
			assert.Equal(t, []string{"q-1"}, consumed.QueuedIDs)
			assert.Empty(t, consumed.UserMessages, "清 chip 那一发不得携带消息行")
			assert.Nil(t, consumed.AssistantMessage, "清 chip 那一发不得携带新 assistant")
		})
	})
}

// ── 补齐轮懒开行(R5)──────────────────────────────────────────────────────────────
//
// 远端父会话的父轮结束后,agentred 改写原消息里那张 agrctl 卡,变化的块以新 seq 的持久帧
// 发来;桌面端没有在飞的轮,这些帧开出一条补齐轮(TriggerCatchUp)。它们全被写回更早那条
// 消息里的卡 —— 这一轮本身什么都没有,不该长出一行空 assistant、不该把会话翻 running。

// earlierAgrctlCard 是库里那条更早消息(id 6300)里那张 agrctl 后台卡:发起调用 T,running。
type earlierAgrctlCard struct {
	mu   sync.Mutex
	card transcriptblocks.SubagentStateBlock
}

func (c *earlierAgrctlCard) snapshot() transcriptblocks.SubagentStateBlock {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.card
}

// catchUpTurnMocks 搭一条远端父会话(空闲)上的补齐轮:m.message 扮演那条更早的消息,
// 新建行 / 会话状态写入 / 最终落库都记下来供断言。
type catchUpTurnMocks struct {
	m           *chatMocks
	sess        *chat_entity.Session
	card        *earlierAgrctlCard
	created     []*chat_entity.Message
	statuses    []string
	finalBlocks string
	finalError  string
	// latest 交回库里最后那一行 assistant。
	latest func() *chat_entity.Message
	// cardSaved 报那张卡落没落过库;nil 即已落库。
	cardSaved func() bool
}

func setupCatchUpTurn(t *testing.T) *catchUpTurnMocks {
	t.Helper()
	m := setupChatTest(t)
	c := &catchUpTurnMocks{
		m: m,
		sess: &chat_entity.Session{
			ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc",
			ExecDeviceID: 3, ExecDeviceFingerprint: "sha256:remote",
		},
		card: &earlierAgrctlCard{card: transcriptblocks.SubagentStateBlock{
			ParentToolCallID: "T", Kind: agentruntime.SubagentKindLocalBash, TaskID: "bg-1", Description: "agrctl send",
			Status: "running", Origin: agentruntime.SubagentOriginAgrctl, ChildSessionID: 77, Mode: "single",
			Runs: []agentruntime.SubagentRun{{ID: "agrctl", Agent: "reviewer", Task: "审一下", Status: "running"}},
		}},
	}
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(c.sess, nil).AnyTimes()
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
			c.statuses = append(c.statuses, s.AgentStatus)
			return nil
		}).AnyTimes()
	// 父轮那一行早已定稿:补齐没有在飞的那一行可认领。
	c.latest = func() *chat_entity.Message {
		return &chat_entity.Message{ID: 6300, SessionID: 100, Role: "assistant", Seq: 4, Model: "claude-opus-5", DurationMs: 900}
	}
	m.message.EXPECT().LatestAssistant(gomock.Any(), int64(100)).DoAndReturn(
		func(context.Context, int64) (*chat_entity.Message, error) { return c.latest(), nil }).AnyTimes()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil).AnyTimes()
	// 事务配成会成功:修复前这一轮照常落行,失败的理由才是「落了行」,而不是事务出错。
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
			msg.ID = 2001
			cp := *msg
			c.created = append(c.created, &cp)
			return nil
		}).AnyTimes()
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
			c.finalBlocks = msg.BlocksJSON
			c.finalError = msg.ErrorText
			return nil
		}).AnyTimes()
	m.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(100), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID string) (*chat_entity.Message, error) {
			if toolCallID != "T" || (c.cardSaved != nil && !c.cardSaved()) {
				return nil, nil
			}
			data, err := json.Marshal(c.card.snapshot())
			if err != nil {
				return nil, err
			}
			return &chat_entity.Message{ID: 6300, SessionID: 100, Role: "assistant", BlocksJSON: `[` +
				`{"type":"tool_use","data":{"id":"T","name":"Bash","input":{"command":"agrctl send --wait","run_in_background":true}}},` +
				`{"type":"subagent_state","data":` + string(data) + `}]`}, nil
		}).AnyTimes()
	// 一次改写之前读它所在的消息:只有一张卡,与不带结果的读是同一张。
	m.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(100), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, sessionID int64, toolCallID, _ string) (*chat_entity.Message, error) {
			return m.message.FindAssistantBySubagentToolCallID(ctx, sessionID, toolCallID)
		}).AnyTimes()
	m.message.EXPECT().PatchSubagentState(gomock.Any(), int64(100), "T", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _ string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
			c.card.mu.Lock()
			defer c.card.mu.Unlock()
			mutate(&c.card.card)
			return true, nil
		}).AnyTimes()
	m.message.EXPECT().AppendSubagentChildren(gomock.Any(), int64(100), "T", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	return c
}

// drive 跑一条补齐轮,依次交来 frames。
func (c *catchUpTurnMocks) drive(frames ...agentruntime.Event) {
	c.driveEndingWith(&agentruntime.RunResult{}, frames...)
}

// driveEndingWith 同 drive,这一轮以 result 收尾。
func (c *catchUpTurnMocks) driveEndingWith(result *agentruntime.RunResult, frames ...agentruntime.Event) {
	evs := make(chan agentruntime.Event, len(frames))
	for _, f := range frames {
		evs <- f
	}
	close(evs)
	chat_svc.DriveAutonomousTurnForTest(c.m.ctx, c.m.svc, 100, &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   12,
			Type: "claudecode",
		},
	},
		agentruntime.AutonomousTurn{Events: evs, Result: result, Trigger: remote.TriggerCatchUp})
}

func (c *catchUpTurnMocks) events(kind chat_svc.ChatStreamEventKind) []chat_svc.ChatStreamEvent {
	var out []chat_svc.ChatStreamEvent
	for _, ev := range c.m.events {
		if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

// failedCardRewrite 是 agentred 改写那张卡之后发来的持久帧:CLI 判的 failed 快照与模型。
func failedCardRewrite() []agentruntime.Event {
	return []agentruntime.Event{
		agentruntime.SubagentDone{ToolCallID: "T", Info: agentruntime.SubagentInfo{
			TaskID: "bg-1", Kind: agentruntime.SubagentKindLocalBash, TaskDescription: "agrctl send",
			Status: "failed", Summary: "exit 1", Mode: "single", Origin: agentruntime.SubagentOriginAgrctl,
			ChildSessionID: 77, FinalText: "构建失败",
			Runs: []agentruntime.SubagentRun{{ID: "agrctl", Agent: "reviewer", Task: "审一下", Status: "failed"}},
		}},
		agentruntime.SubagentModel{ToolCallID: "T", Model: "m-1"},
	}
}

// Given 远端父会话空闲,父轮那张 agrctl 卡在更早的消息里,
// When 补齐轮收到的帧全是 agentred 对那张卡的改写,
// Then 卡在原消息里改好,而这一轮不落 assistant 行、不把会话翻 running、不告诉前端开了一轮。
func TestDriveAutonomousTurn_GivenCatchUpFramesOnlyRewritingAnEarlierAgrctlCard_ThenNoRowAndStatusUntouched(t *testing.T) {
	c := setupCatchUpTurn(t)

	c.drive(failedCardRewrite()...)

	card := c.card.snapshot()
	assert.Equal(t, "failed", card.Status, "改写照旧落到原消息里的卡上")
	assert.Equal(t, "m-1", card.Model)
	assert.Empty(t, c.created, "这一轮没有内容,不该落一行空 assistant")
	assert.NotContains(t, c.statuses, "running", "没有在跑的一轮,会话不该被翻成 running")
	assert.Equal(t, "idle", c.sess.AgentStatus)
	assert.Empty(t, c.events(chat_svc.StreamAutonomousStarted), "前端不该插入一行空回合")
	for _, fin := range c.events(chat_svc.StreamAutonomousFinished) {
		assert.Equal(t, int64(6300), fin.LaunchMessageID, "只有原消息里那张卡的活动收尾,没有别的回合")
	}
	assert.Empty(t, turnEnds(t, c.m), "没有开过一轮,也就没有一轮的终态")
}

// Given 用户发起的那一轮在远端已结束、桌面端还在收尾(最后那一行还是派发时建下的空行),
// When 子代理在这时发来一帧卡片改写,开出一条补齐轮,
// Then 补齐轮不认领它的行(那一行有主),卡片等那一轮落库之后写回 —— 认领了、或把还没落库的
// 卡当成不存在,后面的帧都写不回去,卡片一直停在运行中。
func TestDriveAutonomousTurn_GivenTheUserTurnIsStillFinalizing_ThenCatchUpDoesNotAdoptItsRow(t *testing.T) {
	c := setupCatchUpTurn(t)
	var saved atomic.Bool
	latest := c.latest
	c.latest = func() *chat_entity.Message {
		if saved.Load() {
			return latest()
		}
		return &chat_entity.Message{ID: 6300, SessionID: 100, Role: "assistant", Seq: 4, BlocksJSON: "[]"}
	}
	markSaved := chat_svc.MarkTurnFinalizingForTest(c.m.svc, 100, 6300, "T")
	c.cardSaved = saved.Load
	go func() {
		time.Sleep(50 * time.Millisecond)
		saved.Store(true)
		markSaved()
	}()

	c.drive(failedCardRewrite()...)

	assert.Equal(t, "failed", c.card.snapshot().Status, "改写落到原消息里的卡上")
	assert.Empty(t, c.events(chat_svc.StreamAutonomousStarted), "没有认领那一行,也没有另起一轮")
	assert.Empty(t, c.created)
	assert.NotContains(t, c.statuses, "running", "已经结束的一轮不该被重新翻成 running")
}

// Given 同一场景,When 卡片改写帧之后又来了一段真正属于这一轮的正文,
// Then 只落一行 assistant(补齐轮的 trigger),行里只有那段正文,卡片帧不混进来。
func TestDriveAutonomousTurn_GivenCatchUpCardRewriteThenText_ThenExactlyOneRowHoldingOnlyTheText(t *testing.T) {
	c := setupCatchUpTurn(t)

	c.drive(append(failedCardRewrite(), agentruntime.TextDelta{Text: "补齐的正文"})...)

	assert.Equal(t, "failed", c.card.snapshot().Status)
	require.Len(t, c.created, 1, "正文到来时才落一行")
	assert.Equal(t, "assistant", c.created[0].Role)
	assert.Equal(t, remote.TriggerCatchUp, c.created[0].TurnTrigger)
	var stored []struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(c.finalBlocks), &stored))
	require.Len(t, stored, 1, "行里只有正文:卡片帧已写回原消息")
	assert.Equal(t, "text", stored[0].Type)
	assert.Contains(t, string(stored[0].Data), "补齐的正文")
	started := c.events(chat_svc.StreamAutonomousStarted)
	require.Len(t, started, 1)
	assert.Equal(t, chat_svc.StreamName(100, 2001), started[0].Stream)
	assert.Contains(t, c.statuses, "running")
	assert.Equal(t, "idle", c.sess.AgentStatus)
}

// Given 同一场景,When 一段预览帧正文先于任何持久帧内容到达(重新接管的一轮还在出字),
// Then 这一轮在那一刻落行,逐 token 的正文照旧呈现在这一行的流上。
func TestDriveAutonomousTurn_GivenCatchUpPreviewBeforeAnyDurableContent_ThenTheRowOpensAndTheTokenRenders(t *testing.T) {
	c := setupCatchUpTurn(t)
	evs := make(chan agentruntime.Event)
	go func() {
		// 不带缓冲:第一条持久帧被收下,预览通道就已登记。
		evs <- failedCardRewrite()[0]
		chat_svc.DeliverRemotePreviewForTest(c.m.svc, 100, agentruntime.SubagentModel{ToolCallID: "unknown", Model: "x"})
		chat_svc.DeliverRemotePreviewForTest(c.m.svc, 100, agentruntime.TextDelta{Text: "live-token"})
		close(evs)
	}()
	chat_svc.DriveAutonomousTurnForTest(c.m.ctx, c.m.svc, 100, &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   12,
			Type: "claudecode",
		},
	},
		agentruntime.AutonomousTurn{Events: evs, Result: &agentruntime.RunResult{}, Trigger: remote.TriggerCatchUp})

	require.Len(t, c.created, 1)
	stream := chat_svc.StreamName(100, 2001)
	var chunk string
	startedAt, chunkAt := -1, -1
	for i, ev := range c.m.events {
		p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
		if !ok {
			continue
		}
		if p.Kind == chat_svc.StreamAutonomousStarted && startedAt < 0 {
			startedAt = i
		}
		if p.Kind == chat_svc.StreamChunk && ev.Name == stream {
			chunk += p.Delta
			if chunkAt < 0 {
				chunkAt = i
			}
		}
	}
	assert.Equal(t, "live-token", chunk)
	assert.Less(t, startedAt, chunkAt, "先告诉前端开了这一轮,再在它的流上出字")
}

// Given 远端父会话在桌面端库里还停在 running(上一个桌面进程在那一轮中途退出,daemon 说
// 它还在跑),而补齐轮收到的帧全写回了更早那张 agrctl 卡,
// When 这一轮以终态收尾(被截断带 StopErr,或正常跑完),
// Then 它是这条会话唯一会到来的终态:落一行补齐 assistant 把会话收到 error / idle,
// 截断理由写在那一行上 —— 不落行就是一条永远停在 running、也看不到为什么停下的会话。
// 会话本来就空闲时,同样的收尾不落行、不动状态(没有要收的东西,报错是假失败)。
func TestDriveAutonomousTurn_GivenContentFreeCatchUpTurnEnds_ThenItSettlesOnlyASessionStillActive(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		stopErr    error
		wantRow    bool
		wantStatus string
		wantError  bool
	}{
		{name: "running+截断", status: "running", stopErr: remote.ErrRunInterrupted, wantRow: true, wantStatus: "error", wantError: true},
		{name: "running+正常收尾", status: "running", wantRow: true, wantStatus: "idle"},
		{name: "waiting+断连", status: "waiting", stopErr: remote.ErrDaemonDisconnected, wantRow: true, wantStatus: "error", wantError: true},
		{name: "idle+截断", status: "idle", stopErr: remote.ErrRunInterrupted, wantStatus: "idle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := setupCatchUpTurn(t)
			c.sess.AgentStatus = tc.status

			c.driveEndingWith(&agentruntime.RunResult{StopErr: tc.stopErr}, failedCardRewrite()...)

			assert.Equal(t, "failed", c.card.snapshot().Status, "改写照旧落到原消息里的卡上")
			assert.Equal(t, tc.wantStatus, c.sess.AgentStatus)
			if !tc.wantRow {
				assert.Empty(t, c.created)
				assert.Empty(t, c.statuses, "会话没有要收的东西,状态一笔都不写")
				return
			}
			require.Len(t, c.created, 1)
			assert.Equal(t, remote.TriggerCatchUp, c.created[0].TurnTrigger)
			assert.JSONEq(t, "[]", c.finalBlocks, "卡片帧已写回原消息,这一行没有正文")
			if tc.wantError {
				assert.NotEmpty(t, c.finalError, "截断理由要写在这一行上")
			} else {
				assert.Empty(t, c.finalError)
			}
		})
	}
}

// Given 自主续轮收尾写库失败(例如别的会话长时间持有写锁)
// When  driveAutonomousTurn 收尾
// Then  记一条 Error(chat_svc.driveAutonomousTurn: 前缀,带 sessionId / assistantMsgId / error),
//
//	不再被 `_ =` 吞掉;收尾只交变了的块行,不经 Update。
func TestDriveAutonomousTurn_GivenFinalPersistFails_ThenLogsError(t *testing.T) {
	core, logs := observer.New(zapcore.InfoLevel)
	old := logger.Default()
	logger.SetLogger(zap.New(core))
	t.Cleanup(func() { logger.SetLogger(old) })

	m := setupChatTest(t)
	sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle"}
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   12,
			Type: "claudecode",
		},
	}
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.dbMock.ExpectBegin()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
			msg.ID = 2001
			return nil
		})
	m.dbMock.ExpectCommit()
	var rows [][]int
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *chat_entity.Message, blockRows []*transcript_entity.MessageBlock, _ int) error {
			idx := make([]int, 0, len(blockRows))
			for _, r := range blockRows {
				idx = append(idx, r.Idx)
			}
			rows = append(rows, idx)
			return errors.New("database is locked")
		})

	evs := make(chan agentruntime.Event, 1)
	evs <- agentruntime.TextDelta{Text: "autonomous answer"}
	close(evs)
	chat_svc.DriveAutonomousTurnForTest(m.ctx, m.svc, 100, be, agentruntime.AutonomousTurn{
		Events: evs, Result: &agentruntime.RunResult{}, Trigger: "background_task",
	})

	assert.Equal(t, [][]int{{0}}, rows)
	entries := logs.FilterMessage("chat_svc.driveAutonomousTurn: persist assistant message failed").All()
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.ErrorLevel, entries[0].Level)
	fields := entries[0].ContextMap()
	assert.Equal(t, int64(100), fields["sessionId"])
	assert.Equal(t, int64(2001), fields["assistantMsgId"])
	assert.Equal(t, "database is locked", fields["error"])
}
