package data_svc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo/mock_department_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/data_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type dataSvcMocks struct {
	ctx       context.Context
	providers *mock_llm_provider_repo.MockLLMProviderRepo
	depts     *mock_department_repo.MockDepartmentRepo
	agents    *mock_agent_repo.MockAgentRepo
	devices   *mock_remote_device_repo.MockPairedAgentredRepo
	dbMock    sqlmock.Sqlmock
	svc       data_svc.DataSvc
}

// setupDataSvcTest 注入 4 个 mock repo + sqlmock,返回测试句柄。
func setupDataSvcTest(t *testing.T) *dataSvcMocks {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	dbCtx, _, dbMock := testutils.Database(t)
	_ = db.Ctx(dbCtx) // 提示编译器 dbCtx 已挂上 db

	m := &dataSvcMocks{
		ctx:       dbCtx,
		providers: mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl),
		depts:     mock_department_repo.NewMockDepartmentRepo(ctrl),
		agents:    mock_agent_repo.NewMockAgentRepo(ctrl),
		devices:   mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl),
		dbMock:    dbMock,
	}
	llm_provider_repo.RegisterLLMProvider(m.providers)
	department_repo.RegisterDepartment(m.depts)
	agent_repo.RegisterAgent(m.agents)
	remote_device_repo.RegisterPairedAgentred(m.devices)

	m.svc = data_svc.Default()
	return m
}

func TestExport_LLMProvidersOnly_Scrubbed(t *testing.T) {
	m := setupDataSvcTest(t)

	rows := []*llm_provider_entity.LLMProvider{
		{
			ID: 1, ProviderKey: "key-1", Type: "anthropic", Name: "Main",
			APIKey: "secret", BaseURL: "https://x",
			Enabled: llm_provider_entity.EnabledOn, DefaultModelKey: "mk-1",
			Status: consts.ACTIVE,
		},
	}
	m.providers.EXPECT().List(gomock.Any()).Return(rows, nil)
	m.providers.EXPECT().ListModels(gomock.Any(), int64(1)).Return([]*llm_provider_model_entity.LLMProviderModel{
		{
			ID: 10, ProviderID: 1, ModelKey: "mk-1", ModelID: "claude-3-5-sonnet",
			Name: "Sonnet", ContextWindow: 200000, MaxOutput: 8192,
			Enabled: llm_provider_model_entity.EnabledOn, Status: consts.ACTIVE,
		},
	}, nil)

	Convey("Export llm-providers without secrets", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{
			Scopes:         []string{string(data_svc.ScopeLLMProviders)},
			IncludeSecrets: false,
		})
		So(err, ShouldBeNil)
		So(res, ShouldNotBeNil)

		var bundle data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &bundle), ShouldBeNil)
		So(bundle.Format, ShouldEqual, data_svc.BundleFormat)
		So(bundle.Version, ShouldEqual, data_svc.BundleVersion)
		So(bundle.SecretsIncluded, ShouldBeFalse)
		So(bundle.Items.LLMProviders, ShouldHaveLength, 1)

		p := bundle.Items.LLMProviders[0]
		So(p.ProviderKey, ShouldEqual, "key-1")
		So(p.Name, ShouldEqual, "Main")
		So(p.APIKey, ShouldEqual, "") // 关键断言:脱敏
		// 新 1→N 形状:默认 key + 子模型 + token 元数据原样带出
		So(p.Enabled, ShouldBeTrue)
		So(p.DefaultModelKey, ShouldEqual, "mk-1")
		So(p.Models, ShouldHaveLength, 1)
		So(p.Models[0].ModelKey, ShouldEqual, "mk-1")
		So(p.Models[0].ModelID, ShouldEqual, "claude-3-5-sonnet")
		So(p.Models[0].ContextWindow, ShouldEqual, 200000)
		So(p.Models[0].MaxOutput, ShouldEqual, 8192)
		So(p.Models[0].Enabled, ShouldBeTrue)
		So(res.Summary[string(data_svc.ScopeLLMProviders)], ShouldEqual, 1)
	})
}

func TestExport_LLMProviders_IncludeSecrets(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{
		{ID: 1, ProviderKey: "k1", Type: "anthropic", Name: "M", APIKey: "sk-xxx"},
	}, nil)
	m.providers.EXPECT().ListModels(gomock.Any(), int64(1)).Return(nil, nil)

	Convey("Export 携带 includeSecrets", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{
			Scopes: []string{string(data_svc.ScopeLLMProviders)}, IncludeSecrets: true,
		})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.SecretsIncluded, ShouldBeTrue)
		So(b.Items.LLMProviders[0].APIKey, ShouldEqual, "sk-xxx")
	})
}

func TestExport_Organization_CrossRefsViaExportKey(t *testing.T) {
	m := setupDataSvcTest(t)
	m.depts.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		{ID: 10, Name: "Eng", ParentID: 0, LeadAgentID: 20},
		{ID: 11, Name: "Backend", ParentID: 10, LeadAgentID: 0},
	}, nil)
	m.agents.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		{ID: 20, Name: "Lead", DepartmentID: 10, ParentAgentID: 0},
		{ID: 21, Name: "IC", DepartmentID: 11, ParentAgentID: 20},
	}, nil)

	Convey("Organization scope 串好 exportKey 引用", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{
			Scopes: []string{string(data_svc.ScopeOrganization)},
		})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.Departments, ShouldHaveLength, 2)
		So(b.Items.Agents, ShouldHaveLength, 2)

		// 找 "Backend" 部门,它的 parentKey 必须指向 "Eng" 的 exportKey
		var eng, back data_svc.BundleDepartment
		for _, d := range b.Items.Departments {
			if d.Name == "Eng" {
				eng = d
			}
			if d.Name == "Backend" {
				back = d
			}
		}
		So(back.ParentKey, ShouldEqual, eng.ExportKey)
		So(eng.LeadAgentKey, ShouldNotBeEmpty)
		// 找 IC,parentAgentKey 必须指向 Lead 的 exportKey
		var lead, ic data_svc.BundleAgent
		for _, a := range b.Items.Agents {
			if a.Name == "Lead" {
				lead = a
			}
			if a.Name == "IC" {
				ic = a
			}
		}
		So(ic.ParentAgentKey, ShouldEqual, lead.ExportKey)
	})
}

func TestExport_UnknownScope_Errors(t *testing.T) {
	m := setupDataSvcTest(t)
	Convey("未知 scope 应报错", t, func() {
		_, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{
			Scopes: []string{"nonsense"},
		})
		So(err, ShouldNotBeNil)
	})
}

func TestPreviewImport_RejectsBadFormat(t *testing.T) {
	m := setupDataSvcTest(t)
	Convey("Format 不对应拒收", t, func() {
		_, err := m.svc.PreviewImport(m.ctx, []byte(`{"format":"foo","version":1}`))
		So(err, ShouldNotBeNil)
	})
	Convey("Version > 1 拒收", t, func() {
		_, err := m.svc.PreviewImport(m.ctx, []byte(`{"format":"agentre-data-bundle","version":2}`))
		So(err, ShouldNotBeNil)
	})
}

func TestPreviewImport_NoConflict_DefaultsCreate(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{}, nil)
	m.devices.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{}, nil)
	m.depts.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{}, nil)

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items:  data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{{ProviderKey: "k1", Name: "P1"}}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("无冲突,默认 create", t, func() {
		pv, err := m.svc.PreviewImport(m.ctx, raw)
		So(err, ShouldBeNil)
		So(pv.Items, ShouldHaveLength, 1)
		So(pv.Items[0].Conflict, ShouldBeFalse)
		So(pv.Items[0].DefaultAction, ShouldEqual, data_svc.ActionCreate)
	})
}

func TestPreviewImport_ProviderKeyConflict(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{
		{ID: 5, ProviderKey: "k1", Name: "Local Name"},
	}, nil)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items:  data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{{ProviderKey: "k1", Name: "Bundle Name"}}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("同 providerKey 标 conflict", t, func() {
		pv, err := m.svc.PreviewImport(m.ctx, raw)
		So(err, ShouldBeNil)
		So(pv.Items[0].Conflict, ShouldBeTrue)
		So(pv.Items[0].LocalID, ShouldEqual, 5)
		So(pv.Items[0].LocalName, ShouldEqual, "Local Name")
		So(pv.Items[0].DefaultAction, ShouldEqual, data_svc.ActionSkip)
	})
}

func TestApplyImport_Providers_Create(t *testing.T) {
	m := setupDataSvcTest(t)

	// PreviewImport calls providers+devices+depts once each.
	// applyProviders calls providers.List again; applyRemoteDevices calls devices.List again.
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{}, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)

	m.providers.EXPECT().CreateWithModels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, defaultKey string) error {
			// 连接配置 + 默认 key + 子模型(含 token 元数据)一个业务操作落库
			So(p.ProviderKey, ShouldEqual, "k1")
			So(p.APIKey, ShouldEqual, "sk-x")
			So(defaultKey, ShouldEqual, "mk-1")
			So(models, ShouldHaveLength, 1)
			So(models[0].ModelKey, ShouldEqual, "mk-1") // 稳定 key 原样保留
			So(models[0].ModelID, ShouldEqual, "claude-3-5-sonnet")
			So(models[0].ContextWindow, ShouldEqual, 200000)
			So(models[0].MaxOutput, ShouldEqual, 8192)
			So(models[0].Enabled, ShouldEqual, llm_provider_model_entity.EnabledOn)
			p.ID = 100
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{
			{
				ProviderKey: "k1", Name: "P1", Type: "anthropic", APIKey: "sk-x",
				Enabled: true, DefaultModelKey: "mk-1",
				Models: []data_svc.BundleLLMProviderModel{
					{ModelKey: "mk-1", ModelID: "claude-3-5-sonnet", ContextWindow: 200000, MaxOutput: 8192, Enabled: true},
				},
			},
		}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("create 新行,事务提交", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)
		So(m.dbMock.ExpectationsWereMet(), ShouldBeNil)
	})
}

// 导入的停用供应商与模型不能被 gorm 的 default:1 改写；创建入口按 bundle 的值写明。
func TestApplyImport_Providers_CreateDisabledStaysDisabled(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{}, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)

	m.providers.EXPECT().CreateWithModels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, _ string) error {
			So(p.Enabled, ShouldEqual, llm_provider_entity.EnabledOff)
			So(models, ShouldHaveLength, 1)
			So(models[0].Enabled, ShouldEqual, llm_provider_model_entity.EnabledOff)
			p.ID = 100
			return nil
		})
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{{
			ProviderKey: "k-off", Name: "Off", Type: "anthropic", Enabled: false,
			Models: []data_svc.BundleLLMProviderModel{{ModelKey: "mk-off", ModelID: "m", Enabled: false}},
		}}},
	})
	Convey("导入停用的供应商与模型", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)
	})
}

func TestApplyImport_Providers_SkipConflict(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*llm_provider_entity.LLMProvider{{ID: 5, ProviderKey: "k1", Name: "P1"}}
	m.providers.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
	// 不 EXPECT Create / Update — 必须不调

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{
			{ProviderKey: "k1", Name: "P1"},
		}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("skip 不调写方法", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionSkip,
		})
		So(err, ShouldBeNil)
		So(res.Counts["skipped"], ShouldEqual, 1)
	})
}

func TestApplyImport_Providers_Overwrite(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*llm_provider_entity.LLMProvider{{ID: 5, ProviderKey: "k1", Name: "Old", Status: consts.ACTIVE}}
	m.providers.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)

	m.providers.EXPECT().Update(gomock.Any(), gomock.AssignableToTypeOf(&llm_provider_entity.LLMProvider{})).
		DoAndReturn(func(_ context.Context, p *llm_provider_entity.LLMProvider) error {
			So(p.ID, ShouldEqual, 5)
			So(p.Name, ShouldEqual, "New")
			So(p.Status, ShouldEqual, consts.ACTIVE) // 保留本地原 status
			// 新形状:连接字段外还写 enabled + 默认模型 key
			So(p.Enabled, ShouldEqual, llm_provider_entity.EnabledOn)
			So(p.DefaultModelKey, ShouldEqual, "mk-1")
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{
			{ProviderKey: "k1", Name: "New", Enabled: true, DefaultModelKey: "mk-1"},
		}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("overwrite 调 Update,保留 status", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionOverwrite,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
	})
}

// TestApplyImport_Providers_Overwrite_UpsertsModels 覆盖已有 Provider 时按稳定
// ModelKey 做 upsert:bundle 里的模型已存在则更新 token 元数据,缺失则新建。
func TestApplyImport_Providers_Overwrite_UpsertsModels(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*llm_provider_entity.LLMProvider{{ID: 5, ProviderKey: "k1", Name: "Old", Status: consts.ACTIVE}}
	m.providers.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)

	m.providers.EXPECT().Update(gomock.Any(), gomock.AssignableToTypeOf(&llm_provider_entity.LLMProvider{})).
		DoAndReturn(func(_ context.Context, p *llm_provider_entity.LLMProvider) error {
			So(p.ID, ShouldEqual, 5)
			return nil
		})

	// 已有模型 mk-1 → 更新;mk-2 不存在 → 新建
	m.providers.EXPECT().FindModelByKey(gomock.Any(), "mk-1").Return(
		&llm_provider_model_entity.LLMProviderModel{
			ID: 11, ProviderID: 5, ModelKey: "mk-1", ModelID: "old-id",
			ContextWindow: 1000, MaxOutput: 1000, Enabled: llm_provider_model_entity.EnabledOn,
		}, nil)
	m.providers.EXPECT().FindModelByKey(gomock.Any(), "mk-2").Return(nil, nil)
	m.providers.EXPECT().UpdateModel(gomock.Any(), gomock.AssignableToTypeOf(&llm_provider_model_entity.LLMProviderModel{})).
		DoAndReturn(func(_ context.Context, mdl *llm_provider_model_entity.LLMProviderModel) error {
			So(mdl.ID, ShouldEqual, 11)
			So(mdl.ModelID, ShouldEqual, "claude-3-5-sonnet") // 可编辑字段被覆盖
			So(mdl.ContextWindow, ShouldEqual, 200000)
			So(mdl.MaxOutput, ShouldEqual, 8192)
			So(mdl.ModelKey, ShouldEqual, "mk-1") // 稳定 key 不变
			return nil
		})
	m.providers.EXPECT().CreateModel(gomock.Any(), gomock.AssignableToTypeOf(&llm_provider_model_entity.LLMProviderModel{})).
		DoAndReturn(func(_ context.Context, mdl *llm_provider_model_entity.LLMProviderModel) error {
			So(mdl.ProviderID, ShouldEqual, 5)
			So(mdl.ModelKey, ShouldEqual, "mk-2")
			So(mdl.ModelID, ShouldEqual, "claude-3-5-haiku")
			So(mdl.ContextWindow, ShouldEqual, 100000)
			So(mdl.Enabled, ShouldEqual, llm_provider_model_entity.EnabledOff)
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{
			{
				ProviderKey: "k1", Name: "New", Enabled: true, DefaultModelKey: "mk-1",
				Models: []data_svc.BundleLLMProviderModel{
					{ModelKey: "mk-1", ModelID: "claude-3-5-sonnet", ContextWindow: 200000, MaxOutput: 8192, Enabled: true},
					{ModelKey: "mk-2", ModelID: "claude-3-5-haiku", ContextWindow: 100000, MaxOutput: 4096, Enabled: false},
				},
			},
		}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("overwrite 按 ModelKey upsert 子模型,保留 token 元数据", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionOverwrite,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
	})
}

func TestApplyImport_Org_TwoPassBackfill(t *testing.T) {
	m := setupDataSvcTest(t)
	// PreviewImport calls providers+devices+depts once each.
	// applyProviders/applyRemoteDevices each call their respective List once.
	// applyDepartments uses FindByName (not List). agents.List is never called.
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)
	// agents.List is NOT called (preview doesn't call it, applyAgents uses ListByDepartment)

	// 部门两个:Eng(根) + Backend(parent=Eng);Eng.LeadAgentKey 指向 Lead
	// Agent 两个:Lead(部门 Eng) + IC(部门 Backend,parent Lead)

	// applyDepartments calls FindByName for each dept (Eng: parentID=0, Backend: parentID=100)
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).Return(nil, nil)
	m.depts.EXPECT().FindByName(gomock.Any(), "Backend", int64(100)).Return(nil, nil)

	// applyAgents calls ListByDepartment per agent
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(100)).Return([]*agent_entity.Agent{}, nil)
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(101)).Return([]*agent_entity.Agent{}, nil)

	m.depts.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error {
			switch d.Name {
			case "Eng":
				d.ID = 100
				So(d.ParentID, ShouldEqual, 0)
			case "Backend":
				d.ID = 101
				So(d.ParentID, ShouldEqual, 100) // 已通过 keymap 解析到 Eng
			}
			return nil
		}).Times(2)
	m.agents.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&agent_entity.Agent{})).
		DoAndReturn(func(_ context.Context, a *agent_entity.Agent) error {
			switch a.Name {
			case "Lead":
				a.ID = 200
				So(a.DepartmentID, ShouldEqual, 100)
				So(a.ParentAgentID, ShouldEqual, 0) // 第一遍尚未回填
				So(a.MemoryEnabled, ShouldBeTrue)
			case "IC":
				a.ID = 201
				So(a.DepartmentID, ShouldEqual, 101)
				So(a.ParentAgentID, ShouldEqual, 0) // 第一遍尚未回填
				So(a.MemoryEnabled, ShouldBeTrue)
			}
			return nil
		}).Times(2)

	// backfillOrg: Find Eng dept (ID=100) to set LeadAgentID=200
	m.depts.EXPECT().Find(gomock.Any(), int64(100)).Return(&department_entity.Department{ID: 100, Name: "Eng"}, nil)
	// backfillOrg: Find IC agent (ID=201) to set ParentAgentID=200
	m.agents.EXPECT().Find(gomock.Any(), int64(201)).Return(&agent_entity.Agent{ID: 201, Name: "IC"}, nil)

	// 第二遍:Update Eng 把 LeadAgentID=200,UpdateRow IC 把 ParentAgentID=200
	// (UpdateRow 只落 Agent 行,不碰执行设置)。
	m.depts.EXPECT().Update(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error {
			So(d.ID, ShouldEqual, 100)
			So(d.LeadAgentID, ShouldEqual, 200)
			return nil
		})
	m.agents.EXPECT().UpdateRow(gomock.Any(), gomock.AssignableToTypeOf(&agent_entity.Agent{})).
		DoAndReturn(func(_ context.Context, a *agent_entity.Agent) error {
			So(a.ID, ShouldEqual, 201)
			So(a.ParentAgentID, ShouldEqual, 200)
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				{ExportKey: "dept-eng", Name: "Eng", ParentKey: "", LeadAgentKey: "ag-lead"},
				{ExportKey: "dept-be", Name: "Backend", ParentKey: "dept-eng"},
			},
			Agents: []data_svc.BundleAgent{
				{ExportKey: "ag-lead", Name: "Lead", DepartmentKey: "dept-eng"},
				{ExportKey: "ag-ic", Name: "IC", DepartmentKey: "dept-be", ParentAgentKey: "ag-lead"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("org 两遍 backfill 串好 parent/lead", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 4)
	})
}

func TestApplyImport_Org_OverwriteExistingDept(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	// depts.List called once in PreviewImport; existing Eng causes conflict for bundle Eng
	m.depts.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		{ID: 10, Name: "Eng", ParentID: 0},
	}, nil).Times(1)

	// applyDepartments: FindByName finds the existing dept (same name, same parent)
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).
		Return(&department_entity.Department{ID: 10, Name: "Eng", ParentID: 0}, nil)

	// overwrite calls Update
	m.depts.EXPECT().Update(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error {
			So(d.ID, ShouldEqual, 10)
			So(d.Description, ShouldEqual, "Engineering team")
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				// Same name "Eng" → conflict detected by PreviewImport → overwrite fallback used
				{ExportKey: "dept-eng", Name: "Eng", Description: "Engineering team", ParentKey: ""},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("overwrite 已有部门调 Update", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionOverwrite,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
	})
}

func TestApplyImport_Org_OverwriteExistingAgent(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	// No local depts or agents — no conflict detected by PreviewImport
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	// applyDepartments: new dept, create
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).Return(nil, nil)
	m.depts.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error {
			d.ID = 10
			return nil
		})

	// applyAgents: ListByDepartment returns existing agent "Lead" for overwrite
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(10)).
		Return([]*agent_entity.Agent{{ID: 20, Name: "Lead", DepartmentID: 10}}, nil)
	m.agents.EXPECT().UpdateRow(gomock.Any(), gomock.AssignableToTypeOf(&agent_entity.Agent{})).
		DoAndReturn(func(_ context.Context, a *agent_entity.Agent) error {
			So(a.ID, ShouldEqual, 20)
			So(a.Description, ShouldEqual, "lead agent")
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				{ExportKey: "dept-eng", Name: "Eng", ParentKey: ""},
			},
			Agents: []data_svc.BundleAgent{
				// Same name "Lead" so ListByDepartment finds it; explicit action=overwrite
				{ExportKey: "ag-lead", Name: "Lead", Description: "lead agent", DepartmentKey: "dept-eng"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("overwrite 已有 agent 调 Update (explicit action)", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw,
			// Explicitly override action for this agent
			Actions: map[string]data_svc.ItemAction{
				"organization:ag-lead": data_svc.ActionOverwrite,
			},
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)   // dept created
		So(res.Counts["overwrote"], ShouldEqual, 1) // agent overwrote
	})
}

func TestPreviewImport_OrgScope_AgentsAndDepts(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil)
	m.depts.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		{ID: 10, Name: "Eng", ParentID: 0},
	}, nil)

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				{ExportKey: "dept-eng", Name: "Eng", ParentKey: ""},            // conflict (same root name)
				{ExportKey: "dept-be", Name: "Backend", ParentKey: "dept-eng"}, // parent in bundle → no dangling
				{ExportKey: "dept-x", Name: "X", ParentKey: "dept-missing"},    // parent NOT in bundle → dangling
			},
			Agents: []data_svc.BundleAgent{
				{ExportKey: "ag-1", Name: "A1", DepartmentKey: "dept-eng"},  // dept in bundle
				{ExportKey: "ag-2", Name: "A2", DepartmentKey: "dept-gone"}, // dept NOT in bundle → dangling
				{ExportKey: "ag-3", Name: "A3"},                             // root agent, no refs
				{ExportKey: "ag-4", Name: "A4", ParentAgentKey: "ag-gone"},  // parent NOT in bundle → dangling
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("org preview: conflict, dangling dept parent, dangling agent refs", t, func() {
		pv, err := m.svc.PreviewImport(m.ctx, raw)
		So(err, ShouldBeNil)
		So(pv.Items, ShouldHaveLength, 7)

		// Find Eng dept item — should be conflict
		var engItem data_svc.ImportItem
		for _, it := range pv.Items {
			if it.Scope == string(data_svc.ScopeOrganization) && it.Name == "Eng" {
				engItem = it
			}
		}
		So(engItem.Conflict, ShouldBeTrue)
		So(engItem.DefaultAction, ShouldEqual, data_svc.ActionSkip)
	})
}

func TestExport_RemoteDevices(t *testing.T) {
	m := setupDataSvcTest(t)
	m.devices.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
		{ID: 1, InstanceUUID: "uuid-1", Name: "Server1", URL: "http://x", TLSCertPEM: "pem"},
	}, nil)

	Convey("export remote-devices scope without secrets", t, func() {
		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{
			Scopes:         []string{string(data_svc.ScopeRemoteDevices)},
			IncludeSecrets: false,
		})
		So(err, ShouldBeNil)
		var b data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &b), ShouldBeNil)
		So(b.Items.RemoteDevices, ShouldHaveLength, 1)
		So(b.Items.RemoteDevices[0].InstanceUUID, ShouldEqual, "uuid-1")
		So(b.Items.RemoteDevices[0].TLSCertPEM, ShouldEqual, "") // scrubbed
	})
}

func TestApplyImport_RemoteDevice_Create(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{}, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	m.devices.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&paired_agentred_entity.PairedAgentred{})).
		DoAndReturn(func(_ context.Context, d *paired_agentred_entity.PairedAgentred) error {
			So(d.InstanceUUID, ShouldEqual, "uuid-1")
			So(d.Name, ShouldEqual, "Server1")
			d.ID = 50
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeRemoteDevices)},
		Items: data_svc.BundleItems{
			RemoteDevices: []data_svc.BundleRemoteDevice{
				{InstanceUUID: "uuid-1", Name: "Server1", URL: "http://x"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("create 远端设备", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)
	})
}

func TestApplyImport_RemoteDevice_Skip(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*paired_agentred_entity.PairedAgentred{{ID: 5, InstanceUUID: "uuid-1", Name: "S1"}}
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeRemoteDevices)},
		Items: data_svc.BundleItems{
			RemoteDevices: []data_svc.BundleRemoteDevice{
				{InstanceUUID: "uuid-1", Name: "S1"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("skip 远端设备冲突", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionSkip,
		})
		So(err, ShouldBeNil)
		So(res.Counts["skipped"], ShouldEqual, 1)
	})
}

func TestApplyImport_RemoteDevice_Overwrite(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*paired_agentred_entity.PairedAgentred{{ID: 5, InstanceUUID: "uuid-1", Name: "S1", TLSMode: "none"}}
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	// updateRemoteDevice calls UpdateTLS + UpdateEndpoint + Rename
	m.devices.EXPECT().UpdateTLS(gomock.Any(), int64(5), gomock.Any(), gomock.Any()).Return(nil)
	m.devices.EXPECT().UpdateEndpoint(gomock.Any(), int64(5), gomock.Any(), gomock.Any()).Return(nil)
	m.devices.EXPECT().Rename(gomock.Any(), int64(5), "S1 Renamed").Return(nil)

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeRemoteDevices)},
		Items: data_svc.BundleItems{
			RemoteDevices: []data_svc.BundleRemoteDevice{
				{InstanceUUID: "uuid-1", Name: "S1 Renamed"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("overwrite 远端设备调 UpdateTLS+Rename", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionOverwrite,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
	})
}

func TestApplyImport_Agent_CreateGuardedByExisting(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	// No local depts — no conflict in preview
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	// dept is new
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).Return(nil, nil)
	m.depts.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error {
			d.ID = 10
			return nil
		})

	// agent "Coder" already exists in dept 10 — apply-time conflict
	existingAgent := &agent_entity.Agent{ID: 77, Name: "Coder", DepartmentID: 10}
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(10)).
		Return([]*agent_entity.Agent{existingAgent}, nil)
	// Create must NOT be called — no EXPECT().Create

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				{ExportKey: "dept-eng", Name: "Eng"},
			},
			Agents: []data_svc.BundleAgent{
				{ExportKey: "ag-coder", Name: "Coder", DepartmentKey: "dept-eng"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("agent create guarded by existing local: skipped, keymap wired to existing ID", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["skipped"], ShouldEqual, 1) // agent silently skipped
		So(res.Counts["created"], ShouldEqual, 1) // dept still created
	})
}

func TestApplyImport_NestedDept_CreateGuardedByExisting(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	// No local depts — no conflict in preview (child dept can't be compared without parent resolution)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	// Root Eng dept is new
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).Return(nil, nil)
	m.depts.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error {
			if d.Name == "Eng" {
				d.ID = 10
			}
			return nil
		})

	// Child "Backend" already exists under Eng (parentID=10) at apply-time
	existingChild := &department_entity.Department{ID: 55, Name: "Backend", ParentID: 10}
	m.depts.EXPECT().FindByName(gomock.Any(), "Backend", int64(10)).Return(existingChild, nil)
	// Create for Backend must NOT be called

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				{ExportKey: "dept-eng", Name: "Eng", ParentKey: ""},
				{ExportKey: "dept-be", Name: "Backend", ParentKey: "dept-eng"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("nested dept create guarded by existing: skipped, keymap wired to existing ID", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["skipped"], ShouldEqual, 1) // Backend silently skipped
		So(res.Counts["created"], ShouldEqual, 1) // Eng created
	})
}

func TestApplyImport_RemoteDevice_Overwrite_UpdatesURL(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*paired_agentred_entity.PairedAgentred{{
		ID:                5,
		InstanceUUID:      "uuid-1",
		Name:              "OldName",
		URL:               "ws://old-host:9000",
		DaemonFingerprint: "old-fp",
		TLSMode:           "default",
	}}
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	m.devices.EXPECT().UpdateTLS(gomock.Any(), int64(5), gomock.Any(), gomock.Any()).Return(nil)
	// Key assertion: UpdateEndpoint must be called with new URL + fingerprint
	m.devices.EXPECT().UpdateEndpoint(gomock.Any(), int64(5), "ws://new-host:9000", devicefp.Carrier("new-fp")).Return(nil)
	m.devices.EXPECT().Rename(gomock.Any(), int64(5), "NewName").Return(nil)

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeRemoteDevices)},
		Items: data_svc.BundleItems{
			RemoteDevices: []data_svc.BundleRemoteDevice{
				{
					InstanceUUID:      "uuid-1",
					Name:              "NewName",
					URL:               "ws://new-host:9000",
					DaemonFingerprint: "new-fp",
					TLSMode:           "default",
				},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("overwrite 远端设备时 URL 和 DaemonFingerprint 被持久化", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionOverwrite,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
	})
}

func TestApplyImport_Org_SkipAgent(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	// dept create
	m.depts.EXPECT().FindByName(gomock.Any(), "Eng", int64(0)).Return(nil, nil)
	m.depts.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&department_entity.Department{})).
		DoAndReturn(func(_ context.Context, d *department_entity.Department) error { d.ID = 10; return nil })

	// agent skip — ListByDepartment returns existing match
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(10)).
		Return([]*agent_entity.Agent{{ID: 20, Name: "Lead", DepartmentID: 10}}, nil)

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items: data_svc.BundleItems{
			Departments: []data_svc.BundleDepartment{
				{ExportKey: "dept-eng", Name: "Eng"},
			},
			Agents: []data_svc.BundleAgent{
				{ExportKey: "ag-lead", Name: "Lead", DepartmentKey: "dept-eng"},
			},
		},
	}
	raw, _ := json.Marshal(bundle)

	Convey("skip agent via explicit action", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw,
			Actions: map[string]data_svc.ItemAction{
				"organization:ag-lead": data_svc.ActionSkip,
			},
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["skipped"], ShouldEqual, 1)
		So(res.Counts["created"], ShouldEqual, 1)
	})
}

func TestApplyImport_Provider_Duplicate(t *testing.T) {
	m := setupDataSvcTest(t)
	existing := []*llm_provider_entity.LLMProvider{{ID: 5, ProviderKey: "k1", Name: "P1"}}
	m.providers.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)

	// Duplicate 创建新行(新 UUID key + (copy) 后缀),模型重 mint 新 ModelKey,
	// 默认 key 也重映射到新 key(本地已有同 key 模型,唯一索引不允许复用)。
	m.providers.EXPECT().CreateWithModels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, defaultKey string) error {
			// uniqueName appends " (copy)" since "P1" is taken
			So(p.Name, ShouldEqual, "P1 (copy)")
			So(p.ProviderKey, ShouldNotEqual, "k1")
			So(models, ShouldHaveLength, 1)
			So(models[0].ModelKey, ShouldNotEqual, "mk-1") // 重 mint,不复用旧 key
			So(models[0].ModelID, ShouldEqual, "claude-3-5-sonnet")
			So(defaultKey, ShouldEqual, models[0].ModelKey) // 默认 key 重映射
			p.ID = 99
			return nil
		})

	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	bundle := data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeLLMProviders)},
		Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{
			{
				ProviderKey: "k1", Name: "P1", Type: "anthropic",
				Enabled: true, DefaultModelKey: "mk-1",
				Models: []data_svc.BundleLLMProviderModel{
					{ModelKey: "mk-1", ModelID: "claude-3-5-sonnet", Enabled: true},
				},
			},
		}},
	}
	raw, _ := json.Marshal(bundle)

	Convey("duplicate 走 uniqueName 加 (copy) 后缀", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw, FallbackStrategy: data_svc.ActionDuplicate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["duplicated"], ShouldEqual, 1)
	})
}

// 导入的成员不携带记忆开关；新建副本必须显式打开记忆，不能依赖 gorm 的 default:1。
func TestApplyImport_Agent_DuplicateKeepsMemoryOn(t *testing.T) {
	m := setupDataSvcTest(t)
	m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
	m.depts.EXPECT().List(gomock.Any()).Return(nil, nil).Times(1)
	m.agents.EXPECT().ListByDepartment(gomock.Any(), int64(0)).
		Return([]*agent_entity.Agent{{ID: 20, Name: "Solo"}}, nil)
	m.agents.EXPECT().Create(gomock.Any(), gomock.AssignableToTypeOf(&agent_entity.Agent{})).
		DoAndReturn(func(_ context.Context, a *agent_entity.Agent) error {
			So(a.Name, ShouldEqual, "Solo (copy)")
			So(a.MemoryEnabled, ShouldBeTrue)
			a.ID = 201
			return nil
		})
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()

	raw, _ := json.Marshal(data_svc.BundleV1{
		Format: data_svc.BundleFormat, Version: 1,
		Scopes: []string{string(data_svc.ScopeOrganization)},
		Items:  data_svc.BundleItems{Agents: []data_svc.BundleAgent{{ExportKey: "ag-1", Name: "Solo"}}},
	})
	Convey("导入成员时选 duplicate，副本保留默认开启的记忆", t, func() {
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw: raw,
			Actions: map[string]data_svc.ItemAction{
				"organization:ag-1": data_svc.ActionDuplicate,
			},
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["duplicated"], ShouldEqual, 1)
	})
}

// Given 供应商下的模型含仅文本与支持图片两种标记,
// When  导出备份，以及按新建、覆盖（已有与新增模型）与旧格式（无 textOnly 键）导入,
// Then  仅文本标记往返保留，旧备份缺省一律按支持图片（false）导入。
func TestExportAndImport_LLMProviders_TextOnlyRoundTripAndLegacyDefault(t *testing.T) {
	Convey("导出携带仅文本标记，支持图片时省略该键", t, func() {
		m := setupDataSvcTest(t)
		m.providers.EXPECT().List(gomock.Any()).Return([]*llm_provider_entity.LLMProvider{
			{ID: 1, ProviderKey: "k-rt", Type: "anthropic", Name: "P", Enabled: llm_provider_entity.EnabledOn, DefaultModelKey: "m-text", Status: consts.ACTIVE},
		}, nil)
		m.providers.EXPECT().ListModels(gomock.Any(), int64(1)).Return([]*llm_provider_model_entity.LLMProviderModel{
			{ID: 10, ProviderID: 1, ModelKey: "m-text", ModelID: "deepseek-r1", Name: "R1", Enabled: llm_provider_model_entity.EnabledOn, TextOnly: true, Status: consts.ACTIVE},
			{ID: 11, ProviderID: 1, ModelKey: "m-img", ModelID: "claude-sonnet", Name: "Sonnet", Enabled: llm_provider_model_entity.EnabledOn, TextOnly: false, Status: consts.ACTIVE},
		}, nil)

		res, err := m.svc.Export(m.ctx, &data_svc.ExportRequest{Scopes: []string{string(data_svc.ScopeLLMProviders)}})
		So(err, ShouldBeNil)

		var bundle data_svc.BundleV1
		So(json.Unmarshal(res.JSON, &bundle), ShouldBeNil)
		So(bundle.Items.LLMProviders, ShouldHaveLength, 1)
		So(bundle.Items.LLMProviders[0].Models, ShouldHaveLength, 2)
		So(bundle.Items.LLMProviders[0].Models[0].TextOnly, ShouldBeTrue)
		So(bundle.Items.LLMProviders[0].Models[1].TextOnly, ShouldBeFalse)
		So(string(res.JSON), ShouldContainSubstring, `"textOnly": true`)
		So(string(res.JSON), ShouldNotContainSubstring, `"textOnly": false`)
	})

	Convey("新建导入保留仅文本，旧备份缺省 textOnly 键按支持图片导入", t, func() {
		m := setupDataSvcTest(t)
		m.providers.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
		m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
		m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
		m.providers.EXPECT().CreateWithModels(gomock.Any(), gomock.Any(), gomock.Any(), "m-text").
			DoAndReturn(func(_ context.Context, p *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, _ string) error {
				So(models, ShouldHaveLength, 2)
				So(models[0].ModelKey, ShouldEqual, "m-text")
				So(models[0].TextOnly, ShouldBeTrue)
				So(models[1].ModelKey, ShouldEqual, "m-legacy")
				So(models[1].TextOnly, ShouldBeFalse)
				p.ID = 200
				return nil
			})
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()

		// 显式手写原始 JSON：m-legacy 完全不含 textOnly 键，模拟早先导出的备份。
		raw := []byte(`{"format":"agentre-data-bundle","version":1,"scopes":["llm-providers"],"items":{"llmProviders":[{"providerKey":"k-new","name":"P","type":"anthropic","enabled":true,"defaultModelKey":"m-text","models":[{"modelKey":"m-text","modelId":"deepseek-r1","name":"R1","enabled":true,"textOnly":true},{"modelKey":"m-legacy","modelId":"gpt-4o","name":"4o","enabled":true}]}]}}`)
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionCreate,
		})
		So(err, ShouldBeNil)
		So(res.Counts["created"], ShouldEqual, 1)
	})

	Convey("覆盖导入更新已有模型并新建缺失模型的仅文本标记", t, func() {
		m := setupDataSvcTest(t)
		existing := []*llm_provider_entity.LLMProvider{
			{ID: 5, ProviderKey: "k-ov", Name: "Old", Type: "anthropic", Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE},
		}
		m.providers.EXPECT().List(gomock.Any()).Return(existing, nil).Times(2)
		m.devices.EXPECT().List(gomock.Any()).Return(nil, nil).Times(2)
		m.depts.EXPECT().List(gomock.Any()).Return(nil, nil)
		m.providers.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
		m.providers.EXPECT().FindModelByKey(gomock.Any(), "m-upd").Return(&llm_provider_model_entity.LLMProviderModel{
			ID: 11, ProviderID: 5, ModelKey: "m-upd", ModelID: "deepseek-r1", TextOnly: false, Enabled: llm_provider_model_entity.EnabledOn,
		}, nil)
		m.providers.EXPECT().FindModelByKey(gomock.Any(), "m-add").Return(nil, nil)
		m.providers.EXPECT().UpdateModel(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, mdl *llm_provider_model_entity.LLMProviderModel) error {
				So(mdl.ModelKey, ShouldEqual, "m-upd")
				So(mdl.TextOnly, ShouldBeTrue)
				return nil
			})
		m.providers.EXPECT().CreateModel(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, mdl *llm_provider_model_entity.LLMProviderModel) error {
				So(mdl.ModelKey, ShouldEqual, "m-add")
				So(mdl.TextOnly, ShouldBeTrue)
				return nil
			})
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()

		raw, _ := json.Marshal(data_svc.BundleV1{
			Format: data_svc.BundleFormat, Version: 1,
			Scopes: []string{string(data_svc.ScopeLLMProviders)},
			Items: data_svc.BundleItems{LLMProviders: []data_svc.BundleLLMProvider{{
				ProviderKey: "k-ov", Name: "New", Type: "anthropic", Enabled: true, DefaultModelKey: "m-upd",
				Models: []data_svc.BundleLLMProviderModel{
					{ModelKey: "m-upd", ModelID: "deepseek-r1", Enabled: true, TextOnly: true},
					{ModelKey: "m-add", ModelID: "deepseek-chat", Enabled: true, TextOnly: true},
				},
			}}},
		})
		res, err := m.svc.ApplyImport(m.ctx, &data_svc.ApplyImportRequest{
			Raw:              raw,
			FallbackStrategy: data_svc.ActionOverwrite,
		})
		So(err, ShouldBeNil)
		So(res.Counts["overwrote"], ShouldEqual, 1)
	})
}
