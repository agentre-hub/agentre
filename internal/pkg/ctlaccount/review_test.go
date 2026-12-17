package ctlaccount

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/ctlclient"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer/relaypeertest"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

type reviewTestHarness struct {
	t      *testing.T
	client *Client
	relay  *relaypeertest.Relay
	srv    *httptest.Server

	mu         sync.Mutex
	headsResp  *agentrewire.WorkspaceFsGitHeadsResponse
	rangeResp  *agentrewire.WorkspaceFsGitRangeResponse
	fileAtResp *agentrewire.WorkspaceFsGitFileAtResponse
	mergeResp  *agentrewire.WorkspaceFsGitMergeResponse
	lastMerge  *agentrewire.WorkspaceFsGitMergeRequest
	outdated   bool

	// 会话投递状态
	sessions     map[string]*agentrewire.SessionSummary
	ranRequests  []*agentrewire.RuntimeRunRequest
	steerCalls   []*agentrewire.RuntimeSteerRequest
	savedConvIDs []string
	dispatchPlan map[string]any
	serverFiles  map[string]map[string]any
}

func newReviewTestHarness(t *testing.T) *reviewTestHarness {
	t.Helper()
	h := &reviewTestHarness{
		t:           t,
		sessions:    map[string]*agentrewire.SessionSummary{},
		serverFiles: map[string]map[string]any{},
	}
	h.relay = relaypeertest.New(func(bearer string) bool { return bearer == "tok-1" })

	newReg := func() *protorpc.Registry {
		reg := protorpc.NewRegistry()
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS), func() *agentrewire.WorkspaceFsGitHeadsRequest { return &agentrewire.WorkspaceFsGitHeadsRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitHeadsRequest) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.outdated {
				return nil, rpcerror.ErrMethodNotFound
			}
			if h.headsResp != nil {
				return h.headsResp, nil
			}
			return &agentrewire.WorkspaceFsGitHeadsResponse{
				Heads: []*agentrewire.WorkspaceFsGitHead{
					{Name: "main", Sha: "base111", Current: false},
					{Name: "feat/review", Sha: "head222", Current: true},
				},
				DefaultBase: "main",
			}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE), func() *agentrewire.WorkspaceFsGitRangeRequest { return &agentrewire.WorkspaceFsGitRangeRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitRangeRequest) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.outdated {
				return nil, rpcerror.ErrMethodNotFound
			}
			if h.rangeResp != nil {
				return h.rangeResp, nil
			}
			return &agentrewire.WorkspaceFsGitRangeResponse{
				MergeBase: "base111",
				Head:      "head222",
				BaseSha:   "base111",
				Commits:   []*agentrewire.WorkspaceFsGitCommit{{Sha: "head222", Subject: "feat: add review"}},
			}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT), func() *agentrewire.WorkspaceFsGitFileAtRequest { return &agentrewire.WorkspaceFsGitFileAtRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitFileAtRequest) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.outdated {
				return nil, rpcerror.ErrMethodNotFound
			}
			if h.fileAtResp != nil {
				return h.fileAtResp, nil
			}
			return &agentrewire.WorkspaceFsGitFileAtResponse{Content: []byte("line1\nline2\nline3\n"), Exists: true}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE), func() *agentrewire.WorkspaceFsGitMergeRequest { return &agentrewire.WorkspaceFsGitMergeRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.lastMerge = req
			if h.outdated {
				return nil, rpcerror.ErrMethodNotFound
			}
			if h.mergeResp != nil {
				return h.mergeResp, nil
			}
			return &agentrewire.WorkspaceFsGitMergeResponse{MergedSha: "merged999"}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST), func() *agentrewire.SessionListRequest { return &agentrewire.SessionListRequest{} }, func(_ context.Context, req *agentrewire.SessionListRequest) (*agentrewire.SessionListResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			var out []*agentrewire.SessionSummary
			for _, id := range req.GetConversationIds() {
				if s, ok := h.sessions[id]; ok {
					out = append(out, s)
				}
			}
			return &agentrewire.SessionListResponse{Sessions: out}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH), func() *agentrewire.SessionAttachRequest { return &agentrewire.SessionAttachRequest{} }, func(_ context.Context, _ *agentrewire.SessionAttachRequest) (*agentrewire.SessionAttachResponse, error) {
			return &agentrewire.SessionAttachResponse{}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), func() *agentrewire.RuntimeRunRequest { return &agentrewire.RuntimeRunRequest{} }, func(_ context.Context, req *agentrewire.RuntimeRunRequest) (*agentrewire.RuntimeRunResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.ranRequests = append(h.ranRequests, req)
			if s, ok := h.sessions[req.GetConversationId()]; ok && s.GetLifecycleState() == lifecycleRunning {
				return nil, &rpcerror.Error{Code: rpcerror.CodeRuntimeSessionRunning, Message: "session is running"}
			}
			return &agentrewire.RuntimeRunResponse{ConversationId: req.GetConversationId()}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER), func() *agentrewire.RuntimeSteerRequest { return &agentrewire.RuntimeSteerRequest{} }, func(_ context.Context, req *agentrewire.RuntimeSteerRequest) (*agentrewire.RuntimeSteerResponse, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.steerCalls = append(h.steerCalls, req)
			return &agentrewire.RuntimeSteerResponse{QueuedId: req.GetQueuedId(), Cancellable: true}, nil
		})
		return reg
	}

	h.relay.AddMachine(&relaypeertest.Machine{
		Fingerprint: "sha256:box",
		Registry:    newReg(),
		Identify:    func(string) string { return "sha256:cli" },
	})
	h.relay.AddMachine(&relaypeertest.Machine{
		Fingerprint: "sha256:offline-box",
		Registry:    newReg(),
		Identify:    func(string) string { return "sha256:cli" },
	})
	h.relay.SetOffline("sha256:offline-box", true)

	mux := http.NewServeMux()
	mux.Handle(h.relay.Path, h.relay)
	mux.HandleFunc("/v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"devices": []map[string]any{
					{"id": 1, "name": "build-box", "fingerprint": "sha256:box", "kind": "agentred", "online": true},
					{"id": 2, "name": "sleepy-box", "fingerprint": "sha256:offline-box", "kind": "agentred", "online": false},
				},
			},
		})
	})
	mux.HandleFunc("/v1/workspace/dispatch-target", func(w http.ResponseWriter, _ *http.Request) {
		h.mu.Lock()
		plan := h.dispatchPlan
		h.mu.Unlock()
		if plan == nil {
			plan = map[string]any{
				"engine": map[string]any{"sync_id": "EN-1", "name": "codex-main", "runtime": "codex"},
				"chosen": map[string]any{"device_fingerprint": "sha256:box", "device_name": "build-box", "kind": "agentred", "cwd": "/srv/repo", "runtime": "codex", "engine_sync_id": "EN-1"},
				"devices": []map[string]any{
					{"device_id": 1, "device_name": "build-box", "device_fingerprint": "sha256:box", "eligible": true},
				},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": plan})
	})
	mux.HandleFunc("/v1/saved-sessions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		h.mu.Lock()
		h.savedConvIDs = append(h.savedConvIDs, body["conversation_id"])
		h.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": map[string]any{}})
	})
	mux.HandleFunc("/v1/git/repos/", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		resp, ok := h.serverFiles[r.URL.Path+"?"+r.URL.RawQuery]
		h.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 404, "msg": "ref not found",
				"data": map[string]any{"code": "ref_not_found", "detail": "ref not found"},
			})
			return
		}
		if status, hasStatus := resp["_status"].(int); hasStatus {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(resp["_body"])
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": resp})
	})

	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)

	acct := ctlclient.PersonalTokenAccount(h.srv.URL, "tok-1")
	peer := relaypeer.New(relaypeer.Options{ServerURL: h.srv.URL, Token: acct.Bearer})
	t.Cleanup(peer.Close)
	h.client = New(Options{
		Server:     acct,
		Peer:       peer,
		Catalog:    &stubCatalog{agents: []*agentrewire.CtlAgent{{Id: 12, Name: "reviewer", SyncId: "AG-12"}}},
		ServerURL:  h.srv.URL,
		DeviceName: "cli-test",
	})
	return h
}

type stubCatalog struct {
	agents []*agentrewire.CtlAgent
}

func (c *stubCatalog) List(kind agentrewire.CtlKind) ([]*agentrewire.CtlResource, error) {
	if kind == agentrewire.CtlKind_CTL_KIND_AGENT {
		out := make([]*agentrewire.CtlResource, 0, len(c.agents))
		for _, a := range c.agents {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: a}})
		}
		return out, nil
	}
	return nil, nil
}
func (c *stubCatalog) ByID(agentrewire.CtlKind, int64) *agentrewire.CtlResource { return nil }
func (c *stubCatalog) Path(agentrewire.CtlKind, int64) string                   { return "" }
func (c *stubCatalog) Locate(agentrewire.CtlKind, string) (*agentrewire.CtlResource, error) {
	return nil, errors.New("not implemented")
}

// Given 机器宿主在线，When 通过账号对端调用 GitHeads / GitRange / GitFileAt / GitMerge，Then 返回宿主的 git 结果。
func TestReviewHostGit_GivenOnlineMachine_ThenReturnsGitResults(t *testing.T) {
	h := newReviewTestHarness(t)
	ctx := context.Background()

	heads, err := h.client.GitHeads(ctx, "sha256:box", "/srv/repo")
	require.NoError(t, err)
	assert.Equal(t, "main", heads.GetDefaultBase())
	require.Len(t, heads.GetHeads(), 2)

	rng, err := h.client.GitRange(ctx, "sha256:box", "/srv/repo", "main", "feat/review", false)
	require.NoError(t, err)
	assert.Equal(t, "head222", rng.GetHead())
	assert.Equal(t, "base111", rng.GetMergeBase())
	require.Len(t, rng.GetCommits(), 1)

	file, err := h.client.GitFileAt(ctx, "sha256:box", "/srv/repo", "head222", "main.go")
	require.NoError(t, err)
	assert.True(t, file.GetExists())
	assert.Equal(t, "line1\nline2\nline3\n", string(file.GetContent()))

	merged, err := h.client.GitMerge(ctx, "sha256:box", &agentrewire.WorkspaceFsGitMergeRequest{
		Root: "/srv/repo", Base: "main", Source: "feat/review", ExpectedSource: "head222", Method: "squash", Title: "Add review",
	})
	require.NoError(t, err)
	assert.Equal(t, "merged999", merged.GetMergedSha())
}

// Given 机器宿主离线或版本过旧，When 调用宿主 git RPC，Then 返回与界面一致的 HostUnavailableError（offline / outdated）。
func TestReviewHostGit_GivenOfflineOrOutdatedMachine_ThenReturnsHostUnavailableReason(t *testing.T) {
	h := newReviewTestHarness(t)
	ctx := context.Background()

	_, err := h.client.GitHeads(ctx, "sha256:offline-box", "/srv/repo")
	var hu *HostUnavailableError
	require.ErrorAs(t, err, &hu)
	assert.Equal(t, HostUnavailableOffline, hu.Reason)
	assert.Contains(t, strings.ToLower(err.Error()), "offline")
	assert.Contains(t, err.Error(), "sleepy-box")

	h.mu.Lock()
	h.outdated = true
	h.mu.Unlock()

	_, err = h.client.GitMerge(ctx, "sha256:box", &agentrewire.WorkspaceFsGitMergeRequest{Root: "/srv/repo", Base: "main", Source: "feat"})
	hu = nil
	require.ErrorAs(t, err, &hu)
	assert.Equal(t, HostUnavailableOutdated, hu.Reason)
	assert.Contains(t, strings.ToLower(err.Error()), "upgrade")
}

// Given 机器宿主合并遇到冲突，When 调用 GitMerge，Then 返回包含冲突文件列表的 GitMergeError。
func TestReviewHostGit_GivenMergeConflict_ThenReturnsConflictFiles(t *testing.T) {
	h := newReviewTestHarness(t)
	h.mergeResp = &agentrewire.WorkspaceFsGitMergeResponse{
		ErrorCode: "conflict",
		Detail:    "merge conflict",
		Files:     []string{"a.go", "b.go"},
	}

	_, err := h.client.GitMerge(context.Background(), "sha256:box", &agentrewire.WorkspaceFsGitMergeRequest{
		Root: "/srv/repo", Base: "main", Source: "feat",
	})
	var me *GitMergeError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, "conflict", me.Code)
	assert.Equal(t, []string{"a.go", "b.go"}, me.Files)
	assert.Contains(t, err.Error(), "a.go")
	assert.Contains(t, err.Error(), "b.go")
}

// Given 审阅托管在账号 server 上，When 调用 ServerGitFileAt，Then 从 /v1/git/repos/:project/file 读取解码后的文件内容。
func TestServerGitFileAt_GivenHostedRepo_ThenDecodesBase64Content(t *testing.T) {
	h := newReviewTestHarness(t)
	h.serverFiles["/v1/git/repos/PJ-1/file?commit=head222&path=a.go"] = map[string]any{
		"content": base64.StdEncoding.EncodeToString([]byte("alpha\nbeta\n")),
		"exists":  true,
	}

	content, exists, tooLarge, err := h.client.ServerGitFileAt(context.Background(), "PJ-1", "head222", "a.go")
	require.NoError(t, err)
	assert.True(t, exists)
	assert.False(t, tooLarge)
	assert.Equal(t, "alpha\nbeta\n", string(content))
}

// Given 审阅托管在账号 server 上，When 调用 ServerGitFileAt / ServerGitRange 遇到 HTTP 错误信封，
// Then not_a_repo / ref_not_found（404）映射为 missing，其他托管错误映射为 hosting。
func TestServerGit_GivenHTTPErrors_ThenMapsToMissingOrHosting(t *testing.T) {
	h := newReviewTestHarness(t)
	ctx := context.Background()

	_, _, _, err := h.client.ServerGitFileAt(ctx, "PJ-1", "deadbeef", "missing.go")
	var hu *HostUnavailableError
	require.ErrorAs(t, err, &hu)
	assert.Equal(t, HostUnavailableMissing, hu.Reason)

	h.serverFiles["/v1/git/repos/PJ-1/range?base=b1&head=h1"] = map[string]any{
		"_status": http.StatusBadGateway,
		"_body": map[string]any{
			"code": 500, "msg": "upstream network error",
			"data": map[string]any{"code": "network", "detail": "upstream network error"},
		},
	}
	_, _, err = h.client.ServerGitRange(ctx, "PJ-1", "b1", "h1")
	hu = nil
	require.ErrorAs(t, err, &hu)
	assert.Equal(t, HostUnavailableHosting, hu.Reason)
}

// Given 项目分布在多台机器上（离线、缺分支、在线且有源分支），When 调用 PickReviewHost，
// Then 选出第一台在线且存在源分支的机器；全部失败时逐台列出机器与原因。
func TestPickReviewHost_SelectsFirstMatchingOnlineMachineOrListsAllReasons(t *testing.T) {
	h := newReviewTestHarness(t)
	ctx := context.Background()

	sel, err := h.client.PickReviewHost(ctx, []ProjectLocation{
		{DeviceFingerprint: "sha256:offline-box", DeviceName: "sleepy-box", Path: "/srv/repo"},
		{DeviceFingerprint: "sha256:box", DeviceName: "build-box", Path: "/srv/repo"},
	}, "feat/review")
	require.NoError(t, err)
	assert.Equal(t, "sha256:box", sel.DeviceFingerprint)
	assert.Equal(t, "/srv/repo", sel.Path)
	assert.Equal(t, "main", sel.Heads.GetDefaultBase())

	_, err = h.client.PickReviewHost(ctx, []ProjectLocation{
		{DeviceFingerprint: "sha256:offline-box", DeviceName: "sleepy-box", Path: "/srv/repo"},
		{DeviceFingerprint: "sha256:box", DeviceName: "build-box", Path: "/srv/repo"},
	}, "feat/missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sleepy-box")
	assert.Contains(t, err.Error(), "offline")
	assert.Contains(t, err.Error(), "build-box")
	assert.Contains(t, err.Error(), "feat/missing")
}

// Given 投递目标有已知会话（空闲与运行中两种状态），When 调用 DeliverReview，Then 空闲时发新轮次，运行中时排队插话。
func TestDeliverReview_GivenKnownConversation_ThenSendsOrQueuesWhenBusy(t *testing.T) {
	h := newReviewTestHarness(t)
	ctx := context.Background()

	h.sessions["conv-idle"] = &agentrewire.SessionSummary{
		ConversationId: "conv-idle", PeerFingerprint: "sha256:cli", AgentSyncId: "AG-12",
		ProjectSyncId: "PJ-1", Cwd: "/srv/repo", BackendType: "codex", LifecycleState: "idle",
	}
	h.sessions["conv-busy"] = &agentrewire.SessionSummary{
		ConversationId: "conv-busy", PeerFingerprint: "sha256:cli", AgentSyncId: "AG-12",
		ProjectSyncId: "PJ-1", Cwd: "/srv/repo", BackendType: "codex", LifecycleState: lifecycleRunning,
	}

	res1, err := h.client.DeliverReview(ctx, ReviewDelivery{
		Role: "origin", Conversation: "conv-idle", DeviceFingerprint: "sha256:box", Text: "please fix",
	})
	require.NoError(t, err)
	assert.False(t, res1.Created)
	assert.False(t, res1.Queued)
	require.Len(t, h.ranRequests, 1)
	assert.Equal(t, "please fix", h.ranRequests[0].GetUserText())

	res2, err := h.client.DeliverReview(ctx, ReviewDelivery{
		Role: "origin", Conversation: "conv-busy", DeviceFingerprint: "sha256:box", Text: "queued note",
	})
	require.NoError(t, err)
	assert.False(t, res2.Created)
	assert.True(t, res2.Queued)
	require.Len(t, h.steerCalls, 1)
	assert.Equal(t, "queued note", h.steerCalls[0].GetText())
}

// Given 投递目标只有 agent + project（无已知会话），When 调用 DeliverReview，Then 按派发计划开新会话并返回新会话标识与设备指纹。
func TestDeliverReview_GivenAgentOnly_ThenStartsNewSessionAndSaves(t *testing.T) {
	h := newReviewTestHarness(t)
	ctx := context.Background()

	res, err := h.client.DeliverReview(ctx, ReviewDelivery{
		Role: "reviewer", AgentSyncID: "AG-12", ProjectSyncID: "PJ-1", Text: "please review #7",
	})
	require.NoError(t, err)
	assert.True(t, res.Created)
	assert.NotEmpty(t, res.ConversationID)
	assert.Equal(t, "sha256:box", res.DeviceFingerprint)
	require.Len(t, h.ranRequests, 1)
	assert.Equal(t, "AG-12", h.ranRequests[0].GetAgentSyncId())
	assert.Equal(t, "PJ-1", h.ranRequests[0].GetProjectSyncId())
	assert.Equal(t, "please review #7", h.ranRequests[0].GetUserText())
	assert.Equal(t, []string{res.ConversationID}, h.savedConvIDs)
}
