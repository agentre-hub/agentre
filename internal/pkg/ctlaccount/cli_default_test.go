package ctlaccount

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// V33（spec 2026-12-10 :116）：成员跟随 CLI 的默认模型时，get agent 写出 CLI 默认实际是哪个
// 型号。账号模式与控制台的成员执行设置同一个来源：派发计划里第一台能跑它的设备，经 relay 查
// 它的 CLI 模型目录。解析不出时留一句简短原因，不猜。

func cliEngine() *agentrewire.CtlEngine {
	return &agentrewire.CtlEngine{Id: 6, Type: "claudecode", ReasoningEffort: "high",
		Env: map[string]string{"CLAUDE_CONFIG_DIR": "/srv/claude"}, ConfigJson: `{"defaultPermissionMode":"acceptEdits"}`}
}

func TestFollowsCLIDefault_GivenTheAgentsEngineAndEffectiveModel_ThenOnlyACLILoginWithoutACLIModelFollowsIt(t *testing.T) {
	cases := []struct {
		name   string
		engine *agentrewire.CtlEngine
		agent  *agentrewire.CtlAgent
		want   bool
	}{
		{"CLI login, nothing given to the CLI", cliEngine(), &agentrewire.CtlAgent{EngineId: 6}, true},
		{"CLI login, the member chose cli-default", cliEngine(), &agentrewire.CtlAgent{EngineId: 6,
			ModelOverride: &agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode"}, ModelOverrideApplicable: true}, true},
		{"CLI login, a model is given to the CLI", cliEngine(), &agentrewire.CtlAgent{EngineId: 6, EffectiveCliModel: "opus"}, false},
		{"bound to a provider", &agentrewire.CtlEngine{Id: 5, Type: "codex", ProviderId: 7}, &agentrewire.CtlAgent{EngineId: 5}, false},
		{"a runtime without member overrides", &agentrewire.CtlEngine{Id: 8, Type: "openclaw"}, &agentrewire.CtlAgent{EngineId: 8}, false},
		{"no engine", nil, &agentrewire.CtlAgent{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, FollowsCLIDefault(c.engine, c.agent))
		})
	}
}

func TestCLIDefaultModel_GivenTheCatalog_ThenTheDefaultEntrysDisplayNameElseTheModelID(t *testing.T) {
	models := []*agentrewire.CLIModel{{Value: "default", DisplayName: "Opus", ModelId: "claude-opus-5"}, {Value: "sonnet", DisplayName: "Sonnet"}}
	assert.Equal(t, "Opus", CLIDefaultModel(&agentrewire.CLIModelsListResponse{Models: models, EffectiveValue: "default", EffectiveModelId: "claude-opus-5"}))
	assert.Equal(t, "claude-opus-5", CLIDefaultModel(&agentrewire.CLIModelsListResponse{Models: models, EffectiveValue: "", EffectiveModelId: "claude-opus-5"}))
	assert.Equal(t, "", CLIDefaultModel(&agentrewire.CLIModelsListResponse{Models: models}))
}

// planServer 答 dispatch-target：body 是派发计划；记下每次的 query。
type planServer struct {
	body string
	err  error

	mu      sync.Mutex
	queries []string
}

func (s *planServer) GetRaw(_ context.Context, pathAndQuery string) ([]byte, error) {
	path, query, _ := strings.Cut(pathAndQuery, "?")
	if path != "/v1/workspace/dispatch-target" {
		return nil, errors.New("unexpected GET " + path)
	}
	s.mu.Lock()
	s.queries = append(s.queries, query)
	s.mu.Unlock()
	return []byte(s.body), s.err
}

func (*planServer) PostRaw(context.Context, string, []byte) ([]byte, error) {
	return nil, errors.New("unexpected write")
}

// cliModelsPeer 让每台设备答 CLI_MODELS_LIST，记下收到的请求与打开的目标。
type cliModelsPeer struct {
	t       *testing.T
	answers map[string]func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error)

	mu       sync.Mutex
	opened   []string
	requests []*agentrewire.CLIModelsListRequest
}

func (*cliModelsPeer) Close() {}

func (p *cliModelsPeer) Open(ctx context.Context, target string) (*relaypeer.Conn, error) {
	answer, ok := p.answers[target]
	require.True(p.t, ok, target)
	p.mu.Lock()
	p.opened = append(p.opened, target)
	p.mu.Unlock()
	registry := protorpc.NewRegistry()
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(context.Context, *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{Ok: true, ProtocolVersion: wireversion.Protocol}, nil
		})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_CLI_MODELS_LIST),
		func() *agentrewire.CLIModelsListRequest { return &agentrewire.CLIModelsListRequest{} },
		func(_ context.Context, req *agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error) {
			p.mu.Lock()
			p.requests = append(p.requests, req)
			p.mu.Unlock()
			return answer(req)
		})
	client, server := relaypeer.Pipe()
	go protorpc.NewConn(protorpc.NewPayloadFrameConn(server), registry).Serve(ctx)
	return relaypeer.OpenChannel(ctx, client, "credential")
}

func opusCatalog(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error) {
	return &agentrewire.CLIModelsListResponse{
		Models:         []*agentrewire.CLIModel{{Value: "default", DisplayName: "Opus", ModelId: "claude-opus-5"}},
		EffectiveValue: "default", EffectiveModelId: "claude-opus-5",
	}, nil
}

// twoDevicePlan：笔记本离线（不合格），build-box 能跑。
const twoDevicePlan = `{"code":0,"data":{"found":true,"engine":{"sync_id":"EN-6","name":"claude-cli","runtime":"claudecode"},
	"devices":[
		{"device_id":1,"device_fingerprint":"fp-laptop","device_name":"laptop","kind":"desktop","eligible":false,"reason":{"code":"offline"}},
		{"device_id":2,"device_fingerprint":"fp-box","device_name":"build-box","kind":"agentred","eligible":true}],
	"chosen":{"device_fingerprint":"fp-box","device_name":"build-box","kind":"agentred","engine_sync_id":"EN-6","runtime":"claudecode"}}}`

// Given 成员跟随 CLI 默认、派发计划里第一台合格的是 build-box，When 解析，Then 向它（而不是
// 排在前面但不合格的笔记本）查这份引擎配置的 CLI 目录，写出默认那一项的显示名；请求带上引擎
// 配置的运行时、环境、权限模式与力度（与控制台同一组查询参数）。
func TestResolveCLIDefault_GivenTheFirstEligibleDevice_ThenItsCLICatalogNamesTheModel(t *testing.T) {
	srv := &planServer{body: twoDevicePlan}
	peer := &cliModelsPeer{t: t, answers: map[string]func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error){
		relaypeer.MachineTarget("fp-box"): opusCatalog,
	}}
	agent := &agentrewire.CtlAgent{Id: 44, SyncId: "AG-44", EngineId: 6}
	New(Options{Server: srv, Peer: peer}).ResolveCLIDefault(context.Background(), agent, cliEngine())

	assert.Equal(t, "Opus", agent.GetCliDefaultModel())
	assert.Empty(t, agent.GetCliDefaultUnresolved())
	require.Len(t, srv.queries, 1)
	q, _ := url.ParseQuery(srv.queries[0])
	assert.Equal(t, url.Values{"agent_sync_id": {"AG-44"}}, q, "the member's own plan, no device or engine pinned")
	assert.Equal(t, []string{relaypeer.MachineTarget("fp-box")}, peer.opened)
	require.Len(t, peer.requests, 1)
	req := peer.requests[0]
	assert.Equal(t, "claudecode", req.GetBackendType())
	assert.JSONEq(t, `{"CLAUDE_CONFIG_DIR":"/srv/claude"}`, req.GetEnvJson())
	assert.Equal(t, "acceptEdits", req.GetDefaultPermissionMode())
	assert.Equal(t, "high", req.GetReasoningEffort())
}

// Given 成员不是跟随 CLI 默认，When 解析，Then 什么都不问、什么都不写。
func TestResolveCLIDefault_GivenTheAgentDoesNotFollowTheCLIDefault_ThenNothingIsAsked(t *testing.T) {
	srv := &planServer{body: twoDevicePlan}
	peer := &cliModelsPeer{t: t}
	agent := &agentrewire.CtlAgent{Id: 44, SyncId: "AG-44", EngineId: 6, EffectiveCliModel: "opus"}
	New(Options{Server: srv, Peer: peer}).ResolveCLIDefault(context.Background(), agent, cliEngine())
	assert.Empty(t, srv.queries)
	assert.Empty(t, peer.opened)
	assert.Empty(t, agent.GetCliDefaultModel())
	assert.Empty(t, agent.GetCliDefaultUnresolved())
}

// Given 解析不出（没有合格设备、计划取不到、设备答错、目录里没有默认），When 解析，Then 型号留空，
// 写一句简短原因；CLI 的多行错误只留第一行。
func TestResolveCLIDefault_GivenItCannotBeResolved_ThenAShortReasonIsLeft(t *testing.T) {
	const nowhere = `{"code":0,"data":{"found":false,"engine":{"sync_id":"EN-6","runtime":"claudecode"},
		"devices":[{"device_id":1,"device_fingerprint":"fp-laptop","device_name":"laptop","kind":"desktop","eligible":false,"reason":{"code":"offline"}}]}}`
	type answer = func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error)
	cases := []struct {
		name   string
		plan   string
		srvErr error
		box    answer
		agent  *agentrewire.CtlAgent
		reason string
	}{
		{name: "no eligible device", plan: nowhere,
			reason: "no device can run this agent's engine right now"},
		{name: "the plan cannot be read", srvErr: errors.New("server unavailable"),
			reason: "server unavailable"},
		{name: "the CLI fails on the device", plan: twoDevicePlan,
			box: func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error) {
				return nil, &rpcerror.Error{Code: rpcerror.CodeInternal, Message: "claude: command not found\nPATH=/usr/bin"}
			},
			reason: "claude: command not found"},
		{name: "the catalog names no default", plan: twoDevicePlan,
			box: func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error) {
				return &agentrewire.CLIModelsListResponse{Models: []*agentrewire.CLIModel{{Value: "opus", DisplayName: "Opus"}}}, nil
			},
			reason: "the CLI on build-box did not report its default model"},
		{name: "the agent has no account identity", agent: &agentrewire.CtlAgent{Id: 44, EngineId: 6},
			reason: "this agent has no account identity yet"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := &planServer{body: c.plan, err: c.srvErr}
			peer := &cliModelsPeer{t: t, answers: map[string]func(*agentrewire.CLIModelsListRequest) (*agentrewire.CLIModelsListResponse, error){
				relaypeer.MachineTarget("fp-box"): c.box,
			}}
			agent := c.agent
			if agent == nil {
				agent = &agentrewire.CtlAgent{Id: 44, SyncId: "AG-44", EngineId: 6}
			}
			New(Options{Server: srv, Peer: peer}).ResolveCLIDefault(context.Background(), agent, cliEngine())
			assert.Empty(t, agent.GetCliDefaultModel())
			assert.Equal(t, c.reason, agent.GetCliDefaultUnresolved())
		})
	}
}
