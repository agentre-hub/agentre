package data_svc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/data_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type engineMocks struct {
	profiles *mock_engine_profile_repo.MockEngineProfileRepo
	prefs    *mock_device_pref_repo.MockDevicePrefRepo
	paths    *mock_device_pref_repo.MockCLIPathRepo
}

func setupEngineMocks(t *testing.T) *engineMocks {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	e := &engineMocks{
		profiles: mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl),
		prefs:    mock_device_pref_repo.NewMockDevicePrefRepo(ctrl),
		paths:    mock_device_pref_repo.NewMockCLIPathRepo(ctrl),
	}
	engine_profile_repo.RegisterEngineProfile(e.profiles)
	device_pref_repo.RegisterDevicePref(e.prefs)
	device_pref_repo.RegisterCLIPath(e.paths)
	return e
}

func TestExport_EngineProfiles_CarryConfigAndDefaultMarkButNoDeviceOrCLIPath(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	e.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{{
		ID: 3, Type: "codex", Name: "Codex 主力", LLMProviderKey: "openai-main", LLMModelKey: "gpt",
		EnvJSON: `{"K":"V"}`, ReasoningEffort: "high", Sandbox: "workspace-write", IsAccountDefault: true,
	}}, nil)

	Convey("engine-profiles scope", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeEngineProfiles)}})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.EngineProfiles, ShouldHaveLength, 1)
		p := b.Items.EngineProfiles[0]
		So(p.ExportKey, ShouldNotBeEmpty)
		So(p.Type, ShouldEqual, "codex")
		So(p.LLMProviderKey, ShouldEqual, "openai-main")
		So(p.Config.Sandbox, ShouldEqual, "workspace-write")
		So(p.AccountDefault, ShouldBeTrue)
		So(res.Summary[string(data_svc.ScopeEngineProfiles)], ShouldEqual, 1)
		So(string(res.JSON), ShouldNotContainSubstring, "cliPath")
		So(string(res.JSON), ShouldNotContainSubstring, "deviceId")
	})
}

func TestExport_Organization_CarriesEngineRefsThroughSharedExportKeys(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	e.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{
		{ID: 3, Type: "codex", Name: "Codex"},
	}, nil)
	m.depts.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		{ID: 10, Name: "Eng", DefaultEngineProfileID: 3},
	}, nil)
	m.agents.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{{
		ID: 20, Name: "Lead", DepartmentID: 10, EngineProfileID: 3,
		ExecConstraintJSON: `{"mode":"labels","labels":["gpu"]}`,
		SkillGrantsRuntime: "codex", SkillGrantsJSON: `[{"id":"s"}]`,
	}}, nil)

	Convey("organization + engine-profiles 共用同一份 exportKey", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{
			Scopes: []string{string(data_svc.ScopeOrganization), string(data_svc.ScopeEngineProfiles)}})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		key := b.Items.EngineProfiles[0].ExportKey
		So(b.Items.Departments[0].DefaultEngineKey, ShouldEqual, key)
		a := b.Items.Agents[0]
		So(a.EngineKey, ShouldEqual, key)
		So(a.ExecConstraint, ShouldResemble, &data_svc.BundleExecConstraint{Mode: "labels", Labels: []string{"gpu"}})
		So(a.SkillGrantsRuntime, ShouldEqual, "codex")
		So(a.SkillGrantsJSON, ShouldEqual, `[{"id":"s"}]`)
	})
}

func TestExport_LLMProviders_CarryReachOnlyWhenRestricted(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{
		{ID: 1, ProviderKey: "local", ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:dev-a"]`},
		{ID: 2, ProviderKey: "cloud", ReachMode: llm_provider_entity.ReachAny},
	}, nil)
	m.providers.EXPECT().ListModels(gomock.Any(), gomock.Any()).Return(nil, nil).Times(2)

	Convey("供应商可达范围", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeLLMProviders)}})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.LLMProviders[0].Reach, ShouldResemble, &data_svc.BundleReach{Mode: "devices", Devices: []string{"sha256:dev-a"}})
		So(b.Items.LLMProviders[1].Reach, ShouldBeNil)
	})
}

// 那两列坏了时导出照原样带出去；缺席在导入端是「任何设备」，省掉就等于放开。
func TestExport_LLMProviders_GivenCorruptReach_ThenItIsNotDropped(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{
		{ID: 1, ProviderKey: "empty", ReachMode: "", ReachDevicesJSON: `["sha256:dev-a"]`},
		{ID: 2, ProviderKey: "unknown", ReachMode: "nearby", ReachDevicesJSON: `["sha256:dev-a"]`},
		{ID: 3, ProviderKey: "unreadable", ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:dev-a"`},
	}, nil)
	m.providers.EXPECT().ListModels(gomock.Any(), gomock.Any()).Return(nil, nil).Times(3)

	Convey("可达范围坏了：照原样导出，不当作任何设备", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeLLMProviders)}})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.LLMProviders[0].Reach, ShouldResemble, &data_svc.BundleReach{Mode: ""})
		So(b.Items.LLMProviders[1].Reach, ShouldResemble, &data_svc.BundleReach{Mode: "nearby"})
		So(b.Items.LLMProviders[2].Reach, ShouldResemble, &data_svc.BundleReach{Mode: "devices"})
	})
}

// 这样的 bundle 导入时整份拒绝，不会建出一家任何设备都能用的供应商。
func TestApplyImport_GivenInvalidReachMode_ThenTheImportIsRolledBack(t *testing.T) {
	for _, mode := range []string{"", "nearby"} {
		t.Run("mode "+mode, func(t *testing.T) {
			m := setupDataSvcTest(t)
			m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			m.providers.EXPECT().CreateWithModels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			m.dbMock.ExpectBegin()
			m.dbMock.ExpectRollback()

			raw, _ := json.Marshal(data_svc.BundleV1{
				Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeLLMProviders)},
				Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{{
					ProviderKey: "local", Name: "Local", Type: "openai", Enabled: true,
					Reach: &data_svc.BundleReach{Mode: mode, Devices: []string{"sha256:dev-a"}},
				}}},
			})
			_, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
			require.Error(t, err)
			require.NoError(t, m.dbMock.ExpectationsWereMet())
		})
	}
}

func TestExport_DevicePrefs_CarryLabelsOrderAndCLIPaths(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	e.prefs.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.DevicePref{
		{DeviceFingerprint: "sha256:dev-a", LabelsJSON: `["gpu"]`, SortOrder: 1},
	}, nil)
	e.paths.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.CLIPathOverride{
		{RuntimeType: "claudecode", DeviceFingerprint: "sha256:dev-a", CLIPath: "/opt/claude"},
	}, nil)

	Convey("device-prefs scope", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeDevicePrefs)}})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.DevicePrefs, ShouldResemble, []data_svc.BundleDevicePref{
			{DeviceFingerprint: "sha256:dev-a", Labels: []string{"gpu"}, SortOrder: 1}})
		So(b.Items.DeviceCLIPaths, ShouldResemble, []data_svc.BundleDeviceCLIPath{
			{RuntimeType: "claudecode", DeviceFingerprint: "sha256:dev-a", CLIPath: "/opt/claude"}})
		So(res.Summary[string(data_svc.ScopeDevicePrefs)], ShouldEqual, 2)
	})
}

func TestPreviewImport_EngineProfileConflictsByName(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	e.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{
		{ID: 3, Type: "codex", Name: "Codex"}}, nil)

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeEngineProfiles)},
		Items: data_svc.BundleItems{EngineProfiles: []data_svc.BundleEngineProfile{
			{ExportKey: "ep-a", Type: "codex", Name: "Codex"}, {ExportKey: "ep-b", Type: "codex", Name: "Fresh"}}},
	})
	Convey("同名 = 冲突，默认跳过；新名 = 创建", t, func() {
		p, err := m.svc.PreviewImport(m.ctx, raw)
		So(err, ShouldBeNil)
		So(p.Items, ShouldHaveLength, 2)
		So(p.Items[0].Conflict, ShouldBeTrue)
		So(p.Items[0].LocalID, ShouldEqual, 3)
		So(p.Items[0].DefaultAction, ShouldEqual, data_svc.ActionSkip)
		So(p.Items[1].Conflict, ShouldBeFalse)
		So(p.Items[1].DefaultAction, ShouldEqual, data_svc.ActionCreate)
	})
}

func TestApplyImport_EngineProfilesAndRefsLandThroughNarrowSetters(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	e.profiles.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)

	var created *engine_profile_entity.EngineProfile
	e.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			p.ID = 55
			created = p
			return nil
		})
	// 账号默认是本机决定：导入的标记不抢默认（没有 SetAccountDefault 期望）。
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).Return(nil, nil)
	m.depts.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *department_entity.Department) error { d.ID = 100; return nil })
	m.depts.EXPECT().UpdateDefaultEngineProfile(gomock.Any(), int64(100), int64(55)).Return(nil)
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(100)).Return(nil, nil)
	m.agents.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { a.ID = 200; return nil })
	var settings *agent_entity.Agent
	m.agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { settings = a; return nil })
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeEngineProfiles), string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			EngineProfiles: []data_svc.BundleEngineProfile{{
				ExportKey: "ep-a", Type: "codex", Name: "Codex", AccountDefault: true,
				Config: syncwire.EngineProfileConfig{Sandbox: "read-only"},
			}},
			Departments: []data_svc.BundleDepartment{{ExportKey: "dept-eng", Name: "Eng", DefaultEngineKey: "ep-a"}},
			Agents: []data_svc.BundleAgent{{
				ExportKey: "ag-1", Name: "Lead", DepartmentKey: "dept-eng", EngineKey: "ep-a",
				ExecConstraint:     &data_svc.BundleExecConstraint{Mode: "devices", Devices: []string{"sha256:dev-a"}},
				SkillGrantsRuntime: "codex", SkillGrantsJSON: "[]",
			}},
		},
	})
	Convey("导入引擎配置并解析成员/部门引用", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 3)
		So(created.Name, ShouldEqual, "Codex")
		So(created.Sandbox, ShouldEqual, "read-only")
		So(created.Status, ShouldEqual, consts.ACTIVE)
		So(settings.ID, ShouldEqual, 200)
		So(settings.EngineProfileID, ShouldEqual, 55)
		So(settings.GetExecConstraint(), ShouldResemble, agent_entity.ExecConstraint{
			Mode: "devices", Devices: []devicefp.Carrier{"sha256:dev-a"}})
		So(settings.SkillGrantsRuntime, ShouldEqual, "codex")
	})
}

func TestApplyImport_AgentReferencingEngineOutsideTheBundle_LandsWithoutEngine(t *testing.T) {
	m := setupDataSvcTest(t)
	setupEngineMocks(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(0)).Return(nil, nil)
	m.agents.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { a.ID = 200; return nil })
	// 引用解析不出且没有别的执行设置：不写（没有 UpdateEngineSettings 期望）。
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{Agents: []data_svc.BundleAgent{{ExportKey: "ag-1", Name: "Solo", EngineKey: "ep-missing"}}},
	})
	Convey("引擎不在导入范围内：成员照常导入、回落到继承", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)
	})
}

func TestApplyImport_ProviderReach_LandsThroughNarrowSetter(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.providers.EXPECT().CreateWithModels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *llm_provider_entity.LLMProvider, _ any, _ string) error {
			p.ID = 100
			return nil
		})
	m.providers.EXPECT().UpdateReach(gomock.Any(), int64(100), "devices", `["sha256:dev-a"]`).Return(nil)
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{{
			ProviderKey: "local", Name: "Local", Type: "openai", Enabled: true,
			Reach: &data_svc.BundleReach{Mode: "devices", Devices: []string{"sha256:dev-a"}},
		}}},
	})
	Convey("可达范围随供应商导入", t, func() {
		_, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
		So(err, ShouldBeNil)
	})
}

func TestApplyImport_DevicePrefsAndCLIPaths(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	// 预览与应用各读一次本地。
	e.prefs.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.DevicePref{
		{DeviceFingerprint: "sha256:dev-b", LabelsJSON: `[]`}}, nil).Times(2)
	e.paths.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)

	var createdPref *device_pref_entity.DevicePref
	e.prefs.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *device_pref_entity.DevicePref) error { createdPref = p; return nil })
	e.prefs.EXPECT().SetLabels(gomock.Any(), devicefp.Carrier("sha256:dev-b"), `["home"]`).Return(nil)
	e.prefs.EXPECT().SetSortOrder(gomock.Any(), devicefp.Carrier("sha256:dev-b"), 5).Return(nil)
	var createdPath *device_pref_entity.CLIPathOverride
	e.paths.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *device_pref_entity.CLIPathOverride) error { createdPath = o; return nil })
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeDevicePrefs)},
		Items: data_svc.BundleItems{
			DevicePrefs: []data_svc.BundleDevicePref{
				{DeviceFingerprint: "sha256:dev-a", Labels: []string{"gpu"}, SortOrder: 1},
				{DeviceFingerprint: "sha256:dev-b", Labels: []string{"home"}, SortOrder: 5},
			},
			DeviceCLIPaths: []data_svc.BundleDeviceCLIPath{
				{RuntimeType: "claudecode", DeviceFingerprint: "sha256:dev-a", CLIPath: "/opt/claude"}},
		},
	})
	Convey("新设备创建，已有设备的冲突项选覆盖时走窄写口", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionOverwrite})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 2)
		So(res.Counts["overwrote"], ShouldEqual, 1)
		So(createdPref.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:dev-a"))
		So(createdPref.Labels(), ShouldResemble, []string{"gpu"})
		So(createdPath.RuntimeType, ShouldEqual, "claudecode")
		So(createdPath.CLIPath, ShouldEqual, "/opt/claude")
	})
}

// TestImport_GivenAFileThisVersionDoesNotWrite_ThenNothingIsImported 版本号相同但不是本版
// 导出的形状（范围不认识，或任何一层多出不认识的字段）：预览与导入都整份拒绝，一行不写，事务也不开。
// 只导入认识的部分会悄悄丢掉其余内容（成员没了引擎、供应商没了模型）。
func TestImport_GivenAFileThisVersionDoesNotWrite_ThenNothingIsImported(t *testing.T) {
	for name, tc := range map[string]struct {
		scopes, items string
		want          int
	}{
		"unknown scope": {
			`["agent-backends", "llm-providers"]`,
			`{"agentBackends": [{"exportKey": "ab-1", "name": "Local"}], "llmProviders": [{"providerKey": "p", "name": "P"}]}`,
			code.DataBundleScopeUnknown,
		},
		"unknown item group": {
			`["organization"]`,
			`{"agentBackends": [{"exportKey": "ab-1"}], "departments": [{"exportKey": "d-1", "name": "Eng"}]}`,
			code.DataBundleFormatInvalid,
		},
		"unknown agent field": {
			`["organization"]`,
			`{"departments": [{"exportKey": "d-1", "name": "Eng"}],
			  "agents": [{"exportKey": "ag-1", "name": "Solo", "execTargets": [{"backendKey": "ab-1"}]}]}`,
			code.DataBundleFormatInvalid,
		},
		"unknown provider field after a valid provider": {
			`["llm-providers"]`,
			`{"llmProviders": [{"providerKey": "ok", "name": "Valid", "models": []},
			  {"providerKey": "p", "name": "P", "apiKey": "sk-made-up", "model": "claude", "maxOutput": 8192}]}`,
			code.DataBundleFormatInvalid,
		},
		"unknown engine setting": {
			`["engine-profiles"]`,
			`{"engineProfiles": [{"exportKey": "ep-1", "type": "codex", "name": "Codex", "config": {"deviceId": "7"}}]}`,
			code.DataBundleFormatInvalid,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// 只放行读：没有任何写入与事务的期望，写一次用例就失败。
			m := setupDataSvcTest(t)
			allowEmptyReads(m, setupEngineMocks(t))
			raw := []byte(`{"format": "agentre-data-bundle", "version": 1, "scopes": ` + tc.scopes + `, "items": ` + tc.items + `}`)

			_, err := m.svc.PreviewImport(m.ctx, raw)
			requireBundleError(t, err, tc.want)

			_, err = m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
			requireBundleError(t, err, tc.want)
			require.NoError(t, m.dbMock.ExpectationsWereMet())
		})
	}
}

// allowEmptyReads 让预览读到的本地数据全是空的。
func allowEmptyReads(m *dataSvcMocks, e *engineMocks) {
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	e.profiles.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	e.prefs.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	e.paths.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
}

func requireBundleError(t *testing.T, err error, want int) {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	require.Equal(t, want, httpErr.Code)
	require.NotContains(t, err.Error(), "sk-made-up")
}

// TestImport_GivenAnotherVersionWithUnknownFields_ThenTheVersionIsReported 别的版本号优先
// 按版本报：新版文件多出来的字段不能让人以为选错了文件。
func TestImport_GivenAnotherVersionWithUnknownFields_ThenTheVersionIsReported(t *testing.T) {
	m := setupDataSvcTest(t)
	_, err := m.svc.PreviewImport(m.ctx, []byte(
		`{"format": "agentre-data-bundle", "version": 2, "scopes": ["llm-providers"], "items": {"somethingNew": []}}`))
	requireBundleError(t, err, code.DataBundleVersionUnsupported)
}

// TestExportImport_GivenEveryScopeWithSecrets_ThenTheWholeFileIsAccepted 本版导出的文件
// （全部范围、带密钥、可选字段有值）能被导入端读回：形状检查不会拒绝自己写的字段，密钥也在。
func TestExportImport_GivenEveryScopeWithSecrets_ThenTheWholeFileIsAccepted(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	provider := &llm_provider_entity.LLMProvider{
		ID: 1, ProviderKey: "p1", Type: "anthropic", Name: "P", BaseURL: "https://api.example",
		APIKey: "sk-made-up", Enabled: llm_provider_entity.EnabledOn, DefaultModelKey: "m1",
	}
	require.NoError(t, provider.SetReach(m.ctx, llm_provider_entity.ReachDevices, []devicefp.Carrier{"sha256:a"}))
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{provider}, nil)
	m.providers.EXPECT().ListModels(gomock.Any(), int64(1)).Return([]*llm_provider_model_entity.LLMProviderModel{{
		ModelKey: "m1", ModelID: "claude", Name: "Claude", ContextWindow: 200000, MaxOutput: 8192,
		Enabled: llm_provider_model_entity.EnabledOn,
	}}, nil)
	m.devices.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{{
		InstanceUUID: "u1", Name: "Box", URL: "wss://box", DaemonFingerprint: "sha256:a",
		TLSMode: "pin", TLSCertPEM: "PEM", PairedAt: 5,
	}}, nil)
	e.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{{
		ID: 30, Type: "codex", Name: "Codex", LLMProviderKey: "p1", LLMModelKey: "m1", EnvJSON: `{"A":"1"}`,
		ReasoningEffort: "high", IsAccountDefault: true,
		ModelRoutes: `{"OPUS":{"providerKey":"p1","modelKey":"m1"}}`, Sandbox: "read-only", Approval: "never",
	}}, nil)
	e.prefs.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.DevicePref{{DeviceFingerprint: "sha256:a", LabelsJSON: `["gpu"]`, SortOrder: 2}}, nil)
	e.paths.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.CLIPathOverride{{RuntimeType: "codex", DeviceFingerprint: "sha256:a", CLIPath: "/opt/codex"}}, nil)
	m.depts.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		{ID: 10, Name: "Eng", Description: "d", Icon: "i", AccentColor: "c", SortOrder: 1, LeadAgentID: 20, DefaultEngineProfileID: 30},
		{ID: 11, Name: "Sub", ParentID: 10},
	}, nil)
	lead := &agent_entity.Agent{
		ID: 20, Name: "Lead", Description: "d", AvatarColor: "c", AvatarIcon: "i", AvatarDataURL: "data:,x", SystemBadge: "b",
		DepartmentID: 10, SortOrder: 1, PromptJSON: "{}", EngineProfileID: 30, SkillGrantsRuntime: "codex",
		SkillGrantsJSON: `[{"id":"a@b","enabled":true}]`,
	}
	require.NoError(t, lead.SetExecConstraint(m.ctx, agent_entity.ExecConstraint{
		Mode: agent_entity.ExecConstraintDevices, Devices: []devicefp.Carrier{"sha256:a"},
	}))
	m.agents.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{lead, {ID: 21, Name: "Dev", DepartmentID: 11, ParentAgentID: 20}}, nil)

	exported, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{IncludeSecrets: true, Scopes: []string{
		string(data_svc.ScopeLLMProviders), string(data_svc.ScopeRemoteDevices), string(data_svc.ScopeEngineProfiles),
		string(data_svc.ScopeDevicePrefs), string(data_svc.ScopeOrganization),
	}})
	require.NoError(t, err)

	target := setupDataSvcTest(t)
	allowEmptyReads(target, setupEngineMocks(t))

	preview, err := target.svc.PreviewImport(target.ctx, exported.JSON)
	require.NoError(t, err)
	require.True(t, preview.SecretsIncluded)
	require.Len(t, preview.Items, 9, "provider, device, two departments, two agents, engine, device pref, CLI path")
	var bundle data_svc.BundleV1
	require.NoError(t, json.Unmarshal(exported.JSON, &bundle))
	require.Equal(t, "sk-made-up", bundle.Items.LLMProviders[0].APIKey)
	require.Equal(t, "PEM", bundle.Items.RemoteDevices[0].TLSCertPEM)
}

// TestExportImport_EngineProfileRoundTrip_KeepsModelTargetAndStructuredRoutes 引擎配置的
// 模型目标（provider_key + model_key）与 Claude 分档路由（结构化对象）经包往返不丢。
func TestExportImport_EngineProfileRoundTrip_KeepsModelTargetAndStructuredRoutes(t *testing.T) {
	mA := setupDataSvcTest(t)
	eA := setupEngineMocks(t)
	// 仓储 List 交回的是已解码的行（独占设置已摊到字段上）。
	eA.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{{
		ID: 30, Type: "claudecode", Name: "Claude 分档",
		LLMProviderKey: "anthropic-main", LLMModelKey: "anthropic-opus-01",
		ModelRoutes: `{"OPUS":{"providerKey":"anthropic-main","modelKey":"anthropic-opus-01"},` +
			`"HAIKU":{"providerKey":"anthropic-main","modelKey":"anthropic-haiku-01"}}`,
	}}, nil)
	exported, err := mA.svc.Export(mA.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeEngineProfiles)}})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	mB := setupDataSvcTest(t)
	eB := setupEngineMocks(t)
	mB.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	mB.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	mB.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	eB.profiles.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	var got *engine_profile_entity.EngineProfile
	eB.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error { got = p; p.ID = 100; return nil })
	mB.dbMock.ExpectBegin()
	mB.dbMock.ExpectCommit()

	Convey("引擎配置往返", t, func() {
		_, err := mB.svc.ApplyImport(mB.ctx, &data_svc.ApplyImportRequest{Raw: exported.JSON, FallbackStrategy: data_svc.ActionCreate})
		So(err, ShouldBeNil)
		So(got, ShouldNotBeNil)
		So(got.LLMProviderKey, ShouldEqual, "anthropic-main")
		So(got.LLMModelKey, ShouldEqual, "anthropic-opus-01")
		routes, err := engine_profile_entity.ParseModelRoutes(got.ModelRoutes)
		So(err, ShouldBeNil)
		So(routes, ShouldResemble, map[string]engine_profile_entity.ModelRouteTarget{
			"OPUS":  {ProviderKey: "anthropic-main", ModelKey: "anthropic-opus-01"},
			"HAIKU": {ProviderKey: "anthropic-main", ModelKey: "anthropic-haiku-01"},
		})
	})
}

// TestApplyImport_AgentOverwrite_WritesRowThenEngineSettingsThroughTheNarrowSetter 覆盖已有
// 成员：整行经 UpdateRow（不碰执行设置四列），执行设置随后经 UpdateEngineSettings 落下。
func TestApplyImport_AgentOverwrite_WritesRowThenEngineSettingsThroughTheNarrowSetter(t *testing.T) {
	m := setupDataSvcTest(t)
	e := setupEngineMocks(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	e.profiles.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	e.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error { p.ID = 55; return nil })
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(0)).
		Return([]*agent_entity.Agent{{ID: 20, Name: "Lead"}}, nil)
	var settings *agent_entity.Agent
	gomock.InOrder(
		m.agents.EXPECT().UpdateRow(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, a *agent_entity.Agent) error {
				So(a.ID, ShouldEqual, 20)
				So(a.Description, ShouldEqual, "new")
				return nil
			}),
		m.agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, a *agent_entity.Agent) error { settings = a; return nil }),
	)
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeEngineProfiles), string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			EngineProfiles: []data_svc.BundleEngineProfile{{ExportKey: "ep-a", Type: "codex", Name: "Codex"}},
			Agents: []data_svc.BundleAgent{{
				ExportKey: "ag-lead", Name: "Lead", Description: "new", EngineKey: "ep-a",
				SkillGrantsRuntime: "codex", SkillGrantsJSON: `[{"id":"a@b","enabled":true}]`,
			}},
		},
	})
	Convey("覆盖成员带上执行设置", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			Actions:          map[string]data_svc.ItemAction{"organization:ag-lead": data_svc.ActionOverwrite},
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
		So(settings.EngineProfileID, ShouldEqual, 55)
		So(settings.SkillGrantsRuntime, ShouldEqual, "codex")
		So(settings.SkillGrantsJSON, ShouldEqual, `[{"id":"a@b","enabled":true}]`)
	})
}

// TestExport_Organization_CarriesTheMembersModelAndEffortOverride 成员的模型 / 力度覆盖是
// 执行设置的一部分（spec 2026-12-10），与引擎引用、约束、技能授权一起进包；没设时不带键。
func TestExport_Organization_CarriesTheMembersModelAndEffortOverride(t *testing.T) {
	m := setupDataSvcTest(t)
	setupEngineMocks(t)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.agents.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		{ID: 20, Name: "Lead", ModelOverrideSource: syncwire.ModelOverrideSourceProvider,
			ModelOverrideProviderKey: "p1", ModelOverrideModelKey: "m-sonnet", ReasoningEffortOverride: "max"},
		{ID: 21, Name: "Coder", ModelOverrideSource: syncwire.ModelOverrideSourceCLI,
			ModelOverrideRuntime: "claudecode", ModelOverrideCLIModel: "opus"},
		{ID: 22, Name: "Plain"},
	}, nil)

	Convey("成员覆盖随执行设置进包", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeOrganization)}})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.Agents, ShouldHaveLength, 3)
		So(b.Items.Agents[0].ModelOverride, ShouldResemble, &data_svc.BundleModelOverride{
			Source: "provider", ProviderKey: "p1", ModelKey: "m-sonnet"})
		So(b.Items.Agents[0].ReasoningEffortOverride, ShouldEqual, "max")
		So(b.Items.Agents[1].ModelOverride, ShouldResemble, &data_svc.BundleModelOverride{
			Source: "cli", Runtime: "claudecode", CLIModel: "opus"})
		So(b.Items.Agents[1].ReasoningEffortOverride, ShouldEqual, "")
		So(b.Items.Agents[2].ModelOverride, ShouldBeNil)
		So(string(res.JSON), ShouldNotContainSubstring, "reasoningEffortOverride\":\"\"")
	})
}

// TestApplyImport_MemberOverrideLandsThroughTheNarrowSetter 包里成员的覆盖经执行设置的窄写口
// 落下；引擎引用解析不出时覆盖照样落（适不适用由运行时判定，不在导入时清掉）。
func TestApplyImport_MemberOverrideLandsThroughTheNarrowSetter(t *testing.T) {
	m := setupDataSvcTest(t)
	setupEngineMocks(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(0)).Return(nil, nil)
	m.agents.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { a.ID = 200; return nil })
	var settings *agent_entity.Agent
	m.agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { settings = a; return nil })
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{Agents: []data_svc.BundleAgent{{
			ExportKey: "ag-1", Name: "Lead", EngineKey: "ep-missing",
			ModelOverride:           &data_svc.BundleModelOverride{Source: "provider", ProviderKey: "p1", ModelKey: "m-sonnet"},
			ReasoningEffortOverride: "high",
		}}},
	})
	Convey("导入成员覆盖", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)
		So(settings, ShouldNotBeNil)
		So(settings.ID, ShouldEqual, 200)
		So(settings.GetMemberOverride(), ShouldResemble, syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: "provider", ProviderKey: "p1", ModelKey: "m-sonnet"},
			ReasoningEffort: "high",
		})
	})
}

// TestApplyImport_GivenAMemberOverrideThisVersionDoesNotKnow_ThenTheImportIsRolledBack 包里成员的
// 力度覆盖不是五档之一、或模型覆盖的来源不认识：与引擎配置的力度同一口径整份拒绝、回滚，
// 不把 --effort banana 这类值经窄写口落进成员（运行时会原样交给 CLI）。
func TestApplyImport_GivenAMemberOverrideThisVersionDoesNotKnow_ThenTheImportIsRolledBack(t *testing.T) {
	for name, a := range map[string]data_svc.BundleAgent{
		"unknown effort":     {ExportKey: "ag-1", Name: "Lead", ReasoningEffortOverride: "banana"},
		"effort wrong case":  {ExportKey: "ag-1", Name: "Lead", ReasoningEffortOverride: "High"},
		"unknown model kind": {ExportKey: "ag-1", Name: "Lead", ModelOverride: &data_svc.BundleModelOverride{Source: "gateway", ProviderKey: "p1"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := setupDataSvcTest(t)
			setupEngineMocks(t)
			m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(0)).Return(nil, nil).AnyTimes()
			m.agents.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, a *agent_entity.Agent) error { a.ID = 200; return nil }).AnyTimes()
			// UpdateEngineSettings 没有期望：落一次用例就失败。
			m.dbMock.ExpectBegin()
			m.dbMock.ExpectRollback()

			raw, _ := json.Marshal(data_svc.BundleV1{
				Format: data_svc.BundleFormat, Version: 1, Scopes: []string{string(data_svc.ScopeOrganization)},
				Items: data_svc.BundleItems{Agents: []data_svc.BundleAgent{a}},
			})
			_, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{Raw: raw, FallbackStrategy: data_svc.ActionCreate})
			requireBundleError(t, err, code.DataBundleFormatInvalid)
			require.NoError(t, m.dbMock.ExpectationsWereMet())
		})
	}
}
