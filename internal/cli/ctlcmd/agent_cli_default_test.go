package ctlcmd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// V33（spec 2026-12-10 :116）账号模式：账号 server 不查 CLI 目录，agrctl 与控制台的成员执行
// 设置同一个来源去查——派发计划里第一台能跑这位成员的设备，经 relay 问它的 CLI 模型目录。

// cliWorld 在账号假世界里加一份走 CLI 登录的引擎配置（30）与跟随它的成员 plain-cli（44）：
// 派发计划里笔记本离线，build-box 能跑。
func cliWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	e := w.srv.exec
	e.mu.Lock()
	e.items[agentrewire.CtlKind_CTL_KIND_ENGINE] = append(e.items[agentrewire.CtlKind_CTL_KIND_ENGINE],
		engineDoc(&agentrewire.CtlEngine{Id: 30, Name: "claude-cli", Type: "claudecode", ReasoningEffort: "high"}))
	e.items[agentrewire.CtlKind_CTL_KIND_AGENT] = append(e.items[agentrewire.CtlKind_CTL_KIND_AGENT],
		agentDoc(&agentrewire.CtlAgent{Id: 44, Name: "plain-cli", EngineId: 30, EngineFollows: true}))
	e.mu.Unlock()
	w.syncIDs()
	w.enginePlans["AG-44"] = &enginePlan{engineSync: "EN-30", engineName: "claude-cli", runtime: "claudecode", devices: []devSpec{
		{deviceName: "laptop", fingerprint: laptopFP, kind: "desktop", reasonCode: "offline", deviceID: 1},
		{deviceName: "build-box", fingerprint: boxFP, kind: "agentred", deviceID: 2},
	}}
	return w
}

func accountAgentModel(t *testing.T, name string) *settingView {
	t.Helper()
	r := runWith([]string{"get", "agent", name}, envMap(), term{})
	require.Equal(t, exitOK, r.code, r.stderr)
	var got agentModelView
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &got), r.stdout)
	return got.Model
}

func TestGetAgent_Account_GivenTheAgentFollowsTheCLIDefault_ThenTheFirstEligibleDeviceNamesTheModel(t *testing.T) {
	w := cliWorld(t)
	w.box.cliModels = func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error) {
		return &agentrewire.CLIModelsListResponse{
			Models:         []*agentrewire.CLIModel{{Value: "default", DisplayName: "Opus", ModelId: "claude-opus-5"}},
			EffectiveValue: "default", EffectiveModelId: "claude-opus-5",
		}, nil
	}
	wantSetting(t, "plain-cli model", accountAgentModel(t, "plain-cli"), "Opus (CLI default)", "engine")
	reqs := w.box.cliModelRequests()
	require.Len(t, reqs, 1, "asked the first eligible device, once")
	assert.Equal(t, "claudecode", reqs[0].GetBackendType())
	assert.Equal(t, "high", reqs[0].GetReasoningEffort())
	assert.Empty(t, w.laptop.cliModelRequests(), "the offline laptop is not the source")
	assert.Contains(t, w.planQueries(), "agent_sync_id=AG-44")
}

func TestGetAgent_Account_GivenTheDeviceCannotListTheCLIModels_ThenCLIDefaultWithTheReason(t *testing.T) {
	cliWorld(t) // box.cliModels 为 nil：答 CLI model discovery is not supported
	wantSetting(t, "plain-cli model", accountAgentModel(t, "plain-cli"),
		"CLI default (model not resolved: CLI model discovery is not supported)", "engine")
}

// Given 账号模式，When list agents、或 get 一位不跟随 CLI 默认的成员，Then 不问任何设备的 CLI 目录。
func TestListAndGetAgent_Account_GivenNoCLIDefaultToResolve_ThenNoDeviceIsAsked(t *testing.T) {
	w := cliWorld(t)
	r := runWith([]string{"list", "agents", "-o", "json"}, envMap(), term{})
	require.Equal(t, exitOK, r.code, r.stderr)
	assert.NotContains(t, r.stdout, `"model"`)
	r = runWith([]string{"get", "agent", "tester"}, envMap(), term{}) // codex-main 绑 openrouter
	require.Equal(t, exitOK, r.code, r.stderr)
	assert.Empty(t, w.box.cliModelRequests())
	assert.Empty(t, w.planQueries())
}
