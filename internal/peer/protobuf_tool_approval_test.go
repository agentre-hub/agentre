package peer

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 控制台答工具审批(spec 问题 5 / 决策 13):toolApproval.answer 按 (对话, requestId)
// 回答任意 toolKey 的 tool_approval 卡。桌面端作为 relay 目标时,这一答必须落到本机
// UI 批准时走的**同一个入口**(chat_svc.Chat().AnswerToolApproval,Wails 的
// AnswerToolApproval 绑定调的就是它)—— 另起一套审批存储,两边就会各自以为那张卡还挂着。
//
// 用例打在生产装配(productionProtobufInboundDeps)上:自己拼一份 deps 证明的只是
// 「我这条用例挂了什么」。

// approvalChat 是本机审批入口的替身:只有 AnswerToolApproval 是真的,其余方法一碰就
// nil panic —— 这一答若绕去别的方法,用例会当场炸出来。
type approvalChat struct {
	chat_svc.ChatSvc
	waiters  map[string]chan agenttool.Decision
	answered []int64
}

func (c *approvalChat) AnswerToolApproval(_ context.Context, sessionID int64, requestID string, decision agenttool.Decision) error {
	waiter, ok := c.waiters[requestID]
	if !ok {
		return fmt.Errorf("request %s not found", requestID)
	}
	delete(c.waiters, requestID)
	c.answered = append(c.answered, sessionID)
	waiter <- decision
	return nil
}

// registerToolApprovalChat 装上本机会话仓储(对话 1 → 本地主键 41,其余对话一律没有)
// 与给定的审批入口。
func registerToolApprovalChat(t *testing.T, chat chat_svc.ChatSvc) {
	t.Helper()
	ctrl := gomock.NewController(t)
	sessions := mock_chat_repo.NewMockSessionRepo(ctrl)
	sessions.EXPECT().FindByConversationID(gomock.Any(), convID(1)).
		Return(&chat_entity.Session{ID: 41, ConversationID: convID(1)}, nil).AnyTimes()
	sessions.EXPECT().FindByConversationID(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	prevChat, prevSessions := chat_svc.Chat(), chat_repo.Session()
	chat_repo.RegisterSession(sessions)
	chat_svc.RegisterChat(chat)
	t.Cleanup(func() {
		chat_svc.RegisterChat(prevChat)
		chat_repo.RegisterSession(prevSessions)
	})
}

func callToolApprovalAnswer(t *testing.T, authenticated bool, request *agentrewire.ToolApprovalAnswerRequest) error {
	t.Helper()
	client, ctx := peerSessionWireRig(t, productionProtobufInboundDeps(newDevicePortForward()), authenticated)
	return protorpc.CallMessage(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER),
		request, &agentrewire.ToolApprovalAnswerResponse{})
}

func TestDesktopToolApprovalAnswer_GivenAPendingApproval_WhenTheConsoleAnswers_ThenTheLocalWaiterWakes(t *testing.T) {
	waiter := make(chan agenttool.Decision, 1)
	chat := &approvalChat{waiters: map[string]chan agenttool.Decision{"ctl-1": waiter}}
	registerToolApprovalChat(t, chat)

	err := callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(1), RequestId: "ctl-1", Decision: "once",
	})

	require.NoError(t, err)
	select {
	case dec := <-waiter:
		require.Equal(t, agenttool.DecisionOnce, dec.Kind, "旧客户端 allow=true 必须映射为 once")
	default:
		t.Fatal("控制台答了,本机挂起的那次写工具调用没有被唤醒")
	}
	require.Equal(t, []int64{41}, chat.answered, "答到的不是被点名那条对话的本地会话")
}

func TestDesktopToolApprovalAnswer_GivenFourWayDecision_ThenForwardsDecisionKind(t *testing.T) {
	waiter := make(chan agenttool.Decision, 1)
	chat := &approvalChat{waiters: map[string]chan agenttool.Decision{"plg-1": waiter}}
	registerToolApprovalChat(t, chat)

	err := callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(1), RequestId: "plg-1", Decision: "session",
	})
	require.NoError(t, err)
	require.Equal(t, agenttool.DecisionSession, (<-waiter).Kind)

	err = callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(1), RequestId: "plg-1", Decision: "invalid",
	})
	requirePeerWireError(t, err, protorpc.CodeInvalidParams, `agenttool: unsupported approval decision "invalid"`)
}

func TestDesktopToolApprovalAnswer_GivenADeny_ThenTheWaiterReceivesFalse(t *testing.T) {
	waiter := make(chan agenttool.Decision, 1)
	registerToolApprovalChat(t, &approvalChat{waiters: map[string]chan agenttool.Decision{"org-1": waiter}})

	err := callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(1), RequestId: "org-1", Decision: "deny",
	})

	require.NoError(t, err)
	require.Equal(t, agenttool.DecisionDeny, (<-waiter).Kind)
}

// 过期的 requestId 打在**真的**本机审批入口上:没有任何挂起的卡,答它必须是一条说得清
// 的错误,而不是空成功(控制台会以为批准生效了)。
func TestDesktopToolApprovalAnswer_GivenAStaleRequestID_ThenAnswersNoPendingApproval(t *testing.T) {
	registerToolApprovalChat(t, chat_svc.NewChat(chat_svc.NoopEmitter{}))

	err := callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(1), RequestId: "gone", Decision: "once",
	})

	requirePeerWireError(t, err, protorpc.CodeInvalidParams, `no pending tool approval "gone" in this session`)
}

func TestDesktopToolApprovalAnswer_GivenAnUnknownConversation_ThenAnswersSessionNotFound(t *testing.T) {
	chat := &approvalChat{waiters: map[string]chan agenttool.Decision{"ctl-1": make(chan agenttool.Decision, 1)}}
	registerToolApprovalChat(t, chat)

	err := callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(404), RequestId: "ctl-1", Decision: "once",
	})

	requirePeerWireError(t, err, -32002, chat_svc.ErrPeerSessionNotFound.Error())
	require.Empty(t, chat.answered, "对话不在本机,却有一张卡被答了")
}

func TestDesktopToolApprovalAnswer_GivenAMalformedConversationID_ThenAnswersInvalidParams(t *testing.T) {
	registerToolApprovalChat(t, &approvalChat{waiters: map[string]chan agenttool.Decision{}})

	err := callToolApprovalAnswer(t, true, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: "not-a-conversation", RequestId: "ctl-1", Decision: "once",
	})

	requirePeerWireError(t, err, protorpc.CodeInvalidParams, "invalid conversation id")
}

func TestDesktopToolApprovalAnswer_GivenNoAuth_ThenAnswersLowercaseUnauthorized(t *testing.T) {
	chat := &approvalChat{waiters: map[string]chan agenttool.Decision{"ctl-1": make(chan agenttool.Decision, 1)}}
	registerToolApprovalChat(t, chat)

	err := callToolApprovalAnswer(t, false, &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: convID(1), RequestId: "ctl-1", Decision: "once",
	})

	requirePeerWireError(t, err, -32001, "unauthorized")
	require.Empty(t, chat.answered, "未鉴权的连接答掉了一张审批卡")
}

// Given 桌面端有一张挂起的审批卡，远端对端（设备名 box-b）经 TOOL_APPROVAL_ANSWER 作答，
// When  请求带 answered_by、留空、超长含控制字符、或仅空白控制字符，
// Then  非空时清洗后作为 AnsweredBy，空或清洗后为空时沿用对端设备名 box-b。
func TestDesktopToolApprovalAnswer_AnsweredByRoundTrip(t *testing.T) {
	cases := []struct {
		name           string
		answeredBy     string
		wantAnsweredBy string
	}{
		{
			name:           "插件跨设备作答携带署名",
			answeredBy:     "Telegram · Alice",
			wantAnsweredBy: "Telegram · Alice",
		},
		{
			name:           "人类作答留空时退回对端设备名",
			answeredBy:     "",
			wantAnsweredBy: "box-b",
		},
		{
			name:           "裁剪空白、剔除控制字符并按 200 rune 截断",
			answeredBy:     "  \x00" + strings.Repeat("甲", 195) + "\r\n\t" + strings.Repeat("乙", 20) + "\x7f  ",
			wantAnsweredBy: strings.Repeat("甲", 195) + strings.Repeat("乙", 5),
		},
		{
			name:           "仅空白与控制字符视为留空退回对端设备名",
			answeredBy:     " \t\r\n\x00\x1f ",
			wantAnsweredBy: "box-b",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			waiter := make(chan agenttool.Decision, 1)
			registerToolApprovalChat(t, &approvalChat{waiters: map[string]chan agenttool.Decision{"ctl-ans": waiter}})

			registry := NewProtobufInboundRegistry(productionProtobufInboundDeps(newDevicePortForward()))
			clientTransport, serverTransport := peerProtoPipePair()
			client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
			server := protorpc.NewConn(serverTransport, registry)
			server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "sha256:caller", DeviceName: "box-b"})
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go client.Serve(ctx)
			go server.Serve(ctx)

			err := protorpc.CallMessage(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER),
				&agentrewire.ToolApprovalAnswerRequest{
					ConversationId: convID(1),
					RequestId:      "ctl-ans",
					Decision:       "once",
					AnsweredBy:     tc.answeredBy,
				}, &agentrewire.ToolApprovalAnswerResponse{})
			require.NoError(t, err)

			dec := <-waiter
			assert.Equal(t, agenttool.DecisionOnce, dec.Kind)
			assert.Equal(t, tc.wantAnsweredBy, dec.AnsweredBy)
		})
	}
}
