package chat_svc_test

import (
	"context"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

type fakeExecApprovalRunner struct {
	gotSession  int64
	gotID       string
	gotDecision string
	result      agentruntime.ExecApprovalResolution
	err         error
}

func (f *fakeExecApprovalRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapExecApproval: true}}
}

func (f *fakeExecApprovalRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	events := make(chan agentruntime.Event)
	close(events)
	return events, &agentruntime.RunResult{}, nil
}

func (f *fakeExecApprovalRunner) ResolveExecApproval(_ context.Context, sessionID int64, approvalID, decision string) (agentruntime.ExecApprovalResolution, error) {
	f.gotSession, f.gotID, f.gotDecision = sessionID, approvalID, decision
	return f.result, f.err
}

func TestResolveExecApproval(t *testing.T) {
	m := setupChatTest(t)
	fake := &fakeExecApprovalRunner{result: agentruntime.ExecApprovalResolution{Status: "resolved", Decision: "allow-once"}}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeOpenClaw, fake)
	defer restore()

	m.session.EXPECT().Find(m.ctx, int64(42)).Return(&chat_entity.Session{ID: 42, AgentID: 7, Status: consts.ACTIVE}, nil)
	m.agent.EXPECT().Find(m.ctx, int64(7)).Return(&agent_entity.Agent{ID: 7, EngineProfileID: 12, Status: consts.ACTIVE}, nil)
	m.engine.EXPECT().Find(m.ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{ID: 12, Type: string(engine_profile_entity.TypeOpenClaw), Status: consts.ACTIVE}, nil)

	response, err := m.svc.ResolveExecApproval(m.ctx, &chat_svc.ResolveExecApprovalRequest{
		SessionID: 42, ApprovalID: "approval-1", Decision: "allow-once",
	})
	assert.NoError(t, err)
	assert.Equal(t, "resolved", response.Status)
	assert.Equal(t, "allow-once", response.Decision)
	assert.Equal(t, int64(42), fake.gotSession)
	assert.Equal(t, "approval-1", fake.gotID)
	assert.Equal(t, "allow-once", fake.gotDecision)
}

// Given 会话第一轮钉住了 OpenClaw 那份引擎配置，成员此刻生效的却是另一份（Claude Code），
// When 应答一条执行审批，Then 投递给钉住的那份的运行时——审批属于这条会话实际在跑的进程。
func TestResolveExecApproval_GivenPinnedSession_ThenDeliversToThePinnedEnginesRuntime(t *testing.T) {
	m := setupChatTest(t)
	fake := &fakeExecApprovalRunner{result: agentruntime.ExecApprovalResolution{Status: "resolved", Decision: "deny"}}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeOpenClaw, fake)
	defer restore()

	m.session.EXPECT().Find(m.ctx, int64(43)).Return(&chat_entity.Session{ID: 43, AgentID: 7, EngineProfileID: 31, Status: consts.ACTIVE}, nil)
	m.agent.EXPECT().Find(m.ctx, int64(7)).Return(&agent_entity.Agent{ID: 7, EngineProfileID: 12, Status: consts.ACTIVE}, nil)
	m.engine.EXPECT().FindAnyStatus(m.ctx, int64(31)).Return(&engine_profile_entity.EngineProfile{ID: 31, Type: string(engine_profile_entity.TypeOpenClaw), Status: consts.ACTIVE}, nil)

	response, err := m.svc.ResolveExecApproval(m.ctx, &chat_svc.ResolveExecApprovalRequest{
		SessionID: 43, ApprovalID: "approval-2", Decision: "deny",
	})
	assert.NoError(t, err)
	assert.Equal(t, "resolved", response.Status)
	assert.Equal(t, int64(43), fake.gotSession)
	assert.Equal(t, "deny", fake.gotDecision)
}

// Given 成员没有任何生效的引擎配置、会话也没钉住，Then 报 EngineProfileNotFound，不投递。
func TestResolveExecApproval_GivenNoEngine_ThenEngineProfileNotFound(t *testing.T) {
	m := setupChatTest(t)
	m.session.EXPECT().Find(m.ctx, int64(44)).Return(&chat_entity.Session{ID: 44, AgentID: 7, Status: consts.ACTIVE}, nil)
	m.agent.EXPECT().Find(m.ctx, int64(7)).Return(&agent_entity.Agent{ID: 7, Status: consts.ACTIVE}, nil)

	_, err := m.svc.ResolveExecApproval(m.ctx, &chat_svc.ResolveExecApprovalRequest{
		SessionID: 44, ApprovalID: "approval-3", Decision: "deny",
	})
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.EngineProfileNotFound, httpErr.Code)
}

// Given 同样没有引擎配置，When 回答提问或批准工具，Then 报 EngineProfileRequired，不投递。
func TestAnswerPending_GivenNoEngine_ThenEngineProfileRequired(t *testing.T) {
	for name, answer := range map[string]func(*chatMocks) error{
		"question": func(m *chatMocks) error {
			_, err := m.svc.AnswerUserQuestion(m.ctx, &chat_svc.AnswerUserQuestionRequest{
				SessionID: 45, RequestID: "ask-1", Skipped: true,
			})
			return err
		},
		"tool permission": func(m *chatMocks) error {
			_, err := m.svc.AnswerToolPermission(m.ctx, &chat_svc.AnswerToolPermissionRequest{
				SessionID: 45, RequestID: "perm-1",
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := setupChatTest(t)
			m.session.EXPECT().Find(m.ctx, int64(45)).Return(&chat_entity.Session{ID: 45, AgentID: 7, Status: consts.ACTIVE}, nil)
			m.agent.EXPECT().Find(m.ctx, int64(7)).Return(&agent_entity.Agent{ID: 7, Status: consts.ACTIVE}, nil)

			var httpErr *httputils.Error
			require.ErrorAs(t, answer(m), &httpErr)
			assert.Equal(t, code.EngineProfileRequired, httpErr.Code)
		})
	}
}

func TestResolveExecApprovalRejectsIncompleteRequest(t *testing.T) {
	m := setupChatTest(t)
	_, err := m.svc.ResolveExecApproval(m.ctx, &chat_svc.ResolveExecApprovalRequest{SessionID: 42, ApprovalID: "approval-1"})
	assert.Error(t, err)
}

func TestResolveExecApprovalAcceptsAllowSession(t *testing.T) {
	m := setupChatTest(t)
	fake := &fakeExecApprovalRunner{result: agentruntime.ExecApprovalResolution{Status: "resolved", Decision: "allow-session"}}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeOpenClaw, fake)
	defer restore()

	m.session.EXPECT().Find(m.ctx, int64(42)).Return(&chat_entity.Session{ID: 42, AgentID: 7, Status: consts.ACTIVE}, nil)
	m.agent.EXPECT().Find(m.ctx, int64(7)).Return(&agent_entity.Agent{ID: 7, EngineProfileID: 12, Status: consts.ACTIVE}, nil)
	m.engine.EXPECT().Find(m.ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{ID: 12, Type: string(engine_profile_entity.TypeOpenClaw), Status: consts.ACTIVE}, nil)

	response, err := m.svc.ResolveExecApproval(m.ctx, &chat_svc.ResolveExecApprovalRequest{
		SessionID: 42, ApprovalID: "approval-1", Decision: "allow-session",
	})
	assert.NoError(t, err)
	assert.Equal(t, "allow-session", response.Decision)
	assert.Equal(t, "allow-session", fake.gotDecision)
}

func TestResolveExecApprovalRejectsUnknownDecision(t *testing.T) {
	m := setupChatTest(t)
	_, err := m.svc.ResolveExecApproval(m.ctx, &chat_svc.ResolveExecApprovalRequest{
		SessionID: 42, ApprovalID: "approval-1", Decision: "allow-forever",
	})
	assert.Error(t, err)
}

func TestProjectBlocksCarriesApprovalKindAndContent(t *testing.T) {
	got := chat_svc.ProjectBlocks([]cagoblocks.ContentBlock{&transcriptblocks.ExecApprovalBlock{
		ID: "p-1", Kind: agentruntime.ApprovalKindPlugin, SessionKey: "agentre:12:42",
		CommandText: "cmd", Description: "d", ToolName: "create_issue", PluginName: "github",
		Warnings: []string{"w"}, ActionCategory: agentruntime.ApprovalActionPublish,
		MessageTargets: []string{"#general"}, RecipientCount: 4, PaymentAmount: "1 USD",
		PaymentPayee: "ACME", PublishTarget: "blog", PublishVisibility: "public", AutomationName: "nightly",
		AllowedDecisions: []string{"allow-once", "allow-always", "deny"}, Status: "pending",
	}})
	assert.Equal(t, []chat_svc.ChatBlock{{Type: chat_svc.ChatBlockTypeExecApproval, ExecApproval: &chat_svc.ChatBlockExecApproval{
		ID: "p-1", Kind: agentruntime.ApprovalKindPlugin,
		CommandText: "cmd", Description: "d", ToolName: "create_issue", PluginName: "github",
		Warnings: []string{"w"}, ActionCategory: agentruntime.ApprovalActionPublish,
		MessageTargets: []string{"#general"}, RecipientCount: 4, PaymentAmount: "1 USD",
		PaymentPayee: "ACME", PublishTarget: "blog", PublishVisibility: "public", AutomationName: "nightly",
		AllowedDecisions: []string{"allow-once", "allow-always", "deny"}, Status: "pending",
	}}}, got)
}
