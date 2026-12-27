package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/hosting_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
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

// linkAccountServer 是只认得同步与会话查询的账号服务端：savedConversation 是账号里唯一保存着的会话。
type linkAccountServer struct {
	mu     sync.Mutex
	asked  []string
	pushed []syncwire.PushItem
}

const (
	savedConversation   = "0194f3a2-7b1c-7d2e-8f30-000000000001"
	unsavedConversation = "0194f3a2-7b1c-7d2e-8f30-000000000002"
)

func (s *linkAccountServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := func(data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}
	switch r.URL.Path {
	case "/v1/oauth/token/refresh":
		reply(map[string]any{"access_token": "at-1", "refresh_token": "rt-2"})
	case "/v1/agent-sessions/lookup":
		var body struct {
			ConversationIDs []string `json:"conversation_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.asked = append(s.asked, body.ConversationIDs...)
		reply(map[string]any{"items": []map[string]any{{"conversation_id": savedConversation}}})
	case "/v1/sync/push":
		var body struct {
			Items []syncwire.PushItem `json:"items"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		results := make([]syncwire.PushResult, 0, len(body.Items))
		for _, item := range body.Items {
			s.pushed = append(s.pushed, item)
			results = append(results, syncwire.PushResult{
				Kind: item.Kind, SyncID: item.SyncID, Version: int64(len(s.pushed)), Status: syncwire.PushStatusAccepted,
			})
		}
		reply(map[string]any{"results": results})
	case "/v1/sync/pull":
		reply(syncwire.PullPage{Items: []syncwire.PullItem{}})
	default:
		http.NotFound(w, r)
	}
}

// Given 真实 Init + InitServer 装配完成且账号已登录 When 跑一轮同步 Then 同步引擎问得到哪些会话
// 保存在账号里，并只上传那条会话的任务关联；派发记录只带那一端，也不带任务原文。装配里少了查询能力时引擎一条也不传、也不报错，
// 只有这里看得出来。
func TestInitServer_GivenLoggedInAccount_ThenSavedSessionLinksAndDispatchesAreUploaded(t *testing.T) {
	account := &linkAccountServer{}
	srv := httptest.NewServer(account)
	t.Cleanup(srv.Close)
	kcDir := filepath.Join(t.TempDir(), "kc")
	if err := os.MkdirAll(kcDir, 0o700); err != nil {
		t.Fatalf("mkdir keychain dir: %v", err)
	}
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)
	prevKC := keychain.Default()
	t.Cleanup(func() { keychain.SetDefault(prevKC) })

	ctx := context.Background()
	rt, err := Init(ctx)
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(rt.Close)
	if err := keychain.Default().Set("agentre.server.refresh_token", "rt-1"); err != nil {
		t.Fatalf("set refresh token: %v", err)
	}
	if err := server_state_repo.ServerState().Save(ctx, &server_state_entity.ServerState{
		ID: 1, ServerURL: srv.URL, ServerUserID: 42, DeviceID: 7,
		DeviceFingerprint: "sha256:self-boot", KeychainAccount: "agentre.server.refresh_token",
	}); err != nil {
		t.Fatalf("save server_state: %v", err)
	}
	if err := InitServer(ctx); err != nil {
		t.Fatalf("InitServer() error = %v", err)
	}
	if err := server_svc.Server().Refresh(ctx); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	issue := &issue_entity.Issue{Title: "t", Stage: issue_entity.StageTodo, Status: consts.ACTIVE}
	if err := issue_repo.Issue().Create(ctx, issue); err != nil {
		t.Fatalf("create issue: %v", err)
	}
	for i, conversationID := range []string{savedConversation, unsavedConversation} {
		addSession(t, db.Default(), int64(i+1), conversationID)
		if _, err := session_issue_link_repo.SessionIssueLink().Link(ctx, conversationID, issue.ID); err != nil {
			t.Fatalf("Link() error = %v", err)
		}
	}
	if err := session_dispatch_repo.SessionDispatch().Create(ctx, &session_dispatch_entity.SessionDispatch{
		DispatcherConversationID: savedConversation, DispatchedConversationID: unsavedConversation,
		Method: session_dispatch_entity.MethodAgrctlSend, Task: "secret task text",
		Status: session_dispatch_entity.StatusRunning, Createtime: 1000,
	}); err != nil {
		t.Fatalf("create dispatch: %v", err)
	}
	if err := sync_svc.Default().SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce() error = %v", err)
	}

	account.mu.Lock()
	defer account.mu.Unlock()
	if !slices.Equal(account.asked, []string{savedConversation, unsavedConversation}) {
		t.Fatalf("asked about %v, want both linked sessions", account.asked)
	}
	var links, dispatches []string
	for _, item := range account.pushed {
		switch item.Kind {
		case syncwire.KindSessionIssueLink:
			links = append(links, string(item.Payload))
		case syncwire.KindSessionDispatch:
			dispatches = append(dispatches, string(item.Payload))
		}
	}
	want := `{"conversation_id":"` + savedConversation + `","issue_sync_id":"` + issue.SyncID + `"}`
	if !slices.Equal(links, []string{want}) {
		t.Fatalf("uploaded links = %v, want only %s", links, want)
	}
	wantDispatch := `{"dispatcher_conversation_id":"` + savedConversation + `","dispatched_conversation_id":"","method":"agrctl_send","isolated":false,"status":"running","started_at":1000,"finished_at":0}`
	if !slices.Equal(dispatches, []string{wantDispatch}) {
		t.Fatalf("uploaded dispatches = %v, want only %s", dispatches, wantDispatch)
	}
}
