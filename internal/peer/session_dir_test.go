package peer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/terminal"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// desktopWithLocalSession 装上真的会话清单与目录规则：一个项目在 dir，里面有一条在本机跑过的会话。
func desktopWithLocalSession(t *testing.T, dir string) {
	t.Helper()
	ctrl := gomock.NewController(t)
	agents, engines := mock_agent_repo.NewMockAgentRepo(ctrl), mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	sessions, projects := mock_chat_repo.NewMockSessionRepo(ctrl), mock_project_repo.NewMockProjectRepo(ctrl)
	device := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	prevAgents, prevEngines, prevSessions := agent_repo.Agent(), engine_profile_repo.EngineProfile(), chat_repo.Session()
	prevProjects, prevDevice := project_repo.Project(), remote_device_svc.Default()
	prevChat, prevDispatch := chat_svc.Chat(), dispatch_svc.Dispatch()
	t.Cleanup(func() {
		agent_repo.RegisterAgent(prevAgents)
		engine_profile_repo.RegisterEngineProfile(prevEngines)
		chat_repo.RegisterSession(prevSessions)
		project_repo.RegisterProject(prevProjects)
		remote_device_svc.SetDefault(prevDevice)
		chat_svc.RegisterChat(prevChat)
		dispatch_svc.RegisterDispatch(prevDispatch)
	})
	agent_repo.RegisterAgent(agents)
	engine_profile_repo.RegisterEngineProfile(engines)
	chat_repo.RegisterSession(sessions)
	project_repo.RegisterProject(projects)
	remote_device_svc.SetDefault(device)
	chat_svc.RegisterChat(chat_svc.NewChat(chat_svc.NoopEmitter{}))
	dispatch_svc.RegisterDispatch(dispatch_svc.New(dispatch_svc.DefaultDeps(project_svc.New().ResolveSessionCwd)))

	project := &project_entity.Project{ID: 3, Path: dir, Status: consts.ACTIVE}
	device.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:desktop"), nil).AnyTimes()
	agents.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{{
		ID: 7, Name: "Release captain", EngineProfileID: 11, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "01HXAGENTIDENTITY0000000000"},
	}}, nil).AnyTimes()
	engines.EXPECT().FindAnyStatus(gomock.Any(), int64(11)).Return(&engine_profile_entity.EngineProfile{
		ID: 11, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	projects.EXPECT().List(gomock.Any()).Return([]*project_entity.Project{project}, nil).AnyTimes()
	projects.EXPECT().Find(gomock.Any(), int64(3)).Return(project, nil).AnyTimes()
	sessions.EXPECT().ListIndexPaged(gomock.Any(), gomock.Any(), 0, gomock.Any()).Return([]*chat_entity.Session{{
		ID: 1, ConversationID: convID(1), AgentID: 7, ProjectID: 3, EngineProfileID: 11,
		Title: "Ship the release", AgentStatus: "idle", Status: consts.ACTIVE,
	}}, nil).AnyTimes()
}

// 控制台拿清单里的目录直接去问这台电脑：目录、预览、变更、终端都要认它，而且落在同一个地方。
func TestDesktopSessionDirectory_GivenALocalSession_WhenTheConsoleUsesTheListedDirectory_ThenItsWindowsWork(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	peerTestGit(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.md"), []byte("# hello\n"), 0o600))
	desktopWithLocalSession(t, dir)
	settingsStore(t, nil)
	allowConsoleTerminal(t, "true")
	console := dialTerminalPeer(t, newTerminalInbound(terminal.LocalBackend()), consoleAuth)
	ctx, caller := t.Context(), wirecall.On(console.conn)

	listed, err := wirecall.SessionList(ctx, caller, &agentrewire.SessionListRequest{ConversationIds: []string{convID(1)}})
	require.NoError(t, err)
	require.Len(t, listed.GetSessions(), 1)
	cwd := listed.GetSessions()[0].GetCwd()
	require.Equal(t, dir, cwd)

	entries, err := wirecall.WorkspaceFsListDir(ctx, caller, &agentrewire.WorkspaceFsListDirRequest{Root: cwd})
	require.NoError(t, err)
	require.Len(t, entries.GetEntries(), 1)
	require.Equal(t, "notes.md", entries.GetEntries()[0].GetName())
	file, err := wirecall.WorkspaceFsReadFile(ctx, caller, &agentrewire.WorkspaceFsReadFileRequest{Root: cwd, RelPath: "notes.md"})
	require.NoError(t, err)
	require.Equal(t, "# hello\n", string(file.GetContent()))
	changes, err := wirecall.WorkspaceFsGitChanges(ctx, caller, &agentrewire.WorkspaceFsGitChangesRequest{Root: cwd, Scope: "uncommitted"})
	require.NoError(t, err)
	require.False(t, changes.GetNotARepo())
	require.Len(t, changes.GetChanges(), 1)

	_, err = wirecall.TerminalOpen(ctx, caller, &agentrewire.TerminalOpenRequest{
		TerminalId: "t1", ConversationId: convID(1), Cwd: cwd, Shell: "/bin/sh", Command: "pwd -P", Cols: 200, Rows: 24,
	})
	require.NoError(t, err)
	require.Equal(t, dir, terminalOutput(ctx, t, console))
}

// terminalOutput 收到终端结束为止的全部输出。
func terminalOutput(ctx context.Context, t *testing.T, console terminalPeer) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out bytes.Buffer
	for {
		select {
		case n := <-console.notifications:
			if n.GetTerminalExit() != nil {
				return string(bytes.TrimSpace(out.Bytes()))
			}
			out.Write(n.GetTerminalData().GetData())
		case <-ctx.Done():
			t.Fatalf("终端没有结束，已收到 %q", out.String())
		}
	}
}
