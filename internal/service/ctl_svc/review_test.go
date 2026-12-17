package ctl_svc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

type fakeReviewGateway struct {
	listReq    *review_svc.ListRequest
	listResp   *review_svc.ListResponse
	getReq     *review_svc.GetRequest
	getResp    *review_svc.ReviewDetail
	createReq  *review_svc.CreateRequest
	createResp *review_svc.MutationResult
	readyReq   *review_svc.ReadyRequest
	submitReq  *review_svc.SubmitRequest
	closeReq   *review_svc.CloseRequest
	reopenReq  *review_svc.ReopenRequest
	mergeReq   *review_svc.MergeRequest
	mergeResp  *review_svc.MergeResult
	openReq    *review_svc.OpenThreadRequest
	replyReq   *review_svc.ReplyRequest
	replyErr   error
	commentReq *review_svc.CommentRequest
	resolveReq *review_svc.ResolveThreadRequest
	resolveErr error
	markReq    *review_svc.SetMarkRequest

	sourceResp     *review_svc.SessionReviewSource
	branchesResp   *review_svc.BranchesResult
	branchesCalled bool
	filesOfResp    *review_svc.FilesOfResult
	fileAtFn       func(commit, path string) (*review_svc.FileAtResult, error)

	referencedHashes map[string]string // sha256 -> name
	err              error
}

func (f *fakeReviewGateway) List(_ context.Context, req *review_svc.ListRequest) (*review_svc.ListResponse, error) {
	f.listReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.listResp != nil {
		return f.listResp, nil
	}
	return &review_svc.ListResponse{}, nil
}

func (f *fakeReviewGateway) Get(_ context.Context, req *review_svc.GetRequest) (*review_svc.ReviewDetail, error) {
	f.getReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.getResp != nil {
		// 模拟 review_svc 的草稿可见性规则：agent 看不到草稿对话串。
		cp := *f.getResp
		if req.Actor.Kind == sharedreview.ActorAgent {
			filtered := make([]review_svc.ThreadView, 0, len(cp.Threads))
			for _, th := range cp.Threads {
				if !th.Draft {
					filtered = append(filtered, th)
				}
			}
			cp.Threads = filtered
		}
		return &cp, nil
	}
	return &review_svc.ReviewDetail{}, nil
}

func (f *fakeReviewGateway) Create(_ context.Context, req *review_svc.CreateRequest) (*review_svc.MutationResult, error) {
	f.createReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.createResp != nil {
		return f.createResp, nil
	}
	return &review_svc.MutationResult{Review: &review_svc.ReviewSummary{
		ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", ProjectID: req.ProjectID,
		Title: req.Title, SourceBranch: req.SourceBranch, BaseBranch: req.BaseBranch,
		HasCode: req.SourceBranch != "", Status: sharedreview.StatusPending, Round: 1,
	}}, nil
}

func (f *fakeReviewGateway) Ready(_ context.Context, req *review_svc.ReadyRequest) (*review_svc.MutationResult, error) {
	f.readyReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.MutationResult{Review: &review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", Status: sharedreview.StatusPending, Round: 2}}, nil
}

func (f *fakeReviewGateway) Submit(_ context.Context, req *review_svc.SubmitRequest) (*review_svc.MutationResult, error) {
	f.submitReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.MutationResult{Review: &review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", Status: sharedreview.StatusApproved, Round: 1}}, nil
}

func (f *fakeReviewGateway) Close(_ context.Context, req *review_svc.CloseRequest) (*review_svc.MutationResult, error) {
	f.closeReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.MutationResult{Review: &review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", Status: sharedreview.StatusClosed, Round: 1}}, nil
}

func (f *fakeReviewGateway) Reopen(_ context.Context, req *review_svc.ReopenRequest) (*review_svc.MutationResult, error) {
	f.reopenReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.MutationResult{Review: &review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", Status: sharedreview.StatusPending, Round: 1}}, nil
}

func (f *fakeReviewGateway) Merge(_ context.Context, req *review_svc.MergeRequest) (*review_svc.MergeResult, error) {
	f.mergeReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.mergeResp != nil {
		return f.mergeResp, nil
	}
	return &review_svc.MergeResult{
		Merged: true,
		Review: &review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", Status: sharedreview.StatusMerged, MergedSHA: "deadbeef", MergeMethod: req.Method},
	}, nil
}

func (f *fakeReviewGateway) OpenThread(_ context.Context, req *review_svc.OpenThreadRequest) (*review_svc.ThreadMutationResult, error) {
	f.openReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.ThreadMutationResult{ThreadID: 10, ThreadSyncID: "th-sync-10"}, nil
}

func (f *fakeReviewGateway) Reply(_ context.Context, req *review_svc.ReplyRequest) (*review_svc.CommentMutationResult, error) {
	f.replyReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.replyErr != nil {
		return nil, f.replyErr
	}
	return &review_svc.CommentMutationResult{CommentID: 20, CommentSyncID: "cm-sync-20"}, nil
}

func (f *fakeReviewGateway) Comment(_ context.Context, req *review_svc.CommentRequest) (*review_svc.CommentMutationResult, error) {
	f.commentReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.CommentMutationResult{CommentID: 21, CommentSyncID: "cm-sync-21"}, nil
}

func (f *fakeReviewGateway) ResolveThread(_ context.Context, req *review_svc.ResolveThreadRequest) (*review_svc.ThreadMutationResult, error) {
	f.resolveReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.resolveErr != nil {
		return nil, f.resolveErr
	}
	return &review_svc.ThreadMutationResult{ThreadID: 10, ThreadSyncID: "th-sync-10"}, nil
}

func (f *fakeReviewGateway) SetMark(_ context.Context, req *review_svc.SetMarkRequest) (*review_svc.MarkMutationResult, error) {
	f.markReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &review_svc.MarkMutationResult{ItemID: req.ItemID, Mark: req.Mark}, nil
}

func (f *fakeReviewGateway) SourceOfSession(_ context.Context, _ int64) (*review_svc.SessionReviewSource, error) {
	if f.sourceResp != nil {
		return f.sourceResp, nil
	}
	return &review_svc.SessionReviewSource{SessionID: 42, ProjectID: 1, AgentID: 3, AgentSyncID: "ag-sync-3"}, nil
}

func (f *fakeReviewGateway) Branches(_ context.Context, _ *review_svc.BranchesRequest) (*review_svc.BranchesResult, error) {
	f.branchesCalled = true
	if f.branchesResp != nil {
		return f.branchesResp, nil
	}
	return &review_svc.BranchesResult{
		Heads:       []gitkit.Head{{Name: "main", SHA: "base111"}, {Name: "feat/review", SHA: "head222", Current: true}},
		DefaultBase: "main",
	}, nil
}

func (f *fakeReviewGateway) FilesOf(_ context.Context, _ *review_svc.FilesOfRequest) (*review_svc.FilesOfResult, error) {
	if f.filesOfResp != nil {
		return f.filesOfResp, nil
	}
	return &review_svc.FilesOfResult{BaseCommit: "base111", MergeBase: "base111", HeadCommit: "head222"}, nil
}

func (f *fakeReviewGateway) FileAt(_ context.Context, req *review_svc.FileAtRequest) (*review_svc.FileAtResult, error) {
	if f.fileAtFn != nil {
		return f.fileAtFn(req.Commit, req.Path)
	}
	return &review_svc.FileAtResult{Exists: false}, nil
}

func (f *fakeReviewGateway) LookupAttachment(_ context.Context, sha256Hex string) (string, bool, error) {
	if name, ok := f.referencedHashes[sha256Hex]; ok {
		return name, true, nil
	}
	return "", false, nil
}

type fakeAttachmentGateway struct {
	blobs map[string][]byte
	mimes map[string]string
	names map[string]string
}

func newFakeAttachmentGateway() *fakeAttachmentGateway {
	return &fakeAttachmentGateway{
		blobs: map[string][]byte{},
		mimes: map[string]string{},
		names: map[string]string{},
	}
}

func (f *fakeAttachmentGateway) Put(_ context.Context, r io.Reader, name, mimeType string) (sharedreview.Attachment, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return sharedreview.Attachment{}, err
	}
	if int64(len(raw)) > sharedreview.MaxAttachmentBytes {
		return sharedreview.Attachment{}, attachment_svc.ErrTooLarge
	}
	sum := sha256.Sum256(raw)
	h := hex.EncodeToString(sum[:])
	f.blobs[h] = raw
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	f.mimes[h] = mimeType
	f.names[h] = name
	return sharedreview.Attachment{SHA256: h, Name: name, MIME: mimeType, Size: int64(len(raw))}, nil
}

func (f *fakeAttachmentGateway) Open(_ context.Context, sha256Hex string) (io.ReadCloser, *attachment_svc.StatInfo, error) {
	raw, ok := f.blobs[sha256Hex]
	if !ok {
		return nil, nil, attachment_svc.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(raw)), &attachment_svc.StatInfo{
		SHA256: sha256Hex, Size: int64(len(raw)), MIME: f.mimes[sha256Hex], Local: true,
	}, nil
}

func (f *fakeAttachmentGateway) ResolveID(_ context.Context, ref string) (string, error) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	var match string
	for h := range f.blobs {
		if h == ref || strings.HasPrefix(h, ref) {
			if match != "" {
				return "", attachment_svc.ErrAmbiguousID
			}
			match = h
		}
	}
	if match == "" {
		return "", attachment_svc.ErrNotFound
	}
	return match, nil
}

func (f *fakeAttachmentGateway) ReadText(_ context.Context, sha256Hex string) (string, error) {
	raw, ok := f.blobs[sha256Hex]
	if !ok {
		return "", attachment_svc.ErrNotFound
	}
	return string(raw), nil
}

func postCtlProtoHTTP(t *testing.T, h http.Handler, token string, headers map[string]string, req *agentrewire.CtlRequest) (int, []byte, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	raw, err := protojson.Marshal(req)
	require.NoError(t, err)
	var pendingWhere string
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		Got1xxResponse: func(code int, hdr textproto.MIMEHeader) error {
			if code == http.StatusProcessing {
				pendingWhere = hdr.Get(ApprovalPendingHeader)
			}
			return nil
		},
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/ctl/v1/resources", bytes.NewReader(raw))
	require.NoError(t, err)
	httpReq.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body, pendingWhere
}

func postCtlProto(t *testing.T, h http.Handler, token string, headers map[string]string, req *agentrewire.CtlRequest) *httptest.ResponseRecorder {
	t.Helper()
	status, body, _ := postCtlProtoHTTP(t, h, token, headers, req)
	rec := httptest.NewRecorder()
	rec.WriteHeader(status)
	_, _ = rec.Write(body)
	return rec
}

func newReviewTestHandler(rev *fakeReviewGateway, att *fakeAttachmentGateway) (*ctlHandler, *reviewTestApprovals, *reviewTestExternalApprovals) {
	data := fakeResourceData()
	data.agents[0].SyncId = "ag-sync-3"
	data.agents[1].SyncId = "ag-sync-4"
	data.projects[0].SyncId = "proj-sync-1"
	res := data.resources()
	res.Reviews = rev
	res.Attachments = att
	app := &reviewTestApprovals{allow: true}
	ext := &reviewTestExternalApprovals{allow: true}
	h := newResourceHandler(res)
	h.sessions = &reviewTestSessions{tokens: map[string]agenttool.Ref{
		"sess-tok": {AgentID: 3, SessionID: 42},
	}}
	h.approvals = app
	h.external = ext
	return h, app, ext
}

type reviewTestSessions struct {
	tokens map[string]agenttool.Ref
}

func (f *reviewTestSessions) Lookup(tok string) (agenttool.Ref, bool) {
	ref, ok := f.tokens[tok]
	return ref, ok
}

type reviewTestApprovals struct {
	allow  bool
	called int
	last   string
}

func (f *reviewTestApprovals) BeginToolApproval(_ context.Context, _ int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error) {
	f.called++
	f.last = blk.ToolName
	ch := make(chan agenttool.Decision, 1)
	if f.allow {
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
	} else {
		ch <- agenttool.Decision{Kind: agenttool.DecisionDeny}
	}
	return ch, nil
}

func (f *reviewTestApprovals) FinishToolApproval(_ context.Context, _ int64, _, _, _ string, _ agenttool.Decision) error {
	return nil
}

type reviewTestExternalApprovals struct {
	allow  bool
	called int
}

func (f *reviewTestExternalApprovals) Enqueue(_ context.Context, _ ExternalApproval) (<-chan bool, error) {
	f.called++
	ch := make(chan bool, 1)
	ch <- f.allow
	return ch, nil
}

func (f *reviewTestExternalApprovals) Answer(string, bool) error      { return nil }
func (f *reviewTestExternalApprovals) Withdraw(string) bool           { return true }
func (f *reviewTestExternalApprovals) Pending() []DesktopApprovalItem { return nil }

func TestReview_ListAndGet_AgentVisibilityHidesDrafts(t *testing.T) {
	rev := &fakeReviewGateway{
		listResp: &review_svc.ListResponse{
			Items: []*review_svc.ReviewSummary{
				{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", ProjectID: 1, Title: "Add reviews", Status: sharedreview.StatusPending, Round: 1},
			},
		},
		getResp: &review_svc.ReviewDetail{
			Review: review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", ProjectID: 1, Title: "Add reviews", Status: sharedreview.StatusPending, Round: 1},
			Threads: []review_svc.ThreadView{
				{ID: 1, SyncID: "th-pub", Anchor: sharedreview.AnchorCode, Path: "a.go", Draft: false},
				{ID: 2, SyncID: "th-draft", Anchor: sharedreview.AnchorCode, Path: "b.go", Draft: true},
			},
		},
	}
	h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())

	// List with project and comma-separated status
	rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_List{List: &agentrewire.CtlListRequest{
			Kind:    agentrewire.CtlKind_CTL_KIND_REVIEW,
			Project: "1",
			Status:  "pending,changes",
		}},
	})
	resp := decodeCtlResponse(t, rec)
	require.Len(t, resp.GetList().GetItems(), 1)
	assert.Equal(t, "12345678", resp.GetList().GetItems()[0].GetReview().GetShortId())
	assert.Equal(t, int64(1), rev.listReq.ProjectID)
	assert.Equal(t, []string{"pending", "changes"}, rev.listReq.Statuses)
	assert.Equal(t, sharedreview.ActorAgent, rev.listReq.Actor.Kind)

	// Get as session agent -> draft thread is hidden
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{
			Kind: agentrewire.CtlKind_CTL_KIND_REVIEW,
			Ref:  "#1",
		}},
	})
	resp = decodeCtlResponse(t, rec)
	require.Len(t, resp.GetGet().GetResource().GetReview().GetThreads(), 1)
	assert.Equal(t, "th-pub", resp.GetGet().GetResource().GetReview().GetThreads()[0].GetId())
	assert.Equal(t, sharedreview.ActorAgent, rev.getReq.Actor.Kind)

	// Get as desktop user -> draft thread is visible
	rec = postCtlProto(t, h, testToken, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{
			Kind: agentrewire.CtlKind_CTL_KIND_REVIEW,
			Ref:  "12345678",
		}},
	})
	resp = decodeCtlResponse(t, rec)
	require.Len(t, resp.GetGet().GetResource().GetReview().GetThreads(), 2)
	assert.Equal(t, sharedreview.ActorUser, rev.getReq.Actor.Kind)
}

func TestReview_Create_SessionInferenceAndNoCodeAndDesktopProjectRequired(t *testing.T) {
	t.Run("inside session infers project, source branch, base branch and origin session", func(t *testing.T) {
		rev := &fakeReviewGateway{}
		h, app, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{
						Title: "Implement CLI",
						Host:  &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine},
					},
				}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.Nil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, 0, app.called, "create review must not prompt for approval")
		assert.Equal(t, int64(42), rev.createReq.OriginSessionID)
		assert.Equal(t, int64(1), rev.createReq.ProjectID)
		assert.Equal(t, "feat/review", rev.createReq.SourceBranch)
		assert.Equal(t, "main", rev.createReq.BaseBranch)
		assert.Equal(t, sharedreview.ActorAgent, rev.createReq.Actor.Kind)
		assert.Equal(t, int64(3), rev.createReq.Actor.AgentID)
	})

	t.Run("no-code skips branch inference", func(t *testing.T) {
		rev := &fakeReviewGateway{}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{
						Title:  "Design doc",
						Rounds: []*agentrewire.CtlReviewRound{{Note: "Please review"}},
					},
				}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.Nil(t, resp.GetReviewAction().GetRefusal())
		assert.False(t, rev.branchesCalled)
		assert.Empty(t, rev.createReq.SourceBranch)
		assert.Empty(t, rev.createReq.BaseBranch)
		assert.Equal(t, "Please review", rev.createReq.Note)
	})

	t.Run("outside session requires project", func(t *testing.T) {
		rev := &fakeReviewGateway{}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, testToken, map[string]string{CtlCallerHeader: "human"}, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{Title: "Missing project"},
				}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "invalid_input", resp.GetReviewAction().GetRefusal().GetCode())
		assert.Contains(t, resp.GetReviewAction().GetRefusal().GetDetail(), "outside a session")
	})

	t.Run("inside session without project reports session has no project", func(t *testing.T) {
		rev := &fakeReviewGateway{
			sourceResp: &review_svc.SessionReviewSource{SessionID: 42, ProjectID: 0, AgentID: 3, AgentSyncID: "ag-sync-3"},
		}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{Title: "Free session"},
				}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "invalid_input", resp.GetReviewAction().GetRefusal().GetCode())
		assert.Contains(t, resp.GetReviewAction().GetRefusal().GetDetail(), "session has no project")
		assert.NotContains(t, resp.GetReviewAction().GetRefusal().GetDetail(), "outside a session")
	})

	t.Run("create and submit require real agent sync_id and refuse unknown agents", func(t *testing.T) {
		rev := &fakeReviewGateway{}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())

		// Valid reviewer sync_id passes real sync_id into CreateRequest
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{
						Title:     "With reviewer",
						Project:   &agentrewire.CtlReviewProject{Id: "proj-sync-1"},
						Reviewers: []*agentrewire.CtlReviewReviewer{{Kind: "agent", AgentSyncId: "ag-sync-4", AgentName: "reviewer"}},
					},
				}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.Nil(t, resp.GetReviewAction().GetRefusal())
		require.Len(t, rev.createReq.Reviewers, 1)
		assert.Equal(t, "ag-sync-4", rev.createReq.Reviewers[0].AgentSyncID)
		assert.Equal(t, int64(1), rev.createReq.ProjectID)

		// Passing bare agent name (not sync_id) is refused
		rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{
						Title:     "Bad reviewer",
						Reviewers: []*agentrewire.CtlReviewReviewer{{Kind: "agent", AgentName: "reviewer"}},
					},
				}},
			}},
		})
		resp = decodeCtlResponse(t, rec)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "invalid_input", resp.GetReviewAction().GetRefusal().GetCode())

		// Valid submit fixer sync_id passes real AgentID & AgentSyncID
		rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref: "1",
				Action: &agentrewire.CtlReviewAction_Submit{Submit: &agentrewire.CtlReviewSubmitAction{
					Verdict:  "changes",
					Summary:  "Fix it",
					FixAgent: "ag-sync-3",
				}},
			}},
		})
		resp = decodeCtlResponse(t, rec)
		require.Nil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, int64(3), rev.submitReq.FixAgentID)
		assert.Equal(t, "ag-sync-3", rev.submitReq.FixAgentSyncID)

		// Unknown submit fixer sync_id is refused
		rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref: "1",
				Action: &agentrewire.CtlReviewAction_Submit{Submit: &agentrewire.CtlReviewSubmitAction{
					Verdict:  "changes",
					Summary:  "Fix it",
					FixAgent: "nobody-sync",
				}},
			}},
		})
		resp = decodeCtlResponse(t, rec)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "invalid_input", resp.GetReviewAction().GetRefusal().GetCode())
		assert.Contains(t, resp.GetReviewAction().GetRefusal().GetDetail(), "nobody-sync")
	})
}

func TestReview_OpenThread_SnippetFillingAndPathPrecedence(t *testing.T) {
	att := newFakeAttachmentGateway()
	savedAtt, err := att.Put(context.Background(), strings.NewReader("att line 1\natt line 2\natt line 3\n"), "README.md", "text/markdown")
	require.NoError(t, err)

	rev := &fakeReviewGateway{
		getResp: &review_svc.ReviewDetail{
			Review: review_svc.ReviewSummary{
				ID: 1, SyncID: "rev-1", ShortID: "rev-1", HasCode: true,
				HeadSHA: "head222", Round: 1, Status: sharedreview.StatusPending,
			},
			Rounds: []review_svc.RoundView{{
				Round: 1, HeadSHA: "head222", BaseSHA: "base111", Note: "note 1\nnote 2\n",
				Attachments: []review_svc.AttachmentView{{
					ID: sharedreview.AttachmentID(savedAtt.SHA256), SHA256: savedAtt.SHA256,
					Name: "README.md", MIME: "text/markdown", Size: savedAtt.Size,
				}},
			}},
		},
		fileAtFn: func(commit, path string) (*review_svc.FileAtResult, error) {
			if path == "README.md" && commit == "head222" {
				return &review_svc.FileAtResult{Exists: true, Content: []byte("code 1\ncode 2\ncode 3\n")}, nil
			}
			if path == "README.md" && commit == "base111" {
				return &review_svc.FileAtResult{Exists: true, Content: []byte("base 1\nbase 2\n")}, nil
			}
			return &review_svc.FileAtResult{Exists: false}, nil
		},
	}
	h, _, _ := newReviewTestHandler(rev, att)

	// 1. Code path wins over attachment of same name when anchor is empty
	rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Path: "README.md", StartLine: 1, EndLine: 2, Body: "check this",
			}},
		}},
	})
	resp := decodeCtlResponse(t, rec)
	require.Nil(t, resp.GetReviewAction().GetRefusal())
	assert.Equal(t, sharedreview.AnchorCode, rev.openReq.Anchor)
	assert.Equal(t, "code 1\ncode 2", rev.openReq.Snippet)

	// 2. Explicit anchor=file_line forces attachment
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor: sharedreview.AnchorFileLine, Path: "README.md", StartLine: 2, EndLine: 2, Body: "att comment",
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	require.Nil(t, resp.GetReviewAction().GetRefusal())
	assert.Equal(t, sharedreview.AnchorFileLine, rev.openReq.Anchor)
	assert.Equal(t, "att line 2", rev.openReq.Snippet)
	assert.Equal(t, savedAtt.SHA256, rev.openReq.AttachmentSHA256)

	// 3. Base side reads from base commit
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Path: "README.md", Side: sharedreview.SideBase, StartLine: 1, EndLine: 1, Body: "old line",
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	require.Nil(t, resp.GetReviewAction().GetRefusal())
	assert.Equal(t, "base 1", rev.openReq.Snippet)

	// 4. Line outside file is refused
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Path: "README.md", StartLine: 10, EndLine: 10, Body: "out of range",
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	require.NotNil(t, resp.GetReviewAction().GetRefusal())
	assert.Equal(t, "invalid_input", resp.GetReviewAction().GetRefusal().GetCode())
}

func TestReview_OpenThread_WholeFilePathNamesCodeFileVsAttachment(t *testing.T) {
	newRev := func() (*fakeReviewGateway, *ctlHandler, *fakeAttachmentGateway) {
		att := newFakeAttachmentGateway()
		savedAtt, err := att.Put(context.Background(), strings.NewReader("notes body\n"), "notes.md", "text/markdown")
		require.NoError(t, err)
		rev := &fakeReviewGateway{
			getResp: &review_svc.ReviewDetail{
				Review: review_svc.ReviewSummary{
					ID: 1, SyncID: "rev-1", ShortID: "rev-1", HasCode: true,
					HeadSHA: "head222", Round: 1, Status: sharedreview.StatusPending,
				},
				Rounds: []review_svc.RoundView{{
					Round: 1, HeadSHA: "head222", BaseSHA: "base111",
					Attachments: []review_svc.AttachmentView{{
						ID: sharedreview.AttachmentID(savedAtt.SHA256), SHA256: savedAtt.SHA256,
						Name: "notes.md", MIME: "text/markdown", Size: savedAtt.Size,
					}},
				}},
			},
			fileAtFn: func(commit, path string) (*review_svc.FileAtResult, error) {
				switch path {
				case "icon@2x.png", "packages/@scope/x.ts":
					return &review_svc.FileAtResult{Exists: true, Content: []byte{0x89, 'P', 'N', 'G'}}, nil
				}
				return &review_svc.FileAtResult{Exists: false}, nil
			},
		}
		h, _, _ := newReviewTestHandler(rev, att)
		return rev, h, att
	}

	openWholeFile := func(t *testing.T, h *ctlHandler, path string) *agentrewire.CtlReviewActionResult {
		t.Helper()
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref: "1",
				Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
					Anchor: sharedreview.AnchorFile, Path: path, Body: "whole file",
				}},
			}},
		})
		return decodeCtlResponse(t, rec).GetReviewAction()
	}

	t.Run("code file is refused as a code file that needs a line, not as a missing attachment", func(t *testing.T) {
		for _, path := range []string{"icon@2x.png", "packages/@scope/x.ts"} {
			rev, h, _ := newRev()
			res := openWholeFile(t, h, path)
			require.NotNil(t, res.GetRefusal(), path)
			assert.Equal(t, "invalid_input", res.GetRefusal().GetCode())
			assert.Contains(t, res.GetRefusal().GetDetail(), path)
			assert.Contains(t, res.GetRefusal().GetDetail(), "code file")
			assert.Contains(t, res.GetRefusal().GetDetail(), "line")
			assert.NotContains(t, res.GetRefusal().GetDetail(), "attachment")
			assert.Nil(t, rev.openReq)
		}
	})

	t.Run("real attachment is still accepted as a whole-file thread", func(t *testing.T) {
		rev, h, att := newRev()
		res := openWholeFile(t, h, "notes.md")
		require.Nil(t, res.GetRefusal())
		require.NotNil(t, rev.openReq)
		assert.Equal(t, sharedreview.AnchorFile, rev.openReq.Anchor)
		assert.Equal(t, "notes.md", rev.openReq.Path)
		blob, err := att.ReadText(context.Background(), rev.openReq.AttachmentSHA256)
		require.NoError(t, err)
		assert.Equal(t, "notes body\n", blob)
	})

	// 代码文件没有整文件评论，所以整文件评论只可能指同名附件：仓库里恰好也有 notes.md 时，
	// 不能把它当代码文件拒掉（attachment: 前缀在整文件位置上也不带任何区分）。
	t.Run("attachment sharing its name with a repo file is still commented as a whole file", func(t *testing.T) {
		rev, h, _ := newRev()
		rev.fileAtFn = func(string, string) (*review_svc.FileAtResult, error) {
			return &review_svc.FileAtResult{Exists: true, Content: []byte("# repo notes\n")}, nil
		}
		res := openWholeFile(t, h, "notes.md")
		require.Nil(t, res.GetRefusal())
		require.NotNil(t, rev.openReq)
		assert.Equal(t, sharedreview.AnchorFile, rev.openReq.Anchor)
		assert.Equal(t, "notes.md", rev.openReq.Path)
	})

	t.Run("host unavailable does not block a whole-file comment on a real attachment", func(t *testing.T) {
		att := newFakeAttachmentGateway()
		savedAtt, err := att.Put(context.Background(), strings.NewReader("notes body\n"), "notes.md", "text/markdown")
		require.NoError(t, err)
		rev := &fakeReviewGateway{
			getResp: &review_svc.ReviewDetail{
				Review: review_svc.ReviewSummary{
					ID: 1, SyncID: "rev-1", ShortID: "rev-1", HasCode: true,
					HeadSHA: "head222", Round: 1, Status: sharedreview.StatusPending,
				},
				Rounds: []review_svc.RoundView{{
					Round: 1, HeadSHA: "head222", BaseSHA: "base111",
					Attachments: []review_svc.AttachmentView{{
						ID: sharedreview.AttachmentID(savedAtt.SHA256), SHA256: savedAtt.SHA256,
						Name: "notes.md", MIME: "text/markdown", Size: savedAtt.Size,
					}},
				}},
			},
			fileAtFn: func(commit, path string) (*review_svc.FileAtResult, error) {
				return nil, &review_svc.HostUnavailableError{Reason: review_svc.HostUnavailableOffline, Detail: "offline"}
			},
		}
		h, _, _ := newReviewTestHandler(rev, att)
		res := openWholeFile(t, h, "notes.md")
		require.Nil(t, res.GetRefusal())
		require.NotNil(t, rev.openReq)
		assert.Equal(t, sharedreview.AnchorFile, rev.openReq.Anchor)
		assert.Equal(t, savedAtt.SHA256, rev.openReq.AttachmentSHA256)
	})

	t.Run("unknown path still reports a missing attachment", func(t *testing.T) {
		rev, h, _ := newRev()
		res := openWholeFile(t, h, "missing.bin")
		require.NotNil(t, res.GetRefusal())
		assert.Equal(t, "not_found", res.GetRefusal().GetCode())
		assert.Contains(t, res.GetRefusal().GetDetail(), "attachment")
		assert.Contains(t, res.GetRefusal().GetDetail(), "missing.bin")
		assert.NotContains(t, res.GetRefusal().GetDetail(), "code file")
		assert.Nil(t, rev.openReq)
	})
}

func TestReview_ReplyAndResolve_GivenShortThreadID_ThenResolvedWithinThisReview(t *testing.T) {
	const (
		fullID    = "01M9WB7Z9T8HR55CJVF3F3AH3S"
		otherFull = "01M9WB7Z9T8HR55CJVF3F3ZZZZ"
		shortID   = "F3F3AH3S"
	)
	newRev := func(threads []review_svc.ThreadView) (*fakeReviewGateway, *ctlHandler) {
		rev := &fakeReviewGateway{getResp: &review_svc.ReviewDetail{
			Review:  review_svc.ReviewSummary{ID: 1, SyncID: "rev-sync-12345678", ShortID: "12345678", Status: sharedreview.StatusPending, Round: 1},
			Threads: threads,
		}}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		return rev, h
	}

	// 短标识（同步标识末 8 位）在 --reply 与 --resolve 都解析成本审阅里的完整标识。
	rev, h := newRev([]review_svc.ThreadView{{ID: 1, SyncID: fullID}, {ID: 2, SyncID: otherFull}})
	rec := postCtlProto(t, h, testToken, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
				Thread: shortID, Body: "已修改",
			}},
		}},
	})
	resp := decodeCtlResponse(t, rec)
	require.Nil(t, resp.GetReviewAction().GetRefusal())
	require.NotNil(t, rev.replyReq)
	assert.Equal(t, fullID, rev.replyReq.ThreadRef)

	rec = postCtlProto(t, h, testToken, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{
				Thread: shortID, Resolved: true,
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	require.Nil(t, resp.GetReviewAction().GetRefusal())
	require.NotNil(t, rev.resolveReq)
	assert.Equal(t, fullID, rev.resolveReq.ThreadRef)
	assert.True(t, rev.resolveReq.Resolved)

	// 两个对话串末 8 位相同：拒绝并说明是对话串标识有歧义，不调用服务。
	ambiguous := "02M9WB7Z9T8HR55CJVF3F3AH3S"
	rev, h = newRev([]review_svc.ThreadView{{ID: 1, SyncID: fullID}, {ID: 2, SyncID: ambiguous}})
	rec = postCtlProto(t, h, testToken, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
				Thread: shortID, Body: "已修改",
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, sharedreview.ErrAmbiguousID.Code, refusal.GetCode())
	assert.Contains(t, refusal.GetDetail(), "thread")
	assert.Contains(t, refusal.GetDetail(), "multiple")
	assert.Nil(t, rev.replyReq, "ambiguous short id must be refused before calling the service")

	rec = postCtlProto(t, h, testToken, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{
				Thread: shortID, Resolved: true,
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	refusal = resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, sharedreview.ErrAmbiguousID.Code, refusal.GetCode())
	assert.Nil(t, rev.resolveReq, "ambiguous short id must be refused before calling the service")

	// 未知的标识沿用服务层的「不存在」拒绝。
	rev, h = newRev([]review_svc.ThreadView{{ID: 1, SyncID: fullID}})
	rev.replyErr = i18n.NewError(context.Background(), code.ReviewNotFound)
	rec = postCtlProto(t, h, testToken, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref: "1",
			Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
				Thread: "ZZZZZZZZ", Body: "hi",
			}},
		}},
	})
	resp = decodeCtlResponse(t, rec)
	refusal = resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, sharedreview.ErrNotFound.Code, refusal.GetCode())
	require.NotNil(t, rev.replyReq)
	assert.Equal(t, "ZZZZZZZZ", rev.replyReq.ThreadRef)
}

func TestReview_ApprovalPolicy_MergeAndCloseRequireApproval(t *testing.T) {
	t.Run("session merge waits for approval and returns conflict files on refusal", func(t *testing.T) {
		rev := &fakeReviewGateway{
			mergeResp: &review_svc.MergeResult{
				Merged:  false,
				Refusal: &review_svc.MergeRefusal{Code: "conflict", Detail: "merge conflict", Files: []string{"a.go", "b.go"}},
			},
		}
		h, app, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref:    "1",
				Action: &agentrewire.CtlReviewAction_Merge{Merge: &agentrewire.CtlReviewMergeAction{Method: "squash"}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		assert.Equal(t, 1, app.called)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "conflict", resp.GetReviewAction().GetRefusal().GetCode())
		assert.Equal(t, []string{"a.go", "b.go"}, resp.GetReviewAction().GetRefusal().GetFiles())
	})

	t.Run("session close rejected by user returns 403", func(t *testing.T) {
		rev := &fakeReviewGateway{}
		h, app, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		app.allow = false
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref:    "1",
				Action: &agentrewire.CtlReviewAction_Close{Close: &agentrewire.CtlReviewCloseAction{}},
			}},
		})
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Nil(t, rev.closeReq)
	})

	t.Run("human desktop merge skips approval; external desktop merge waits for desktop approval", func(t *testing.T) {
		rev := &fakeReviewGateway{}
		h, _, ext := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, testToken, map[string]string{CtlCallerHeader: "human"}, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref:    "1",
				Action: &agentrewire.CtlReviewAction_Merge{Merge: &agentrewire.CtlReviewMergeAction{Method: "merge"}},
			}},
		})
		_ = decodeCtlResponse(t, rec)
		assert.Equal(t, 0, ext.called)

		rec = postCtlProto(t, h, testToken, map[string]string{CtlCallerHeader: "external"}, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref:    "1",
				Action: &agentrewire.CtlReviewAction_Close{Close: &agentrewire.CtlReviewCloseAction{}},
			}},
		})
		_ = decodeCtlResponse(t, rec)
		assert.Equal(t, 1, ext.called)
	})

	t.Run("review_svc i18n error maps to structured refusal", func(t *testing.T) {
		rev := &fakeReviewGateway{err: i18n.NewError(context.Background(), code.ReviewNotApproved)}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, testToken, map[string]string{CtlCallerHeader: "human"}, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref:    "1",
				Action: &agentrewire.CtlReviewAction_Merge{Merge: &agentrewire.CtlReviewMergeAction{}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "not_approved", resp.GetReviewAction().GetRefusal().GetCode())
	})

	// 规格「推送失败则不创建审阅并返回原因」「拒绝原因与界面一致」：带参数的错误码不能在 agrctl 里丢掉原因
	t.Run("push failure refusal keeps its cause", func(t *testing.T) {
		rev := &fakeReviewGateway{err: i18n.NewError(context.Background(), code.ReviewPushFailed, "remote rejected: quota")}
		h, _, _ := newReviewTestHandler(rev, newFakeAttachmentGateway())
		rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{
					Review: &agentrewire.CtlReview{
						Title: "Implement CLI",
						Host:  &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine},
					},
				}},
			}},
		})
		resp := decodeCtlResponse(t, rec)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, "push_failed", resp.GetReviewAction().GetRefusal().GetCode())
		assert.Contains(t, resp.GetReviewAction().GetRefusal().GetDetail(), "remote rejected: quota")
		assert.NotContains(t, resp.GetReviewAction().GetRefusal().GetDetail(), "MISSING")
	})
}

func TestAttachment_PutChunkedAndGetWithVisibility(t *testing.T) {
	att := newFakeAttachmentGateway()
	rev := &fakeReviewGateway{referencedHashes: map[string]string{}}
	h, _, _ := newReviewTestHandler(rev, att)

	payload := bytes.Repeat([]byte("hello world\n"), 60000) // ~720 KiB > 512 KiB -> 2 chunks
	sum := sha256.Sum256(payload)
	hashHex := hex.EncodeToString(sum[:])

	chunk1 := payload[:wirelimits.CtlAttachmentChunkBytes]
	chunk2 := payload[wirelimits.CtlAttachmentChunkBytes:]

	// Chunk 1
	rec := postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
			Name: "report.txt", Mime: "text/plain", Size: int64(len(payload)), Sha256: hashHex, Offset: 0, Data: chunk1,
		}},
	})
	resp1 := decodeCtlResponse(t, rec).GetAttachmentPut()
	require.NotEmpty(t, resp1.GetUploadId())
	assert.Equal(t, int64(len(chunk1)), resp1.GetReceived())
	assert.Nil(t, resp1.GetAttachment())

	// Chunk 2
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
			UploadId: resp1.GetUploadId(), Name: "report.txt", Mime: "text/plain",
			Size: int64(len(payload)), Sha256: hashHex, Offset: int64(len(chunk1)), Data: chunk2,
		}},
	})
	resp2 := decodeCtlResponse(t, rec).GetAttachmentPut()
	require.NotNil(t, resp2.GetAttachment())
	assert.Equal(t, hashHex, resp2.GetAttachment().GetSha256())
	assert.Equal(t, sharedreview.AttachmentID(hashHex), resp2.GetAttachment().GetId())

	// Get chunks back (allowed because caller uploaded it)
	var got bytes.Buffer
	var offset int64
	for {
		rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: &agentrewire.CtlAttachmentGet{
				Ref: resp2.GetAttachment().GetId(), Offset: offset,
			}},
		})
		g := decodeCtlResponse(t, rec).GetAttachmentGet()
		got.Write(g.GetData())
		offset += int64(len(g.GetData()))
		if g.GetEof() {
			break
		}
	}
	assert.Equal(t, payload, got.Bytes())

	// Unreferenced attachment not uploaded via ctl is refused (404)
	other, err := att.Put(context.Background(), strings.NewReader("secret"), "secret.txt", "text/plain")
	require.NoError(t, err)
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: &agentrewire.CtlAttachmentGet{
			Ref: other.SHA256, Offset: 0,
		}},
	})
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// Reject chunk exceeding CtlAttachmentChunkBytes
	tooBigChunk := make([]byte, wirelimits.CtlAttachmentChunkBytes+1)
	rec = postCtlProto(t, h, "sess-tok", nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
			Name: "big.bin", Size: int64(len(tooBigChunk)), Sha256: hashHex, Offset: 0, Data: tooBigChunk,
		}},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// 生产挂到 gateway 的是 ControlHandler()：每个请求现建一个 ctlHandler。分块上传的会话
// 必须跨请求存活，否则第二块恒 404、第一块的临时文件也没人清理。
func TestAttachment_ChunkedUploadThroughMountedControlHandler(t *testing.T) {
	att := newFakeAttachmentGateway()
	res := fakeResourceData().resources()
	res.Reviews = &fakeReviewGateway{referencedHashes: map[string]string{}}
	res.Attachments = att
	svc := newCtlSvc()
	svc.RegisterResources(res)
	h := svc.ControlHandler()

	payload := bytes.Repeat([]byte("hello world\n"), 60000) // ~720 KiB > 512 KiB -> 2 chunks
	sum := sha256.Sum256(payload)
	hashHex := hex.EncodeToString(sum[:])
	chunk1 := payload[:wirelimits.CtlAttachmentChunkBytes]
	chunk2 := payload[wirelimits.CtlAttachmentChunkBytes:]

	rec := postCtlProto(t, h, svc.token, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
			Name: "report.txt", Mime: "text/plain", Size: int64(len(payload)), Sha256: hashHex, Offset: 0, Data: chunk1,
		}},
	})
	resp1 := decodeCtlResponse(t, rec).GetAttachmentPut()
	require.NotEmpty(t, resp1.GetUploadId())

	rec = postCtlProto(t, h, svc.token, nil, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
			UploadId: resp1.GetUploadId(), Name: "report.txt", Mime: "text/plain",
			Size: int64(len(payload)), Sha256: hashHex, Offset: int64(len(chunk1)), Data: chunk2,
		}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp2 := decodeCtlResponse(t, rec).GetAttachmentPut()
	require.NotNil(t, resp2.GetAttachment())
	assert.Equal(t, hashHex, resp2.GetAttachment().GetSha256())
}

var _ = errors.New
