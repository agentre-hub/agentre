package chat_svc_test

import (
	"context"
	"errors"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type cliSetterRunner struct {
	recordingRunner
	values []string
	err    error
}

func (r *cliSetterRunner) SetCLIModel(_ context.Context, _ int64, value string) error {
	r.values = append(r.values, value)
	return r.err
}

func TestSessionCLIModelSwitch(t *testing.T) {
	Convey("Given a native Claude session, When selecting a model, Then idle switches validate before persisting and busy switches defer", t, func() {
		for _, tc := range []struct {
			status      string
			reject      bool
			storageFail bool
		}{{"idle", false, false}, {"idle", true, false}, {"running", false, false}, {"idle", false, true}} {
			ctrl := gomock.NewController(t)
			sessions := mock_chat_repo.NewMockSessionRepo(ctrl)
			agents := mock_agent_repo.NewMockAgentRepo(ctrl)
			profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
			messages := mock_transcript_repo.NewMockMessageRepo(ctrl)
			oldS, oldA, oldP, oldM := chat_repo.Session(), agent_repo.Agent(), engine_profile_repo.EngineProfile(), transcript_repo.Message()
			chat_repo.RegisterSession(sessions)
			agent_repo.RegisterAgent(agents)
			engine_profile_repo.RegisterEngineProfile(profiles)
			transcript_repo.RegisterMessage(messages)
			sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: tc.status}
			profile := &engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode", DefaultModel: "opus"}
			sessions.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil)
			agents.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7, EngineProfileID: 12}, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(12)).Return(profile, nil)
			runner := &cliSetterRunner{}
			if tc.reject {
				runner.err = errors.New("Model 'bad' not found")
			}
			restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
			if !tc.reject {
				var persistErr error
				if tc.storageFail {
					persistErr = errors.New("disk full")
				}
				sessions.EXPECT().UpdateCLIModel(gomock.Any(), int64(100), "fixed", "sonnet").Return(persistErr)
				if !tc.storageFail {
					messages.EXPECT().CreateAtNextSeq(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msgs ...*chat_entity.Message) error {
						require.Contains(t, noticeTextOf(t, msgs[0]), `"kind":"cli_model"`)
						return nil
					})
				}
			}
			svc := chat_svc.NewChat(nil)
			resp, err := svc.SetChatSessionCLIModel(context.Background(), &chat_svc.SetChatSessionCLIModelRequest{SessionID: 100, Mode: "fixed", Value: "sonnet"})
			if tc.storageFail {
				require.Error(t, err)
				So(sess.CLIModelMode, ShouldBeEmpty)
			} else if tc.reject {
				require.ErrorContains(t, err, "Model 'bad' not found")
				So(sess.CLIModelMode, ShouldBeEmpty)
			} else {
				require.NoError(t, err)
				So(resp.Mode, ShouldEqual, "fixed")
				So(sess.ProviderKey, ShouldBeEmpty)
				So(sess.ModelKey, ShouldBeEmpty)
			}
			if tc.status == "running" {
				So(runner.values, ShouldBeEmpty)
			} else if tc.storageFail {
				So(runner.values, ShouldResemble, []string{"sonnet", "opus"})
			} else {
				So(runner.values, ShouldResemble, []string{"sonnet"})
			}
			restore()
			chat_repo.RegisterSession(oldS)
			agent_repo.RegisterAgent(oldA)
			engine_profile_repo.RegisterEngineProfile(oldP)
			transcript_repo.RegisterMessage(oldM)
			ctrl.Finish()
		}
	})
}

// spec 2026-12-10「会话」：会话 CLI 模型切回「跟随」时，交给活进程的是下一轮会跑的那个值 ——
// 会话用的是成员生效的那份引擎配置时就是成员的 CLI 覆盖，而不是引擎配置本身的默认模型。
func TestSessionCLIModelSwitch_FollowResolvesTheMemberOverride(t *testing.T) {
	Convey("Given an idle native Claude session pinned to a fixed model and a member CLI override, When switching back to follow, Then the CLI gets the member's model", t, func() {
		ctrl := gomock.NewController(t)
		sessions := mock_chat_repo.NewMockSessionRepo(ctrl)
		agents := mock_agent_repo.NewMockAgentRepo(ctrl)
		profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
		messages := mock_transcript_repo.NewMockMessageRepo(ctrl)
		oldS, oldA, oldP, oldM := chat_repo.Session(), agent_repo.Agent(), engine_profile_repo.EngineProfile(), transcript_repo.Message()
		chat_repo.RegisterSession(sessions)
		agent_repo.RegisterAgent(agents)
		engine_profile_repo.RegisterEngineProfile(profiles)
		transcript_repo.RegisterMessage(messages)
		defer func() {
			chat_repo.RegisterSession(oldS)
			agent_repo.RegisterAgent(oldA)
			engine_profile_repo.RegisterEngineProfile(oldP)
			transcript_repo.RegisterMessage(oldM)
			ctrl.Finish()
		}()
		sess := &chat_entity.Session{ID: 101, AgentID: 7, AgentStatus: "idle", CLIModelMode: "fixed", CLIModel: "haiku"}
		a := &agent_entity.Agent{ID: 7, EngineProfileID: 12}
		a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
			Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "sonnet",
		}})
		sessions.EXPECT().Find(gomock.Any(), int64(101)).Return(sess, nil)
		agents.EXPECT().Find(gomock.Any(), int64(7)).Return(a, nil)
		profiles.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode", DefaultModel: "opus"}, nil).AnyTimes()
		sessions.EXPECT().UpdateCLIModel(gomock.Any(), int64(101), "", "").Return(nil)
		messages.EXPECT().CreateAtNextSeq(gomock.Any(), gomock.Any()).Return(nil)
		runner := &cliSetterRunner{}
		defer agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)()

		_, err := chat_svc.NewChat(nil).SetChatSessionCLIModel(context.Background(),
			&chat_svc.SetChatSessionCLIModelRequest{SessionID: 101, Mode: "", Value: ""})
		require.NoError(t, err)
		So(runner.values, ShouldResemble, []string{"sonnet"})
	})
}

// nextTurnSteerRunner 是能把排队消息留给下一轮的 Pi 式 runtime 替身：默认把消息送进正在
// 跑的那一轮，DeliverAfterTurn 则扣下它、等这一轮结束后作为下一轮的 prompt。
type nextTurnSteerRunner struct {
	recordingRunner
	state    agentruntime.CLIModelState
	steered  []string
	deferred []string
}

func (r *nextTurnSteerRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	if req.Mode == agentruntime.DeliverAfterTurn {
		r.deferred = append(r.deferred, req.Text)
	} else {
		r.steered = append(r.steered, req.Text)
	}
	return agentruntime.SteerReceipt{}, nil
}

func (r *nextTurnSteerRunner) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn}}
}

func (r *nextTurnSteerRunner) CLIModelState(context.Context, int64) agentruntime.CLIModelState {
	return r.state
}

func TestEnqueue_PendingCLIModelHoldsQueuedMessageForNextTurn(t *testing.T) {
	Convey("Given 一条 Pi 会话正在跑一轮，轮中把 CLI 模型切到了 deepseek/deepseek-flash", t, func() {
		for _, tc := range []struct {
			name         string
			applied      string
			wantSteered  []string
			wantDeferred []string
		}{
			// 挂起：这条排队消息属于下一轮，必须先应用挂起的模型，不能塞进旧模型那一轮。
			{"When 进程上仍是旧模型时排队一条消息 Then 消息留给下一轮", "", nil, []string{"Reply with exactly: OK4"}},
			// 不挂起：照常插进当前这一轮。
			{"When 进程上已是所选模型时排队一条消息 Then 照常插进当前这一轮", "deepseek/deepseek-flash", []string{"Reply with exactly: OK4"}, nil},
		} {
			Convey(tc.name, func() {
				ctrl := gomock.NewController(t)
				defer ctrl.Finish()
				sessions := mock_chat_repo.NewMockSessionRepo(ctrl)
				agents := mock_agent_repo.NewMockAgentRepo(ctrl)
				profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
				oldS, oldA, oldP := chat_repo.Session(), agent_repo.Agent(), engine_profile_repo.EngineProfile()
				chat_repo.RegisterSession(sessions)
				agent_repo.RegisterAgent(agents)
				engine_profile_repo.RegisterEngineProfile(profiles)
				defer func() {
					chat_repo.RegisterSession(oldS)
					agent_repo.RegisterAgent(oldA)
					engine_profile_repo.RegisterEngineProfile(oldP)
				}()
				sessions.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
					ID: 100, AgentID: 7, EngineProfileID: 12, AgentStatus: "running",
					CLIModelMode: agentruntime.CLIModelModeFixed, CLIModel: "deepseek/deepseek-flash",
				}, nil)
				agents.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7}, nil)
				profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{ID: 12, Type: string(engine_profile_entity.TypePiAgent)}, nil)
				runner := &nextTurnSteerRunner{state: agentruntime.CLIModelState{Active: true, AppliedValue: tc.applied}}
				restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypePiAgent, runner)
				defer restore()

				resp, err := chat_svc.NewChat(nil).Enqueue(context.Background(), &chat_svc.EnqueueRequest{SessionID: 100, Text: "Reply with exactly: OK4"})
				require.NoError(t, err)
				So(resp.Queued, ShouldBeTrue)
				So(runner.steered, ShouldResemble, tc.wantSteered)
				So(runner.deferred, ShouldResemble, tc.wantDeferred)
			})
		}
	})
}
