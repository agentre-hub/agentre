package review_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	mockProjectLocation "github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	mockProject "github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type stubMachineGit struct {
	headsByKey map[string]*workspacefs.GitHeadsResult
	headsErr   error
	rangeRes   *workspacefs.GitRangeResult
	rangeErr   error
	fileRes    *workspacefs.GitFileAtResult
	fileErr    error
	mergeRes   *workspacefs.GitMergeResult
	mergeErr   error
	syncRes    *workspacefs.GitSyncRemoteResult
	syncErr    error
	lastSync   workspacefs.GitSyncRemoteRequest
	lastDevID  int64
}

func (s *stubMachineGit) GitHeads(_ context.Context, deviceID int64, root string) (*workspacefs.GitHeadsResult, error) {
	s.lastDevID = deviceID
	if s.headsErr != nil {
		return nil, s.headsErr
	}
	if res, ok := s.headsByKey[root]; ok {
		return res, nil
	}
	return &workspacefs.GitHeadsResult{}, nil
}

func (s *stubMachineGit) GitRange(_ context.Context, deviceID int64, _, _, _ string, _ bool) (*workspacefs.GitRangeResult, error) {
	s.lastDevID = deviceID
	if s.rangeErr != nil {
		return nil, s.rangeErr
	}
	if s.rangeRes != nil {
		return s.rangeRes, nil
	}
	return &workspacefs.GitRangeResult{}, nil
}

func (s *stubMachineGit) GitFileAt(_ context.Context, deviceID int64, _, _, _ string) (*workspacefs.GitFileAtResult, error) {
	s.lastDevID = deviceID
	if s.fileErr != nil {
		return nil, s.fileErr
	}
	if s.fileRes != nil {
		return s.fileRes, nil
	}
	return &workspacefs.GitFileAtResult{}, nil
}

func (s *stubMachineGit) GitMerge(_ context.Context, deviceID int64, _ workspacefs.GitMergeRequest) (*workspacefs.GitMergeResult, error) {
	s.lastDevID = deviceID
	if s.mergeErr != nil {
		return nil, s.mergeErr
	}
	if s.mergeRes != nil {
		return s.mergeRes, nil
	}
	return &workspacefs.GitMergeResult{}, nil
}

func (s *stubMachineGit) GitSyncRemote(_ context.Context, deviceID int64, req workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error) {
	s.lastDevID = deviceID
	s.lastSync = req
	if s.syncErr != nil {
		return nil, s.syncErr
	}
	if s.syncRes != nil {
		return s.syncRes, nil
	}
	return &workspacefs.GitSyncRemoteResult{}, nil
}

type stubServerGit struct {
	repos      []server_svc.GitRepoInfo
	reposErr   error
	reposCalls int
	headsRes   *server_svc.GitHeadsResponse
	headsErr   error
	rangeRes   *server_svc.GitRangeResponse
	rangeErr   error
	fileRes    *server_svc.GitFileResponse
	fileErr    error
	mergeRes   *server_svc.GitMergeResponse
	mergeErr   error
	upRes      *server_svc.GitPushUpstreamResponse
	upErr      error
	upBase     string
	cred       *server_svc.GitCredential
	credErr    error
}

func (s *stubServerGit) ListGitRepos(_ context.Context) ([]server_svc.GitRepoInfo, error) {
	s.reposCalls++
	if s.reposErr != nil {
		return nil, s.reposErr
	}
	return s.repos, nil
}
func (s *stubServerGit) GitRepoHeads(_ context.Context, _ string) (*server_svc.GitHeadsResponse, error) {
	return s.headsRes, s.headsErr
}
func (s *stubServerGit) GitRepoRange(_ context.Context, _, _, _ string, _ bool) (*server_svc.GitRangeResponse, error) {
	return s.rangeRes, s.rangeErr
}
func (s *stubServerGit) GitRepoFile(_ context.Context, _, _, _ string) (*server_svc.GitFileResponse, error) {
	return s.fileRes, s.fileErr
}
func (s *stubServerGit) GitRepoMerge(_ context.Context, _ string, _ server_svc.GitMergeRequest) (*server_svc.GitMergeResponse, error) {
	return s.mergeRes, s.mergeErr
}
func (s *stubServerGit) GitRepoPushUpstream(_ context.Context, _ string, req server_svc.GitPushUpstreamRequest) (*server_svc.GitPushUpstreamResponse, error) {
	s.upBase = req.Base
	return s.upRes, s.upErr
}
func (s *stubServerGit) MintGitCredentials(_ context.Context) (*server_svc.GitCredential, error) {
	return s.cred, s.credErr
}

func TestHost_ResolveTarget_AndCache(t *testing.T) {
	Convey("Given review_svc.NewHost 的 ResolveTarget", t, func() {
		Convey("When 账号服务端启用了托管，Then 解析到 server 并短暂缓存、失效后重新拉取", func() {
			ctrl := gomock.NewController(t)
			projects := mockProject.NewMockProjectRepo(ctrl)
			locs := mockProjectLocation.NewMockProjectLocationRepo(ctrl)
			srvGit := &stubServerGit{
				repos: []server_svc.GitRepoInfo{
					{ProjectSyncID: "proj-sync-1", URL: "https://hub.example/git/proj-sync-1.git", Enabled: true},
				},
			}
			now := time.Unix(1700000000, 0)
			h := review_svc.NewHost(review_svc.HostDeps{
				LocalFingerprint: func() (devicefp.Carrier, error) { return "sha256:self", nil },
				Projects:         projects,
				ProjectLocations: locs,
				ServerGit:        srvGit,
				MachineGit:       &stubMachineGit{},
				Now:              func() time.Time { return now },
			})

			proj := &project_entity.Project{ID: 1, Path: "/local/proj"}
			proj.SyncID = "proj-sync-1"
			projects.EXPECT().Find(gomock.Any(), int64(1)).Return(proj, nil).AnyTimes()

			t1, err := h.ResolveTarget(context.Background(), 1, 0)
			So(err, ShouldBeNil)
			So(t1.Kind, ShouldEqual, sharedreview.HostServer)
			So(t1.ProjectSyncID, ShouldEqual, "proj-sync-1")
			So(srvGit.reposCalls, ShouldEqual, 1)

			// 缓存命中
			t2, err := h.ResolveTarget(context.Background(), 1, 0)
			So(err, ShouldBeNil)
			So(t2.Kind, ShouldEqual, sharedreview.HostServer)
			So(srvGit.reposCalls, ShouldEqual, 1)

			// 显式失效后重新拉取（通过真实 ReviewSvc.InvalidateHostingCache 委托到 DefaultHost）
			svc := review_svc.New(review_svc.Options{Host: h})
			svc.InvalidateHostingCache()
			_, err = h.ResolveTarget(context.Background(), 1, 0)
			So(err, ShouldBeNil)
			So(srvGit.reposCalls, ShouldEqual, 2)
		})

		Convey("When 未登录（ErrNotLoggedIn），Then 绝不解析为 server，回落到本机项目路径", func() {
			ctrl := gomock.NewController(t)
			projects := mockProject.NewMockProjectRepo(ctrl)
			locs := mockProjectLocation.NewMockProjectLocationRepo(ctrl)
			srvGit := &stubServerGit{reposErr: server_svc.ErrNotLoggedIn}
			h := review_svc.NewHost(review_svc.HostDeps{
				LocalFingerprint: func() (devicefp.Carrier, error) { return "sha256:self", nil },
				Projects:         projects,
				ProjectLocations: locs,
				ServerGit:        srvGit,
				MachineGit:       &stubMachineGit{},
			})

			proj := &project_entity.Project{ID: 2, Path: "/local/p2"}
			proj.SyncID = "proj-sync-2"
			projects.EXPECT().Find(gomock.Any(), int64(2)).Return(proj, nil)

			target, err := h.ResolveTarget(context.Background(), 2, 0)
			So(err, ShouldBeNil)
			So(target.Kind, ShouldEqual, sharedreview.HostMachine)
			So(target.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:self"))
			So(target.Path, ShouldEqual, "/local/p2")
		})

		Convey("When 从会话发起且会话 cwd 是共享 refs 的 worktree，Then 优先使用项目路径；分支不一致时回落会话 cwd", func() {
			ctrl := gomock.NewController(t)
			projects := mockProject.NewMockProjectRepo(ctrl)
			locs := mockProjectLocation.NewMockProjectLocationRepo(ctrl)
			mGit := &stubMachineGit{
				headsByKey: map[string]*workspacefs.GitHeadsResult{
					"/wt/feat":   {Heads: []gitkit.Head{{Name: "feat/x", SHA: "abc123", Current: true}}},
					"/main/proj": {Heads: []gitkit.Head{{Name: "feat/x", SHA: "abc123", Current: false}}},
				},
			}
			h := review_svc.NewHost(review_svc.HostDeps{
				LocalFingerprint: func() (devicefp.Carrier, error) { return "sha256:self", nil },
				Projects:         projects,
				ProjectLocations: locs,
				ResolveSession:   func(_ context.Context, _ int64) (int64, string, error) { return 0, "/wt/feat", nil },
				MachineGit:       mGit,
			})

			proj := &project_entity.Project{ID: 3, Path: "/main/proj"}
			projects.EXPECT().Find(gomock.Any(), int64(3)).Return(proj, nil).Times(2)

			t1, err := h.ResolveTarget(context.Background(), 3, 99)
			So(err, ShouldBeNil)
			So(t1.Path, ShouldEqual, "/main/proj")

			// 分支指向不同提交 → 回落会话 cwd
			mGit.headsByKey["/main/proj"] = &workspacefs.GitHeadsResult{
				Heads: []gitkit.Head{{Name: "feat/x", SHA: "different", Current: false}},
			}
			t2, err := h.ResolveTarget(context.Background(), 3, 99)
			So(err, ShouldBeNil)
			So(t2.Path, ShouldEqual, "/wt/feat")
		})

		Convey("When 无会话且本机无路径，Then 选在线 agentred 的项目位置；都无则返回 ErrNoHost", func() {
			ctrl := gomock.NewController(t)
			projects := mockProject.NewMockProjectRepo(ctrl)
			locs := mockProjectLocation.NewMockProjectLocationRepo(ctrl)
			devices := []*remote_device_svc.DeviceView{
				{ID: 11, DaemonFingerprint: "sha256:dev-offline", Online: false},
				{ID: 12, DaemonFingerprint: "sha256:dev-online", Online: true},
			}
			h := review_svc.NewHost(review_svc.HostDeps{
				LocalFingerprint:  func() (devicefp.Carrier, error) { return "sha256:self", nil },
				Projects:          projects,
				ProjectLocations:  locs,
				ListRemoteDevices: func(_ context.Context) ([]*remote_device_svc.DeviceView, error) { return devices, nil },
				MachineGit:        &stubMachineGit{},
			})

			proj := &project_entity.Project{ID: 4, Path: ""}
			projects.EXPECT().Find(gomock.Any(), int64(4)).Return(proj, nil).Times(2)
			locs.EXPECT().ListByProject(gomock.Any(), int64(4)).Return([]*project_location_entity.ProjectLocation{
				{ProjectID: 4, DeviceFingerprint: "sha256:dev-offline", Path: "/srv/off"},
				{ProjectID: 4, DeviceFingerprint: "sha256:dev-online", Path: "/srv/on"},
			}, nil)

			target, err := h.ResolveTarget(context.Background(), 4, 0)
			So(err, ShouldBeNil)
			So(target.Kind, ShouldEqual, sharedreview.HostMachine)
			So(target.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:dev-online"))
			So(target.Path, ShouldEqual, "/srv/on")

			// 没有任何位置 → ErrNoHost
			locs.EXPECT().ListByProject(gomock.Any(), int64(4)).Return(nil, nil)
			_, err = h.ResolveTarget(context.Background(), 4, 0)
			So(errors.Is(err, review_svc.ErrNoHost), ShouldBeTrue)
		})
	})
}

func TestHost_UnavailableReasons(t *testing.T) {
	Convey("Given review_svc.Host 的不可用原因分类", t, func() {
		ctrl := gomock.NewController(t)
		projects := mockProject.NewMockProjectRepo(ctrl)
		locs := mockProjectLocation.NewMockProjectLocationRepo(ctrl)
		mGit := &stubMachineGit{}
		srvGit := &stubServerGit{}
		h := review_svc.NewHost(review_svc.HostDeps{
			LocalFingerprint: func() (devicefp.Carrier, error) { return "sha256:self", nil },
			Projects:         projects,
			ProjectLocations: locs,
			ListRemoteDevices: func(_ context.Context) ([]*remote_device_svc.DeviceView, error) {
				return []*remote_device_svc.DeviceView{
					{ID: 21, DaemonFingerprint: "sha256:agentred-1", Online: true},
				}, nil
			},
			MachineGit: mGit,
			ServerGit:  srvGit,
		})

		Convey("When 目标属于另一台桌面端指纹，Then 返回 other_desktop", func() {
			_, err := h.Heads(context.Background(), review_svc.Target{
				Kind:              sharedreview.HostMachine,
				DeviceFingerprint: "sha256:other-desktop",
				Path:              "/Users/other/proj",
			})
			reason, _, ok := review_svc.HostUnavailableReasonOf(err)
			So(ok, ShouldBeTrue)
			So(reason, ShouldEqual, review_svc.HostUnavailableOtherDesktop)
		})

		Convey("When agentred 不支持新 RPC 方法，Then 返回 outdated", func() {
			mGit.headsErr = &protorpc.Error{Code: protorpc.CodeMethodNotFound, Message: "method not found"}
			_, err := h.Heads(context.Background(), review_svc.Target{
				Kind:              sharedreview.HostMachine,
				DeviceFingerprint: "sha256:agentred-1",
				Path:              "/srv/proj",
			})
			reason, _, ok := review_svc.HostUnavailableReasonOf(err)
			So(ok, ShouldBeTrue)
			So(reason, ShouldEqual, review_svc.HostUnavailableOutdated)
		})

		Convey("When agentred 离线，Then 返回 offline", func() {
			mGit.headsErr = errors.New("dial tcp: connection refused")
			_, err := h.Heads(context.Background(), review_svc.Target{
				Kind:              sharedreview.HostMachine,
				DeviceFingerprint: "sha256:agentred-1",
				Path:              "/srv/proj",
			})
			reason, _, ok := review_svc.HostUnavailableReasonOf(err)
			So(ok, ShouldBeTrue)
			So(reason, ShouldEqual, review_svc.HostUnavailableOffline)
		})

		Convey("When 本机目录或仓库不存在，Then 返回 missing", func() {
			mGit.headsErr = workspacefs.ErrNotFound
			_, err := h.Heads(context.Background(), review_svc.Target{
				Kind:              sharedreview.HostMachine,
				DeviceFingerprint: "sha256:self",
				Path:              "/gone/proj",
			})
			reason, _, ok := review_svc.HostUnavailableReasonOf(err)
			So(ok, ShouldBeTrue)
			So(reason, ShouldEqual, review_svc.HostUnavailableMissing)
		})

		Convey("When 托管服务端不可达，Then 返回 hosting", func() {
			srvGit.headsErr = server_svc.ErrServerUnreachable
			_, err := h.Heads(context.Background(), review_svc.Target{
				Kind:          sharedreview.HostServer,
				ProjectSyncID: "proj-1",
			})
			reason, _, ok := review_svc.HostUnavailableReasonOf(err)
			So(ok, ShouldBeTrue)
			So(reason, ShouldEqual, review_svc.HostUnavailableHosting)
		})
	})
}

func TestHost_ServerMergeAndUpstream_ReadsTheNestedUpstreamResult(t *testing.T) {
	Convey("Given 托管宿主的合并与重推上游", t, func() {
		srvGit := &stubServerGit{}
		h := review_svc.NewHost(review_svc.HostDeps{ServerGit: srvGit})
		target := review_svc.Target{Kind: sharedreview.HostServer, ProjectSyncID: "proj-1"}

		Convey("When 没有配置上游（state=none），Then 合并成功且没有上游结果", func() {
			srvGit.mergeRes = &server_svc.GitMergeResponse{MergedSHA: "m1", Upstream: server_svc.GitUpstreamPush{State: server_svc.GitUpstreamNone}}
			res, err := h.Merge(context.Background(), target, review_svc.HostMergeRequest{})
			So(err, ShouldBeNil)
			So(res.MergedSHA, ShouldEqual, "m1")
			So(res.HasUpstreamResult, ShouldBeFalse)
		})

		Convey("When 上游推送失败，Then 带上失败原因与错误码", func() {
			srvGit.mergeRes = &server_svc.GitMergeResponse{MergedSHA: "m1", Upstream: server_svc.GitUpstreamPush{
				State: server_svc.GitUpstreamFailed, Code: "diverged", Detail: "upstream moved",
			}}
			res, err := h.Merge(context.Background(), target, review_svc.HostMergeRequest{})
			So(err, ShouldBeNil)
			So(res.HasUpstreamResult, ShouldBeTrue)
			So(res.UpstreamOK, ShouldBeFalse)
			So(res.UpstreamError, ShouldEqual, "diverged: upstream moved")
		})

		Convey("When 重推上游，Then 推的是审阅的基线分支，成功与失败都如实返回", func() {
			srvGit.upRes = &server_svc.GitPushUpstreamResponse{Upstream: server_svc.GitUpstreamPush{State: server_svc.GitUpstreamOK}}
			res, err := h.PushUpstream(context.Background(), target, "release")
			So(err, ShouldBeNil)
			So(srvGit.upBase, ShouldEqual, "release")
			So(res.OK, ShouldBeTrue)

			srvGit.upRes = &server_svc.GitPushUpstreamResponse{Upstream: server_svc.GitUpstreamPush{
				State: server_svc.GitUpstreamFailed, Code: "auth_failed", Detail: "token rejected",
			}}
			res, err = h.PushUpstream(context.Background(), target, "release")
			So(err, ShouldBeNil)
			So(res.OK, ShouldBeFalse)
			So(res.Reason, ShouldEqual, "auth_failed: token rejected")
		})
	})
}

func TestHost_ResolveTarget_ServerUnreachableKeepsLastKnownHosting(t *testing.T) {
	Convey("Given 上次已读到项目启用了托管、缓存已过期", t, func() {
		ctrl := gomock.NewController(t)
		projects := mockProject.NewMockProjectRepo(ctrl)
		proj := &project_entity.Project{ID: 1, Path: "/local/proj"}
		proj.SyncID = "proj-sync-1"
		projects.EXPECT().Find(gomock.Any(), int64(1)).Return(proj, nil).AnyTimes()
		srvGit := &stubServerGit{repos: []server_svc.GitRepoInfo{{ProjectSyncID: "proj-sync-1", Enabled: true, UpstreamURL: "https://github.com/org/repo.git"}}}
		now := time.Unix(1700000000, 0)
		h := review_svc.NewHost(review_svc.HostDeps{
			LocalFingerprint: func() (devicefp.Carrier, error) { return "sha256:self", nil },
			Projects:         projects,
			ServerGit:        srvGit,
			MachineGit:       &stubMachineGit{},
			Now:              func() time.Time { return now },
		})
		_, err := h.ResolveTarget(context.Background(), 1, 0)
		So(err, ShouldBeNil)
		now = now.Add(time.Hour)

		Convey("When 服务端暂时连不上，Then 仍解析到托管宿主，不悄悄改用本机", func() {
			srvGit.reposErr = server_svc.ErrServerUnreachable
			target, err := h.ResolveTarget(context.Background(), 1, 0)
			So(err, ShouldBeNil)
			So(target.Kind, ShouldEqual, sharedreview.HostServer)
			upstream, known := h.UpstreamURL(context.Background(), target)
			So(known, ShouldBeTrue)
			So(upstream, ShouldEqual, "https://github.com/org/repo.git")
			_, known = h.UpstreamURL(context.Background(), review_svc.Target{Kind: sharedreview.HostServer, ProjectSyncID: "other"})
			So(known, ShouldBeFalse)
		})

		Convey("When 已登出，Then 回落到本机", func() {
			srvGit.reposErr = server_svc.ErrNotLoggedIn
			target, err := h.ResolveTarget(context.Background(), 1, 0)
			So(err, ShouldBeNil)
			So(target.Kind, ShouldEqual, sharedreview.HostMachine)
		})
	})
}
