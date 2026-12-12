package ctl_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc/mock_ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// V33（spec 2026-12-10 :116）：成员跟随 CLI 的默认模型时，桌面执行者在 get agent 里写出 CLI
// 默认实际是哪个型号——与成员详情同一条本机 CLI 模型目录（ListEngineProfileCLIModels，设备空 =
// 本机）。解析不出时写一句简短原因；list 不查目录。

// cliDefaultResources：成员 5 走 CLI 登录（引擎 30）、跟随 CLI 默认；成员 6 交给 CLI 的是 opus；
// 成员 7 的引擎绑提供方。
func cliDefaultResources(cat CLIModelCatalog) Resources {
	f := fakeResourceData()
	f.engines = append(f.engines, &agentrewire.CtlEngine{Id: 30, Name: "claude-cli", Type: "claudecode"})
	f.agents = []*agentrewire.CtlAgent{
		{Id: 5, Name: "plain-cli", EngineId: 30},
		{Id: 6, Name: "cli-dev", EngineId: 30, EffectiveCliModel: "opus"},
		{Id: 7, Name: "bound", EngineId: 31, EffectiveModelId: 21},
	}
	r := f.resources()
	r.CLIModels = cat
	return r
}

func getAgentDoc(t *testing.T, h *ctlHandler, id string) *agentrewire.CtlAgent {
	t.Helper()
	resp := decodeCtlResponse(t, postResources(t, h, testToken, `{"get":{"kind":"CTL_KIND_AGENT","id":"`+id+`"}}`))
	a := resp.GetGet().GetResource().GetAgent()
	require.NotNil(t, a)
	return a
}

func TestGetAgent_GivenTheAgentFollowsTheCLIDefault_ThenTheLocalCLICatalogNamesTheModel(t *testing.T) {
	cat := mock_ctl_svc.NewMockCLIModelCatalog(gomock.NewController(t))
	cat.EXPECT().ListEngineProfileCLIModels(gomock.Any(), &engine_profile_svc.ListEngineProfileCLIModelsRequest{EngineProfileID: 30}).
		Return(&engine_profile_svc.ListCLIModelsResponse{
			Models:         []agentruntime.CLIModel{{Value: "sonnet", DisplayName: "Sonnet"}, {Value: "default", DisplayName: "Opus", ModelID: "claude-opus-5"}},
			EffectiveValue: "default", EffectiveModelID: "claude-opus-5",
		}, nil)
	a := getAgentDoc(t, newResourceHandler(cliDefaultResources(cat)), "5")
	assert.Equal(t, "Opus", a.GetCliDefaultModel())
	assert.Empty(t, a.GetCliDefaultUnresolved())
}

func TestGetAgent_GivenTheCLIDefaultCannotBeResolved_ThenAShortReasonAndNoModel(t *testing.T) {
	cases := map[string]struct {
		resp   *engine_profile_svc.ListCLIModelsResponse
		err    error
		reason string
	}{
		"the CLI query fails (first line kept)": {
			resp:   &engine_profile_svc.ListCLIModelsResponse{Error: "claude: executable file not found in $PATH\nsearched: /usr/bin"},
			reason: "claude: executable file not found in $PATH"},
		"the service refuses": {err: assert.AnError, reason: assert.AnError.Error()},
		"the catalog names no default": {
			resp:   &engine_profile_svc.ListCLIModelsResponse{Models: []agentruntime.CLIModel{{Value: "opus", DisplayName: "Opus"}}},
			reason: "the CLI did not report its default model"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cat := mock_ctl_svc.NewMockCLIModelCatalog(gomock.NewController(t))
			cat.EXPECT().ListEngineProfileCLIModels(gomock.Any(), gomock.Any()).Return(c.resp, c.err)
			a := getAgentDoc(t, newResourceHandler(cliDefaultResources(cat)), "5")
			assert.Empty(t, a.GetCliDefaultModel())
			assert.Equal(t, c.reason, a.GetCliDefaultUnresolved())
		})
	}
}

// Given 成员不是跟随 CLI 默认（交给 CLI 的模型已定、引擎绑提供方），或请求是 list，When 读，
// Then 不查 CLI 目录（mock 没有任何期望，一查就红），两格都空。
func TestGetAgent_GivenNoCLIDefaultToResolveOrAList_ThenTheCatalogIsNotAsked(t *testing.T) {
	cat := mock_ctl_svc.NewMockCLIModelCatalog(gomock.NewController(t))
	h := newResourceHandler(cliDefaultResources(cat))
	for _, id := range []string{"6", "7"} {
		a := getAgentDoc(t, h, id)
		assert.Empty(t, a.GetCliDefaultModel(), id)
		assert.Empty(t, a.GetCliDefaultUnresolved(), id)
	}
	resp := decodeCtlResponse(t, postResources(t, h, testToken, `{"list":{"kind":"CTL_KIND_AGENT"}}`))
	for _, it := range resp.GetList().GetItems() {
		assert.Empty(t, it.GetAgent().GetCliDefaultModel())
		assert.Empty(t, it.GetAgent().GetCliDefaultUnresolved())
	}
}
