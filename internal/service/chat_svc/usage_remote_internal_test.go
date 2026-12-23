package chat_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

// Given agentred 转来它已经记下的一笔, When 桌面端入账, Then 时刻、归属与由谁上报逐格照抄,
// 项目换成本机主键:会话换过项目也仍按记账那一刻的项目算。那个项目在本机没了而会话已在别的项目里,
// 只会是它被合并掉了(别的操作不改会话的项目),算进会话此刻所在的那个。
func TestOnRemoteUsage_CopiesTheRowAndResolvesTheProjectLocally(t *testing.T) {
	for _, tc := range []struct {
		name          string
		sessProject   int64
		projectSyncID string
		want          int64
	}{
		{"会话仍在那个项目里", 4, "project-4", 4},
		{"会话此后换了项目", 5, "project-4", 4},
		{"那个项目已并进会话此刻所在的", 5, "project-gone", 5},
		{"那个项目已不在、会话也不属于任何项目", 0, "project-gone", 0},
		{"项目还没有同步标识", 6, "", 6},
		{"记账时不属于任何项目", 5, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			sessions, projects, ledger := mock_chat_repo.NewMockSessionRepo(ctrl), mock_project_repo.NewMockProjectRepo(ctrl), mock_usage_repo.NewMockUsageRepo(ctrl)
			oldSession, oldProject, oldUsage := chat_repo.Session(), project_repo.Project(), usage_repo.Usage()
			chat_repo.RegisterSession(sessions)
			project_repo.RegisterProject(projects)
			usage_repo.RegisterUsage(ledger)
			t.Cleanup(func() {
				chat_repo.RegisterSession(oldSession)
				project_repo.RegisterProject(oldProject)
				usage_repo.RegisterUsage(oldUsage)
			})
			local := map[int64]*project_entity.Project{}
			for id, syncID := range map[int64]string{4: "project-4", 5: "project-5", 6: ""} {
				local[id] = &project_entity.Project{ID: id, SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID}}
			}
			sessions.EXPECT().FindAnyStatus(gomock.Any(), int64(1)).Return(&chat_entity.Session{ID: 1, ProjectID: tc.sessProject}, nil)
			projects.EXPECT().Find(gomock.Any(), tc.sessProject).Return(local[tc.sessProject], nil).AnyTimes()
			projects.EXPECT().List(gomock.Any()).Return([]*project_entity.Project{local[4], local[5], local[6]}, nil).AnyTimes()
			ledger.EXPECT().Append(gomock.Any(), []*usage_entity.Record{{
				ConversationID: "conv-1", DedupeID: "m1", Model: "opus", Subagent: true, OutputTokens: 9,
				AgentSyncID: "agent-s", ProjectSyncID: tc.projectSyncID, ProjectID: tc.want,
				BackendType: "claudecode", ProviderKey: "relay", DeviceFingerprint: "sha256:box", Createtime: 1_700_000_000_000,
			}}).Return(nil)

			(&chatSvc{}).onRemoteUsage(context.Background(), 1, "conv-1", agentruntime.UsageRecorded{
				Entry:        usage.Entry{DedupeID: "m1", Model: "opus", Subagent: true, Tokens: usage.Tokens{Output: 9}},
				RecordedAtMs: 1_700_000_000_000, AgentSyncID: "agent-s", ProjectSyncID: tc.projectSyncID,
				BackendType: "claudecode", ProviderKey: "relay", ReportedBy: "sha256:box",
			})
		})
	}
}

type loginState struct {
	server_svc.ServerSvc
	state *server_state_entity.ServerState
}

func (s loginState) GetState(context.Context) (*server_state_entity.ServerState, error) {
	return s.state, nil
}

// 派发时报出的账号与 agentred 自己登录时存的是同一种写法(server 的用户编号);没登录就两格都空。
func TestDesktopAccount_IsEmptyUnlessLoggedIn(t *testing.T) {
	old := server_svc.Server()
	t.Cleanup(func() { server_svc.SetDefault(old) })
	read := func(st *server_state_entity.ServerState) [2]string {
		server_svc.SetDefault(loginState{state: st})
		serverURL, accountID := desktopAccount(context.Background())
		return [2]string{serverURL, accountID}
	}
	assert.Equal(t, [2]string{"https://a", "42"}, read(&server_state_entity.ServerState{
		ServerURL: "https://a", ServerUserID: 42, DeviceID: 7, KeychainAccount: "k",
	}))
	assert.Equal(t, [2]string{}, read(&server_state_entity.ServerState{ServerURL: "https://a", ServerUserID: 42}), "登录信息不全")
	assert.Equal(t, [2]string{}, read(nil))
}

// Given 桌面端给一台 agentred 建的 Runtime(生产接线), When 离线期间落下的一笔用量随补齐取回,
// Then 它落进本机账本,带着执行端记下的时刻与上报方。
func TestRemotePoolRuntime_CaughtUpUsageReachesTheLedger(t *testing.T) {
	const (
		sid int64 = 100
		fp        = "sha256:beef"
	)
	cid := execConvID(sid)
	ctrl := gomock.NewController(t)
	sessions, ledger := mock_chat_repo.NewMockSessionRepo(ctrl), mock_usage_repo.NewMockUsageRepo(ctrl)
	oldSession, oldUsage := chat_repo.Session(), usage_repo.Usage()
	chat_repo.RegisterSession(sessions)
	usage_repo.RegisterUsage(ledger)
	t.Cleanup(func() { chat_repo.RegisterSession(oldSession); usage_repo.RegisterUsage(oldUsage) })
	row := &chat_entity.Session{ID: sid, ConversationID: cid, ExecDeviceFingerprint: fp, EventCursor: 17}
	sessions.EXPECT().Find(gomock.Any(), sid).Return(row, nil).AnyTimes()
	sessions.EXPECT().FindAnyStatus(gomock.Any(), sid).Return(row, nil)
	sessions.EXPECT().UpdateEventCursor(gomock.Any(), sid, gomock.Any(), int64(20)).Return(nil).AnyTimes()
	ledger.EXPECT().Append(gomock.Any(), []*usage_entity.Record{{
		ConversationID: cid, DedupeID: "m1", OutputTokens: 9, DeviceFingerprint: fp, Createtime: 1_700_000_000_000,
	}}).Return(nil)

	conn := newScriptedDaemonClient(func(method string, _, result any) error {
		switch method {
		case wire.MethodSessionList:
			*(result.(*wire.SessionListResult)) = wire.SessionListResult{Sessions: []wire.SessionSummary{
				{ConversationID: cid, LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 20},
			}}
		case wire.MethodSessionAttach:
			*(result.(*wire.SessionAttachResult)) = wire.SessionAttachResult{ConversationID: cid, LatestSeq: 20}
		case wire.MethodSessionPull:
			*(result.(*wire.SessionPullResult)) = wire.SessionPullResult{Cursor: 20, Notifications: []wire.DurableNotification{{
				Seq: 20, Method: wire.NotifyEvent, Params: &wire.EventFrame{ConversationID: cid, Event: agentruntime.UsageRecorded{
					Entry: usage.Entry{DedupeID: "m1", Tokens: usage.Tokens{Output: 9}}, RecordedAtMs: 1_700_000_000_000, ReportedBy: fp,
				}},
			}}}
		}
		return nil
	})
	svc := NewChat(NoopEmitter{}).(*chatSvc)
	rt := remotePoolHost{s: svc}.NewRuntime(7, nil, protorpctest.WrapConnection(conn), fp)
	_, err := rt.CatchUpSessions(context.Background(), []int64{sid})
	require.NoError(t, err)
	require.NoError(t, rt.Close(), "Close 当场落游标,不留到别的用例里")
}
