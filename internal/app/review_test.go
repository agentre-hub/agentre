package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo/mock_review_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc/mock_attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc/mock_review_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func setupReviewBindingTest(t *testing.T) (*App, *mock_review_svc.MockReviewSvc, *mock_attachment_svc.MockAttachmentSvc) {
	t.Helper()
	ctrl := gomock.NewController(t)
	mockReview := mock_review_svc.NewMockReviewSvc(ctrl)
	mockAtt := mock_attachment_svc.NewMockAttachmentSvc(ctrl)

	prevReview := review_svc.Default()
	prevAtt := attachment_svc.Default()
	review_svc.Register(mockReview)
	attachment_svc.Register(mockAtt)
	t.Cleanup(func() {
		review_svc.Register(prevReview)
		attachment_svc.Register(prevAtt)
	})

	a := NewApp(RuntimeModeHeadless)
	a.ctx = context.Background()
	t.Cleanup(func() {
		a.closeReviewAttachments()
	})
	return a, mockReview, mockAtt
}

func TestReviewBindings_ListAndCodedError(t *testing.T) {
	a, mockReview, _ := setupReviewBindingTest(t)

	prevFP := reviewLocalFingerprint
	reviewLocalFingerprint = func() devicefp.Carrier { return "sha256:self" }
	t.Cleanup(func() { reviewLocalFingerprint = prevFP })

	mockReview.EXPECT().List(gomock.Any(), &review_svc.ListRequest{
		ProjectID: 7,
		Status:    "needs_me",
		NeedsMe:   true,
	}).Return(&review_svc.ListResponse{
		Items: []*review_svc.ReviewSummary{{
			ID:                    12,
			SyncID:                "rev-12",
			ShortID:               "rev-12",
			ProjectID:             7,
			Title:                 "本地分支审阅",
			SourceBranch:          "feat/review",
			BaseBranch:            "main",
			HasCode:               true,
			HostKind:              sharedreview.HostMachine,
			HostDeviceFingerprint: "sha256:self",
			HostPath:              "/repo/app",
			Status:                sharedreview.StatusPending,
			Round:                 1,
			NeedsMe:               true,
		}},
		StatusCounts: map[string]int64{"pending": 1},
		NeedsMeCount: 1,
	}, nil)

	resp, err := a.ListReviews(ReviewListRequest{ProjectID: 7, Status: "needs_me", NeedsMe: true})
	require.NoError(t, err)
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "rev-12", resp.Items[0].SyncID)
	assert.True(t, resp.Items[0].HostIsLocal)
	assert.Equal(t, int64(1), resp.NeedsMeCount)

	// cago 业务错误经 codedError 保留错误码前缀。
	mockReview.EXPECT().Get(gomock.Any(), &review_svc.GetRequest{ReviewRef: "missing"}).
		Return(nil, httputils.NewError(http.StatusNotFound, code.ReviewNotFound, "review not found"))

	_, err = a.GetReview("missing")
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), CodedErrorPrefix))
}

func TestReviewBindings_FilesAndBranchesHostUnavailable(t *testing.T) {
	a, mockReview, _ := setupReviewBindingTest(t)

	mockReview.EXPECT().FilesOf(gomock.Any(), &review_svc.FilesOfRequest{
		ReviewRef: "rev-1",
		Range:     review_svc.DiffRangeAll,
	}).Return(nil, &review_svc.HostUnavailableError{
		Reason: review_svc.HostUnavailableOtherDesktop,
		Detail: "host is on another desktop",
	})

	filesRes, err := a.ReviewFiles(ReviewFilesRequest{ReviewRef: "rev-1", Range: "all"})
	require.NoError(t, err)
	assert.False(t, filesRes.Ok)
	assert.Equal(t, "otherDesktop", filesRes.UnavailableReason)
	assert.Equal(t, "host is on another desktop", filesRes.UnavailableDetail)

	mockReview.EXPECT().Branches(gomock.Any(), &review_svc.BranchesRequest{ProjectID: 3}).
		Return(&review_svc.BranchesResult{
			Target:      review_svc.Target{Kind: sharedreview.HostServer},
			Heads:       []gitkit.Head{{Name: "main"}, {Name: "feat/a", Current: true}},
			DefaultBase: "main",
		}, nil)

	brRes, err := a.ReviewBranches(3)
	require.NoError(t, err)
	assert.True(t, brRes.Ok)
	assert.Equal(t, []string{"main", "feat/a"}, brRes.Branches)
	assert.Equal(t, "main", brRes.DefaultBase)
	assert.True(t, brRes.Hosted)

	mockReview.EXPECT().Branches(gomock.Any(), &review_svc.BranchesRequest{ProjectID: 4}).
		Return(nil, &review_svc.HostUnavailableError{
			Reason: review_svc.HostUnavailableOffline,
			Detail: "daemon offline",
		})

	brErr, err := a.ReviewBranches(4)
	require.NoError(t, err)
	assert.False(t, brErr.Ok)
	assert.Equal(t, "offline", brErr.UnavailableReason)
}

func TestReviewBindings_LookupConversations(t *testing.T) {
	a, _, _ := setupReviewBindingTest(t)
	ctrl := gomock.NewController(t)
	mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)
	prevSess := chat_repo.Session()
	chat_repo.RegisterSession(mockSess)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSess) })

	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-alive").Return(&chat_entity.Session{
		ID:          42,
		AgentStatus: "running",
		Updatetime:  1700000000000,
	}, nil)
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-gone").Return(nil, nil)

	res, err := a.ReviewLookupConversations([]string{"conv-alive", "conv-gone", "conv-alive", ""})
	require.NoError(t, err)
	require.Len(t, res, 2)
	assert.Equal(t, "conv-alive", res[0].Conversation)
	assert.True(t, res[0].Exists)
	assert.Equal(t, int64(42), res[0].SessionID)
	assert.Equal(t, "running", res[0].AgentStatus)

	assert.Equal(t, "conv-gone", res[1].Conversation)
	assert.False(t, res[1].Exists)
	assert.Equal(t, int64(0), res[1].SessionID)
}

func TestReviewBindings_ChunkedAttachmentUploadAndLimit(t *testing.T) {
	a, _, mockAtt := setupReviewBindingTest(t)

	// 正常分块上传：两块拼接落盘后交给 PutFile，并清理临时文件。
	uploadID, err := a.ReviewAttachmentBeginUpload("report.md", "text/markdown")
	require.NoError(t, err)
	require.NotEmpty(t, uploadID)

	require.NoError(t, a.ReviewAttachmentAppendChunk(uploadID, base64.StdEncoding.EncodeToString([]byte("# Hello\n"))))
	require.NoError(t, a.ReviewAttachmentAppendChunk(uploadID, base64.StdEncoding.EncodeToString([]byte("world"))))

	var capturedPath string
	var capturedBytes []byte
	mockAtt.EXPECT().PutFile(gomock.Any(), gomock.Any(), "report.md", "text/markdown").
		DoAndReturn(func(_ context.Context, path, name, mime string) (sharedreview.Attachment, error) {
			capturedPath = path
			b, rerr := os.ReadFile(path) //nolint:gosec // 测试自己的临时文件
			require.NoError(t, rerr)
			capturedBytes = b
			return sharedreview.Attachment{
				SHA256: strings.Repeat("a", 64),
				Name:   name,
				MIME:   mime,
				Size:   int64(len(b)),
			}, nil
		})
	mockAtt.EXPECT().HTTPHandler().Return(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).AnyTimes()

	dto, err := a.ReviewAttachmentFinishUpload(uploadID)
	require.NoError(t, err)
	assert.Equal(t, "# Hello\nworld", string(capturedBytes))
	assert.Equal(t, strings.Repeat("a", 64), dto.SHA256)
	assert.Contains(t, dto.URL, strings.Repeat("a", 64))

	// 临时文件应已被删除。
	_, statErr := os.Stat(capturedPath)
	assert.True(t, os.IsNotExist(statErr))

	// 超限边界：超过 25 MiB 立即拒绝并清理。
	bigID, err := a.ReviewAttachmentBeginUpload("huge.bin", "application/octet-stream")
	require.NoError(t, err)
	a.reviewAttachmentsMu.Lock()
	a.reviewUploads[bigID].written = sharedreview.MaxAttachmentBytes
	bigPath := a.reviewUploads[bigID].path
	a.reviewAttachmentsMu.Unlock()

	err = a.ReviewAttachmentAppendChunk(bigID, base64.StdEncoding.EncodeToString([]byte("x")))
	require.Error(t, err)
	_, statErr = os.Stat(bigPath)
	assert.True(t, os.IsNotExist(statErr))

	// 未知 uploadID 拒绝。
	err = a.ReviewAttachmentAppendChunk("no-such-id", base64.StdEncoding.EncodeToString([]byte("x")))
	require.Error(t, err)
}

func TestReviewBindings_AttachmentURLAndDownload(t *testing.T) {
	a, _, mockAtt := setupReviewBindingTest(t)

	hash := strings.Repeat("b", 64)
	mockAtt.EXPECT().HTTPHandler().Return(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/"+hash, r.URL.Path)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png-bytes"))
	})).AnyTimes()

	u, err := a.ReviewAttachmentURL(hash, "shot.png")
	require.NoError(t, err)
	require.Contains(t, u, hash)

	// 正确 token 可访问。
	resp, err := http.Get(u) //nolint:gosec
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "png-bytes", string(body))

	// 篡改 token 被拒绝。
	badURL := strings.Replace(u, "/"+a.reviewAttToken+"/", "/wrong-token/", 1)
	badResp, err := http.Get(badURL) //nolint:gosec
	require.NoError(t, err)
	_ = badResp.Body.Close()
	assert.Equal(t, http.StatusNotFound, badResp.StatusCode)

	// 下载：取消保存对话框返回 false。
	prevDialog := reviewSaveFileDialog
	t.Cleanup(func() { reviewSaveFileDialog = prevDialog })
	reviewSaveFileDialog = func(_ context.Context, _ string) (string, error) { return "", nil }
	saved, err := a.ReviewAttachmentDownload(hash, "shot.png")
	require.NoError(t, err)
	assert.False(t, saved)

	// 下载：确认路径后流式写入文件。
	dst := filepath.Join(t.TempDir(), "shot.png")
	reviewSaveFileDialog = func(_ context.Context, suggested string) (string, error) {
		assert.Equal(t, "shot.png", suggested)
		return dst, nil
	}
	mockAtt.EXPECT().Open(gomock.Any(), hash).Return(io.NopCloser(bytes.NewReader([]byte("saved-payload"))), nil, nil)
	saved, err = a.ReviewAttachmentDownload(hash, "shot.png")
	require.NoError(t, err)
	assert.True(t, saved)
	got, err := os.ReadFile(dst) //nolint:gosec // 测试自己的临时文件
	require.NoError(t, err)
	assert.Equal(t, "saved-payload", string(got))
}

type noopReviewTx struct{}

func (noopReviewTx) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func TestReviewBindings_OpenThreadAllAnchorsValidatedByRealService(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockReviews := mock_review_repo.NewMockReviewRepo(ctrl)
	mockThreads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	mockComments := mock_review_repo.NewMockReviewCommentRepo(ctrl)

	prevR, prevT, prevC := review_repo.Review(), review_repo.ReviewThread(), review_repo.ReviewComment()
	review_repo.RegisterReview(mockReviews)
	review_repo.RegisterReviewThread(mockThreads)
	review_repo.RegisterReviewComment(mockComments)
	t.Cleanup(func() {
		review_repo.RegisterReview(prevR)
		review_repo.RegisterReviewThread(prevT)
		review_repo.RegisterReviewComment(prevC)
	})

	prevSvc := review_svc.Default()
	review_svc.Register(review_svc.New(review_svc.Options{Tx: noopReviewTx{}}))
	t.Cleanup(func() { review_svc.Register(prevSvc) })

	a := NewApp(RuntimeModeHeadless)
	a.ctx = context.Background()

	openRow := &review_entity.Review{
		ID:           7,
		ProjectID:    1,
		Title:        "审阅标题",
		ReviewStatus: sharedreview.StatusPending,
		Round:        2,
		SyncMeta:     syncmeta_entity.SyncMeta{SyncID: "rev-7"},
	}

	// 六种锚点全部走真实 review_svc.OpenThread → pkg/syncwire/review.ValidateThread。
	validCases := []ReviewOpenThreadRequest{
		{ReviewRef: "rev-7", Anchor: "code", Path: "pkg/a.go", Side: "base", StartLine: 10, EndLine: 12, Body: "base line"},
		{ReviewRef: "rev-7", Anchor: "code", Path: "pkg/a.go", Side: "source", StartLine: 20, EndLine: 20, Body: "source line"},
		{ReviewRef: "rev-7", Anchor: "note_line", Side: "base", StartLine: 1, EndLine: 2, Body: "note base"},
		{ReviewRef: "rev-7", Anchor: "file_line", Path: "report.md", AttachmentSHA256: strings.Repeat("a", 64), Side: "source", StartLine: 3, EndLine: 4, Body: "doc line"},
		{ReviewRef: "rev-7", Anchor: "image", Path: "shot.png", AttachmentSHA256: strings.Repeat("b", 64), X: 40, Y: 60, Body: "pin"},
		{ReviewRef: "rev-7", Anchor: "file", Path: "archive.zip", AttachmentSHA256: strings.Repeat("c", 64), Body: "file note"},
		{ReviewRef: "rev-7", Anchor: "checklist", ItemID: "chk-1", Body: "checklist note"},
	}

	for _, req := range validCases {
		mockReviews.EXPECT().FindBySyncID(gomock.Any(), "rev-7").Return(openRow, nil)
		mockReviews.EXPECT().Find(gomock.Any(), int64(7)).Return(openRow, nil)
		mockThreads.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
		mockComments.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)

		res, err := a.ReviewOpenThread(req)
		require.NoError(t, err, "anchor=%s side=%s", req.Anchor, req.Side)
		require.NotNil(t, res)
	}

	// 非法 side（如 "old"/"new"）必须被真实共享规则拒掉。
	for _, badSide := range []string{"old", "new"} {
		mockReviews.EXPECT().FindBySyncID(gomock.Any(), "rev-7").Return(openRow, nil)
		_, err := a.ReviewOpenThread(ReviewOpenThreadRequest{
			ReviewRef: "rev-7",
			Anchor:    "code",
			Path:      "pkg/a.go",
			Side:      badSide,
			StartLine: 1,
			EndLine:   1,
			Body:      "bad",
		})
		require.Error(t, err, "side=%s must be rejected", badSide)
	}
}

func TestReviewBindings_ReviewsOfIssuesIncludesTitle(t *testing.T) {
	a, mockReview, _ := setupReviewBindingTest(t)

	mockReview.EXPECT().ReviewsOfIssues(gomock.Any(), []int64{10}).Return(map[int64][]*review_svc.IssueReviewChip{
		10: {{
			ReviewID:        1,
			ReviewSyncID:    "rev-1",
			ShortID:         "rev-1",
			Title:           "重构登录流程",
			Status:          sharedreview.StatusPending,
			Round:           2,
			UnresolvedCount: 1,
		}},
	}, nil)

	groups, err := a.ReviewsOfIssues([]int64{10})
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Len(t, groups[0].Reviews, 1)
	assert.Equal(t, "重构登录流程", groups[0].Reviews[0].Title)
}

func TestReviewBindings_RequestReviewAndCanRunAgrctl(t *testing.T) {
	a, mockReview, _ := setupReviewBindingTest(t)

	// 1. RequestReview 正常派发返回投递结果（含排队文案 Text）
	mockReview.EXPECT().RequestReview(gomock.Any(), &review_svc.RequestReviewRequest{
		SessionID: 42,
		HasCode:   true,
	}).Return(&review_svc.RequestReviewResult{
		Delivery: review_svc.DeliveryResult{
			Role:         review_svc.DeliveryRoleOrigin,
			Conversation: "conv-42",
			SessionID:    42,
			State:        review_svc.DeliveryStateQueued,
			QueueID:      "q-42",
			Text:         "请整理成审阅",
		},
	}, nil)

	res, err := a.ReviewRequestReview(42, true)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "queued", res.State)
	assert.Equal(t, "conv-42", res.Conversation)
	assert.Equal(t, "q-42", res.QueueID)
	assert.Equal(t, "请整理成审阅", res.Text)

	// 2. RequestReview 业务错误带 codedError 前缀
	mockReview.EXPECT().RequestReview(gomock.Any(), &review_svc.RequestReviewRequest{
		SessionID: 43,
		HasCode:   false,
	}).Return(nil, httputils.NewError(http.StatusConflict, code.ReviewArrangePending, "arrange pending"))

	_, err = a.ReviewRequestReview(43, false)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), CodedErrorPrefix))

	// 3. ReviewSessionCanRunAgrctl 直接委托给 review_svc.SessionArrangeStatus（含 arranging）
	mockReview.EXPECT().SessionArrangeStatus(gomock.Any(), int64(10)).Return(&review_svc.SessionArrangeStatus{
		CanRun:     false,
		ReasonCode: "codex_read_only",
		Reason:     "codex read-only sandbox cannot run agrctl",
		Arranging:  false,
	}, nil)

	capRO, err := a.ReviewSessionCanRunAgrctl(10)
	require.NoError(t, err)
	assert.False(t, capRO.CanRun)
	assert.Equal(t, "codex_read_only", capRO.ReasonCode)
	assert.False(t, capRO.Arranging)

	mockReview.EXPECT().SessionArrangeStatus(gomock.Any(), int64(11)).Return(&review_svc.SessionArrangeStatus{
		CanRun:    true,
		Arranging: true,
	}, nil)

	capCC, err := a.ReviewSessionCanRunAgrctl(11)
	require.NoError(t, err)
	assert.True(t, capCC.CanRun)
	assert.True(t, capCC.Arranging)

	// 4. MergeReview 同时返回 Delivery 与 Deliveries（含 Text）
	mockReview.EXPECT().Merge(gomock.Any(), &review_svc.MergeRequest{
		ReviewRef: "rev-1",
		Method:    "squash",
	}).Return(&review_svc.MergeResult{
		Merged: true,
		Delivery: &review_svc.DeliveryResult{
			Role:         review_svc.DeliveryRoleOrigin,
			State:        review_svc.DeliveryStateQueued,
			SessionID:    11,
			Conversation: "conv-11",
			QueueID:      "q-merge",
			Text:         "审阅已合并",
		},
	}, nil)

	mRes, err := a.MergeReview(ReviewMergeRequest{ReviewRef: "rev-1", Method: "squash"})
	require.NoError(t, err)
	require.Len(t, mRes.Deliveries, 1)
	assert.Equal(t, "q-merge", mRes.Deliveries[0].QueueID)
	assert.Equal(t, "审阅已合并", mRes.Deliveries[0].Text)

	// 5. 规格「对方版本过旧时显示「需要升级 agentred / 桌面端」」：合并被拒保留「版本过旧」，不并成「宿主不可用」
	mockReview.EXPECT().Merge(gomock.Any(), &review_svc.MergeRequest{ReviewRef: "rev-2", Method: "squash"}).
		Return(nil, &review_svc.HostUnavailableError{Reason: review_svc.HostUnavailableOutdated, Detail: "agentred protocol outdated"})
	oRes, err := a.MergeReview(ReviewMergeRequest{ReviewRef: "rev-2", Method: "squash"})
	require.NoError(t, err)
	assert.False(t, oRes.Ok)
	assert.Equal(t, "host_outdated", oRes.ErrorCode)
	assert.Equal(t, "agentred protocol outdated", oRes.Detail)
}
