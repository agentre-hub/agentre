package hosting_svc_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/hosting_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type fakeServerAdmin struct {
	repos     []server_svc.GitRepoInfo
	listErr   error
	listCalls atomic.Int32
	enableFn  func(ctx context.Context, projectSyncID string, req server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error)
	syncFn    func(ctx context.Context, projectSyncID string) (*server_svc.GitRepoInfo, error)
	disableFn func(ctx context.Context, projectSyncID string) error
	deleteFn  func(ctx context.Context, projectSyncID string) error
	mintFn    func(ctx context.Context) (*server_svc.GitCredential, error)
	mintCalls atomic.Int32
}

func (f *fakeServerAdmin) ListGitRepos(_ context.Context) ([]server_svc.GitRepoInfo, error) {
	f.listCalls.Add(1)
	if f.listErr != nil {
		return nil, f.listErr
	}
	cp := make([]server_svc.GitRepoInfo, len(f.repos))
	copy(cp, f.repos)
	return cp, nil
}

func (f *fakeServerAdmin) EnableGitRepo(ctx context.Context, projectSyncID string, req server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error) {
	if f.enableFn != nil {
		return f.enableFn(ctx, projectSyncID, req)
	}
	return &server_svc.GitRepoInfo{
		ProjectSyncID: projectSyncID,
		URL:           "https://app.agentrehub.com/git/" + projectSyncID + ".git",
		UpstreamURL:   req.UpstreamURL,
		Enabled:       true,
		Empty:         req.UpstreamURL == "",
	}, nil
}

func (f *fakeServerAdmin) SyncGitRepo(ctx context.Context, projectSyncID string) (*server_svc.GitRepoInfo, error) {
	if f.syncFn != nil {
		return f.syncFn(ctx, projectSyncID)
	}
	return &server_svc.GitRepoInfo{ProjectSyncID: projectSyncID, Enabled: true, LastSyncOK: true, LastSyncAt: 1700000000000}, nil
}

func (f *fakeServerAdmin) DisableGitRepo(ctx context.Context, projectSyncID string) error {
	if f.disableFn != nil {
		return f.disableFn(ctx, projectSyncID)
	}
	return nil
}

func (f *fakeServerAdmin) DeleteGitRepo(ctx context.Context, projectSyncID string) error {
	if f.deleteFn != nil {
		return f.deleteFn(ctx, projectSyncID)
	}
	return nil
}

func (f *fakeServerAdmin) MintGitCredentials(ctx context.Context) (*server_svc.GitCredential, error) {
	f.mintCalls.Add(1)
	if f.mintFn != nil {
		return f.mintFn(ctx)
	}
	//nolint:gosec // G101: 单测假凭据，非真实密钥
	return &server_svc.GitCredential{
		Username:  "agentre",
		Password:  "agr_git_short_secret",
		ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	}, nil
}

type syncRemoteCall struct {
	deviceID int64
	req      workspacefs.GitSyncRemoteRequest
}

type fakeMachineGit struct {
	mu      sync.Mutex
	headsFn func(ctx context.Context, deviceID int64, root string) (*workspacefs.GitHeadsResult, error)
	syncFn  func(ctx context.Context, deviceID int64, req workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error)
	calls   []syncRemoteCall
}

func (f *fakeMachineGit) GitHeads(ctx context.Context, deviceID int64, root string) (*workspacefs.GitHeadsResult, error) {
	if f.headsFn != nil {
		return f.headsFn(ctx, deviceID, root)
	}
	return &workspacefs.GitHeadsResult{
		DefaultBase: "main",
		Heads:       []gitkit.Head{{Name: "main", SHA: "aaa111", Current: true}},
	}, nil
}

func (f *fakeMachineGit) GitRange(context.Context, int64, string, string, string, bool) (*workspacefs.GitRangeResult, error) {
	return nil, nil
}

func (f *fakeMachineGit) GitFileAt(context.Context, int64, string, string, string) (*workspacefs.GitFileAtResult, error) {
	return nil, nil
}

func (f *fakeMachineGit) GitMerge(context.Context, int64, workspacefs.GitMergeRequest) (*workspacefs.GitMergeResult, error) {
	return nil, nil
}

func (f *fakeMachineGit) GitSyncRemote(ctx context.Context, deviceID int64, req workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, syncRemoteCall{deviceID: deviceID, req: req})
	f.mu.Unlock()
	if f.syncFn != nil {
		return f.syncFn(ctx, deviceID, req)
	}
	return &workspacefs.GitSyncRemoteResult{HeadSHA: "aaa111"}, nil
}

func loggedInServerState() *server_state_entity.ServerState {
	return &server_state_entity.ServerState{
		ServerURL:       "https://app.agentrehub.com",
		ServerUserID:    1,
		DeviceID:        1,
		KeychainAccount: "server-refresh-token",
	}
}

func TestHostingSvc_StatusAndCacheRules(t *testing.T) {
	Convey("Given hosting_svc", t, func() {
		ctrl := gomock.NewController(t)
		projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
		locRepo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
		admin := &fakeServerAdmin{}
		mGit := &fakeMachineGit{}
		var reviewInvalidations atomic.Int32

		Convey("When 未登录调用 Status，Then 返回 signedOut", func() {
			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState: func(context.Context) (*server_state_entity.ServerState, error) {
					return &server_state_entity.ServerState{}, nil
				},
				ServerAdmin:           admin,
				Projects:              projRepo,
				ProjectLocations:      locRepo,
				MachineGit:            mGit,
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
			})
			view, err := svc.Status(context.Background(), 1, false)
			So(err, ShouldBeNil)
			So(view.State, ShouldEqual, hosting_svc.StateSignedOut)
		})

		Convey("When 服务端暂时不可达，Then 保留上次缓存的托管状态而不清空；真正未登录才清空缓存", func() {
			now := time.Now()
			admin.repos = []server_svc.GitRepoInfo{{
				ProjectSyncID: "proj-sync-1",
				URL:           "https://app.agentrehub.com/git/proj-sync-1.git",
				Enabled:       true,
			}}
			proj := &project_entity.Project{ID: 1, Name: "demo", Path: "/repo", SyncID: "proj-sync-1"}
			projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return nil, nil
				},
				MachineGit: mGit,
				InspectLocalRemote: func(context.Context, string, string) (string, bool, bool) {
					return "https://app.agentrehub.com/git/proj-sync-1.git", true, true
				},
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
				Now:                   func() time.Time { return now },
			})

			v1, err := svc.Status(context.Background(), 1, false)
			So(err, ShouldBeNil)
			So(v1.State, ShouldEqual, hosting_svc.StateEnabled)
			So(admin.listCalls.Load(), ShouldEqual, 1)

			// 缓存期内不重复拉取
			v2, err := svc.Status(context.Background(), 1, false)
			So(err, ShouldBeNil)
			So(v2.State, ShouldEqual, hosting_svc.StateEnabled)
			So(admin.listCalls.Load(), ShouldEqual, 1)

			// 服务端不可达时沿用上次缓存，不清空
			admin.listErr = server_svc.ErrServerUnreachable
			v3, err := svc.Status(context.Background(), 1, true)
			So(err, ShouldBeNil)
			So(v3.State, ShouldEqual, hosting_svc.StateEnabled)

			// 真正未登录时清空缓存并返回 signedOut
			admin.listErr = server_svc.ErrNotLoggedIn
			v4, err := svc.Status(context.Background(), 1, true)
			So(err, ShouldBeNil)
			So(v4.State, ShouldEqual, hosting_svc.StateSignedOut)
			So(reviewInvalidations.Load(), ShouldBeGreaterThanOrEqualTo, 1)
		})

		// 规格「停用托管：只停止同步与新审阅使用托管，不删除仓库；删除仓库需要在设置里单独确认」：
		// 停用后的视图仍带着上游配置（重新启用不丢）并标明仓库还在（可单独删除）；从未启用过的没有仓库。
		Convey("When 托管已停用但仓库还在，Then 视图带上游地址、令牌已设置与仓库存在；从未启用的项目没有仓库", func() {
			admin.repos = []server_svc.GitRepoInfo{{
				ProjectSyncID:    "proj-sync-1",
				URL:              "https://app.agentrehub.com/git/proj-sync-1.git",
				UpstreamURL:      "https://github.com/org/repo.git",
				UpstreamTokenSet: true,
				Enabled:          false,
			}}
			projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(&project_entity.Project{ID: 1, Name: "demo", Path: "/repo", SyncID: "proj-sync-1"}, nil).AnyTimes()
			projRepo.EXPECT().Find(gomock.Any(), int64(2)).Return(&project_entity.Project{ID: 2, Name: "fresh", Path: "/fresh", SyncID: "proj-sync-2"}, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:           func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:           admin,
				Projects:              projRepo,
				ProjectLocations:      locRepo,
				MachineGit:            mGit,
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
			})

			v, err := svc.Status(context.Background(), 1, true)
			So(err, ShouldBeNil)
			So(v.State, ShouldEqual, hosting_svc.StateDisabled)
			So(v.UpstreamURL, ShouldEqual, "https://github.com/org/repo.git")
			So(v.TokenSet, ShouldBeTrue)
			So(v.RepoExists, ShouldBeTrue)

			fresh, err := svc.Status(context.Background(), 2, true)
			So(err, ShouldBeNil)
			So(fresh.State, ShouldEqual, hosting_svc.StateDisabled)
			So(fresh.RepoExists, ShouldBeFalse)
			So(fresh.UpstreamURL, ShouldBeEmpty)
		})
	})
}

func TestHostingSvc_EnableInitialPushAndRemoteSetup(t *testing.T) {
	Convey("Given hosting_svc.Enable", t, func() {
		ctrl := gomock.NewController(t)
		projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
		locRepo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
		admin := &fakeServerAdmin{}
		mGit := &fakeMachineGit{}
		var reviewInvalidations atomic.Int32

		Convey("When 无上游启用且本机有项目目录，Then 添各机 remote 并从本机推基线分支", func() {
			proj := &project_entity.Project{ID: 1, Name: "demo", Path: "/local/repo", SyncID: "proj-1"}
			projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(1)).Return([]*project_location_entity.ProjectLocation{
				{ProjectID: 1, DeviceFingerprint: devicefp.Carrier("fp-box1"), DeviceID: "10", Path: "/srv/repo"},
			}, nil).AnyTimes()
			admin.enableFn = func(_ context.Context, sid string, _ server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error) {
				info := server_svc.GitRepoInfo{
					ProjectSyncID: sid,
					URL:           "https://app.agentrehub.com/git/" + sid + ".git",
					Enabled:       true,
					Empty:         true,
				}
				admin.repos = []server_svc.GitRepoInfo{info}
				return &info, nil
			}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return []*remote_device_svc.DeviceView{
						{ID: 10, Name: "box1", Online: true, DaemonFingerprint: devicefp.Carrier("fp-box1")},
					}, nil
				},
				MachineGit: mGit,
				InspectLocalRemote: func(context.Context, string, string) (string, bool, bool) {
					return "https://app.agentrehub.com/git/proj-1.git", true, true
				},
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
			})

			view, err := svc.Enable(context.Background(), 1, "", nil)
			So(err, ShouldBeNil)
			So(view.State, ShouldEqual, hosting_svc.StateEnabled)
			So(reviewInvalidations.Load(), ShouldBeGreaterThanOrEqualTo, 1)

			// 本机与在线 agentred 都配了 agentre remote，且本机推了 main 分支
			var pushedLocal, syncedRemote bool
			for _, c := range mGit.calls {
				if c.deviceID == 0 && c.req.PushBranch == "main" && c.req.GitToken == "agr_git_short_secret" {
					pushedLocal = true
				}
				if c.deviceID == 10 && c.req.RemoteName == "agentre" && c.req.URL == "https://app.agentrehub.com/git/proj-1.git" {
					syncedRemote = true
				}
			}
			So(pushedLocal, ShouldBeTrue)
			So(syncedRemote, ShouldBeTrue)
		})

		Convey("When 无上游启用且本机无路径但有一台在线 agentred 有路径，Then 从该 agentred 推基线分支", func() {
			proj := &project_entity.Project{ID: 2, Name: "remote-only", LocalPathMissing: true, SyncID: "proj-2"}
			projRepo.EXPECT().Find(gomock.Any(), int64(2)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(2)).Return([]*project_location_entity.ProjectLocation{
				{ProjectID: 2, DeviceFingerprint: devicefp.Carrier("fp-box2"), DeviceID: "20", Path: "/srv/remote-only"},
			}, nil).AnyTimes()
			admin.enableFn = func(_ context.Context, sid string, _ server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error) {
				info := server_svc.GitRepoInfo{
					ProjectSyncID: sid,
					URL:           "https://app.agentrehub.com/git/" + sid + ".git",
					Enabled:       true,
					Empty:         true,
				}
				admin.repos = []server_svc.GitRepoInfo{info}
				return &info, nil
			}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return []*remote_device_svc.DeviceView{
						{ID: 20, Name: "box2", Online: true, DaemonFingerprint: devicefp.Carrier("fp-box2")},
					}, nil
				},
				MachineGit:            mGit,
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
			})

			view, err := svc.Enable(context.Background(), 2, "", nil)
			So(err, ShouldBeNil)
			So(view.State, ShouldEqual, hosting_svc.StateEnabled)
			var pushedOnRemote bool
			for _, c := range mGit.calls {
				if c.deviceID == 20 && c.req.PushBranch == "main" {
					pushedOnRemote = true
				}
			}
			So(pushedOnRemote, ShouldBeTrue)
		})

		Convey("When 无上游启用但本机与远端均不可达/无路径，Then 返回已启用视图并带 basePush 问题列表，后续可通过 PushBase 补推", func() {
			proj := &project_entity.Project{ID: 3, Name: "orphan", LocalPathMissing: true, SyncID: "proj-3"}
			projRepo.EXPECT().Find(gomock.Any(), int64(3)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(3)).Return(nil, nil).AnyTimes()
			admin.enableFn = func(_ context.Context, sid string, _ server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error) {
				info := server_svc.GitRepoInfo{
					ProjectSyncID: sid,
					URL:           "https://app.agentrehub.com/git/" + sid + ".git",
					Enabled:       true,
					Empty:         true,
				}
				admin.repos = []server_svc.GitRepoInfo{info}
				return &info, nil
			}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return nil, nil
				},
				MachineGit:            mGit,
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
			})

			view, err := svc.Enable(context.Background(), 3, "", nil)
			So(err, ShouldBeNil)
			So(view.State, ShouldEqual, hosting_svc.StateEnabled)
			So(view.BasePush, ShouldNotBeNil)
			So(view.BasePush.Problems, ShouldHaveLength, 1)
			So(view.BasePush.Problems[0].Code, ShouldEqual, hosting_svc.BasePushProblemNoMachine)

			// 重新打开设置读取 Status 仍保留 basePush 入口
			reopened, err := svc.Status(context.Background(), 3, false)
			So(err, ShouldBeNil)
			So(reopened.State, ShouldEqual, hosting_svc.StateEnabled)
			So(reopened.BasePush, ShouldNotBeNil)

			// 补配本机路径后调用 PushBase，推成功并清空 basePush
			proj.LocalPathMissing = false
			proj.Path = "/local/orphan"
			mGit.syncFn = func(_ context.Context, _ int64, req workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error) {
				if req.PushBranch != "" {
					admin.repos[0].Empty = false
				}
				return &workspacefs.GitSyncRemoteResult{HeadSHA: "bbb222"}, nil
			}
			pushed, err := svc.PushBase(context.Background(), 3)
			So(err, ShouldBeNil)
			So(pushed.State, ShouldEqual, hosting_svc.StateEnabled)
			So(pushed.BasePush, ShouldBeNil)
		})

		Convey("When 重启后首次打开设置，Then 在线 agentred 自动探测 remote 状态，离线 agentred 留空不误标 missing", func() {
			proj := &project_entity.Project{ID: 7, Name: "restart", LocalPathMissing: true, SyncID: "proj-7"}
			projRepo.EXPECT().Find(gomock.Any(), int64(7)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(7)).Return([]*project_location_entity.ProjectLocation{
				{ProjectID: 7, DeviceFingerprint: devicefp.Carrier("fp-on"), DeviceID: "71", Path: "/srv/on"},
				{ProjectID: 7, DeviceFingerprint: devicefp.Carrier("fp-off"), DeviceID: "72", Path: "/srv/off"},
			}, nil).AnyTimes()
			admin.repos = []server_svc.GitRepoInfo{{
				ProjectSyncID: "proj-7",
				URL:           "https://app.agentrehub.com/git/proj-7.git",
				Enabled:       true,
			}}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return []*remote_device_svc.DeviceView{
						{ID: 71, Name: "online-box", Online: true, DaemonFingerprint: devicefp.Carrier("fp-on")},
						{ID: 72, Name: "offline-box", Online: false, DaemonFingerprint: devicefp.Carrier("fp-off")},
					}, nil
				},
				MachineGit: mGit,
			})

			view, err := svc.Status(context.Background(), 7, true)
			So(err, ShouldBeNil)
			So(view.Machines, ShouldHaveLength, 2)
			So(view.Machines[0].Name, ShouldEqual, "online-box")
			So(view.Machines[0].Remote, ShouldEqual, hosting_svc.RemoteStatusOK)
			So(view.Machines[1].Name, ShouldEqual, "offline-box")
			So(view.Machines[1].Remote, ShouldEqual, "")
		})

		Convey("When 多台机器并发配 remote 且一台慢/超时，Then 不阻塞其它机器且保留快机器结果", func() {
			proj := &project_entity.Project{ID: 8, Name: "par", LocalPathMissing: true, SyncID: "proj-8"}
			projRepo.EXPECT().Find(gomock.Any(), int64(8)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(8)).Return([]*project_location_entity.ProjectLocation{
				{ProjectID: 8, DeviceFingerprint: devicefp.Carrier("fp-slow"), DeviceID: "81", Path: "/srv/slow"},
				{ProjectID: 8, DeviceFingerprint: devicefp.Carrier("fp-fast"), DeviceID: "82", Path: "/srv/fast"},
			}, nil).AnyTimes()
			admin.enableFn = func(_ context.Context, sid string, _ server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error) {
				info := server_svc.GitRepoInfo{
					ProjectSyncID: sid,
					URL:           "https://app.agentrehub.com/git/" + sid + ".git",
					UpstreamURL:   "https://github.com/org/par.git",
					Enabled:       true,
					Empty:         false,
				}
				admin.repos = []server_svc.GitRepoInfo{info}
				return &info, nil
			}
			mGit.syncFn = func(ctx context.Context, deviceID int64, _ workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error) {
				if deviceID == 81 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return &workspacefs.GitSyncRemoteResult{}, nil
			}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return []*remote_device_svc.DeviceView{
						{ID: 81, Name: "slow-box", Online: true, DaemonFingerprint: devicefp.Carrier("fp-slow")},
						{ID: 82, Name: "fast-box", Online: true, DaemonFingerprint: devicefp.Carrier("fp-fast")},
					}, nil
				},
				MachineGit:      mGit,
				RemoteOpTimeout: 80 * time.Millisecond,
			})

			started := time.Now()
			view, err := svc.Enable(context.Background(), 8, "https://github.com/org/par.git", nil)
			So(err, ShouldBeNil)
			So(time.Since(started), ShouldBeLessThan, time.Second)
			So(view.Machines, ShouldHaveLength, 2)
			So(view.Machines[1].Name, ShouldEqual, "fast-box")
			So(view.Machines[1].Remote, ShouldEqual, hosting_svc.RemoteStatusOK)
		})

		Convey("When 传入非法项目 ID，Then 返回带业务码 HostingInvalidProject 的错误", func() {
			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState: func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin: admin,
				Projects:    projRepo,
			})
			_, err := svc.Status(context.Background(), 0, false)
			var he *httputils.Error
			So(errors.As(err, &he), ShouldBeTrue)
			So(he.Code, ShouldEqual, code.HostingInvalidProject)
		})

		Convey("When remote 名称冲突，Then 按机器标记 conflict 且不覆盖", func() {
			proj := &project_entity.Project{ID: 4, Name: "conflict", Path: "/local/conflict", SyncID: "proj-4"}
			projRepo.EXPECT().Find(gomock.Any(), int64(4)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(4)).Return(nil, nil).AnyTimes()
			admin.repos = []server_svc.GitRepoInfo{{
				ProjectSyncID: "proj-4",
				URL:           "https://app.agentrehub.com/git/proj-4.git",
				Enabled:       true,
			}}
			mGit.syncFn = func(_ context.Context, _ int64, _ workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error) {
				return &workspacefs.GitSyncRemoteResult{Conflict: true}, nil
			}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return nil, nil
				},
				MachineGit: mGit,
				InspectLocalRemote: func(context.Context, string, string) (string, bool, bool) {
					return "https://other.example/foo.git", true, true
				},
			})

			v, err := svc.Status(context.Background(), 4, true)
			So(err, ShouldBeNil)
			So(v.Machines, ShouldHaveLength, 1)
			So(v.Machines[0].Remote, ShouldEqual, hosting_svc.RemoteStatusConflict)
			So(v.Machines[0].RemoteURL, ShouldEqual, "https://other.example/foo.git")
		})

		Convey("When 停用或删除托管，Then 不动各机器上的 remote 并清空审阅缓存", func() {
			proj := &project_entity.Project{ID: 5, Name: "dis", Path: "/local/dis", SyncID: "proj-5"}
			projRepo.EXPECT().Find(gomock.Any(), int64(5)).Return(proj, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(5)).Return(nil, nil).AnyTimes()

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:           func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:           admin,
				Projects:              projRepo,
				ProjectLocations:      locRepo,
				MachineGit:            mGit,
				InvalidateReviewCache: func() { reviewInvalidations.Add(1) },
			})

			v, err := svc.Disable(context.Background(), 5)
			So(err, ShouldBeNil)
			So(v.State, ShouldEqual, hosting_svc.StateDisabled)
			So(mGit.calls, ShouldBeEmpty)

			v2, err := svc.DeleteRepo(context.Background(), 5)
			So(err, ShouldBeNil)
			So(v2.State, ShouldEqual, hosting_svc.StateDisabled)
			So(mGit.calls, ShouldBeEmpty)
			So(reviewInvalidations.Load(), ShouldEqual, 2)
		})

		Convey("When 设备上线钩子短时间内重复触发，Then 限频且幂等不重复轰炸 RPC", func() {
			now := time.Now()
			proj := &project_entity.Project{ID: 6, Name: "rl", Path: "/local/rl", SyncID: "proj-6"}
			projRepo.EXPECT().List(gomock.Any()).Return([]*project_entity.Project{proj}, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(6)).Return([]*project_location_entity.ProjectLocation{
				{ProjectID: 6, DeviceFingerprint: devicefp.Carrier("fp-box6"), DeviceID: "60", Path: "/srv/rl"},
			}, nil).AnyTimes()
			admin.repos = []server_svc.GitRepoInfo{{
				ProjectSyncID: "proj-6",
				URL:           "https://app.agentrehub.com/git/proj-6.git",
				Enabled:       true,
			}}

			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState:      func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin:      admin,
				Projects:         projRepo,
				ProjectLocations: locRepo,
				ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
					return []*remote_device_svc.DeviceView{
						{ID: 60, Name: "box6", Online: true, DaemonFingerprint: devicefp.Carrier("fp-box6")},
					}, nil
				},
				MachineGit:     mGit,
				EnsureCooldown: 30 * time.Second,
				Now:            func() time.Time { return now },
			})

			svc.EnsureRemotesForDevice(context.Background(), 60)
			svc.EnsureRemotesForDevice(context.Background(), 60)
			So(len(mGit.calls), ShouldEqual, 1)

			// 超过冷却期后再触发才会重试
			now = now.Add(31 * time.Second)
			svc.EnsureRemotesForDevice(context.Background(), 60)
			So(len(mGit.calls), ShouldEqual, 2)
		})

		_ = errors.New
	})
}

func TestHostingSvc_SyncFailureCodes(t *testing.T) {
	Convey("Given 上次上游同步失败，When 读托管状态，Then 失败归成稳定的原因码，原文照旧带着", t, func() {
		for _, c := range []struct{ serverCode, detail, want string }{
			{"diverged", "hosted base branch and upstream have diverged", hosting_svc.SyncFailDiverged},
			{"auth_failed", "fatal: Authentication failed", hosting_svc.SyncFailAuth},
			{"network", "could not resolve host", hosting_svc.SyncFailNetwork},
			{"rejected", "git storage quota exceeded", hosting_svc.SyncFailQuota},
			{"rejected", "private upstream address blocked", hosting_svc.SyncFailPrivateAddress},
			{"rejected", "upstream base branch not found", hosting_svc.SyncFailBaseMissing},
			{"rejected", "pre-receive hook declined", hosting_svc.SyncFailRejected},
			{"", "something else", ""},
		} {
			ctrl := gomock.NewController(t)
			projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
			locRepo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
			projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(&project_entity.Project{ID: 1, Name: "demo", SyncID: "proj-1"}, nil).AnyTimes()
			locRepo.EXPECT().ListByProject(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()
			svc := hosting_svc.New(hosting_svc.Deps{
				ServerState: func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
				ServerAdmin: &fakeServerAdmin{repos: []server_svc.GitRepoInfo{{
					ProjectSyncID: "proj-1", UpstreamURL: "https://github.com/org/repo.git", Enabled: true,
					LastSyncAt: 1700000000000, LastSyncError: c.detail, LastSyncErrorCode: c.serverCode,
				}}},
				Projects:         projRepo,
				ProjectLocations: locRepo,
				MachineGit:       &fakeMachineGit{},
			})

			v, err := svc.Status(context.Background(), 1, true)
			So(err, ShouldBeNil)
			So(v.LastSync.Code, ShouldEqual, c.want)
			So(v.LastSync.Reason, ShouldEqual, c.detail)
		}
	})

	Convey("Given 服务端连不上，When 立即同步，Then 以业务码说明，不把底层错误原样抛给界面", t, func() {
		ctrl := gomock.NewController(t)
		projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
		projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(&project_entity.Project{ID: 1, Name: "demo", SyncID: "proj-1"}, nil).AnyTimes()
		svc := hosting_svc.New(hosting_svc.Deps{
			ServerAdmin: &fakeServerAdmin{syncFn: func(context.Context, string) (*server_svc.GitRepoInfo, error) {
				return nil, server_svc.ErrServerUnreachable
			}},
			Projects: projRepo,
		})
		_, err := svc.SyncNow(context.Background(), 1)
		var coded *httputils.Error
		So(errors.As(err, &coded), ShouldBeTrue)
		So(coded.Code, ShouldEqual, code.ServerUnreachable)
	})
}

func TestHostingSvc_SyncNowFillsMissingRemote(t *testing.T) {
	Convey("Given 用户已把撞名的 remote 改掉，When 立即同步，Then 重新在各机器上配 agentre remote（不受限频影响）", t, func() {
		ctrl := gomock.NewController(t)
		projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
		locRepo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
		projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(&project_entity.Project{ID: 1, Name: "demo", Path: "/repo", SyncID: "proj-1"}, nil).AnyTimes()
		locRepo.EXPECT().ListByProject(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()
		mGit := &fakeMachineGit{}
		svc := hosting_svc.New(hosting_svc.Deps{
			ServerState: func(context.Context) (*server_state_entity.ServerState, error) { return loggedInServerState(), nil },
			ServerAdmin: &fakeServerAdmin{repos: []server_svc.GitRepoInfo{{
				ProjectSyncID: "proj-1", URL: "https://app.agentrehub.com/git/proj-1.git", Enabled: true,
			}}},
			Projects:           projRepo,
			ProjectLocations:   locRepo,
			MachineGit:         mGit,
			InspectLocalRemote: func(context.Context, string, string) (string, bool, bool) { return "", false, true },
		})
		for range 2 {
			_, err := svc.SyncNow(context.Background(), 1)
			So(err, ShouldBeNil)
		}
		So(mGit.calls, ShouldHaveLength, 2)
		So(mGit.calls[0].req.URL, ShouldEqual, "https://app.agentrehub.com/git/proj-1.git")
	})
}
