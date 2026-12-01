package agent_backend_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// registerConfigChangeSpy 装配 config:changed 的替身 emitter（各服务包各留一份，见
// llm_provider_svc 同名 helper）。它断言的规则是：本机写完这几类资源之后喊一声，
// 失败的、回滚的写入一声不吭。
func registerConfigChangeSpy(t *testing.T) *[][]string {
	t.Helper()
	got := &[][]string{}
	sync_svc.SetConfigChangeEmitter(func(kinds []string) {
		*got = append(*got, kinds)
	})
	t.Cleanup(func() { sync_svc.SetConfigChangeEmitter(nil) })
	return got
}

func TestEngineProfileSvc_Create_EmitsConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)
	m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			p.ID = 1
			return nil
		})

	_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: "codex"})

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got)
}

func TestEngineProfileSvc_Create_GivenRepoFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)
	m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("db down"))

	_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: "codex"})

	assert.Error(t, err)
	assert.Empty(t, *got)
}

func TestEngineProfileSvc_CreateOpenClaw_EmitsConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.secrets = keychain.NewMemory()
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
	m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			p.ID, p.SyncID = 31, "sync-openclaw-31"
			return nil
		})

	_, err := svc.CreateOpenClaw(ctx, openClawProfileCreateRequest(), "token")

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got)
}

// token 写不进 keychain 时新建被撤回，界面不该看到一份只在库里存在过的配置。
func TestEngineProfileSvc_CreateOpenClaw_GivenTokenSaveFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.secrets = &failingOpenClawKeychain{setErr: errors.New("keychain locked")}
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
	m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			p.ID, p.SyncID = 32, "sync-openclaw-32"
			return nil
		})
	m.profiles.EXPECT().Delete(gomock.Any(), int64(32)).Return(nil)

	_, err := svc.CreateOpenClaw(ctx, openClawProfileCreateRequest(), "token")

	require.ErrorContains(t, err, "keychain locked")
	assert.Empty(t, *got)
}

// 撤回本身也失败时行留在库里，但这一笔仍然以错误结束：不发通知，界面按失败处理。
func TestEngineProfileSvc_CreateOpenClaw_GivenTokenSaveAndRollbackFail_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.secrets = &failingOpenClawKeychain{setErr: errors.New("keychain locked")}
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
	m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			p.ID, p.SyncID = 33, "sync-openclaw-33"
			return nil
		})
	m.profiles.EXPECT().Delete(gomock.Any(), int64(33)).Return(errors.New("db down"))

	_, err := svc.CreateOpenClaw(ctx, openClawProfileCreateRequest(), "token")

	require.Error(t, err)
	assert.Empty(t, *got)
}

func TestEngineProfileSvc_Update_EmitsConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(3)).Return(activeProfile(3, "codex", true), nil)
	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.Update(ctx, &UpdateEngineProfileRequest{ID: 3, Name: "Codex 快"})

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got)
}

func TestEngineProfileSvc_Update_GivenRepoFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(3)).Return(activeProfile(3, "codex", true), nil)
	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("db down"))

	_, err := svc.Update(ctx, &UpdateEngineProfileRequest{ID: 3, Name: "Codex 快"})

	assert.Error(t, err)
	assert.Empty(t, *got)
}

func TestEngineProfileSvc_UpdateOpenClaw_EmitsConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.secrets = keychain.NewMemory()
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(34)).Return(savedOpenClawProfile(34), nil)
	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.UpdateOpenClaw(ctx, openClawProfileUpdateRequest(34), "", false)

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got)
}

func TestEngineProfileSvc_UpdateOpenClaw_GivenTokenSaveFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.secrets = &failingOpenClawKeychain{setErr: errors.New("keychain locked")}
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(34)).Return(savedOpenClawProfile(34), nil)
	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	_, err := svc.UpdateOpenClaw(ctx, openClawProfileUpdateRequest(34), "new", false)

	require.ErrorContains(t, err, "keychain locked")
	assert.Empty(t, *got)
}

// 回滚也失败时行留着新设置，但这一笔以错误结束：同样不发通知。
func TestEngineProfileSvc_UpdateOpenClaw_GivenTokenSaveAndRollbackFail_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.secrets = &failingOpenClawKeychain{setErr: errors.New("keychain locked")}
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(34)).Return(savedOpenClawProfile(34), nil)
	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("db down"))

	_, err := svc.UpdateOpenClaw(ctx, openClawProfileUpdateRequest(34), "new", false)

	require.Error(t, err)
	assert.Empty(t, *got)
}

func TestEngineProfileSvc_Delete_GivenReferences_EmitsConfigChangedForEveryChangedKind(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(4)).Return(activeProfile(4, "codex", false), nil)
	m.agents.EXPECT().ListByEngineProfile(gomock.Any(), int64(4)).
		Return([]*agent_entity.Agent{{ID: 11}}, nil)
	m.depts.EXPECT().ListByDefaultEngineProfile(gomock.Any(), int64(4)).
		Return([]*department_entity.Department{{ID: 7}}, nil)
	m.agents.EXPECT().ClearEngineProfile(gomock.Any(), int64(4)).Return(nil)
	m.depts.EXPECT().ClearDefaultEngineProfile(gomock.Any(), int64(4)).Return(nil)
	m.profiles.EXPECT().Delete(gomock.Any(), int64(4)).Return(nil)

	_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 4})

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile, syncwire.KindAgent, syncwire.KindDepartment}}, *got,
		"一次删除只发一次，按真正变了的类型带上成员与部门")
}

func TestEngineProfileSvc_Delete_GivenNoReferences_EmitsOnlyEngineProfile(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(4)).Return(activeProfile(4, "codex", false), nil)
	m.agents.EXPECT().ListByEngineProfile(gomock.Any(), int64(4)).Return(nil, nil)
	m.depts.EXPECT().ListByDefaultEngineProfile(gomock.Any(), int64(4)).Return(nil, nil)
	m.agents.EXPECT().ClearEngineProfile(gomock.Any(), int64(4)).Return(nil)
	m.depts.EXPECT().ClearDefaultEngineProfile(gomock.Any(), int64(4)).Return(nil)
	m.profiles.EXPECT().Delete(gomock.Any(), int64(4)).Return(nil)

	_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 4})

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got,
		"没有成员 / 部门被改动时不带那两类")
}

func TestEngineProfileSvc_Delete_GivenTxFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(4)).Return(activeProfile(4, "codex", false), nil)
	m.agents.EXPECT().ListByEngineProfile(gomock.Any(), int64(4)).
		Return([]*agent_entity.Agent{{ID: 11}}, nil)
	m.depts.EXPECT().ListByDefaultEngineProfile(gomock.Any(), int64(4)).Return(nil, nil)
	m.agents.EXPECT().ClearEngineProfile(gomock.Any(), int64(4)).Return(errors.New("db down"))

	_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 4})

	assert.Error(t, err)
	assert.Empty(t, *got)
}

func TestEngineProfileSvc_Delete_GivenAccountDefault_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(1)).Return(activeProfile(1, "claudecode", true), nil)

	_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 1})

	assert.Error(t, err)
	assert.Empty(t, *got)
}

func TestEngineProfileSvc_SetAccountDefault_EmitsConfigChangedOnce(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(4)).Return(activeProfile(4, "codex", false), nil)
	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "claudecode", true), nil)
	m.profiles.EXPECT().SetAccountDefault(gomock.Any(), int64(4)).Return(nil)

	_, err := svc.SetAccountDefault(ctx, &SetAccountDefaultEngineProfileRequest{ID: 4})

	require.NoError(t, err)
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got,
		"默认标记在两次上行里挪动，界面只刷一次")
}

func TestEngineProfileSvc_SetAccountDefault_GivenRepoFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Find(gomock.Any(), int64(4)).Return(activeProfile(4, "codex", false), nil)
	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)
	m.profiles.EXPECT().SetAccountDefault(gomock.Any(), int64(4)).Return(errors.New("db down"))

	_, err := svc.SetAccountDefault(ctx, &SetAccountDefaultEngineProfileRequest{ID: 4})

	assert.Error(t, err)
	assert.Empty(t, *got)
}

func hermesProfileWithIdentity() *engine_profile_entity.EngineProfile {
	p := activeProfile(9, string(engine_profile_entity.TypeHermes), false)
	p.HermesAuthProvider = "basic"
	p.HermesUserID = "user-7"
	return p
}

func TestAgentBackendSvc_ClearHermesIdentity_EmitsConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.now = func() int64 { return 1700000000000 }
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	require.NoError(t, svc.backends.clearHermesIdentity(ctx, hermesProfileWithIdentity()))
	assert.Equal(t, [][]string{{syncwire.KindEngineProfile}}, *got)
}

func TestAgentBackendSvc_ClearHermesIdentity_GivenNothingToClear_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, _, svc := setupEngineProfileTest(t)
	got := registerConfigChangeSpy(t)

	require.NoError(t, svc.backends.clearHermesIdentity(ctx, activeProfile(9, string(engine_profile_entity.TypeHermes), false)))
	assert.Empty(t, *got, "没有可清的登录时什么都没写，也就不发通知")
}

func TestAgentBackendSvc_ClearHermesIdentity_GivenRepoFails_DoesNotEmitConfigChanged(t *testing.T) {
	ctx, m, svc := setupEngineProfileTest(t)
	svc.backends.now = func() int64 { return 1700000000000 }
	got := registerConfigChangeSpy(t)

	m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("db down"))

	err := svc.backends.clearHermesIdentity(ctx, hermesProfileWithIdentity())
	assert.Error(t, err)
	assert.Empty(t, *got)
}
