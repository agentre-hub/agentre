package ctlaccount

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 一条没钉模型（跟随）的会话，get session 的 model 是它那位成员这一层之后实际跑的模型
// （spec 2026-12-10：会话 > 成员 > 引擎配置）：成员的覆盖适用时就是成员设定的那个，否则是
// 引擎配置的固定模型。提供方默认 / CLI 默认时不知道是哪个，交回空串 —— 不猜。
func TestSessionModel_GivenAFollowingSession_ThenTheAgentsEffectiveModelRunsOverTheEngines(t *testing.T) {
	agentDoc := func(a *agentrewire.CtlAgent) *agentrewire.CtlResource {
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: a}}
	}
	catalog := func(a *agentrewire.CtlAgent) Catalog {
		return fixedCatalog(t, map[agentrewire.CtlKind][]*agentrewire.CtlResource{
			agentrewire.CtlKind_CTL_KIND_AGENT: {agentDoc(a)},
			agentrewire.CtlKind_CTL_KIND_ENGINE: {
				{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{Id: 5, Type: "codex", ProviderId: 7, ModelId: 21}}},
				{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{Id: 6, Type: "claudecode"}}},
			},
			agentrewire.CtlKind_CTL_KIND_MODEL: {
				{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{Id: 21, ProviderId: 7, ModelId: "openai/gpt-5.1"}}},
				{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{Id: 22, ProviderId: 7, ModelId: "openai/gpt-5.1-mini"}}},
			},
		})
	}
	providerOverride := func(model int64) *agentrewire.CtlModelOverride {
		return &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 7, ModelId: model}
	}

	cases := []struct {
		name    string
		agent   *agentrewire.CtlAgent
		backend string
		want    string
	}{
		{"member override applies → the member's model", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: providerOverride(22), ModelOverrideApplicable: true, EffectiveModelId: 22}, "codex", "openai/gpt-5.1-mini"},
		{"member chose the provider default → unknown, not the engine's fixed model", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: providerOverride(0), ModelOverrideApplicable: true}, "codex", ""},
		{"no override → the effective (engine's) model", &agentrewire.CtlAgent{EngineId: 5, EffectiveModelId: 21}, "codex", "openai/gpt-5.1"},
		{"no effective value reported → falls back to the engine's model", &agentrewire.CtlAgent{EngineId: 5}, "codex", "openai/gpt-5.1"},
		{"override does not apply → the engine's model", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 9, ModelId: 99}, EffectiveModelId: 21}, "codex", "openai/gpt-5.1"},
		{"CLI login with a member CLI model → that model", &agentrewire.CtlAgent{EngineId: 6,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"},
			ModelOverrideApplicable: true, EffectiveCliModel: "opus"}, "claudecode", "opus"},
		{"CLI login on the CLI default → unknown", &agentrewire.CtlAgent{EngineId: 6}, "claudecode", ""},
		{"the session runs another runtime than the agent's engine → unknown", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: providerOverride(22), ModelOverrideApplicable: true, EffectiveModelId: 22}, "claudecode", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.agent.SyncId = "ag-1"
			a := &Client{cat: catalog(c.agent)}
			assert.Equal(t, c.want, a.sessionModel(modelChoice{}, "ag-1", c.backend))
		})
	}
}

type pipePeer struct {
	open func(ctx context.Context) (*relaypeer.Conn, error)
}

func (p *pipePeer) Open(ctx context.Context, _ string) (*relaypeer.Conn, error) { return p.open(ctx) }
func (p *pipePeer) Close()                                                      {}

// Given 另一台设备上有挂起的审批卡，
// When  插件路径通过 AnswerInput.AnsweredBy 传入回答者署名，人类路径留空，
// Then  线上的 ToolApprovalAnswerRequest 原样携带或留空 answered_by。
func TestAnswer_GivenAnsweredBy_ThenForwardsOnWireAndEmptyLeavesEmpty(t *testing.T) {
	const convID = "00000000-0000-4000-8000-000000000077"
	var gotReqs []*agentrewire.ToolApprovalAnswerRequest

	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(context.Context, *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{Ok: true, ProtocolVersion: wireversion.Protocol, PeerFingerprint: "sha256:caller"}, nil
		},
	)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST),
		func() *agentrewire.SessionListRequest { return &agentrewire.SessionListRequest{} },
		func(context.Context, *agentrewire.SessionListRequest) (*agentrewire.SessionListResponse, error) {
			return &agentrewire.SessionListResponse{
				Sessions: []*agentrewire.SessionSummary{{ConversationId: convID, PeerFingerprint: "sha256:caller"}},
			}, nil
		},
	)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_PENDING_WAITERS),
		func() *agentrewire.SessionPendingWaitersRequest { return &agentrewire.SessionPendingWaitersRequest{} },
		func(context.Context, *agentrewire.SessionPendingWaitersRequest) (*agentrewire.SessionPendingWaitersResponse, error) {
			return &agentrewire.SessionPendingWaitersResponse{
				Approvals: []*agentrewire.PendingApproval{{RequestId: "req-1", Title: "github.create_issue"}},
			}, nil
		},
	)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER),
		func() *agentrewire.ToolApprovalAnswerRequest { return &agentrewire.ToolApprovalAnswerRequest{} },
		func(_ context.Context, req *agentrewire.ToolApprovalAnswerRequest) (*agentrewire.ToolApprovalAnswerResponse, error) {
			gotReqs = append(gotReqs, req)
			return &agentrewire.ToolApprovalAnswerResponse{}, nil
		},
	)

	client := New(Options{
		Peer: &pipePeer{open: func(ctx context.Context) (*relaypeer.Conn, error) {
			cEnd, sEnd := relaypeer.Pipe()
			srv := protorpc.NewConn(protorpc.NewPayloadFrameConn(sEnd), reg)
			go srv.Serve(ctx)
			t.Cleanup(func() { _ = srv.Close() })
			return relaypeer.OpenChannel(ctx, cEnd, "tok")
		}},
	})

	ctx := context.Background()
	kind, err := client.Answer(ctx, AnswerInput{
		Session:    convID,
		Item:       "req-1",
		Allow:      true,
		AnsweredBy: "Telegram · Alice",
	})
	require.NoError(t, err)
	assert.Equal(t, "approval", kind)

	kind, err = client.Answer(ctx, AnswerInput{
		Session: convID,
		Item:    "req-1",
		Deny:    true,
	})
	require.NoError(t, err)
	assert.Equal(t, "approval", kind)

	require.Len(t, gotReqs, 2)
	assert.Equal(t, "Telegram · Alice", gotReqs[0].GetAnsweredBy())
	assert.True(t, (gotReqs[0].GetDecision() == "once"))
	assert.Empty(t, gotReqs[1].GetAnsweredBy())
	assert.False(t, (gotReqs[1].GetDecision() == "once"))
}
