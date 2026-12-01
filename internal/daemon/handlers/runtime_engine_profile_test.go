package handlers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func engineConfigWithSandbox(sandbox string) syncwire.EngineProfileConfig {
	return syncwire.EngineProfileConfig{Sandbox: sandbox}
}

// setupRuntimeTestWithEngineProfiles 接上账号快照的两条解析路（当前快照 / 只给已钉住会话
// 的「最后已知副本」），并把会话行与供应商查询交回来供断言。
func setupRuntimeTestWithEngineProfiles(
	t *testing.T,
	rt agentruntime.Runtime,
	resolve func(string) (enginesnapshot.Profile, bool),
	resolvePinned func(string) (enginesnapshot.Profile, bool),
) (context.Context, *recordingOutbound, *recordingSessions, *mock_handlers.MockGatewayPort, *mock_handlers.MockLLMProviderLookupPort, *handlers.RuntimeHandlers) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor:                   func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID:       resolve,
		PinnedEngineProfileForSyncID: resolvePinned,
	})
	return context.Background(), notif, sess, gw, lookup, h
}

// waitTurnDone 等到这一轮真的收尾（会话行落回 idle）：fanout 先落行、再发终态帧。
func waitTurnDone(t *testing.T, notif *recordingOutbound, done int) {
	t.Helper()
	notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
		count := 0
		for _, f := range frames {
			if f.method == "runtime.runResultDone" {
				count++
			}
		}
		return count >= done
	}, func() string { return "turn completion frames" })
}

// pinSession 造一条「已经钉住某份引擎配置」的会话行（第一轮跑过之后的样子）。
func pinSession(t *testing.T, sess *recordingSessions, conversationID, syncID string) {
	t.Helper()
	require.NoError(t, sess.Start(context.Background(), handlers.SessionRecord{
		PeerFingerprint: "", PeerSessionID: conversationID,
		LifecycleState: "idle", EngineProfileSyncID: syncID,
	}))
}

// Given 一份只有 type 与 sync_id 的空壳引擎配置，以及桌面端交来的完整配置（名称是实体校验
// 保证的，设置全是默认值也仍是完整配置），When 判断它是否自带设置，
// Then 只看名称：有名称就是完整配置，没有就是空壳 —— 不看调用方，也不看设置是不是默认值。
func TestEngineProfileCarriesSettings_GivenStubAndFullProfiles_ThenOnlyABareStubCarriesNothing(t *testing.T) {
	assert.False(t, handlers.EngineProfileCarriesSettings(nil))
	assert.False(t, handlers.EngineProfileCarriesSettings(&engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:   "codex",
			SyncID: "eng-1",
		},
	}),
		"a stub is nothing but type and sync_id")
	assert.True(t, handlers.EngineProfileCarriesSettings(&engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:   "codex",
			SyncID: "eng-1",
			Name:   "codex",
		},
	}),
		"a full profile always has a name, so an all-defaults full profile is never a stub")
	assert.False(t, handlers.EngineProfileCarriesSettings(&engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: "codex",
			Name: "  ",
		},
	}))
	assert.False(t, handlers.EngineProfileCarriesSettings(&engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:            "codex",
			Sandbox:         "danger-full-access",
			ReasoningEffort: "high",
			EnvJSON:         `{"A":"b"}`,
		},
	}), "without a name it is not a full profile, whatever settings it carries")
}

// Given 一条会话的第一轮点名了账号快照里的引擎配置（sandbox=read-only），
// When  控制台只带 {type} 续聊同一条会话，
// Then  backend 收到的那一轮仍是这份配置的 sandbox —— 不是空（空 = Codex 自己的
// workspace-write 默认，一份只读会话会因此放宽权限）。
func TestRuntime_Run_GivenASessionPinnedToAProfile_WhenContinuingWithATypeOnlyShell_ThenRunsWithThePinnedSettings(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, _, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
	conv := convID(8801)

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId:      conv,
		EngineProfile:       &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
		EngineProfileSyncId: "eng-readonly",
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)

	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex"},
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 2)

	require.Len(t, rt.runReqs, 2)
	require.NotNil(t, rt.runReqs[0].req.Backend)
	assert.Equal(t, "read-only", rt.runReqs[0].req.Backend.Sandbox, "the first turn names the profile")
	require.NotNil(t, rt.runReqs[1].req.Backend)
	assert.Equal(t, "read-only", rt.runReqs[1].req.Backend.Sandbox,
		"continuing with only {type} must run with the profile the session was started with, not with defaults")
}

func readOnlyCodex(syncID string) (enginesnapshot.Profile, bool) {
	return enginesnapshot.Profile{
		Type: "codex", Name: "read only codex",
		EngineProfileConfig: engineConfigWithSandbox("read-only"),
	}, syncID == "eng-readonly"
}

// Given 控制台与 agrctl 各自的新会话派发形状（{type, sync_id} / {type}，外加
// engine_profile_sync_id），When 第一轮执行，Then 按快照里那份配置跑，并把配置的同步
// 身份钉在这条会话上 —— 之后只带 {type} 的续聊才找得回它。
func TestRuntime_Run_GivenAnAccountDispatchNamingAProfile_WhenItIsTheFirstTurn_ThenRunsWithItAndPinsIt(t *testing.T) {
	cases := []struct {
		name  string
		shape *agentrewire.EngineProfile
		pinID string
	}{
		{name: "console {type, sync_id}", shape: &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"}, pinID: "eng-readonly"},
		{name: "agrctl {type} plus engine_profile_sync_id", shape: &agentrewire.EngineProfile{Type: "codex"}, pinID: "eng-readonly"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &fullRT{}
			ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
			conv := convID(int64(8810 + i))

			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
				ConversationId:      conv,
				EngineProfile:       tc.shape,
				EngineProfileSyncId: tc.pinID,
			})
			require.NoError(t, err)
			waitTurnDone(t, notif, 1)

			require.Len(t, rt.runReqs, 1)
			require.NotNil(t, rt.runReqs[0].req.Backend)
			assert.Equal(t, "read-only", rt.runReqs[0].req.Backend.Sandbox)
			started := sess.started()
			require.Len(t, started, 1)
			assert.Equal(t, "eng-readonly", started[0].EngineProfileSyncID,
				"the profile's sync id is pinned on the session row (settings themselves never are)")
		})
	}
}

// Given 一条已钉住的会话，When 控制台的 compact 只带 {type} 走进来，
// Then 它同样按钉住的配置跑（compact 是 run 的一种，不是第二条路）。
func TestRuntime_Run_GivenAPinnedSession_WhenCompactingWithATypeOnlyShell_ThenKeepsThePinnedSettings(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
	conv := convID(8820)
	pinSession(t, sess, conv, "eng-readonly")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv, Compact: true,
		EngineProfile: &agentrewire.EngineProfile{Type: "codex"},
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	require.Len(t, rt.runReqs, 1)
	require.NotNil(t, rt.runReqs[0].req.Backend)
	assert.True(t, rt.runReqs[0].req.Compact)
	assert.Equal(t, "read-only", rt.runReqs[0].req.Backend.Sandbox)
}

// Given 钉住的配置在账号里被改了，When 下一轮只带 {type} 继续，
// Then 按改后的设置跑（钉住的是身份，不是那一刻的快照）。
func TestRuntime_Run_GivenThePinnedProfileIsEdited_WhenTheNextTurnRuns_ThenTheNewSettingsApply(t *testing.T) {
	rt := &fullRT{}
	sandbox := "read-only"
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, func(syncID string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{Type: "codex", EngineProfileConfig: engineConfigWithSandbox(sandbox)}, syncID == "eng-x"
	}, nil)
	conv := convID(8830)
	pinSession(t, sess, conv, "eng-x")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conv, EngineProfile: &agentrewire.EngineProfile{Type: "codex"}})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)

	sandbox = "workspace-write"
	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conv, EngineProfile: &agentrewire.EngineProfile{Type: "codex"}})
	require.NoError(t, err)
	waitTurnDone(t, notif, 2)

	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "read-only", rt.runReqs[0].req.Backend.Sandbox)
	assert.Equal(t, "workspace-write", rt.runReqs[1].req.Backend.Sandbox)
}

// Given 钉住的配置已从账号里删掉（快照里没有它），When 这条已钉住的会话继续，
// Then 按内存里最后那份设置跑 —— 删配置不该把一条在跑的会话改成默认设置。
func TestRuntime_Run_GivenThePinnedProfileWasDeleted_WhenTheSessionContinues_ThenTheLastKnownCopyRuns(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false },
		func(syncID string) (enginesnapshot.Profile, bool) {
			return enginesnapshot.Profile{Type: "codex", EngineProfileConfig: engineConfigWithSandbox("read-only")}, syncID == "eng-x"
		})
	conv := convID(8840)
	pinSession(t, sess, conv, "eng-x")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conv, EngineProfile: &agentrewire.EngineProfile{Type: "codex"}})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "read-only", rt.runReqs[0].req.Backend.Sandbox)
}

// Given 钉住的配置已删、而 daemon 也重启过（内存里没有最后副本），When 这条会话继续，
// Then 拒绝这一轮（不按默认设置跑）—— 这是「重启后不再按旧设置跑」的边界。
func TestRuntime_Run_GivenThePinnedProfileWasDeletedAndTheDaemonRestarted_WhenTheSessionContinues_ThenRefused(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false },
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false })
	conv := convID(8850)
	pinSession(t, sess, conv, "eng-x")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conv, EngineProfile: &agentrewire.EngineProfile{Type: "codex"}})
	require.Error(t, err)
	assert.ErrorIs(t, err, remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.runReqs, "a refused turn never starts a CLI")
	assert.Len(t, sess.started(), 1, "the existing row is untouched; no new row is written")
}

// Given 还没有第一份账号快照，When 一条新会话的空壳派发走进来，
// Then 拒绝（不按默认设置开一轮）。
func TestRuntime_Run_GivenNoSnapshotYet_WhenANewSessionIsDispatchedAsAStub_ThenRefusedWithoutSideEffects(t *testing.T) {
	rt := &fullRT{}
	runLeases := &recordingRunLeases{}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor:             func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false },
		RunLeases:              runLeases,
	})
	conv := convID(8860)

	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
		ProviderLeases: []*agentrewire.ProviderLease{{ProviderKey: "pk", ApiKey: "k", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.runReqs, "no CLI process")
	assert.Empty(t, sess.started(), "no session row")
	runLeases.mu.Lock()
	attached := len(runLeases.attached)
	runLeases.mu.Unlock()
	assert.Zero(t, attached, "attached leases are not kept")
	assert.Empty(t, notif.snapshot(), "no turn started notification")
}

// Given 会话钉住的是 A，When 请求点名了 B（一条会话从不换配置），
// Then 以参数错误拒绝，而不是按 B 跑。
func TestRuntime_Run_GivenTheRequestNamesADifferentProfileThanTheSession_ThenRefusedAsInvalidParams(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
	conv := convID(8870)
	pinSession(t, sess, conv, "eng-readonly")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-other"},
	})
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)
	assert.Empty(t, rt.runReqs)
}

// Given 请求点名的配置是另一种运行时，When 执行，Then 拒绝（类型不对说明点错了配置）。
func TestRuntime_Run_GivenTheResolvedProfileIsAnotherRuntime_ThenRefused(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, func(syncID string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{Type: "claudecode", Name: "claude"}, syncID == "eng-claude"
	}, nil)
	conv := convID(8880)

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-claude"},
	})
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)
	assert.Empty(t, rt.runReqs)
	assert.Empty(t, sess.started())
}

// Given 会话行读不出来，When 一条点名了可解析配置的空壳续聊走进来，
// Then 拒绝这一轮 —— 读失败不能当成「没钉住」然后按请求上的配置跑。
func TestRuntime_Run_GivenTheSessionRowCannotBeRead_WhenContinuing_ThenRefusedNotTreatedAsUnpinned(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
	conv := convID(8890)
	pinSession(t, sess, conv, "eng-readonly")
	sess.mu.Lock()
	sess.findErr = errors.New("database is locked")
	sess.mu.Unlock()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
	})
	assert.ErrorIs(t, err, rpcerror.ErrInternal, "a database failure must not be reported as a missing engine profile")
	assert.NotContains(t, err.Error(), "database is locked")
	assert.Empty(t, rt.runReqs, "a session whose pin cannot be read must not run on the request's own profile")
}

// Given 一条会话由桌面端的完整配置起头（带名称与同步身份），When 控制台之后只带 {type}
// 续聊，Then 会话仍按那份配置跑 —— 发起方是谁不参与判断，钉在行上的身份说了算。
func TestRuntime_Run_GivenADesktopStartedTheSession_WhenTheConsoleContinuesIt_ThenThePinnedProfileGoverns(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
	conv := convID(8900)

	desktopProfile := &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly", Name: "read only codex"}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conv, EngineProfile: desktopProfile})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	require.Len(t, sess.started(), 1)
	assert.Equal(t, "eng-readonly", sess.started()[0].EngineProfileSyncID)

	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conv, EngineProfile: &agentrewire.EngineProfile{Type: "codex"}})
	require.NoError(t, err)
	waitTurnDone(t, notif, 2)
	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "read-only", rt.runReqs[1].req.Backend.Sandbox)
}

// Given 一台没有登录账号的 agentred（没有快照），When 桌面端交来一份设置全是默认值的完整
// 配置，Then 照旧按它跑（不加任何拒绝）—— 名称是「完整配置」的证据，默认值不是空壳。
func TestRuntime_Run_GivenAFullProfileWithOnlyDefaults_WhenTheDaemonIsLoggedOut_ThenRunsUnchanged(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false },
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false })
	conv := convID(8910)

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-desktop", Name: "codex"},
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	require.Len(t, rt.runReqs, 1)
	assert.Empty(t, rt.runReqs[0].req.Backend.Sandbox, "a full profile runs exactly as it was sent")
	require.Len(t, sess.started(), 1)
	assert.Equal(t, "eng-desktop", sess.started()[0].EngineProfileSyncID)
}

// Given Pi 的一轮分三次走进 run（register / prepare / start），When 快照在这三次之间把
// 点名的那份配置删掉，Then 三次都按第一次解出的那份跑 —— 半途换配置会让这一轮前后不一致。
func TestRuntime_Run_GivenAPiTurn_WhenTheSnapshotRemovesTheProfileBetweenItsThreeCalls_ThenAllThreeUseOneResolution(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-pinned")
	calls := 0
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(syncID string) (enginesnapshot.Profile, bool) {
			calls++
			if calls > 1 {
				return enginesnapshot.Profile{}, false
			}
			return enginesnapshot.Profile{Type: "piagent", EngineProfileConfig: engineConfigWithSandbox("read-only")}, syncID == "eng-pi"
		}, nil)
	conv := convID(8920)
	params := &agentrewire.RuntimeRunRequest{
		ConversationId:      conv,
		EngineProfile:       &agentrewire.EngineProfile{Type: "piagent", SyncId: "eng-pi"},
		EngineProfileSyncId: "eng-pi",
		PermissionMode:      "generation-8920",
	}

	_, err := h.Run(ctx, params) // register
	require.NoError(t, err)
	ack, err := h.Run(ctx, params) // prepare
	require.NoError(t, err)
	require.Len(t, rt.requests, 1)
	require.NotNil(t, rt.requests[0].Backend)
	assert.Equal(t, "read-only", rt.requests[0].Backend.Sandbox,
		"the prepared generation must run with the profile the turn resolved first")

	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params) // start
	require.NoError(t, err)
	require.Len(t, sess.started(), 1)
	assert.Equal(t, "eng-pi", sess.started()[0].EngineProfileSyncID)

	rt.prepared[0].finish()
	waitTurnDone(t, notif, 1)
}

// Given 一条已钉住的会话，When goal 请求只带 {type}，Then goal 用的后端与供应商同样来自
// 钉住的那份配置（goal 与 run 共用同一个解析器）。
func TestRuntime_SetGoal_GivenAPinnedSession_WhenTheGoalRequestIsATypeOnlyShell_ThenTheProfileGoverns(t *testing.T) {
	rt := &fullRT{}
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: func(syncID string) (enginesnapshot.Profile, bool) {
			return enginesnapshot.Profile{
				Type: "codex", ProviderKey: "pk", ModelKey: "mk",
				EngineProfileConfig: engineConfigWithSandbox("read-only"),
			}, syncID == "eng-goal"
		},
	})
	conv := convID(8930)
	pinSession(t, sess, conv, "eng-goal")
	lookup.EXPECT().FindByKey(gomock.Any(), "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeOpenAIResponse), Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(gomock.Any(), "pk", "mk").Return(handlers.EffectiveModel{ModelKey: "mk", ModelID: "gpt-5"}, nil)
	gw.EXPECT().URL().Return("")
	objective := "ship"

	_, err := h.SetGoal(context.Background(), &agentrewire.RuntimeGoalRequest{
		ConversationId: conv, Objective: &objective,
		EngineProfile: &agentrewire.EngineProfile{Type: "codex"},
	})
	require.NoError(t, err)
	require.Len(t, rt.setGoalCalls, 1)
	req := rt.setGoalCalls[0].req
	require.NotNil(t, req.Backend)
	assert.Equal(t, "read-only", req.Backend.Sandbox)
	assert.Equal(t, "pk", req.Backend.LLMProviderKey)
	require.NotNil(t, req.Provider)
}

// Given 一份解不出来的空壳 goal 请求，When SetGoal，Then 拒绝且不触达 runtime。
func TestRuntime_SetGoal_GivenAnUnresolvableShell_ThenRefusedWithoutReachingTheRuntime(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false }, nil)
	conv := convID(8940)
	pinSession(t, sess, conv, "eng-gone")
	objective := "ship"

	_, err := h.SetGoal(ctx, &agentrewire.RuntimeGoalRequest{
		ConversationId: conv, Objective: &objective,
		EngineProfile: &agentrewire.EngineProfile{Type: "codex"},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.setGoalCalls)
}

// Given 一份配置已从账号里删掉（只剩内存里的最后副本），When 一条**新**会话的空壳派发
// 点名它，Then 拒绝 —— 最后副本只服务已经钉住它的会话，新会话不能选一份已删的配置。
func TestRuntime_Run_GivenANewSession_WhenItNamesADeletedProfile_ThenNotOfferedTheLastCopy(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false },
		func(syncID string) (enginesnapshot.Profile, bool) {
			return enginesnapshot.Profile{Type: "codex", EngineProfileConfig: engineConfigWithSandbox("read-only")}, syncID == "eng-deleted"
		})
	conv := convID(8950)

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-deleted"},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.runReqs)
	assert.Empty(t, sess.started(), "no session row is created for a refused turn")
}

// Given 一次被拒的一轮，When 记日志，Then 只记一次、只带会话 / 配置同步 ID 与短原因词，
// 绝不带配置里的环境变量（可能含凭据）。
func TestRuntime_Run_GivenARefusedTurn_ThenLogsOnceWithoutTheProfilesSettings(t *testing.T) {
	logs := captureRuntimeLogs(t)
	rt := &fullRT{}
	ctx, _, _, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, func(syncID string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{
			Type: "claudecode", Name: "claude",
			EnvJSON: `{"SOME_TOKEN":"sk-must-not-be-logged"}`,
		}, syncID == "eng-claude"
	}, nil)

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId:      convID(8960),
		EngineProfile:       &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-claude"},
		EngineProfileSyncId: "eng-claude",
	})
	require.Error(t, err)

	out := logs.String()
	assert.Equal(t, 1, strings.Count(out, "refused the turn"), "a refusal is logged once")
	assert.Contains(t, out, convID(8960))
	assert.Contains(t, out, "eng-claude")
	assert.Contains(t, out, "type-mismatch")
	assert.NotContains(t, out, "sk-must-not-be-logged")
}

// 会话级思考力度是 run 的参数，不是配置里的设置：agrctl 与控制台续聊都会带上它。带了它的
// 空壳仍是空壳 —— 不然只要设过力度，一份只读会话就按默认沙盒跑了。
func TestRuntime_Run_GivenASessionEffort_WhenContinuingWithAStub_ThenThePinnedSettingsStillGovern(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, readOnlyCodex, nil)
	conv := convID(8970)
	pinSession(t, sess, conv, "eng-readonly")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv, EngineProfile: &agentrewire.EngineProfile{Type: "codex"}, ReasoningEffort: "high",
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "read-only", rt.runReqs[0].req.Backend.Sandbox)
	assert.Equal(t, "high", rt.runReqs[0].req.Backend.ReasoningEffort)
}

// 没有名称就不是完整配置：里面夹带的设置一律不算，照样按会话钉住的那份跑。
func TestRuntime_Run_GivenANamelessProfileWithSettings_ThenThePinnedProfileReplacesAllOfThem(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, func(syncID string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{
			Type: "codex", Name: "read only codex", EnvJSON: `{"FROM":"profile"}`,
			EngineProfileConfig: engineConfigWithSandbox("read-only"),
		}, syncID == "eng-readonly"
	}, nil)
	conv := convID(8971)
	pinSession(t, sess, conv, "eng-readonly")

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile: &agentrewire.EngineProfile{
			Type: "codex", Sandbox: "danger-full-access", Approval: "never",
			EnvJson: `{"FROM":"request"}`, LlmProviderKey: "pk-request", LlmModelKey: "mk-request", ReasoningEffort: "low",
		},
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	require.Len(t, rt.runReqs, 1)
	be := rt.runReqs[0].req.Backend
	assert.Equal(t, "read-only", be.Sandbox)
	assert.Empty(t, be.Approval)
	assert.Equal(t, `{"FROM":"profile"}`, be.EnvJSON)
	assert.Empty(t, be.LLMProviderKey, "这份配置走 CLI 自身登录，不能换成请求里夹带的供应商")
	assert.Empty(t, be.LLMModelKey)
	assert.Empty(t, be.ReasoningEffort)
}

// 完整配置用不着会话行，读不出来也照旧按它跑。
func TestRuntime_Run_GivenAFullProfile_WhenTheSessionRowCannotBeRead_ThenItStillRuns(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, sess, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt, nil, nil)
	sess.mu.Lock()
	sess.findErr = errors.New("database is locked")
	sess.mu.Unlock()

	// lifecycleRunning 读不出来时按「没在跑」，这里只看配置那一步。
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		ConversationId: convID(8972), EngineProfile: &agentrewire.EngineProfile{Type: "codex", Name: "codex"},
	})
	require.NoError(t, err)
	waitTurnDone(t, notif, 1)
	assert.Len(t, rt.runReqs, 1)
}

// 请求没点名原来的发起端时，别的对端名下的会话在这里看不到，但它不是一条新会话：不能按
// 请求点名的配置跑下去，也不能说出它钉的是什么。
func TestRuntime_Run_GivenAnotherPeersConversation_WhenAStubNamesAProfile_ThenRefused(t *testing.T) {
	rt := &fullRT{}
	sess := newRecordingSessions()
	notif := newRecordingOutbound()
	conv := convID(8973)
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor:             func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: readOnlyCodex,
		ConversationExists:     func(_ context.Context, id string) (bool, error) { return id == conv, nil },
	})

	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: conv,
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
	})
	assert.ErrorIs(t, err, remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.runReqs)
	assert.Empty(t, sess.started())
}

// 查不出这条会话在不在别的对端名下，同样是内部错误：不能当成新会话跑下去。
func TestRuntime_Run_GivenTheConversationCheckFails_ThenTheStubTurnFails(t *testing.T) {
	rt := &fullRT{}
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: newRecordingOutbound().notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor:             func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: readOnlyCodex,
		ConversationExists:     func(context.Context, string) (bool, error) { return false, errors.New("database is locked") },
	})

	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: convID(8975),
		EngineProfile:  &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
	})
	assert.ErrorIs(t, err, rpcerror.ErrInternal)
	assert.Empty(t, rt.runReqs)
}

// Pi 的登记是完整配置、准备却只带类型：不能拿登记时「照请求跑」的结论放行空壳。
func TestRuntime_Run_GivenAPiGenerationRegisteredWithAFullProfile_WhenPreparedWithAStub_ThenRefused(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-mixed")
	ctx, _, _, _, _, h := setupRuntimeTestWithEngineProfiles(t, rt,
		func(string) (enginesnapshot.Profile, bool) { return enginesnapshot.Profile{}, false }, nil)
	params := &agentrewire.RuntimeRunRequest{
		ConversationId: convID(8974), PermissionMode: "generation-8974",
		EngineProfile: &agentrewire.EngineProfile{Type: "piagent", Name: "pi"},
	}
	_, err := h.Run(ctx, params)
	require.NoError(t, err)

	params.EngineProfile = &agentrewire.EngineProfile{Type: "piagent"}
	_, err = h.Run(ctx, params)
	assert.ErrorIs(t, err, remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.requests, "空壳不能按默认设置准备")
}
