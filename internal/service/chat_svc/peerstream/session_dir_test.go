package peerstream

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
)

// setupSessionDirTest 装上生产那份会话目录规则：桌面端自己的窗口与这份清单问的是同一处。
func setupSessionDirTest(t *testing.T) *peerSessionTestDeps {
	t.Helper()
	deps := setupPeerSessionTest(t)
	previous := dispatch_svc.Dispatch()
	dispatch_svc.RegisterDispatch(dispatch_svc.New(dispatch_svc.DefaultDeps(project_svc.New().ResolveSessionCwd)))
	t.Cleanup(func() { dispatch_svc.RegisterDispatch(previous) })
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	deps.agent.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		{ID: 7, Name: "Release captain", EngineProfileID: 11, Status: consts.ACTIVE,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "01HXAGENTIDENTITY0000000000"}},
	}, nil).AnyTimes()
	profile := &engine_profile_entity.EngineProfile{ID: 11, Type: string(engine_profile_entity.TypeClaudeCode)}
	deps.engine.EXPECT().Find(gomock.Any(), int64(11)).Return(profile, nil).AnyTimes()
	deps.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(11)).Return(profile, nil).AnyTimes()
	return deps
}

// ranHere 是一条在本机跑过的会话。
func ranHere(id, projectID int64) *chat_entity.Session {
	return &chat_entity.Session{
		ID: id, ConversationID: convID(id), AgentID: 7, ProjectID: projectID, EngineProfileID: 11,
		Title: fmt.Sprintf("s%d", id), AgentStatus: "idle", Status: consts.ACTIVE,
	}
}

// listDirs 列一遍会话，交回每条的目录；一条都不许少。
func listDirs(t *testing.T, deps *peerSessionTestDeps, sessions ...*chat_entity.Session) []string {
	t.Helper()
	deps.session.EXPECT().ListIndexPaged(gomock.Any(), peerListFilter(""), 0, math.MaxInt).Return(sessions, nil)
	got, err := deps.svc.ListPeerSessions(context.Background(), wire.SessionListParams{})
	require.NoError(t, err)
	want := make([]string, 0, len(sessions))
	listed, dirs := make([]string, 0, len(sessions)), make([]string, 0, len(sessions))
	for _, session := range sessions {
		want = append(want, session.ConversationID)
	}
	for _, summary := range got.Sessions {
		listed = append(listed, summary.ConversationID)
		dirs = append(dirs, summary.Cwd)
	}
	require.Equal(t, want, listed, "目录答不出来不能让会话从清单里消失")
	return dirs
}

func TestListPeerSessions_GivenSessionsOnThisComputer_ThenReportsTheDirectoryItsOwnWindowsOpen(t *testing.T) {
	deps := setupSessionDirTest(t)
	projectDir, ownDir := t.TempDir(), t.TempDir()
	deps.project.EXPECT().Find(gomock.Any(), int64(3)).
		Return(&project_entity.Project{ID: 3, Path: projectDir, Status: consts.ACTIVE}, nil).AnyTimes()
	inProject, free, imported := ranHere(41, 3), ranHere(42, 0), ranHere(43, 3)
	// 导入的会话钉着自己的目录，没跑过第一轮也已经定在本机。
	imported.Cwd, imported.EngineProfileID, imported.ProviderSessionID = ownDir, 0, "provider-43"
	sessions := []*chat_entity.Session{inProject, free, imported}

	dirs := listDirs(t, deps, sessions...)

	assert.Equal(t, projectDir, dirs[0])
	assert.Equal(t, "7", filepath.Base(dirs[1]), "自由会话是 Agent 默认目录")
	assert.Equal(t, ownDir, dirs[2])
	for i, session := range sessions {
		want, err := dispatch_svc.Dispatch().SessionCwd(context.Background(), session, "")
		require.NoError(t, err)
		assert.Equal(t, want, dirs[i])
	}
}

// 别的机器上的路径绝不能安到这台电脑头上，哪怕本机恰好有同名目录。
func TestListPeerSessions_GivenSessionsNotKnownToBeHere_ThenReportsNoDirectory(t *testing.T) {
	deps := setupSessionDirTest(t)
	existsHereToo := t.TempDir()
	pinnedElsewhere, importedElsewhere, undecided := ranHere(41, 3), ranHere(42, 0), ranHere(43, 3)
	pinnedElsewhere.ExecDeviceFingerprint, pinnedElsewhere.Cwd = "sha256:agentred-9", existsHereToo
	importedElsewhere.ExecDeviceFingerprint, importedElsewhere.Cwd = "sha256:desktop-2", existsHereToo
	importedElsewhere.EngineProfileID = 0
	undecided.EngineProfileID = 0

	assert.Equal(t, []string{"", "", ""}, listDirs(t, deps, pinnedElsewhere, importedElsewhere, undecided))
}

func TestListPeerSessions_GivenADirectoryThatCannotBeAnswered_ThenLeavesItBlankAndKeepsTheSession(t *testing.T) {
	deps := setupSessionDirTest(t)
	deps.project.EXPECT().Find(gomock.Any(), int64(3)).
		Return(&project_entity.Project{ID: 3, LocalPathMissing: true, Status: consts.ACTIVE}, nil).AnyTimes()
	deps.project.EXPECT().Find(gomock.Any(), int64(4)).Return(nil, errors.New("database is locked")).AnyTimes()
	deps.project.EXPECT().Find(gomock.Any(), int64(5)).
		Return(&project_entity.Project{ID: 5, Path: filepath.Join(t.TempDir(), "gone"), Status: consts.ACTIVE}, nil).AnyTimes()

	assert.Equal(t, []string{"", "", ""}, listDirs(t, deps, ranHere(41, 3), ranHere(42, 4), ranHere(43, 5)))

	dispatch_svc.RegisterDispatch(nil)
	assert.Equal(t, []string{""}, listDirs(t, deps, ranHere(41, 3)))
}

// 一次列举里同一个项目只查一次库；失败的也不逐条重试。
func TestListPeerSessions_GivenManySessionsOfOneProject_ThenResolvesTheDirectoryOnce(t *testing.T) {
	deps := setupSessionDirTest(t)
	dir := t.TempDir()
	deps.project.EXPECT().Find(gomock.Any(), int64(3)).
		Return(&project_entity.Project{ID: 3, Path: dir, Status: consts.ACTIVE}, nil).Times(1)
	deps.project.EXPECT().Find(gomock.Any(), int64(4)).Return(nil, errors.New("database is locked")).Times(1)
	var sessions []*chat_entity.Session
	var want []string
	for id := int64(100); id < 200; id += 2 {
		sessions = append(sessions, ranHere(id, 3), ranHere(id+1, 4))
		want = append(want, dir, "")
	}

	assert.Equal(t, want, listDirs(t, deps, sessions...))
}

// 控制台每次重问清单都拿到此刻的目录：上一次的答案不留到下一次。
func TestListPeerSessions_GivenTheDirectoryChanged_WhenListedAgain_ThenReportsTheNewOne(t *testing.T) {
	deps := setupSessionDirTest(t)
	paths := map[int64]string{3: t.TempDir(), 4: t.TempDir()}
	deps.project.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*project_entity.Project, error) {
			return &project_entity.Project{ID: id, Path: paths[id], Status: consts.ACTIVE}, nil
		}).AnyTimes()
	require.Equal(t, []string{paths[3]}, listDirs(t, deps, ranHere(41, 3)))

	paths[3] = t.TempDir()
	assert.Equal(t, []string{paths[3]}, listDirs(t, deps, ranHere(41, 3)), "项目改了本机路径")
	assert.Equal(t, []string{paths[4]}, listDirs(t, deps, ranHere(41, 4)), "会话并到了别的项目")
}
