package ctl_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/llm_provider_svc"
	"github.com/agentre-hub/agentre/internal/service/project_location_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 生产网关把服务层的读模型投影成 ctl 文档；这里钉死每个字段的来处。

func TestAgentDocFrom(t *testing.T) {
	got := agentDocFrom(&department_svc.AgentItem{
		ID: 3, SyncID: "01AG3", Name: "architect", Description: "d", DepartmentID: 2, Pinned: true,
		AvatarColor: "blue", AvatarIcon: "bot", SystemBadge: "system",
	})
	assert.Equal(t, &agentrewire.CtlAgent{
		Id: 3, SyncId: "01AG3", Name: "architect", Description: "d", DepartmentId: 2, Pinned: true,
		AvatarColor: "blue", AvatarIcon: "bot", SystemBadge: "system",
	}, got, "没有生效的引擎配置：engineId 为 0")
}

// Given 组织视图给出成员生效的引擎配置（成员自己指定的，或沿部门链 / 账号默认继承来的）
// When 投影成 ctl 文档 Then engineId 是那份配置的 id（与 CtlEngine.id 同一套），engineFollows
// 说它是不是继承来的。
func TestAgentDocFrom_GivenAnEffectiveEngineThenEngineIDAndWhetherItIsInherited(t *testing.T) {
	for source, follows := range map[string]bool{
		department_svc.EngineSourceMember:         false,
		department_svc.EngineSourceDepartment:     true,
		department_svc.EngineSourceAccountDefault: true,
	} {
		got := agentDocFrom(&department_svc.AgentItem{ID: 3, Name: "architect",
			EffectiveEngine: &department_svc.EffectiveEngineView{EngineProfileID: 31, EngineProfileName: "claude-main", Source: source}})
		assert.Equal(t, int64(31), got.GetEngineId(), source)
		assert.Equal(t, follows, got.GetEngineFollows(), source)
	}
}

func TestDepartmentDocFrom(t *testing.T) {
	got := departmentDocFrom(&department_svc.DepartmentItem{
		ID: 2, Name: "eng", Description: "d", Icon: "i", AccentColor: "red", ParentID: 1, LeadAgentID: 3,
	})
	assert.Equal(t, &agentrewire.CtlDepartment{
		Id: 2, Name: "eng", Description: "d", Icon: "i", AccentColor: "red", ParentId: 1, LeadAgentId: 3,
	}, got)
}

func TestProjectDocFrom(t *testing.T) {
	got := projectDocFrom(
		&project_entity.Project{ID: 1, ParentID: 0, Name: "agentre", Icon: "i", Color: "c", Description: "d", Path: "/src/agentre",
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "01PROJ"}},
		[]*project_svc.ProjectAgentMember{{AgentID: 3}, {AgentID: 4}},
		[]*project_location_svc.ProjectLocationView{{DeviceFingerprint: "sha256:ab", DeviceName: "box", Path: "/srv/agentre"}},
	)
	assert.Equal(t, &agentrewire.CtlProject{
		Id: 1, Name: "agentre", Icon: "i", Color: "c", Description: "d", Path: "/src/agentre", SyncId: "01PROJ",
		MemberAgentIds: []int64{3, 4},
		Locations:      []*agentrewire.CtlProjectLocation{{DeviceId: "sha256:ab", DeviceName: "box", Path: "/srv/agentre"}},
	}, got)
}

func TestProviderDocFrom_UsesServiceMask(t *testing.T) {
	got := providerDocFrom(&llm_provider_svc.ProviderItem{ //nolint:gosec // 掩码后的假数据，不是凭据。
		ID: 1, ProviderKey: "pk-1", Name: "anthropic", Type: "anthropic", BaseURL: "https://x", Enabled: true,
		MaskedAPIKey: "sk-a••••••1111", HasAPIKey: true, DefaultModelKey: "mk-1",
	}, 2)
	assert.Equal(t, &agentrewire.CtlProvider{ //nolint:gosec // 掩码后的假数据，不是凭据。
		Id: 1, Name: "anthropic", Type: "anthropic", BaseUrl: "https://x", Enabled: true,
		ApiKey: "sk-a••••••1111", ApiKeySet: true, DefaultModelKey: "mk-1", BackendRefs: 2, SyncId: "pk-1",
	}, got, "provider key 就是提供方的同步标识")
}

func TestModelDocFrom(t *testing.T) {
	got := modelDocFrom(&llm_provider_svc.ModelItem{
		ID: 21, ProviderID: 1, ModelKey: "mk-1", ModelID: "claude-opus-5", Name: "Opus",
		ContextWindow: 200000, MaxOutput: 32000, Enabled: true, IsDefault: true, TextOnly: true,
	}, 1)
	assert.Equal(t, &agentrewire.CtlModel{
		Id: 21, ProviderId: 1, Key: "mk-1", ModelId: "claude-opus-5", Name: "Opus",
		ContextWindow: 200000, EffectiveContextWindow: 200000,
		MaxOutput: 32000, Enabled: true, IsDefault: true, TextOnly: true, BackendRefs: 1,
	}, got)

	// 留空 = 跟随模型资料:写入用的那一格仍是空,另报此刻实际会用的数字。
	follows := modelDocFrom(&llm_provider_svc.ModelItem{ID: 22, ModelID: "glm-5.4", CatalogContextWindow: 1_000_000}, 0)
	assert.Zero(t, follows.GetContextWindow())
	assert.EqualValues(t, 1_000_000, follows.GetEffectiveContextWindow())
	filled := modelDocFrom(&llm_provider_svc.ModelItem{ContextWindow: 600_000, CatalogContextWindow: 1_000_000}, 0)
	assert.EqualValues(t, 600_000, filled.GetEffectiveContextWindow())
}

// 生产网关要把设备清单接上：自动化的两个设备字段靠它把名字解析成指纹，也靠它把指纹写回名字。
func TestProductionResources_GivenDeviceFieldsThenTheDeviceCatalogIsWired(t *testing.T) {
	res := ProductionResources()
	if res.Devices == nil {
		t.Fatal("设备清单没接上：自动化的设备字段就只剩指纹可写")
	}
	automations, ok := res.Automations.(automationSvcResources)
	if !ok || automations.devices == nil {
		t.Fatalf("自动化读网关没接设备清单：%T %+v", res.Automations, automations.devices)
	}
}
