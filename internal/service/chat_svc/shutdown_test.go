package chat_svc_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// beginShutdownForTest 开始退出应用的收尾,并在用例结束时撤销(收尾标志是进程级的)。
func beginShutdownForTest(t *testing.T) {
	t.Helper()
	t.Cleanup(cliprocess.ResetShutdownForTest)
	chat_svc.BeginShutdown()
}

// Given 退出应用的收尾已经开始, When 任何一路要开新一轮(用户、对端、压缩、重新生成、
// 编辑、目标), Then 都被拒成 ErrShuttingDown,且一个仓储方法都没碰(mock 没配任何期望,
// 碰了即失败):没有新建会话行、没有消息行、会话也没翻 running。
func TestShutdown_GivenShutdownStarted_ThenEveryWayToOpenATurnIsRefusedBeforeTouchingTheStore(t *testing.T) {
	objective := "ship it"
	cases := []struct {
		name string
		open func(ctx context.Context, svc chat_svc.ChatSvc) error
	}{
		{"user message on an existing session", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.Send(ctx, &chat_svc.SendRequest{SessionID: 100, Text: "hi"})
			return err
		}},
		{"user message opening a new session", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.Send(ctx, &chat_svc.SendRequest{AgentID: 7, Text: "hi"})
			return err
		}},
		{"message from another device", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			adapter, ok := svc.(peerRunAdapter)
			require.True(t, ok)
			_, err := adapter.RunPeerSession(ctx, wire.RunParams{ConversationID: convID(1), UserText: "hi"},
				chat_svc.PeerSessionSource{Device: "fp-web", Name: "Chrome"})
			return err
		}},
		{"compact", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.Compact(ctx, &chat_svc.CompactRequest{SessionID: 100})
			return err
		}},
		{"regenerate", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.Regenerate(ctx, &chat_svc.RegenerateRequest{SessionID: 100, MessageID: 9})
			return err
		}},
		{"edit", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.Edit(ctx, &chat_svc.EditRequest{SessionID: 100, MessageID: 9, Text: "again"})
			return err
		}},
		{"set goal", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.SetGoal(ctx, &chat_svc.SetGoalRequest{SessionID: 100, Objective: &objective})
			return err
		}},
		{"start goal", func(ctx context.Context, svc chat_svc.ChatSvc) error {
			_, err := svc.StartGoal(ctx, &chat_svc.StartGoalRequest{AgentID: 7, Objective: &objective})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setupChatTest(t)
			beginShutdownForTest(t)

			err := tc.open(m.ctx, m.svc)

			require.ErrorIs(t, err, agentruntime.ErrShuttingDown)
			assert.Empty(t, m.events, "a refused turn tells the frontend nothing")
		})
	}
}

// shutdownTurnRunner 跑一轮,跑的过程中退出应用的收尾开始了;这一轮随后以 end 交代的方式收场。
type shutdownTurnRunner struct {
	// runErr 非空时 Run 直接失败(进程起不来 / 刚起就被结束);否则交回一条带 stopErr 的流。
	runErr  error
	stopErr error
	drains  atomic.Int32
	runs    atomic.Int32
}

func (*shutdownTurnRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *shutdownTurnRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.runs.Add(1)
	chat_svc.BeginShutdown()
	if r.runErr != nil {
		return nil, nil, r.runErr
	}
	events := make(chan agentruntime.Event, 1)
	events <- agentruntime.TextDelta{Text: "half a sen"}
	close(events)
	return events, &agentruntime.RunResult{ProviderSessionID: "sess-abc", StopErr: r.stopErr}, nil
}

func (r *shutdownTurnRunner) DrainPending(context.Context, int64) []agentruntime.ConsumedSteer {
	r.drains.Add(1)
	return []agentruntime.ConsumedSteer{{QueuedID: "q-left", Text: "排队的话"}}
}

// Given 一轮跑着、还排着一条没送出的消息, When 退出应用的收尾在这一轮里开始、这一轮随后正常
// 跑完, Then 排队的消息不被取走、不补发成下一轮(它仍是「没送出」,不会被标成已送达),
// 这一轮本身照常落成 idle。
func TestShutdown_GivenQueuedMessagesWhenTheTurnEndsDuringShutdown_ThenTheyStayUnsent(t *testing.T) {
	runner := &shutdownTurnRunner{}
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	t.Cleanup(cliprocess.ResetShutdownForTest)

	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "我的一轮"})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Zero(t, runner.drains.Load(), "unsent messages stay in the backend")
	assert.EqualValues(t, 1, runner.runs.Load(), "no follow-up turn is opened")
	assert.NotContains(t, rig.kinds(), chat_svc.StreamSteerConsumed, "nothing is reported as delivered")
	assert.Equal(t, "idle", rig.sessionStatus(), "the turn itself finished normally")
}

// Given 一轮跑着, When 退出应用的收尾把 agent 结束了(这一轮以 signal: terminated / exit
// status 143 收场,或进程刚起就被拒、被结束), Then 消息上不留信号名或退出码,会话行停在
// running 不落成 error —— 下次启动由既有规则把它标成出错;对话里也不收到带这段文字的错误。
func TestShutdown_GivenATurnInterruptedByShutdown_ThenNoSignalTextIsStoredAndTheSessionStaysRunning(t *testing.T) {
	cases := []struct {
		name   string
		runner *shutdownTurnRunner
	}{
		{"the stream ends with the signal", &shutdownTurnRunner{stopErr: errors.New("signal: terminated")}},
		{"the stream ends with the exit code", &shutdownTurnRunner{stopErr: errors.New("exit status 143")}},
		{"the run itself fails", &shutdownTurnRunner{runErr: errors.New("signal: terminated")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, tc.runner)
			t.Cleanup(cliprocess.ResetShutdownForTest)

			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "我的一轮"})
			require.NoError(t, err)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			assert.Empty(t, rig.errorTexts(), "no signal name or exit code is stored on the message")
			assert.Equal(t, "running", rig.sessionStatus(), "the row stays running for the next startup to settle")
			for _, ev := range rig.events {
				if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok {
					assert.NotEqual(t, chat_svc.StreamError, p.Kind, "the conversation shows no error carrying the signal")
				}
			}
			assert.Zero(t, tc.runner.drains.Load())
		})
	}
}

// Given 一轮自主续轮跑着(本机会话), When 退出应用的收尾在这一轮里开始、这一轮随后被结束,
// Then 与用户轮一样:不留信号名,会话不落成 error。
func TestShutdown_GivenAnAutonomousTurnInterruptedByShutdown_ThenNoSignalTextIsStored(t *testing.T) {
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, &shutdownTurnRunner{})
	t.Cleanup(cliprocess.ResetShutdownForTest)

	evs := make(chan agentruntime.Event)
	done := make(chan struct{})
	go func() {
		defer close(done)
		chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{StopErr: errors.New("signal: terminated")},
			Trigger: "background_task",
		})
	}()
	evs <- agentruntime.TextDelta{Text: "half"}
	// 第二帧送进去时,这一轮必然已经落行开轮(落行发生在读第二帧之前)。
	evs <- agentruntime.TextDelta{Text: " a sen"}
	chat_svc.BeginShutdown()
	close(evs)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the autonomous turn did not finish")
	}

	require.Equal(t, []string{"assistant"}, rig.roles(), "the turn had opened before shutdown")
	assert.Empty(t, rig.errorTexts())
	assert.Equal(t, "running", rig.sessionStatus())
}

// Given 退出应用的收尾已经开始, When 本机 CLI 因为一个后台任务完成自己又开了一轮,
// Then 桌面端不开这一轮(不落行、不翻 running、前端不收到开轮),但那条任务完成通知照常
// 写进它的派遣卡;这一轮的事件流被抽干,不卡住 CLI 的读循环。
func TestShutdown_GivenShutdownStarted_WhenTheCLIStartsAnAutonomousTurn_ThenItIsNotOpenedButItsNotificationIsSaved(t *testing.T) {
	m := setupChatTest(t)
	m.session.EXPECT().Find(gomock.Any(), int64(100)).
		Return(&chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle"}, nil).AnyTimes()
	// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
	m.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(100), "tu1", gomock.Any()).Return(nil, nil)
	m.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(100), "bg-1").Return(nil, nil)
	m.message.EXPECT().
		FlipSubagentStatus(gomock.Any(), int64(100), "tu1", "bg-1", "completed", "Background command completed").
		Return("tu1", nil).Times(1)
	beginShutdownForTest(t)

	evs := make(chan agentruntime.Event, 2)
	evs <- agentruntime.TextDelta{Text: "后台命令跑完了"}
	evs <- agentruntime.TextDelta{Text: "继续"}
	close(evs)
	chat_svc.DriveAutonomousTurnForTest(m.ctx, m.svc, 100, &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}},
		agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{},
			Trigger: "background_task",
			CompletedTask: &agentruntime.CompletedBackgroundTask{
				ToolCallID: "tu1", TaskID: "bg-1", Status: "completed", Summary: "Background command completed",
			},
		})

	_, open := <-evs
	assert.False(t, open, "the event stream is drained")
	for _, ev := range m.events {
		if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok {
			assert.NotEqual(t, chat_svc.StreamAutonomousStarted, p.Kind, "no turn is opened in the frontend")
		}
	}
}

// Given 退出应用的收尾已经开始, When 远端(agentred)会话上补齐来一轮, Then 照常落行:
// 那一轮是 agentred 自己的,桌面端拒收只会丢掉它的转录(游标已经推进)。
func TestShutdown_GivenShutdownStarted_WhenARemoteSessionDeliversATurn_ThenItIsStillRecorded(t *testing.T) {
	m := setupChatTest(t)
	sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ExecDeviceID: 3, ExecDeviceFingerprint: "sha256:remote"}
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.dbMock.ExpectBegin()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
			msg.ID = 2001
			return nil
		}).Times(1)
	m.dbMock.ExpectCommit()
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	beginShutdownForTest(t)

	evs := make(chan agentruntime.Event, 1)
	evs <- agentruntime.TextDelta{Text: "远端的回答"}
	close(evs)
	chat_svc.DriveAutonomousTurnForTest(m.ctx, m.svc, 100, &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}},
		agentruntime.AutonomousTurn{Events: evs, Result: &agentruntime.RunResult{}, Trigger: "background_task"})
}
