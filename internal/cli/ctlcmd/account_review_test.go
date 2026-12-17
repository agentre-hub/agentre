package ctlcmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/relaypeer/relaypeertest"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

type accountReviewWorld struct {
	t     *testing.T
	srv   *httptest.Server
	relay *relaypeertest.Relay

	mu             sync.Mutex
	reviews        map[string]*agentrewire.CtlReview
	hostedProjects map[string]bool
	locations      []*agentrewire.CtlProjectLocation
	actions        []*agentrewire.CtlReviewAction
	uploadCalls    int
	onAction       func(act *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult
	blobs          map[string][]byte
	blobNames      map[string]string
	serverGit      map[string]any // path+query -> map[string]any (or with _status/_body for HTTP errors)

	// 机器宿主假状态
	hostHeads      *agentrewire.WorkspaceFsGitHeadsResponse
	hostRange      *agentrewire.WorkspaceFsGitRangeResponse
	hostRangeCalls []*agentrewire.WorkspaceFsGitRangeRequest
	hostRangeErr   error
	hostFiles      map[string][]byte
	hostMerge      *agentrewire.WorkspaceFsGitMergeResponse
	lastMerge      *agentrewire.WorkspaceFsGitMergeRequest
	hostOutdate    bool

	// 会话投递假状态
	sessions   map[string]*agentrewire.SessionSummary
	ranReqs    []*agentrewire.RuntimeRunRequest
	steerReqs  []*agentrewire.RuntimeSteerRequest
	savedConvs []string
}

func newAccountReviewWorld(t *testing.T) *accountReviewWorld {
	t.Helper()
	w := &accountReviewWorld{
		t:              t,
		reviews:        map[string]*agentrewire.CtlReview{},
		hostedProjects: map[string]bool{},
		locations: []*agentrewire.CtlProjectLocation{
			{DeviceId: laptopFP, DeviceName: "laptop", Path: "/Users/dev/repo"},
			{DeviceId: boxFP, DeviceName: "build-box", Path: "/srv/repo"},
		},
		blobs:     map[string][]byte{},
		blobNames: map[string]string{},
		serverGit: map[string]any{},
		hostFiles: map[string][]byte{},
		sessions:  map[string]*agentrewire.SessionSummary{},
	}
	w.relay = relaypeertest.New(func(bearer string) bool { return bearer == personalToken })

	newReg := func() *protorpc.Registry {
		reg := protorpc.NewRegistry()
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS), func() *agentrewire.WorkspaceFsGitHeadsRequest { return &agentrewire.WorkspaceFsGitHeadsRequest{} }, func(_ context.Context, _ *agentrewire.WorkspaceFsGitHeadsRequest) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.hostOutdate {
				return nil, rpcerror.ErrMethodNotFound
			}
			if w.hostHeads != nil {
				return w.hostHeads, nil
			}
			return &agentrewire.WorkspaceFsGitHeadsResponse{
				Heads: []*agentrewire.WorkspaceFsGitHead{
					{Name: "main", Sha: "base-tip-sha", Current: false},
					{Name: "feat/x", Sha: "head-sha-1", Current: true},
				},
				DefaultBase: "main",
			}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE), func() *agentrewire.WorkspaceFsGitRangeRequest { return &agentrewire.WorkspaceFsGitRangeRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitRangeRequest) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.hostRangeCalls = append(w.hostRangeCalls, req)
			if w.hostOutdate {
				return nil, rpcerror.ErrMethodNotFound
			}
			if w.hostRangeErr != nil {
				return nil, w.hostRangeErr
			}
			if w.hostRange != nil {
				return w.hostRange, nil
			}
			return &agentrewire.WorkspaceFsGitRangeResponse{
				MergeBase: "merge-base-sha",
				Head:      "head-sha-1",
				BaseSha:   "base-tip-sha",
				Commits:   []*agentrewire.WorkspaceFsGitCommit{{Sha: "head-sha-1", Subject: "feat: implement x"}},
			}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT), func() *agentrewire.WorkspaceFsGitFileAtRequest { return &agentrewire.WorkspaceFsGitFileAtRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitFileAtRequest) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.hostOutdate {
				return nil, rpcerror.ErrMethodNotFound
			}
			if b, ok := w.hostFiles[req.GetCommit()+":"+req.GetPath()]; ok {
				return &agentrewire.WorkspaceFsGitFileAtResponse{Content: b, Exists: true}, nil
			}
			return &agentrewire.WorkspaceFsGitFileAtResponse{Exists: false}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE), func() *agentrewire.WorkspaceFsGitMergeRequest { return &agentrewire.WorkspaceFsGitMergeRequest{} }, func(_ context.Context, req *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.lastMerge = req
			if w.hostOutdate {
				return nil, rpcerror.ErrMethodNotFound
			}
			if w.hostMerge != nil {
				return w.hostMerge, nil
			}
			return &agentrewire.WorkspaceFsGitMergeResponse{MergedSha: "merged-sha-9"}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST), func() *agentrewire.SessionListRequest { return &agentrewire.SessionListRequest{} }, func(_ context.Context, req *agentrewire.SessionListRequest) (*agentrewire.SessionListResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			var out []*agentrewire.SessionSummary
			for _, id := range req.GetConversationIds() {
				if s, ok := w.sessions[id]; ok {
					out = append(out, s)
				}
			}
			return &agentrewire.SessionListResponse{Sessions: out}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH), func() *agentrewire.SessionAttachRequest { return &agentrewire.SessionAttachRequest{} }, func(_ context.Context, _ *agentrewire.SessionAttachRequest) (*agentrewire.SessionAttachResponse, error) {
			return &agentrewire.SessionAttachResponse{}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), func() *agentrewire.RuntimeRunRequest { return &agentrewire.RuntimeRunRequest{} }, func(_ context.Context, req *agentrewire.RuntimeRunRequest) (*agentrewire.RuntimeRunResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.ranReqs = append(w.ranReqs, req)
			if s, ok := w.sessions[req.GetConversationId()]; ok && s.GetLifecycleState() == "running" {
				return nil, &rpcerror.Error{Code: rpcerror.CodeRuntimeSessionRunning, Message: "running"}
			}
			return &agentrewire.RuntimeRunResponse{ConversationId: req.GetConversationId()}, nil
		})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER), func() *agentrewire.RuntimeSteerRequest { return &agentrewire.RuntimeSteerRequest{} }, func(_ context.Context, req *agentrewire.RuntimeSteerRequest) (*agentrewire.RuntimeSteerResponse, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.steerReqs = append(w.steerReqs, req)
			return &agentrewire.RuntimeSteerResponse{QueuedId: req.GetQueuedId(), Cancellable: true}, nil
		})
		return reg
	}

	w.relay.AddMachine(&relaypeertest.Machine{Fingerprint: boxFP, Registry: newReg(), Identify: identify})
	w.relay.AddMachine(&relaypeertest.Machine{Fingerprint: laptopFP, Registry: newReg(), Identify: identify})
	w.relay.SetOffline(laptopFP, true)

	mux := http.NewServeMux()
	mux.Handle(w.relay.Path, w.relay)
	mux.HandleFunc("/v1/devices", func(rw http.ResponseWriter, _ *http.Request) {
		writeEnvelope(rw, map[string]any{
			"devices": []map[string]any{
				{"id": 1, "name": "laptop", "fingerprint": laptopFP, "kind": "desktop", "online": false},
				{"id": 2, "name": "build-box", "fingerprint": boxFP, "kind": "agentred", "online": true},
			},
		})
	})
	mux.HandleFunc("/v1/workspace/dispatch-target", func(rw http.ResponseWriter, _ *http.Request) {
		writeEnvelope(rw, map[string]any{
			"engine": map[string]any{"sync_id": "EN-1", "name": "codex-main", "runtime": "codex"},
			"chosen": map[string]any{"device_fingerprint": boxFP, "device_name": "build-box", "kind": "agentred", "cwd": "/srv/repo", "runtime": "codex", "engine_sync_id": "EN-1"},
			"devices": []map[string]any{
				{"device_id": 2, "device_name": "build-box", "device_fingerprint": boxFP, "eligible": true},
			},
		})
	})
	mux.HandleFunc("/v1/saved-sessions", func(rw http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.mu.Lock()
		w.savedConvs = append(w.savedConvs, body["conversation_id"])
		w.mu.Unlock()
		writeEnvelope(rw, map[string]any{})
	})
	mux.HandleFunc("/v1/git/repos/", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		resp, ok := w.serverGit[r.URL.Path+"?"+r.URL.RawQuery]
		w.mu.Unlock()
		if !ok {
			rw.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"code": 404, "msg": "ref not found",
				"data": map[string]any{"code": "ref_not_found", "detail": "ref not found"},
			})
			return
		}
		if m, isMap := resp.(map[string]any); isMap {
			if status, hasStatus := m["_status"].(int); hasStatus {
				rw.WriteHeader(status)
				_ = json.NewEncoder(rw).Encode(m["_body"])
				return
			}
		}
		writeEnvelope(rw, resp)
	})
	mux.HandleFunc("/v1/ctl/resources", func(rw http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req agentrewire.CtlRequest
		require.NoError(t, protojson.Unmarshal(raw, &req))

		var resp *agentrewire.CtlResponse
		switch op := req.GetOp().(type) {
		case *agentrewire.CtlRequest_List:
			var items []*agentrewire.CtlResource
			switch op.List.GetKind() {
			case agentrewire.CtlKind_CTL_KIND_PROJECT:
				w.mu.Lock()
				locs := append([]*agentrewire.CtlProjectLocation(nil), w.locations...)
				w.mu.Unlock()
				items = []*agentrewire.CtlResource{
					{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{
						Id: 1, Name: "agentre", SyncId: "PJ-1", Locations: locs,
					}}},
				}
			case agentrewire.CtlKind_CTL_KIND_AGENT:
				items = []*agentrewire.CtlResource{
					{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{Id: 12, Name: "reviewer", SyncId: "AG-12"}}},
					{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{Id: 20, Name: "coder", SyncId: "AG-20"}}},
				}
			case agentrewire.CtlKind_CTL_KIND_REVIEW:
				w.mu.Lock()
				items = make([]*agentrewire.CtlResource, 0, len(w.reviews))
				for _, rv := range w.reviews {
					items = append(items, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Review{Review: rv}})
				}
				w.mu.Unlock()
			}
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: items}}}
		case *agentrewire.CtlRequest_Get:
			w.mu.Lock()
			rv := w.reviews[op.Get.GetRef()]
			w.mu.Unlock()
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Get{Get: &agentrewire.CtlGetResponse{
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Review{Review: rv}},
			}}}
		case *agentrewire.CtlRequest_ReviewAction:
			w.mu.Lock()
			w.actions = append(w.actions, op.ReviewAction)
			fn := w.onAction
			w.mu.Unlock()
			var res *agentrewire.CtlReviewActionResult
			if fn != nil {
				res = fn(op.ReviewAction)
			}
			if res == nil {
				res = w.defaultServerReviewAction(op.ReviewAction)
			}
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_ReviewAction{ReviewAction: res}}
		case *agentrewire.CtlRequest_AttachmentPut:
			w.mu.Lock()
			w.uploadCalls++
			w.mu.Unlock()
			put := op.AttachmentPut
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentPut{
				AttachmentPut: &agentrewire.CtlAttachmentPutResponse{
					UploadId: "up-1", Received: put.GetSize(),
					Attachment: &agentrewire.CtlAttachment{Id: sharedreview.AttachmentID(put.GetSha256()), Sha256: put.GetSha256(), Name: put.GetName(), Size: put.GetSize()},
				},
			}}
		case *agentrewire.CtlRequest_AttachmentGet:
			w.mu.Lock()
			var data []byte
			var name, h string
			for k, v := range w.blobs {
				if k == op.AttachmentGet.GetRef() || strings.HasPrefix(k, op.AttachmentGet.GetRef()) {
					h, data, name = k, v, w.blobNames[k]
					break
				}
			}
			w.mu.Unlock()
			if h == "" {
				rw.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(rw, `{"error":"attachment not found"}`)
				return
			}
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentGet{
				AttachmentGet: &agentrewire.CtlAttachmentGetResponse{
					Attachment: &agentrewire.CtlAttachment{Id: sharedreview.AttachmentID(h), Sha256: h, Name: name, Size: int64(len(data))},
					Data:       data,
					Eof:        true,
				},
			}}
		}
		out, err := protojson.Marshal(resp)
		require.NoError(t, err)
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write(out)
	})

	w.srv = httptest.NewServer(mux)
	t.Cleanup(w.srv.Close)
	return w
}

// defaultServerReviewAction 模拟真实 agentre-server ctl_svc/review.go 的行为：
// - createReview：带代码且非托管项目时，若缺 head_sha/base_sha/commits，返回 needs_host 并原样回显请求里的 host_fingerprint/host_path（首次为空）；
// - readyReview：带代码且非托管项目时，若缺 head_sha/base_sha/commits，返回 needs_host 并带上已记录的宿主指纹与路径；
// - mergeReview：先校验 sharedreview.CanMerge，再在机器宿主且无 merged_sha 时返回 needs_host。
func (w *accountReviewWorld) defaultServerReviewAction(act *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch a := act.GetAction().(type) {
	case *agentrewire.CtlReviewAction_Create:
		in := a.Create.GetReview()
		hasCode := strings.TrimSpace(in.GetSourceBranch()) != ""
		projID := in.GetProject().GetId()
		hosted := w.hostedProjects[projID]
		var r0 *agentrewire.CtlReviewRound
		if len(in.GetRounds()) > 0 {
			r0 = in.GetRounds()[0]
		}
		if hasCode && !hosted {
			if in.GetHeadSha() == "" || r0.GetBaseSha() == "" || len(r0.GetCommits()) == 0 {
				return &agentrewire.CtlReviewActionResult{
					Refusal: &agentrewire.CtlReviewActionRefusal{
						Code:            "needs_host",
						Detail:          "machine host: head_sha, base_sha, commits are required (read them on the host and retry)",
						HostFingerprint: in.GetHost().GetDeviceFingerprint(),
						HostPath:        in.GetHost().GetPath(),
					},
				}
			}
		}
		created := &agentrewire.CtlReview{
			Id: "rev-sync-11112222", ShortId: "11112222", Status: "pending", Round: 1,
			Title: in.GetTitle(), SourceBranch: in.GetSourceBranch(), BaseBranch: in.GetBaseBranch(),
			HeadSha: in.GetHeadSha(), Host: in.GetHost(), Rounds: in.GetRounds(),
		}
		if hasCode && hosted && created.BaseBranch == "" {
			created.BaseBranch = "main"
		}
		w.reviews[created.ShortId] = created
		return &agentrewire.CtlReviewActionResult{Review: created}

	case *agentrewire.CtlReviewAction_Ready:
		rv := w.reviews[act.GetRef()]
		if rv == nil {
			return &agentrewire.CtlReviewActionResult{Refusal: &agentrewire.CtlReviewActionRefusal{Code: "not_found", Detail: "review not found"}}
		}
		if rv.GetSourceBranch() != "" && rv.GetHost().GetKind() != sharedreview.HostServer {
			if a.Ready.GetHeadSha() == "" || a.Ready.GetBaseSha() == "" || len(a.Ready.GetCommits()) == 0 {
				return &agentrewire.CtlReviewActionResult{
					Refusal: &agentrewire.CtlReviewActionRefusal{
						Code:            "needs_host",
						Detail:          "machine host: head_sha, base_sha, commits are required",
						HostFingerprint: rv.GetHost().GetDeviceFingerprint(),
						HostPath:        rv.GetHost().GetPath(),
					},
				}
			}
		}
		rv.Round++
		rv.Status = "pending"
		rv.HeadSha = a.Ready.GetHeadSha()
		return &agentrewire.CtlReviewActionResult{Review: rv}

	case *agentrewire.CtlReviewAction_Merge:
		rv := w.reviews[act.GetRef()]
		if rv == nil {
			return &agentrewire.CtlReviewActionResult{Refusal: &agentrewire.CtlReviewActionRefusal{Code: "not_found", Detail: "review not found"}}
		}
		if err := sharedreview.CanMerge(sharedreview.Review{
			SourceBranch: rv.GetSourceBranch(), Status: rv.GetStatus(), ApprovedHead: rv.GetApprovedHead(),
		}, rv.GetHeadSha()); err != nil {
			var re *sharedreview.Error
			code := "invalid_input"
			if errorsAsReviewErr(err, &re) {
				code = re.Code
			}
			return &agentrewire.CtlReviewActionResult{Refusal: &agentrewire.CtlReviewActionRefusal{Code: code, Detail: err.Error()}}
		}
		if rv.GetHost().GetKind() != sharedreview.HostServer && strings.TrimSpace(a.Merge.GetMergedSha()) == "" {
			return &agentrewire.CtlReviewActionResult{
				Refusal: &agentrewire.CtlReviewActionRefusal{
					Code:            "needs_host",
					Detail:          "review is hosted by a machine: merge it there and report merged_sha back",
					HostFingerprint: rv.GetHost().GetDeviceFingerprint(),
					HostPath:        rv.GetHost().GetPath(),
				},
			}
		}
		rv.Status = "merged"
		return &agentrewire.CtlReviewActionResult{Review: rv}
	}
	return &agentrewire.CtlReviewActionResult{
		Review: &agentrewire.CtlReview{Id: "rev-sync-11112222", ShortId: "11112222", Status: "pending", Round: 1, Title: "Review"},
	}
}

func errorsAsReviewErr(err error, target **sharedreview.Error) bool {
	re, ok := err.(*sharedreview.Error)
	if ok {
		*target = re
	}
	return ok
}

func (w *accountReviewWorld) run(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	s := &sys{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		lookupEnv: func(k string) (string, bool) {
			switch k {
			case "AGENTRE_TOKEN":
				return personalToken, true
			case "AGENTRE_SERVER_URL":
				return w.srv.URL, true
			}
			return "", false
		},
	}
	code := run(args, s)
	return code, stdout.String(), stderr.String()
}

func (w *accountReviewWorld) seedBlob(name string, content []byte) string {
	sum := sha256.Sum256(content)
	h := hex.EncodeToString(sum[:])
	w.mu.Lock()
	w.blobs[h] = content
	w.blobNames[h] = name
	w.mu.Unlock()
	return h
}

// Given 账号模式下对未托管项目发起带代码审阅，真实 server 返回空 host_fingerprint/host_path 的 needs_host，
// When 运行 agrctl create review --project agentre --source feat/x，
// Then agrctl 从 CtlProject.locations 挑出第一台在线且有源分支的机器（跳过离线的 laptop 选中 build-box），
// 使用 GetBaseSha()（而非 merge_base）填 base_sha 并重发，再将 reviewer 投递开出的新会话回传 server。
func TestAccountReview_Create_PicksMachineFromProjectLocationsAndUsesBaseSHA(t *testing.T) {
	w := newAccountReviewWorld(t)
	var createCalls int
	var linked *agentrewire.CtlReviewLinkConversationAction
	w.onAction = func(act *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
		switch a := act.GetAction().(type) {
		case *agentrewire.CtlReviewAction_Create:
			createCalls++
			if createCalls == 1 {
				// 真实 server 在未托管项目首次 create 时回显空的 host_fingerprint/host_path。
				return w.defaultServerReviewAction(act)
			}
			rv := a.Create.GetReview()
			assert.Equal(t, "feat/x", rv.GetSourceBranch())
			assert.Equal(t, "main", rv.GetBaseBranch())
			assert.Equal(t, "head-sha-1", rv.GetHeadSha())
			assert.Equal(t, boxFP, rv.GetHost().GetDeviceFingerprint())
			assert.Equal(t, "/srv/repo", rv.GetHost().GetPath())
			require.Len(t, rv.GetRounds(), 1)
			assert.Equal(t, "base-tip-sha", rv.GetRounds()[0].GetBaseSha(), "base_sha must be GetBaseSha(), not merge_base")
			require.Len(t, rv.GetRounds()[0].GetCommits(), 1)
			return &agentrewire.CtlReviewActionResult{
				Review: &agentrewire.CtlReview{Id: "rev-sync-aaaa1111", ShortId: "aaaa1111", Status: "pending", Round: 1, Title: rv.GetTitle()},
				Deliveries: []*agentrewire.CtlReviewDelivery{{
					Role:          "reviewer",
					AgentSyncId:   "AG-12",
					ProjectSyncId: "PJ-1",
					Text:          "Please review aaaa1111",
				}},
			}
		case *agentrewire.CtlReviewAction_LinkConversation:
			linked = a.LinkConversation
			return &agentrewire.CtlReviewActionResult{
				Review: &agentrewire.CtlReview{Id: "rev-sync-aaaa1111", ShortId: "aaaa1111", Status: "pending", Round: 1},
			}
		}
		return nil
	}

	code, stdout, stderr := w.run("create", "review", "--project", "agentre", "--title", "Add feature X", "--source", "feat/x", "--reviewer", "reviewer")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	assert.Contains(t, stdout, "aaaa1111")
	assert.Equal(t, 2, createCalls)
	require.NotNil(t, linked)
	assert.Equal(t, "reviewer", linked.GetRole())
	assert.Equal(t, "AG-12", linked.GetAgentSyncId())
	assert.Equal(t, boxFP, linked.GetDeviceFingerprint())
	assert.NotEmpty(t, linked.GetConversation())
}

// Given 账号模式下 create review 既没给 --source 也没给 --no-code，
// When 运行命令（即使带了 --attach），
// Then 在上传任何附件之前以用法错误（退出码 2）拒绝。
func TestAccountReview_Create_RequiresSourceOrNoCodeBeforeUpload(t *testing.T) {
	w := newAccountReviewWorld(t)
	att := filepath.Join(t.TempDir(), "notes.txt")
	require.NoError(t, os.WriteFile(att, []byte("hello"), 0o600))

	code, _, stderr := w.run("create", "review", "--project", "agentre", "--title", "T", "--attach", att)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "--source")
	assert.Contains(t, stderr, "--no-code")
	assert.Equal(t, 0, w.uploadCalls, "must refuse before uploading attachments")
}

// Given 账号模式下 create review 在所有项目机器上都找不到 --source 分支，
// When 运行命令，Then 错误列出每台尝试过的机器与各自原因（离线 / 缺分支）。
func TestAccountReview_Create_NoHostHasSourceBranch_ListsMachinesAndReasons(t *testing.T) {
	w := newAccountReviewWorld(t)
	code, _, stderr := w.run("create", "review", "--project", "agentre", "--title", "T", "--source", "feat/nonexistent")
	assert.Equal(t, exitFailed, code)
	assert.Contains(t, stderr, "laptop")
	assert.Contains(t, strings.ToLower(stderr), "offline")
	assert.Contains(t, stderr, "build-box")
	assert.Contains(t, stderr, "feat/nonexistent")
}

// Given 账号模式下传入桌面本地任务编号 --issue 12，When 运行 agrctl create review，
// Then 以用法错误（退出码 2）拒绝；传入任务同步 id 时放行。
func TestAccountReview_Create_IssueFlagRefusesLocalNumberAndAllowsSyncID(t *testing.T) {
	w := newAccountReviewWorld(t)

	code, _, stderr := w.run("create", "review", "--project", "agentre", "--title", "T", "--no-code", "--note", "hi", "--issue", "12")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, strings.ToLower(stderr), "sync id")

	code, _, stderr = w.run("create", "review", "--project", "agentre", "--title", "T", "--no-code", "--note", "hi", "--issue", "#12")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, strings.ToLower(stderr), "sync id")

	code, _, stderr = w.run("create", "review", "--project", "agentre", "--title", "T", "--no-code", "--note", "hi", "--issue", "iss-sync-42")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 1)
	assert.Equal(t, "iss-sync-42", w.actions[0].GetCreate().GetReview().GetIssue().GetId())
}

// Given 账号模式下对机器宿主审阅执行 --ready，server 返回 needs_host，且需要向运行中的审阅者会话投递，
// When 运行 agrctl update review --ready，
// Then agrctl 调 GIT_RANGE 以 GetBaseSha() 填 base_sha 后重发 --ready，并对忙会话排队插话（RuntimeSteer）。
func TestAccountReview_Ready_NeedsHostUsesBaseSHAAndQueuesBusyDelivery(t *testing.T) {
	w := newAccountReviewWorld(t)
	rv := &agentrewire.CtlReview{
		Id: "rev-sync-22223333", ShortId: "22223333", Title: "Fix bug",
		SourceBranch: "feat/x", BaseBranch: "main", Status: "changes", Round: 1,
		Host: &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
	}
	w.reviews["22223333"] = rv
	w.sessions["conv-reviewer"] = &agentrewire.SessionSummary{
		ConversationId: "conv-reviewer", PeerFingerprint: patFP, AgentSyncId: "AG-12",
		ProjectSyncId: "PJ-1", Cwd: "/srv/repo", BackendType: "codex", LifecycleState: "running",
	}

	readyCalls := 0
	w.onAction = func(act *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
		readyCalls++
		if readyCalls == 1 {
			return w.defaultServerReviewAction(act)
		}
		assert.Equal(t, "head-sha-1", act.GetReady().GetHeadSha())
		assert.Equal(t, "base-tip-sha", act.GetReady().GetBaseSha(), "ready base_sha must be GetBaseSha(), not merge_base")
		return &agentrewire.CtlReviewActionResult{
			Review: &agentrewire.CtlReview{Id: "rev-sync-22223333", ShortId: "22223333", Status: "pending", Round: 2},
			Deliveries: []*agentrewire.CtlReviewDelivery{{
				Role: "reviewer", Conversation: "conv-reviewer", DeviceFingerprint: boxFP, Text: "Round 2 ready",
			}},
		}
	}

	code, stdout, stderr := w.run("update", "review", "22223333", "--ready", "--note", "addressed comments")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	assert.Contains(t, stdout, "22223333")
	assert.Equal(t, 2, readyCalls)
	require.Len(t, w.steerReqs, 1)
	assert.Equal(t, "Round 2 ready", w.steerReqs[0].GetText())
}

// Given 审阅未通过（pending）、approved_head 为空，或宿主源分支已前进超出 approved_head，
// When 运行 --merge，
// Then 客户端绝不调用机器宿主的 GIT_MERGE，并在本地直接拒绝。
func TestAccountReview_Merge_RefusesUnapprovedEmptyApprovedHeadOrMovedSourceBeforeGitMerge(t *testing.T) {
	t.Run("pending review never reaches GIT_MERGE even if server returns needs_host", func(t *testing.T) {
		w := newAccountReviewWorld(t)
		rv := &agentrewire.CtlReview{
			Id: "rev-pending", ShortId: "pend1111", Title: "Pending",
			SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1", ApprovedHead: "",
			Status: "pending", Round: 1,
			Host: &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
		}
		w.reviews["pend1111"] = rv
		w.onAction = func(_ *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
			return &agentrewire.CtlReviewActionResult{
				Review:  rv,
				Refusal: &agentrewire.CtlReviewActionRefusal{Code: "needs_host", HostFingerprint: boxFP, HostPath: "/srv/repo"},
			}
		}

		code, _, stderr := w.run("update", "review", "pend1111", "--merge")
		assert.Equal(t, exitFailed, code)
		assert.NotEmpty(t, stderr)
		assert.Nil(t, w.lastMerge, "GIT_MERGE must never be called for a pending review")
	})

	t.Run("approved review with empty approved_head refuses before GIT_MERGE", func(t *testing.T) {
		w := newAccountReviewWorld(t)
		rv := &agentrewire.CtlReview{
			Id: "rev-noapp", ShortId: "noap1111", Title: "NoApprovedHead",
			SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1", ApprovedHead: "",
			Status: "approved", Round: 1,
			Host: &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
		}
		w.reviews["noap1111"] = rv
		w.onAction = func(_ *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
			return &agentrewire.CtlReviewActionResult{
				Review:  rv,
				Refusal: &agentrewire.CtlReviewActionRefusal{Code: "needs_host", HostFingerprint: boxFP, HostPath: "/srv/repo"},
			}
		}

		code, _, stderr := w.run("update", "review", "noap1111", "--merge")
		assert.Equal(t, exitFailed, code)
		assert.NotEmpty(t, stderr)
		assert.Nil(t, w.lastMerge, "GIT_MERGE must never be called when approved_head is empty")
	})

	t.Run("approved review whose live source head moved refuses before GIT_MERGE", func(t *testing.T) {
		w := newAccountReviewWorld(t)
		rv := &agentrewire.CtlReview{
			Id: "rev-moved", ShortId: "move1111", Title: "Moved",
			SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "old-approved-sha", ApprovedHead: "old-approved-sha",
			Status: "approved", Round: 1,
			Host: &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
		}
		w.reviews["move1111"] = rv
		// 宿主上 feat/x 当前是 head-sha-1 != old-approved-sha
		code, _, stderr := w.run("update", "review", "move1111", "--merge")
		assert.Equal(t, exitFailed, code)
		assert.Contains(t, stderr, "source_moved")
		assert.Nil(t, w.lastMerge, "GIT_MERGE must never be called when live source head moved")
	})
}

// Given 账号模式下对已通过的机器宿主审阅执行 --merge，server 返回 needs_host，
// When 运行 agrctl update review --merge squash，
// Then agrctl 先查 GitHeads 过 CanMerge，再调 GIT_MERGE 并将 merged_sha 回传 server；上游推送失败时输出警告。
func TestAccountReview_Merge_NeedsHostAndUpstreamWarning(t *testing.T) {
	w := newAccountReviewWorld(t)
	rv := &agentrewire.CtlReview{
		Id: "rev-sync-44445555", ShortId: "44445555", Title: "Ship feature",
		SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1", ApprovedHead: "head-sha-1",
		Status: "approved", Round: 1,
		Host:   &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
		Rounds: []*agentrewire.CtlReviewRound{{Round: 1, Commits: []*agentrewire.CtlReviewCommit{{Sha: "head-sha-1", Subject: "feat: ship"}}}},
	}
	w.reviews["44445555"] = rv

	mergeCalls := 0
	w.onAction = func(act *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
		mergeCalls++
		if mergeCalls == 1 {
			return w.defaultServerReviewAction(act)
		}
		assert.Equal(t, "merged-sha-9", act.GetMerge().GetMergedSha())
		return &agentrewire.CtlReviewActionResult{
			Review: &agentrewire.CtlReview{
				Id: "rev-sync-44445555", ShortId: "44445555", Status: "merged",
				UpstreamState: sharedreview.UpstreamFailed, UpstreamError: "auth_failed: token expired",
			},
		}
	}

	code, stdout, stderr := w.run("update", "review", "44445555", "--merge", "squash")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	assert.Contains(t, stdout, "merged")
	assert.Contains(t, stderr, "Warning: merged, but pushing to the upstream failed: auth_failed: token expired")
	require.NotNil(t, w.lastMerge)
	assert.Equal(t, "head-sha-1", w.lastMerge.GetExpectedSource())
	assert.Equal(t, "Ship feature", w.lastMerge.GetTitle())
	assert.Equal(t, "feat: ship", w.lastMerge.GetBody())
}

// Given 审阅动作已落库，但投递目标设备离线导致投递失败，
// When 运行 agrctl update review --submit changes，
// Then 以非零退出码返回，且 stderr 明确说明审阅改动已保存并给出投递失败原因。
func TestAccountReview_DeliveryFailure_ExitsNonZeroAndStatesChangeWasSaved(t *testing.T) {
	w := newAccountReviewWorld(t)
	w.onAction = func(_ *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
		return &agentrewire.CtlReviewActionResult{
			Review: &agentrewire.CtlReview{Id: "rev-sync-66667777", ShortId: "66667777", Status: "changes", Round: 1},
			Deliveries: []*agentrewire.CtlReviewDelivery{{
				Role: "origin", Conversation: "conv-origin", DeviceFingerprint: laptopFP, Text: "please fix",
			}},
		}
	}

	code, stdout, stderr := w.run("update", "review", "66667777", "--submit", "changes", "--body", "fix lint")
	assert.Equal(t, exitFailed, code)
	assert.Contains(t, stdout, "66667777")
	assert.Contains(t, strings.ToLower(stderr), "saved")
	assert.Contains(t, strings.ToLower(stderr), "offline")
}

// Given 账号模式下 --comment PATH:LINE --side base，
// When 机器宿主与托管宿主分别取 base 侧片段，
// Then 均先查 range(base_sha, head_sha) 取 merge_base（而非 base_sha）；range 失败直接报错不回退。
func TestAccountReview_Comment_SideBaseUsesMergeBaseAndFailsWithoutFallback(t *testing.T) {
	w := newAccountReviewWorld(t)
	w.hostFiles["merge-base-sha:README.md"] = []byte("mb-line-1\nmb-line-2\n")
	w.hostFiles["base-tip-sha:README.md"] = []byte("WRONG-base-tip-1\nWRONG-base-tip-2\n")
	w.reviews["mb-machine"] = &agentrewire.CtlReview{
		Id: "rev-mb-m", ShortId: "mb-machine", Title: "BaseSide",
		SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1",
		Status: "pending", Round: 1,
		Host:   &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
		Rounds: []*agentrewire.CtlReviewRound{{Round: 1, HeadSha: "head-sha-1", BaseSha: "base-tip-sha"}},
	}

	code, _, stderr := w.run("update", "review", "mb-machine", "--comment", "README.md:2", "--side", "base", "--body", "on base")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 1)
	assert.Equal(t, "mb-line-2", w.actions[0].GetOpenThread().GetSnippet())
	require.Len(t, w.hostRangeCalls, 1)
	assert.Equal(t, "base-tip-sha", w.hostRangeCalls[0].GetBase())
	assert.Equal(t, "head-sha-1", w.hostRangeCalls[0].GetHead())

	// range 失败时直接报错，不回退到 base_sha
	w.hostRangeErr = rpcerror.ErrInternal
	code, _, stderr = w.run("update", "review", "mb-machine", "--comment", "README.md:2", "--side", "base", "--body", "must fail")
	assert.Equal(t, exitFailed, code)
	assert.NotEmpty(t, stderr)
	assert.Len(t, w.actions, 1, "must not submit comment when range fails")
	w.hostRangeErr = nil

	// 托管宿主同样调用 ServerGitRange(base_sha, head_sha) 取 merge_base
	w.reviews["mb-server"] = &agentrewire.CtlReview{
		Id: "rev-mb-s", ShortId: "mb-server", Title: "HostedBase",
		Project:      &agentrewire.CtlReviewProject{Id: "PJ-1", Name: "agentre"},
		SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1",
		Status: "pending", Round: 1,
		Host:   &agentrewire.CtlReviewHost{Kind: sharedreview.HostServer},
		Rounds: []*agentrewire.CtlReviewRound{{Round: 1, HeadSha: "head-sha-1", BaseSha: "base-tip-sha"}},
	}
	w.serverGit["/v1/git/repos/PJ-1/range?base=base-tip-sha&head=head-sha-1"] = map[string]any{
		"merge_base": "srv-merge-base",
		"base_sha":   "base-tip-sha",
	}
	w.serverGit["/v1/git/repos/PJ-1/file?commit=srv-merge-base&path=main.go"] = map[string]any{
		"content": base64.StdEncoding.EncodeToString([]byte("old-1\nold-2\n")),
		"exists":  true,
	}
	code, _, stderr = w.run("update", "review", "mb-server", "--comment", "main.go:1", "--side", "base", "--body", "hosted base")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 2)
	assert.Equal(t, "old-1", w.actions[1].GetOpenThread().GetSnippet())
}

// Given 账号模式下 --comment PATH:START 同时存在同名代码文件与附件，
// When 运行 --comment README.md:2 与 --comment attachment:README.md:2，
// Then 不带前缀时代码优先并填入 snippet；带 attachment: 前缀时强制取附件并填入 snippet；越界行号被拒绝。
func TestAccountReview_Comment_PrecedenceSnippetAndOutOfBounds(t *testing.T) {
	w := newAccountReviewWorld(t)
	attSHA := w.seedBlob("README.md", []byte("att-1\natt-2\n"))
	w.hostFiles["head-sha-1:README.md"] = []byte("code-1\ncode-2\ncode-3\n")
	w.reviews["88889999"] = &agentrewire.CtlReview{
		Id: "rev-sync-88889999", ShortId: "88889999", Title: "Docs",
		SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1",
		Status: "pending", Round: 1,
		Host: &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: boxFP, Path: "/srv/repo"},
		Rounds: []*agentrewire.CtlReviewRound{{
			Round:       1,
			Note:        "note-line-1\nnote-line-2\n",
			Attachments: []*agentrewire.CtlAttachment{{Id: sharedreview.AttachmentID(attSHA), Sha256: attSHA, Name: "README.md", Size: 12}},
		}},
	}

	// 1. 不带前缀：代码优先
	code, _, stderr := w.run("update", "review", "88889999", "--comment", "README.md:1-2", "--body", "code comment")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 1)
	open1 := w.actions[0].GetOpenThread()
	assert.Equal(t, sharedreview.AnchorCode, open1.GetAnchor())
	assert.Equal(t, "code-1\ncode-2", open1.GetSnippet())

	// 2. attachment: 前缀强制附件
	code, _, stderr = w.run("update", "review", "88889999", "--comment", "attachment:README.md:2", "--body", "att comment")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 2)
	open2 := w.actions[1].GetOpenThread()
	assert.Equal(t, sharedreview.AnchorFileLine, open2.GetAnchor())
	assert.Equal(t, "att-2", open2.GetSnippet())

	// 3. 越界行号被拒绝，不发给 server
	code, _, stderr = w.run("update", "review", "88889999", "--comment", "README.md:99", "--body", "oob")
	assert.NotEqual(t, exitOK, code)
	assert.Contains(t, stderr, "outside")
	assert.Len(t, w.actions, 2)

	// 4. note:1-2 填充交付说明片段
	code, _, stderr = w.run("update", "review", "88889999", "--comment", "note:1-2", "--body", "note comment")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 3)
	openNote := w.actions[2].GetOpenThread()
	assert.Equal(t, sharedreview.AnchorNoteLine, openNote.GetAnchor())
	assert.Equal(t, "note-line-1\nnote-line-2", openNote.GetSnippet())

	// 5. 代码里不存在的路径自动回退到同名附件
	onlyAttSHA := w.seedBlob("design.md", []byte("design-1\ndesign-2\n"))
	w.reviews["88889999"].Rounds[0].Attachments = append(w.reviews["88889999"].Rounds[0].Attachments,
		&agentrewire.CtlAttachment{Id: sharedreview.AttachmentID(onlyAttSHA), Sha256: onlyAttSHA, Name: "design.md", Size: 18})
	code, _, stderr = w.run("update", "review", "88889999", "--comment", "design.md:1", "--body", "fallback att")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 4)
	openFallback := w.actions[3].GetOpenThread()
	assert.Equal(t, sharedreview.AnchorFileLine, openFallback.GetAnchor())
	assert.Equal(t, "design-1", openFallback.GetSnippet())

	// 6. 托管在 server 上的代码文件也能取到 snippet
	w.reviews["server-rev"] = &agentrewire.CtlReview{
		Id: "rev-sync-srv", ShortId: "server-rev", Title: "Hosted",
		Project:      &agentrewire.CtlReviewProject{Id: "PJ-1", Name: "agentre"},
		SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1",
		Status: "pending", Round: 1,
		Host:   &agentrewire.CtlReviewHost{Kind: sharedreview.HostServer},
		Rounds: []*agentrewire.CtlReviewRound{{Round: 1}},
	}
	w.serverGit["/v1/git/repos/PJ-1/file?commit=head-sha-1&path=main.go"] = map[string]any{
		"content": base64.StdEncoding.EncodeToString([]byte("pkg main\nfunc f() {}\n")),
		"exists":  true,
	}
	code, _, stderr = w.run("update", "review", "server-rev", "--comment", "main.go:2", "--body", "hosted comment")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	require.Len(t, w.actions, 5)
	open3 := w.actions[4].GetOpenThread()
	assert.Equal(t, sharedreview.AnchorCode, open3.GetAnchor())
	assert.Equal(t, "func f() {}", open3.GetSnippet())
}

// Given 账号模式下一份 text/html 附件（界面只给下载、不给按行评论）；When --comment attachment:report.html:1；
// Then 与本机执行器同一口径拒绝，不发给 server。
func TestAccountReview_Comment_RefusesNonAnchorableAttachment(t *testing.T) {
	w := newAccountReviewWorld(t)
	sha := w.seedBlob("report.html", []byte("<p>hi</p>\n<p>there</p>\n"))
	w.reviews["77776666"] = &agentrewire.CtlReview{
		Id: "rev-sync-77776666", ShortId: "77776666", Title: "Report",
		Status: "pending", Round: 1,
		Rounds: []*agentrewire.CtlReviewRound{{
			Round: 1,
			Attachments: []*agentrewire.CtlAttachment{{
				Id: sharedreview.AttachmentID(sha), Sha256: sha, Name: "report.html", Mime: "text/html", Size: 24,
			}},
		}},
	}

	code, _, stderr := w.run("update", "review", "77776666", "--comment", "attachment:report.html:1", "--body", "line on html")
	assert.NotEqual(t, exitOK, code)
	assert.Contains(t, stderr, "report.html")
	assert.Empty(t, w.actions)
}

// Given 机器宿主离线或版本过旧，When 执行需要宿主的 --merge，
// Then 以非零退出码拒绝并输出与界面一致的离线 / 升级原因。
func TestAccountReview_Merge_HostOfflineAndOutdated(t *testing.T) {
	w := newAccountReviewWorld(t)
	rv := &agentrewire.CtlReview{
		Id: "rev-sync-off", ShortId: "off12345", Title: "Off",
		SourceBranch: "feat/x", BaseBranch: "main", HeadSha: "head-sha-1", ApprovedHead: "head-sha-1",
		Status: "approved", Round: 1,
		Host: &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine, DeviceFingerprint: laptopFP, Path: "/srv/repo"},
	}
	w.reviews["off12345"] = rv

	code, _, stderr := w.run("update", "review", "off12345", "--merge")
	assert.Equal(t, exitFailed, code)
	assert.Contains(t, strings.ToLower(stderr), "offline")

	// 换在线但版本过旧的 build-box
	w.hostOutdate = true
	rv.Host.DeviceFingerprint = boxFP
	code, _, stderr = w.run("update", "review", "off12345", "--merge")
	assert.Equal(t, exitFailed, code)
	assert.Contains(t, strings.ToLower(stderr), "upgrade")
}

// Given 账号模式下 get attachment 与 list reviews / get review，
// When 运行这些只读命令，Then 直接通过账号执行者返回结果并校验附件内容。
func TestAccountReview_ListGetAndAttachment(t *testing.T) {
	w := newAccountReviewWorld(t)
	attSHA := w.seedBlob("spec.md", []byte("# Spec\n"))
	w.reviews["rev-1"] = &agentrewire.CtlReview{
		Id: "rev-1", ShortId: "rev-1", Title: "Account review", Status: "pending", Round: 1,
		Project: &agentrewire.CtlReviewProject{Id: "PJ-1", Name: "agentre"},
	}

	code, stdout, stderr := w.run("list", "reviews", "--project", "agentre")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	assert.Contains(t, stdout, "Account review")

	code, stdout, stderr = w.run("get", "review", "rev-1")
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	assert.Contains(t, stdout, "Account review")

	outPath := filepath.Join(t.TempDir(), "spec.md")
	code, _, stderr = w.run("get", "attachment", attSHA[:8], "-o", outPath)
	require.Equal(t, exitOK, code, "stderr: %s", stderr)
	got, err := os.ReadFile(outPath) //nolint:gosec // G304: 测试临时目录文件
	require.NoError(t, err)
	assert.Equal(t, "# Spec\n", string(got))
}
