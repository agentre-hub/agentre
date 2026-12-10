package handlers_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 控制台与账号模式 agrctl 开的一轮只点名引擎配置、带着成员的同步标识；agentred 按账号快照
// 补齐设置时，成员这一层（规格「会话 > 成员 > 引擎配置」）也只能在这里叠上。

const memberAgentSyncID = "agent-1"

// setupRuntimeTestWithMembers 在快照的配置查询之外再接上成员一节。
func setupRuntimeTestWithMembers(
	t *testing.T,
	rt agentruntime.Runtime,
	profiles map[string]enginesnapshot.Profile,
	member func(string) (enginesnapshot.Member, bool),
) (context.Context, *recordingOutbound, *mock_handlers.MockGatewayPort, *mock_handlers.MockLLMProviderLookupPort, *handlers.RuntimeHandlers) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	gw.EXPECT().URL().Return("").AnyTimes()
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: func(syncID string) (enginesnapshot.Profile, bool) {
			p, ok := profiles[syncID]
			return p, ok
		},
		MemberForSyncID: member,
	})
	return context.Background(), notif, gw, lookup, h
}

// memberOf 是快照里只有 agent-1 这一名成员：生效的配置是 engine，覆盖是 o。
func memberOf(engine string, o syncwire.MemberOverride) func(string) (enginesnapshot.Member, bool) {
	return func(syncID string) (enginesnapshot.Member, bool) {
		return enginesnapshot.Member{EngineProfileSyncID: engine, Override: o}, syncID == memberAgentSyncID
	}
}

func cliModelOverride(runtime, model string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: runtime, CLIModel: model}
}

// stubRun 是控制台 / 账号模式 agrctl 的一轮：空壳 {type, sync_id}，外加成员的同步标识。
func stubRun(conv, runtime string, edit func(*agentrewire.RuntimeRunRequest)) *agentrewire.RuntimeRunRequest {
	req := &agentrewire.RuntimeRunRequest{
		ConversationId:      conv,
		EngineProfile:       &agentrewire.EngineProfile{Type: runtime, SyncId: "eng-1"},
		EngineProfileSyncId: "eng-1",
		AgentSyncId:         memberAgentSyncID,
	}
	if edit != nil {
		edit(req)
	}
	return req
}

func runOneTurn(t *testing.T, h *handlers.RuntimeHandlers, notif *recordingOutbound, req *agentrewire.RuntimeRunRequest, done int) {
	t.Helper()
	_, err := h.Run(context.Background(), req)
	require.NoError(t, err)
	waitTurnDone(t, notif, done)
}

func expectProviderModel(lookup *mock_handlers.MockLLMProviderLookupPort, modelKey string) {
	lookup.EXPECT().FindByKey(gomock.Any(), "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeOpenAIResponse), Status: consts.ACTIVE,
	}, nil)
	// 成员的固定模型在叠覆盖时先查一次目录(失效则回落),这一轮解析模型时再查一次。
	lookup.EXPECT().ResolveModel(gomock.Any(), "pk", modelKey).Return(handlers.EffectiveModel{ModelKey: modelKey, ModelID: modelKey}, nil).MinTimes(1)
}

func providerProfile() map[string]enginesnapshot.Profile {
	return map[string]enginesnapshot.Profile{"eng-1": {Type: "codex", Name: "standard", ProviderKey: "pk", ModelKey: "mk-profile"}}
}

func cliProfile(runtime, defaultModel, effort string) map[string]enginesnapshot.Profile {
	return map[string]enginesnapshot.Profile{"eng-1": {
		Type: runtime, Name: "standard", ReasoningEffort: effort,
		EngineProfileConfig: syncwire.EngineProfileConfig{DefaultModel: defaultModel},
	}}
}

// Given 成员在它生效的那份供应商配置上选了另一个模型，When 空壳一轮跟随成员，
// Then 这一轮按成员的模型跑，供应商不变。
func TestRuntime_Run_GivenAMemberProviderModelOverride_WhenAStubTurnFollows_ThenTheMembersModelRuns(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, _, lookup, h := setupRuntimeTestWithMembers(t, rt, providerProfile(), memberOf("eng-1", syncwire.MemberOverride{
		Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk", ModelKey: "mk-member"},
	}))
	expectProviderModel(lookup, "mk-member")

	_, err := h.Run(ctx, stubRun(convID(9400), "codex", nil))
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)

	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	assert.Equal(t, "pk", req.Backend.LLMProviderKey)
	assert.Equal(t, "mk-member", req.Backend.LLMModelKey)
	require.NotNil(t, req.Effective)
	assert.Equal(t, "mk-member", req.Effective.ModelKey)
}

// Given 成员在走 CLI 登录的配置上选了 CLI 模型（Claude Code 与 Codex 各一），When 空壳一轮
// 跟随成员，Then 交给 CLI 的是成员的模型。
func TestRuntime_Run_GivenAMemberCLIModelOverride_WhenAStubTurnFollows_ThenTheCLIGetsTheMembersModel(t *testing.T) {
	for i, runtime := range []string{"claudecode", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			rt := &fullRT{}
			_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile(runtime, "profile-model", ""),
				memberOf("eng-1", syncwire.MemberOverride{Model: cliModelOverride(runtime, "member-model")}))

			runOneTurn(t, h, notif, stubRun(convID(int64(9410+i)), runtime, nil), 1)

			require.Len(t, rt.runReqs, 1)
			assert.Equal(t, "member-model", rt.runReqs[0].req.CLIModelChoiceValue())
		})
	}
}

// Given 成员设了思考力度，When 空壳一轮跟随成员，Then 按成员的力度跑。
func TestRuntime_Run_GivenAMemberEffortOverride_WhenAStubTurnFollows_ThenTheMembersEffortRuns(t *testing.T) {
	rt := &fullRT{}
	_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile("codex", "", "low"),
		memberOf("eng-1", syncwire.MemberOverride{ReasoningEffort: "high"}))

	runOneTurn(t, h, notif, stubRun(convID(9420), "codex", nil), 1)

	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "high", rt.runReqs[0].req.Backend.ReasoningEffort)
}

// Given 成员三项都设了覆盖，When 会话自己在请求上选了模型 / CLI 模型 / 力度，
// Then 会话的值胜出 —— 成员只是会话「跟随」的那一层。
func TestRuntime_Run_GivenMemberOverrides_WhenTheSessionChoseItsOwnValues_ThenTheSessionWins(t *testing.T) {
	t.Run("provider model and effort", func(t *testing.T) {
		rt := &fullRT{}
		_, notif, _, lookup, h := setupRuntimeTestWithMembers(t, rt, providerProfile(), memberOf("eng-1", syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk", ModelKey: "mk-member"},
			ReasoningEffort: "high",
		}))
		// 成员的固定模型仍在目录里(叠覆盖时查一次),随后被会话的值盖过。
		lookup.EXPECT().ResolveModel(gomock.Any(), "pk", "mk-member").Return(handlers.EffectiveModel{ModelKey: "mk-member"}, nil)
		expectProviderModel(lookup, "mk-session")

		runOneTurn(t, h, notif, stubRun(convID(9430), "codex", func(r *agentrewire.RuntimeRunRequest) {
			r.LlmProviderKey, r.LlmModelKey, r.ReasoningEffort = "pk", "mk-session", "minimal"
		}), 1)

		require.Len(t, rt.runReqs, 1)
		req := rt.runReqs[0].req
		require.NotNil(t, req.Effective)
		assert.Equal(t, "mk-session", req.Effective.ModelKey)
		assert.Equal(t, "minimal", req.Backend.ReasoningEffort)
	})
	for i, tc := range []struct{ mode, value, want string }{
		{mode: agentruntime.CLIModelModeFixed, value: "session-model", want: "session-model"},
		{mode: agentruntime.CLIModelModeCLIDefault, want: ""},
	} {
		t.Run("cli model "+tc.mode, func(t *testing.T) {
			rt := &fullRT{}
			_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile("claudecode", "profile-model", ""),
				memberOf("eng-1", syncwire.MemberOverride{Model: cliModelOverride("claudecode", "member-model")}))

			runOneTurn(t, h, notif, stubRun(convID(int64(9431+i)), "claudecode", func(r *agentrewire.RuntimeRunRequest) {
				r.CliModelMode, r.CliModel = tc.mode, tc.value
			}), 1)

			require.Len(t, rt.runReqs, 1)
			assert.Equal(t, tc.want, rt.runReqs[0].req.CLIModelChoiceValue())
		})
	}
}

// Given 成员的覆盖没有轮到这一轮 —— 成员生效的是另一份配置、覆盖不适用于这份配置、快照里
// 没有这名成员、请求没带成员，When 空壳一轮，Then 按引擎配置自己的值跑。
func TestRuntime_Run_GivenTheMemberOverrideDoesNotReachTheTurn_ThenTheProfileValuesRun(t *testing.T) {
	cases := []struct {
		name            string
		runtime         string
		member          func(string) (enginesnapshot.Member, bool)
		noMember        bool
		wantCLIModel    string
		wantEffort      string
		profileEffort   string
		profileCLIModel string
	}{
		{
			name: "the member's effective profile is another one", runtime: "codex",
			member:          memberOf("eng-other", syncwire.MemberOverride{Model: cliModelOverride("codex", "member-model"), ReasoningEffort: "high"}),
			profileCLIModel: "profile-model", profileEffort: "low", wantCLIModel: "profile-model", wantEffort: "low",
		},
		{
			name: "the CLI override was chosen for another runtime", runtime: "codex",
			member:          memberOf("eng-1", syncwire.MemberOverride{Model: cliModelOverride("claudecode", "member-model")}),
			profileCLIModel: "profile-model", wantCLIModel: "profile-model",
		},
		{
			name: "the runtime does not take an effort", runtime: "acp",
			member:        memberOf("eng-1", syncwire.MemberOverride{ReasoningEffort: "high"}),
			profileEffort: "low", wantEffort: "low",
		},
		{
			name: "the member is not in the snapshot", runtime: "codex",
			member:          func(string) (enginesnapshot.Member, bool) { return enginesnapshot.Member{}, false },
			profileCLIModel: "profile-model", profileEffort: "low", wantCLIModel: "profile-model", wantEffort: "low",
		},
		{
			name: "the request names no member", runtime: "codex", noMember: true,
			member:          memberOf("eng-1", syncwire.MemberOverride{Model: cliModelOverride("codex", "member-model"), ReasoningEffort: "high"}),
			profileCLIModel: "profile-model", profileEffort: "low", wantCLIModel: "profile-model", wantEffort: "low",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &fullRT{}
			_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile(tc.runtime, tc.profileCLIModel, tc.profileEffort), tc.member)

			runOneTurn(t, h, notif, stubRun(convID(int64(9440+i)), tc.runtime, func(r *agentrewire.RuntimeRunRequest) {
				if tc.noMember {
					r.AgentSyncId = ""
				}
			}), 1)

			require.Len(t, rt.runReqs, 1)
			req := rt.runReqs[0].req
			assert.Equal(t, tc.wantCLIModel, req.CLIModelChoiceValue())
			assert.Equal(t, tc.wantEffort, req.Backend.ReasoningEffort)
		})
	}

	t.Run("the provider override names another provider", func(t *testing.T) {
		rt := &fullRT{}
		_, notif, _, lookup, h := setupRuntimeTestWithMembers(t, rt, providerProfile(), memberOf("eng-1", syncwire.MemberOverride{
			Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk-other", ModelKey: "mk-member"},
		}))
		expectProviderModel(lookup, "mk-profile")

		runOneTurn(t, h, notif, stubRun(convID(9449), "codex", nil), 1)

		require.Len(t, rt.runReqs, 1)
		assert.Equal(t, "mk-profile", rt.runReqs[0].req.Backend.LLMModelKey)
	})

	// 规格「不适用的判定」末段：覆盖指向的固定模型被停用或删除时，这一轮回落到跟随 —— 不把
	// 失效的 key 交给这一轮去硬失败；力度覆盖与模型无关，照用。
	t.Run("the member's fixed model is gone from the provider's catalog", func(t *testing.T) {
		rt := &fullRT{}
		_, notif, _, lookup, h := setupRuntimeTestWithMembers(t, rt, providerProfile(), memberOf("eng-1", syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk", ModelKey: "mk-gone"},
			ReasoningEffort: "high",
		}))
		lookup.EXPECT().ResolveModel(gomock.Any(), "pk", "mk-gone").
			Return(handlers.EffectiveModel{}, errors.New(`model "mk-gone" not configured on provider "pk"`)).AnyTimes()
		expectProviderModel(lookup, "mk-profile")

		runOneTurn(t, h, notif, stubRun(convID(9459), "codex", nil), 1)

		require.Len(t, rt.runReqs, 1)
		req := rt.runReqs[0].req
		assert.Equal(t, "mk-profile", req.Backend.LLMModelKey)
		require.NotNil(t, req.Effective)
		assert.Equal(t, "mk-profile", req.Effective.ModelKey)
		assert.Equal(t, "high", req.Backend.ReasoningEffort)
	})
}

// Given 跟随成员的会话，When 新快照改了成员的覆盖，Then 下一轮就按新的覆盖跑。
func TestRuntime_Run_GivenTheSnapshotChangesTheMembersOverride_WhenTheNextTurnRuns_ThenTheNewOverrideApplies(t *testing.T) {
	rt := &fullRT{}
	effort := "high"
	_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile("codex", "", "low"),
		func(syncID string) (enginesnapshot.Member, bool) {
			return enginesnapshot.Member{
				EngineProfileSyncID: "eng-1", Override: syncwire.MemberOverride{ReasoningEffort: effort},
			}, syncID == memberAgentSyncID
		})
	conv := convID(9450)

	runOneTurn(t, h, notif, stubRun(conv, "codex", nil), 1)
	effort = "medium"
	runOneTurn(t, h, notif, stubRun(conv, "codex", nil), 2)

	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "high", rt.runReqs[0].req.Backend.ReasoningEffort)
	assert.Equal(t, "medium", rt.runReqs[1].req.Backend.ReasoningEffort)
}

// Given 桌面端交来的完整配置（桌面端已按「会话 > 成员 > 引擎配置」解析好），When 快照里同一
// 名成员带着覆盖，Then agentred 不再叠成员这一层。
func TestRuntime_Run_GivenAFullProfileFromTheDesktop_ThenTheSnapshotsMemberOverrideIsNotApplied(t *testing.T) {
	rt := &fullRT{}
	_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile("codex", "profile-model", "medium"),
		memberOf("eng-1", syncwire.MemberOverride{Model: cliModelOverride("codex", "member-model"), ReasoningEffort: "high"}))

	runOneTurn(t, h, notif, stubRun(convID(9460), "codex", func(r *agentrewire.RuntimeRunRequest) {
		r.EngineProfile = &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-1", Name: "standard", ReasoningEffort: "low"}
	}), 1)

	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	assert.Equal(t, "profile-model", req.CLIModelChoiceValue())
	assert.Equal(t, "low", req.Backend.ReasoningEffort)
}

// Given Pi 的一轮分三次走进 run，When 快照在三次之间改了成员的覆盖，Then 三次按第一次的
// 解析跑 —— 成员这一层随引擎配置一起缓存在这一轮上。
func TestRuntime_Run_GivenAPiTurn_WhenTheMembersOverrideChangesBetweenItsThreeCalls_ThenAllThreeUseOneResolution(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-member")
	effort := "high"
	_, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, cliProfile("piagent", "", "low"),
		func(syncID string) (enginesnapshot.Member, bool) {
			current := effort
			effort = "minimal"
			return enginesnapshot.Member{
				EngineProfileSyncID: "eng-1", Override: syncwire.MemberOverride{ReasoningEffort: current},
			}, syncID == memberAgentSyncID
		})
	params := stubRun(convID(9470), "piagent", func(r *agentrewire.RuntimeRunRequest) {
		r.PermissionMode = "generation-9470"
	})

	_, err := h.Run(context.Background(), params) // register
	require.NoError(t, err)
	ack, err := h.Run(context.Background(), params) // prepare
	require.NoError(t, err)
	require.Len(t, rt.requests, 1)
	assert.Equal(t, "high", rt.requests[0].Backend.ReasoningEffort)

	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(context.Background(), params) // start
	require.NoError(t, err)

	rt.prepared[0].finish()
	waitTurnDone(t, notif, 1)
}

// Given 一条跟随成员的会话，When 控制台的 goal 请求只带 {type} 与成员，Then goal 与 run 按
// 同一份解析跑（共用 CLI 会话池，两边不一致会让启动身份反复翻转）。
func TestRuntime_SetGoal_GivenAMemberProviderModelOverride_WhenTheGoalIsAStub_ThenItUsesTheMembersModel(t *testing.T) {
	rt := &fullRT{}
	_, _, _, lookup, h := setupRuntimeTestWithMembers(t, rt, providerProfile(), memberOf("eng-1", syncwire.MemberOverride{
		Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk", ModelKey: "mk-member"},
	}))
	expectProviderModel(lookup, "mk-member")
	objective := "ship"

	_, err := h.SetGoal(context.Background(), &agentrewire.RuntimeGoalRequest{
		ConversationId: convID(9480), Objective: &objective, AgentSyncId: memberAgentSyncID,
		EngineProfile: &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-1"},
	})
	require.NoError(t, err)
	require.Len(t, rt.setGoalCalls, 1)
	assert.Equal(t, "mk-member", rt.setGoalCalls[0].req.Backend.LLMModelKey)
}
