package bootstrap

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/hosting_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

// capabilityServerStub 同时扮演 ServerSvc 与各能力接口，模拟生产里 *service 的完整能力集合。
type capabilityServerStub struct {
	server_svc.ServerSvc
	state     *server_state_entity.ServerState
	repos     []server_svc.GitRepoInfo
	listCalls int
	mintCalls int
}

func (s *capabilityServerStub) GetState(context.Context) (*server_state_entity.ServerState, error) {
	return s.state, nil
}

func (s *capabilityServerStub) ListGitRepos(context.Context) ([]server_svc.GitRepoInfo, error) {
	s.listCalls++
	return s.repos, nil
}

func (s *capabilityServerStub) EnableGitRepo(_ context.Context, projectSyncID string, _ server_svc.EnableGitRepoRequest) (*server_svc.GitRepoInfo, error) {
	return &server_svc.GitRepoInfo{ProjectSyncID: projectSyncID, Enabled: true}, nil
}

func (s *capabilityServerStub) SyncGitRepo(context.Context, string) (*server_svc.GitRepoInfo, error) {
	return &server_svc.GitRepoInfo{Enabled: true, LastSyncOK: true}, nil
}

func (s *capabilityServerStub) DisableGitRepo(context.Context, string) error { return nil }

func (s *capabilityServerStub) DeleteGitRepo(context.Context, string) error { return nil }

func (s *capabilityServerStub) MintGitCredentials(context.Context) (*server_svc.GitCredential, error) {
	s.mintCalls++
	return &server_svc.GitCredential{Username: "agentre", Password: "agr_short_lived", ExpiresAt: 1700003600000}, nil
}

func (s *capabilityServerStub) GitRepoHeads(context.Context, string) (*server_svc.GitHeadsResponse, error) {
	return nil, nil
}

func (s *capabilityServerStub) GitRepoRange(context.Context, string, string, string, bool) (*server_svc.GitRangeResponse, error) {
	return nil, nil
}

func (s *capabilityServerStub) GitRepoFile(context.Context, string, string, string) (*server_svc.GitFileResponse, error) {
	return nil, nil
}

func (s *capabilityServerStub) GitRepoMerge(context.Context, string, server_svc.GitMergeRequest) (*server_svc.GitMergeResponse, error) {
	return nil, nil
}

func (s *capabilityServerStub) GitRepoPushUpstream(context.Context, string, server_svc.GitPushUpstreamRequest) (*server_svc.GitPushUpstreamResponse, error) {
	return nil, nil
}

func installDefaultServerForTest(t *testing.T, inner server_svc.ServerSvc) {
	t.Helper()
	prev := server_svc.Server()
	server_svc.SetDefault(inner)
	t.Cleanup(func() { server_svc.SetDefault(prev) })
}

func TestReplayOnLoginServer_GivenLoggedIn_ThenHostingSeesAdminClient(t *testing.T) {
	stub := &capabilityServerStub{
		state: &server_state_entity.ServerState{
			ServerURL:       "https://app.agentrehub.com/",
			ServerUserID:    1,
			DeviceID:        2,
			KeychainAccount: "acct",
		},
		repos: []server_svc.GitRepoInfo{{
			ProjectSyncID: "proj-sync-1",
			URL:           "https://app.agentrehub.com/git/proj-sync-1.git",
			Enabled:       true,
		}},
	}
	installDefaultServerForTest(t, &replayOnLoginServer{ServerSvc: stub})

	ctrl := gomock.NewController(t)
	projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
	locRepo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	proj := &project_entity.Project{ID: 1, Name: "demo", SyncID: "proj-sync-1"}
	projRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(proj, nil).AnyTimes()
	locRepo.EXPECT().ListByProject(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()

	svc := hosting_svc.New(hosting_svc.Deps{
		Projects:         projRepo,
		ProjectLocations: locRepo,
		ListRemoteDevices: func(context.Context) ([]*remote_device_svc.DeviceView, error) {
			return nil, nil
		},
	})

	view, err := svc.Status(context.Background(), 1, false)
	if err != nil {
		t.Fatalf("Status() error = %v, want nil", err)
	}
	if view.State != hosting_svc.StateEnabled {
		t.Fatalf("Status() state = %q, want %q (admin client hidden by replay wrapper)", view.State, hosting_svc.StateEnabled)
	}
	if stub.listCalls != 1 {
		t.Fatalf("ListGitRepos calls = %d, want 1", stub.listCalls)
	}
}

func TestReplayOnLoginServer_GivenLoggedIn_ThenGitCredentialSeesGitClient(t *testing.T) {
	stub := &capabilityServerStub{
		state: &server_state_entity.ServerState{
			ServerURL:       "https://app.agentrehub.com/",
			ServerUserID:    1,
			DeviceID:        2,
			KeychainAccount: "acct",
		},
	}
	installDefaultServerForTest(t, &replayOnLoginServer{ServerSvc: stub})

	cred, err := ctl_svc.ServerGitCredentialMinter().MintGitCredential(context.Background())
	if err != nil {
		t.Fatalf("MintGitCredential() error = %v, want nil", err)
	}
	if cred.ServerURL != "https://app.agentrehub.com" || cred.Username != "agentre" || cred.Password != "agr_short_lived" {
		t.Fatalf("MintGitCredential() = %+v, want trimmed server URL and minted short-lived credential", cred)
	}
	if stub.mintCalls != 1 {
		t.Fatalf("MintGitCredentials calls = %d, want 1", stub.mintCalls)
	}
}

func TestReplayOnLoginServer_GivenSignedOut_ThenCapabilitiesStaySignedOut(t *testing.T) {
	stub := &capabilityServerStub{state: &server_state_entity.ServerState{}}
	installDefaultServerForTest(t, &replayOnLoginServer{ServerSvc: stub})

	ctrl := gomock.NewController(t)
	projRepo := mock_project_repo.NewMockProjectRepo(ctrl)
	locRepo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	svc := hosting_svc.New(hosting_svc.Deps{
		Projects:         projRepo,
		ProjectLocations: locRepo,
	})
	view, err := svc.Status(context.Background(), 1, false)
	if err != nil {
		t.Fatalf("Status() error = %v, want nil", err)
	}
	if view.State != hosting_svc.StateSignedOut {
		t.Fatalf("Status() state = %q, want %q", view.State, hosting_svc.StateSignedOut)
	}
	if stub.listCalls != 0 {
		t.Fatalf("ListGitRepos calls = %d, want 0", stub.listCalls)
	}

	_, err = ctl_svc.ServerGitCredentialMinter().MintGitCredential(context.Background())
	if !errors.Is(err, server_svc.ErrNotLoggedIn) {
		t.Fatalf("MintGitCredential() error = %v, want ErrNotLoggedIn", err)
	}
	if stub.mintCalls != 0 {
		t.Fatalf("MintGitCredentials calls = %d, want 0", stub.mintCalls)
	}
}

// 装饰器盖住的能力，经 server_svc.Server() 取用的一方只会得到「不可用」。新增能力时同样要转发。
func TestReplayOnLoginServer_ForwardsEveryCapabilityOfTheRealService(t *testing.T) {
	inner := reflect.TypeOf(server_svc.New(server_svc.NewHTTPClient("https://app.agentrehub.com", ""), nil))
	wrapper := reflect.TypeOf(&replayOnLoginServer{})
	// 用量在装配时直接拿到里面的服务，不经 server_svc.Server()。
	direct := []string{"FetchUsageOverview", "FetchUsageBill"}
	var hidden []string
	for method := range inner.Methods() {
		if _, ok := wrapper.MethodByName(method.Name); !ok && !slices.Contains(direct, method.Name) {
			hidden = append(hidden, method.Name)
		}
	}
	if len(hidden) > 0 {
		t.Fatalf("replayOnLoginServer hides %v", hidden)
	}
}

type appShareServerStub struct {
	server_svc.ServerSvc
	server_svc.AppShareClient
	opened  server_svc.AppShareOpenRequest
	deleted int64
}

func (s *appShareServerStub) OpenAppShare(_ context.Context, req server_svc.AppShareOpenRequest) (*server_svc.AppShare, error) {
	s.opened = req
	return &server_svc.AppShare{ID: 7, Ref: req.Ref}, nil
}

func (s *appShareServerStub) DeleteAppShare(_ context.Context, id int64) error {
	s.deleted = id
	return nil
}

func TestReplayOnLoginServer_GivenAnInstalledServer_ThenAppsCanBeShared(t *testing.T) {
	stub := &appShareServerStub{}
	installDefaultServerForTest(t, &replayOnLoginServer{ServerSvc: stub})

	client, ok := server_svc.Server().(server_svc.AppShareClient)
	if !ok {
		t.Fatal("the installed server does not offer app sharing")
	}
	share, err := client.OpenAppShare(context.Background(), server_svc.AppShareOpenRequest{Kind: "app", Ref: "app-1"})
	if err != nil || share.ID != 7 || stub.opened.Ref != "app-1" {
		t.Fatalf("OpenAppShare() = %+v, %v; forwarded %+v", share, err, stub.opened)
	}
	if err := client.DeleteAppShare(context.Background(), 7); err != nil || stub.deleted != 7 {
		t.Fatalf("DeleteAppShare() error = %v, forwarded id %d", err, stub.deleted)
	}
}
