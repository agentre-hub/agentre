package chat_svc

import (
	"context"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// newRemoteTitleRig 是一条钉在 7 号 agentred 上的 Claude Code 会话(id 100)。
func newRemoteTitleRig(t *testing.T, client *scriptedDaemonClient) (*chatSvc, *mock_chat_repo.MockSessionRepo) {
	t.Helper()
	ctrl := gomock.NewController(t)
	svc := &chatSvc{emitter: NoopEmitter{}}
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	lease := mock_remote_device_svc.NewMockLease(ctrl)
	pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil).AnyTimes()
	lease.EXPECT().Client().Return(protorpctest.WrapConnection(client)).AnyTimes()
	lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
	lease.EXPECT().Release().AnyTimes()
	svc.setConnPoolForTest(pool)
	installPairedDevice(t, ctrl, 7)
	registerUnreadableProviders(t, ctrl)

	sessions := mock_chat_repo.NewMockSessionRepo(ctrl)
	sessions.EXPECT().Find(gomock.Any(), int64(100)).DoAndReturn(func(context.Context, int64) (*chat_entity.Session, error) {
		return &chat_entity.Session{
			ID: 100, AgentID: 3, ConversationID: convID(100), Title: "旧名字", Status: consts.ACTIVE,
			EngineProfileID: 12, ExecDeviceID: 7, ExecDeviceFingerprint: testDeviceFingerprint(7),
		}, nil
	}).AnyTimes()
	prevSessions := chat_repo.Session()
	chat_repo.RegisterSession(sessions)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(3)).Return(&agent_entity.Agent{ID: 3, EngineProfileID: 12, Status: consts.ACTIVE}, nil).AnyTimes()
	prevAgents := agent_repo.Agent()
	agent_repo.RegisterAgent(agents)
	engines := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	engine := &engine_profile_entity.EngineProfile{ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE}
	engines.EXPECT().Find(gomock.Any(), int64(12)).Return(engine, nil).AnyTimes()
	engines.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(engine, nil).AnyTimes()
	prevEngines := engine_profile_repo.EngineProfile()
	engine_profile_repo.RegisterEngineProfile(engines)
	messages := mock_transcript_repo.NewMockMessageRepo(ctrl)
	messages.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	prevMessages := transcript_repo.Message()
	transcript_repo.RegisterMessage(messages)
	t.Cleanup(func() {
		chat_repo.RegisterSession(prevSessions)
		agent_repo.RegisterAgent(prevAgents)
		engine_profile_repo.RegisterEngineProfile(prevEngines)
		transcript_repo.RegisterMessage(prevMessages)
	})
	return svc, sessions
}

// Given 一条跑在 agentred 上的会话 When 用户改名
// Then 新名字写回那台机器上的 CLI,用完归还连接。
func TestRename_RemoteSession_WritesTheNameBackToTheExecutorsCLI(t *testing.T) {
	renamed := make(chan *agentrewire.RuntimeRenameSessionRequest, 1)
	svc, sessions := newRemoteTitleRig(t, newScriptedDaemonClient(func(method string, params, _ any) error {
		if method == wire.MethodRenameSession {
			renamed <- params.(*agentrewire.RuntimeRenameSessionRequest)
		}
		return nil
	}))
	sessions.EXPECT().UpdateTitle(gomock.Any(), int64(100), "新名字", chat_entity.TitleSourceCustom, false).Return(true, nil)

	_, err := svc.Rename(context.Background(), &RenameRequest{SessionID: 100, Title: "新名字"})
	require.NoError(t, err)

	select {
	case req := <-renamed:
		assert.Equal(t, convID(100), req.GetConversationId())
		assert.Equal(t, "新名字", req.GetTitle())
	case <-time.After(2 * time.Second):
		t.Fatal("改名没有到达执行端")
	}
	require.Eventually(t, func() bool { return svc.remoteRuntimeCount(7) == 0 }, 2*time.Second, 5*time.Millisecond)
}

// Given 一条跑在 agentred 上的会话 When 用户点「重新生成标题」
// Then 标题由那台机器上的 CLI 起,存好后写回去,用完归还连接(不占着就不会挡住空闲回收)。
func TestGenerateTitle_RemoteSession_UsesTheExecutorsCLIAndReleasesTheConnection(t *testing.T) {
	renamed := make(chan string, 1)
	svc, sessions := newRemoteTitleRig(t, newScriptedDaemonClient(func(method string, params, result any) error {
		switch method {
		case wire.MethodGenerateSessionTitle:
			result.(*agentrewire.RuntimeGenerateSessionTitleResponse).Title = "登录页白屏排查"
		case wire.MethodRenameSession:
			renamed <- params.(*agentrewire.RuntimeRenameSessionRequest).GetTitle()
		}
		return nil
	}))
	sessions.EXPECT().UpdateTitle(gomock.Any(), int64(100), "登录页白屏排查", chat_entity.TitleSourceAuto, false).Return(true, nil)

	resp, err := svc.GenerateTitle(context.Background(), &GenerateTitleRequest{SessionID: 100})

	require.NoError(t, err)
	assert.Equal(t, "登录页白屏排查", resp.Title)
	select {
	case title := <-renamed:
		assert.Equal(t, "登录页白屏排查", title)
	case <-time.After(2 * time.Second):
		t.Fatal("新标题没有写回执行端")
	}
	require.Eventually(t, func() bool { return svc.remoteRuntimeCount(7) == 0 }, 2*time.Second, 5*time.Millisecond)
}

// Given 首轮在 agentred 上跑完 When 自动起标题
// Then 只有那台设备报告这个引擎会起标题时才去问:远程 runtime 对每种引擎都是同一个类型,
// 光看它实现了接口分不出 Pi。
func TestAutoGenerateTitle_RemoteSession_AsksOnlyWhenTheDeviceReportsTheCapability(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps map[capability.Capability]bool
		asks int
	}{
		{"能起标题", map[capability.Capability]bool{capability.CapGenerateTitle: true}, 1},
		{"不能起标题", map[capability.Capability]bool{capability.CapSteer: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newScriptedDaemonClient(func(method string, _, result any) error {
				switch method {
				case wire.MethodCapabilities:
					*(result.(*wire.CapabilitiesResult)) = wire.CapabilitiesResult{Capabilities: capability.Capabilities{Set: tc.caps}}
				case wire.MethodGenerateSessionTitle:
					result.(*agentrewire.RuntimeGenerateSessionTitleResponse).Title = "登录页白屏排查"
				}
				return nil
			})
			svc, sessions := newRemoteTitleRig(t, client)
			sessions.EXPECT().UpdateTitle(gomock.Any(), int64(100), "登录页白屏排查", chat_entity.TitleSourceAuto, true).
				Return(true, nil).Times(tc.asks)
			sess, err := sessions.Find(context.Background(), 100)
			require.NoError(t, err)
			be, err := sessionProviderBackend(context.Background(), sess)
			require.NoError(t, err)
			runner, release, err := svc.probeRunner(context.Background(), be)
			require.NoError(t, err)
			defer release()

			<-svc.maybeAutoGenerateTitle(context.Background(), sess, be, runner)

			assert.Equal(t, tc.asks, client.countOf(wire.MethodGenerateSessionTitle))
		})
	}
}
