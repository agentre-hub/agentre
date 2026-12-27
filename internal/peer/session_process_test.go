package peer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// processChat 只答会话进程那一格,其余方法不该被走到。
type processChat struct {
	cliModelChatPort
	chat_svc.SessionProcessSvc
	asked []int64
}

func (c *processChat) ListSessionProcesses(_ context.Context, req *chat_svc.ListSessionProcessesRequest) (*chat_svc.ListSessionProcessesResponse, error) {
	c.asked = append(c.asked, req.SessionID)
	return &chat_svc.ListSessionProcessesResponse{Processes: []chat_svc.SessionProcessView{
		{PID: 4242, Command: "pnpm dev", Ports: []int{5173, 5174}, StartedAt: 1700, Cwd: "/src/app"},
	}}, nil
}

func processRig(t *testing.T, find func(*mock_chat_repo.MockSessionRepo)) *processChat {
	t.Helper()
	repo := mock_chat_repo.NewMockSessionRepo(gomock.NewController(t))
	find(repo)
	oldRepo, oldChat := chat_repo.Session(), chat_svc.Chat()
	t.Cleanup(func() {
		chat_repo.RegisterSession(oldRepo)
		chat_svc.RegisterChat(oldChat)
	})
	chat_repo.RegisterSession(repo)
	chat := &processChat{}
	chat_svc.RegisterChat(chat)
	return chat
}

func TestDesktopSessionProcesses_GivenASessionOnThisComputer_WhenTheConsoleLists_ThenEveryFieldArrives(t *testing.T) {
	chat := processRig(t, func(repo *mock_chat_repo.MockSessionRepo) {
		repo.EXPECT().FindByConversationID(gomock.Any(), convID(7)).Return(&chat_entity.Session{ID: 71, ConversationID: convID(7)}, nil)
	})
	client, ctx := peerSessionWireRig(t, productionProtobufInboundDeps(nil), true)

	got, err := wirecall.RuntimeListSessionProcesses(ctx, wirecall.On(client), &agentrewire.RuntimeListSessionProcessesRequest{ConversationId: convID(7)})

	require.NoError(t, err)
	require.Equal(t, []int64{71}, chat.asked)
	require.Len(t, got.GetProcesses(), 1)
	process := got.GetProcesses()[0]
	require.EqualValues(t, 4242, process.GetPid())
	require.Equal(t, "pnpm dev", process.GetCommand())
	require.Equal(t, []uint32{5173, 5174}, process.GetPorts())
	require.EqualValues(t, 1700, process.GetStartedAtMs())
	require.Equal(t, "/src/app", process.GetCwd())
}

func TestDesktopSessionProcesses_GivenAnUnknownSessionOrNoHandshake_WhenListed_ThenNothingIsScanned(t *testing.T) {
	chat := processRig(t, func(repo *mock_chat_repo.MockSessionRepo) {
		repo.EXPECT().FindByConversationID(gomock.Any(), convID(8)).Return(nil, nil)
	})
	request := &agentrewire.RuntimeListSessionProcessesRequest{ConversationId: convID(8)}

	client, ctx := peerSessionWireRig(t, productionProtobufInboundDeps(nil), true)
	_, err := wirecall.RuntimeListSessionProcesses(ctx, wirecall.On(client), request)
	requireTerminalCode(t, err, -32002)

	stranger, strangerCtx := peerSessionWireRig(t, productionProtobufInboundDeps(nil), false)
	_, err = wirecall.RuntimeListSessionProcesses(strangerCtx, wirecall.On(stranger), request)
	requireTerminalCode(t, err, -32001)
	require.Empty(t, chat.asked)
}
