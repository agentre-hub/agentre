package review_svc_test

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

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo/mock_issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo/mock_review_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo/mock_session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc/mock_attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type passTx struct{}

func (passTx) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

type fakeHost struct {
	target       review_svc.Target
	targetErr    error
	heads        review_svc.HostHeads
	headsErr     error
	rng          review_svc.HostRange
	rngErr       error
	file         review_svc.HostFile
	fileErr      error
	mergeRes     review_svc.HostMergeResult
	mergeErr     error
	upRes        review_svc.HostUpstreamResult
	upErr        error
	upURL        string
	upURLUnknown bool
	pushErr      error
	pushed       []string
}

func (f *fakeHost) ResolveTarget(_ context.Context, _, _ int64) (review_svc.Target, error) {
	return f.target, f.targetErr
}
func (f *fakeHost) Heads(_ context.Context, _ review_svc.Target) (review_svc.HostHeads, error) {
	return f.heads, f.headsErr
}
func (f *fakeHost) Range(_ context.Context, _ review_svc.Target, _, _ string, _ bool) (review_svc.HostRange, error) {
	return f.rng, f.rngErr
}
func (f *fakeHost) FileAt(_ context.Context, _ review_svc.Target, _, _ string) (review_svc.HostFile, error) {
	return f.file, f.fileErr
}
func (f *fakeHost) Merge(_ context.Context, _ review_svc.Target, _ review_svc.HostMergeRequest) (review_svc.HostMergeResult, error) {
	return f.mergeRes, f.mergeErr
}
func (f *fakeHost) PushSource(_ context.Context, _ review_svc.Target, branch string) error {
	f.pushed = append(f.pushed, branch)
	return f.pushErr
}
func (f *fakeHost) PushUpstream(_ context.Context, _ review_svc.Target, _ string) (review_svc.HostUpstreamResult, error) {
	return f.upRes, f.upErr
}

func (f *fakeHost) UpstreamURL(_ context.Context, _ review_svc.Target) (string, bool) {
	return f.upURL, !f.upURLUnknown
}

type deliveredCall struct {
	target review_svc.DeliveryTarget
	text   string
	images []chat_svc.SendImage
}

type fakeMessenger struct {
	mu            sync.Mutex
	deliverFn     func(target review_svc.DeliveryTarget, text string, images []chat_svc.SendImage) review_svc.DeliveryResult
	delivered     []deliveredCall
	cancelErr     error
	canceled      [][2]string
	stopErr       error
	stopped       []string
	exists        map[string]bool
	canRunAgrctl  bool
	cantRunReason string
	acceptsImages map[string]bool
}

func (f *fakeMessenger) Deliver(_ context.Context, target review_svc.DeliveryTarget, text string, images []chat_svc.SendImage) review_svc.DeliveryResult {
	f.mu.Lock()
	f.delivered = append(f.delivered, deliveredCall{target: target, text: text, images: images})
	fn := f.deliverFn
	f.mu.Unlock()
	if fn != nil {
		return fn(target, text, images)
	}
	conv := target.Conversation
	if conv == "" {
		conv = "conv-new-" + target.AgentSyncID
	}
	return review_svc.DeliveryResult{
		Role:              target.Role,
		State:             review_svc.DeliveryStateSent,
		Conversation:      conv,
		AgentID:           target.AgentID,
		AgentSyncID:       target.AgentSyncID,
		DeviceFingerprint: devicefp.Carrier("sha256:local"),
		Title:             target.Title,
	}
}

func (f *fakeMessenger) CancelQueued(_ context.Context, conversation, queueID string) error {
	f.mu.Lock()
	f.canceled = append(f.canceled, [2]string{conversation, queueID})
	err := f.cancelErr
	f.mu.Unlock()
	return err
}

func (f *fakeMessenger) Stop(_ context.Context, conversation string) error {
	f.mu.Lock()
	f.stopped = append(f.stopped, conversation)
	err := f.stopErr
	f.mu.Unlock()
	return err
}

func (f *fakeMessenger) SessionExists(_ context.Context, conversation string) (bool, error) {
	if f.exists == nil {
		return conversation != "", nil
	}
	return f.exists[conversation], nil
}

func (f *fakeMessenger) CanRunAgrctl(_ context.Context, _ int64) (bool, string, error) {
	return f.canRunAgrctl, f.cantRunReason, nil
}

func (f *fakeMessenger) SessionAcceptsImages(_ context.Context, conversation string) (bool, error) {
	if f.acceptsImages == nil {
		return false, nil
	}
	return f.acceptsImages[conversation], nil
}

type fakeIssueMover struct {
	mu    sync.Mutex
	moves [][2]any
	err   error
}

func (f *fakeIssueMover) MoveStage(_ context.Context, issueID int64, stage string) error {
	f.mu.Lock()
	f.moves = append(f.moves, [2]any{issueID, stage})
	err := f.err
	f.mu.Unlock()
	return err
}

type reviewTestEnv struct {
	ctx        context.Context
	ctrl       *gomock.Controller
	reviews    *mock_review_repo.MockReviewRepo
	activities *mock_review_repo.MockReviewActivityRepo
	threads    *mock_review_repo.MockReviewThreadRepo
	comments   *mock_review_repo.MockReviewCommentRepo
	marks      *mock_review_repo.MockReviewMarkRepo
	sessions   *mock_chat_repo.MockSessionRepo
	agents     *mock_agent_repo.MockAgentRepo
	issues     *mock_issue_repo.MockIssueRepo
	links      *mock_session_issue_link_repo.MockSessionIssueLinkRepo
	atts       *mock_attachment_svc.MockAttachmentSvc
	host       *fakeHost
	messenger  *fakeMessenger
	issueMover *fakeIssueMover
	now        int64
	svc        review_svc.ReviewSvc
}

func newReviewTestEnv(t *testing.T) *reviewTestEnv {
	t.Helper()
	ctrl := gomock.NewController(t)
	env := &reviewTestEnv{
		ctx:        context.Background(),
		ctrl:       ctrl,
		reviews:    mock_review_repo.NewMockReviewRepo(ctrl),
		activities: mock_review_repo.NewMockReviewActivityRepo(ctrl),
		threads:    mock_review_repo.NewMockReviewThreadRepo(ctrl),
		comments:   mock_review_repo.NewMockReviewCommentRepo(ctrl),
		marks:      mock_review_repo.NewMockReviewMarkRepo(ctrl),
		sessions:   mock_chat_repo.NewMockSessionRepo(ctrl),
		agents:     mock_agent_repo.NewMockAgentRepo(ctrl),
		issues:     mock_issue_repo.NewMockIssueRepo(ctrl),
		links:      mock_session_issue_link_repo.NewMockSessionIssueLinkRepo(ctrl),
		atts:       mock_attachment_svc.NewMockAttachmentSvc(ctrl),
		host:       &fakeHost{target: review_svc.Target{Kind: sharedreview.HostMachine, Path: "/repo"}},
		messenger:  &fakeMessenger{canRunAgrctl: true},
		issueMover: &fakeIssueMover{},
		now:        1700000000000,
	}

	prevRev := review_repo.Review()
	prevAct := review_repo.ReviewActivity()
	prevTh := review_repo.ReviewThread()
	prevCm := review_repo.ReviewComment()
	prevMk := review_repo.ReviewMark()
	prevSess := chat_repo.Session()
	prevAg := agent_repo.Agent()
	prevIss := issue_repo.Issue()
	prevLinks := session_issue_link_repo.SessionIssueLink()

	review_repo.RegisterReview(env.reviews)
	review_repo.RegisterReviewActivity(env.activities)
	review_repo.RegisterReviewThread(env.threads)
	review_repo.RegisterReviewComment(env.comments)
	review_repo.RegisterReviewMark(env.marks)
	chat_repo.RegisterSession(env.sessions)
	agent_repo.RegisterAgent(env.agents)
	issue_repo.RegisterIssue(env.issues)
	session_issue_link_repo.RegisterSessionIssueLink(env.links)

	t.Cleanup(func() {
		review_repo.RegisterReview(prevRev)
		review_repo.RegisterReviewActivity(prevAct)
		review_repo.RegisterReviewThread(prevTh)
		review_repo.RegisterReviewComment(prevCm)
		review_repo.RegisterReviewMark(prevMk)
		chat_repo.RegisterSession(prevSess)
		agent_repo.RegisterAgent(prevAg)
		issue_repo.RegisterIssue(prevIss)
		session_issue_link_repo.RegisterSessionIssueLink(prevLinks)
	})

	env.svc = review_svc.New(review_svc.Options{
		Host:        env.host,
		Messenger:   env.messenger,
		Attachments: env.atts,
		Issues:      env.issueMover,
		Tx:          passTx{},
		Now:         func() int64 { return env.now },
	})
	return env
}

func errCodeOf(err error) int {
	var he *httputils.Error
	if errors.As(err, &he) {
		return he.Code
	}
	return 0
}

func makeReviewEntity(id int64, status string, hasCode bool, reviewers []sharedreview.Reviewer) *review_entity.Review {
	r := &review_entity.Review{
		ID:                 id,
		ProjectID:          3,
		Title:              "测试审阅",
		OriginKind:         sharedreview.OriginSession,
		OriginAgentID:      2,
		OriginAgentSyncID:  "ag-origin",
		OriginConversation: "conv-origin",
		OriginTitle:        "来源会话",
		IssueID:            99,
		IssueSyncID:        "iss-99",
		ReviewStatus:       status,
		Round:              1,
		Status:             1,
		SyncMeta:           syncmeta_entity.SyncMeta{SyncID: "01REVIEWSYNCID00000001"},
	}
	if hasCode {
		r.SourceBranch = "feat/demo"
		r.BaseBranch = "main"
		r.HostKind = sharedreview.HostMachine
		r.HostPath = "/repo"
		r.HeadSHA = "bbbbbbb2"
		if status == sharedreview.StatusApproved {
			r.ApprovedHead = "bbbbbbb2"
		}
	}
	if len(reviewers) == 0 {
		reviewers = []sharedreview.Reviewer{{Kind: sharedreview.ActorUser}}
	}
	_ = r.SetReviewers(reviewers)
	return r
}

func TestCreate_CodeAndNoCode_IssueLink_HostingPush(t *testing.T) {
	Convey("Given review_svc.Create", t, func() {
		Convey("When 从会话发起带代码审阅且关联唯一任务、启用托管推送成功时，Then 推送分支、落库、联动任务进待审并派发 agent 审阅者", func() {
			env := newReviewTestEnv(t)
			env.host.target = review_svc.Target{Kind: sharedreview.HostServer, Path: "/srv/repo"}
			env.host.rng = review_svc.HostRange{
				MergeBase: "aaaaaaa1",
				BaseSHA:   "ccccccc3",
				Head:      "bbbbbbb2",
				Commits:   []sharedreview.CommitInfo{{SHA: "bbbbbbb2", Subject: "feat: review"}},
			}
			env.sessions.EXPECT().Find(env.ctx, int64(10)).Return(&chat_entity.Session{
				ID:             10,
				ProjectID:      3,
				AgentID:        2,
				ConversationID: "conv-origin",
				Title:          "做审阅",
			}, nil)
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{
				ID: 2, Name: "Coder", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-coder"},
			}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, int64(5)).Return(&agent_entity.Agent{
				ID: 5, Name: "Reviewer", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-rev"},
			}, nil).AnyTimes()
			env.links.EXPECT().ListBySession(env.ctx, int64(10)).Return([]*session_issue_link_entity.SessionIssueLink{
				{SessionID: 10, IssueID: 99},
			}, nil)
			env.issues.EXPECT().Find(env.ctx, int64(99)).Return(&issue_entity.Issue{
				ID: 99, Title: "任务99", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "iss-99"},
			}, nil)
			env.reviews.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, r *review_entity.Review) error {
				r.ID = 1
				r.EnsureSyncID()
				return nil
			})
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *review_entity.Activity) error {
				a.ID = 10
				So(a.HeadSHA, ShouldEqual, "bbbbbbb2")
				So(a.BaseSHA, ShouldEqual, "ccccccc3") // 基线分支当时的提交，不是分叉点
				a.EnsureSyncID()
				return nil
			})
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-rev": 5, "ag-coder": 2}, nil).AnyTimes()

			res, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID:       3,
				Title:           "审阅测试",
				Note:            "请审阅",
				SourceBranch:    "feat/review",
				BaseBranch:      "main",
				OriginKind:      sharedreview.OriginSession,
				OriginSessionID: 10,
				Reviewers: []sharedreview.Reviewer{
					{Kind: sharedreview.ActorUser},
					{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev"},
				},
			})
			So(err, ShouldBeNil)
			So(res.Review.ID, ShouldEqual, 1)
			So(res.Review.IssueID, ShouldEqual, 99)
			So(res.Review.Status, ShouldEqual, sharedreview.StatusPending)
			So(env.host.pushed, ShouldResemble, []string{"feat/review"})
			So(env.issueMover.moves, ShouldHaveLength, 1)
			So(env.issueMover.moves[0][1], ShouldEqual, sharedreview.StageReview)
			So(res.Deliveries, ShouldHaveLength, 1)
			So(res.Deliveries[0].Role, ShouldEqual, review_svc.DeliveryRoleReviewer)
			So(res.Deliveries[0].Conversation, ShouldEqual, "conv-new-ag-rev")
		})

		Convey("When 托管项目推送源分支失败时，Then 拒绝发起并返回 ReviewPushFailed", func() {
			env := newReviewTestEnv(t)
			env.host.target = review_svc.Target{Kind: sharedreview.HostServer, Path: "/srv/repo"}
			env.host.pushErr = errors.New("remote rejected")
			env.sessions.EXPECT().Find(env.ctx, int64(10)).Return(&chat_entity.Session{
				ID:             10,
				ProjectID:      3,
				AgentID:        2,
				ConversationID: "conv-origin",
			}, nil)
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil)
			env.links.EXPECT().ListBySession(env.ctx, int64(10)).Return(nil, nil)

			_, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID:       3,
				Title:           "推失败",
				SourceBranch:    "feat/fail",
				BaseBranch:      "main",
				OriginKind:      sharedreview.OriginSession,
				OriginSessionID: 10,
				Reviewers:       []sharedreview.Reviewer{{Kind: sharedreview.ActorUser}},
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewPushFailed)
			// 规格「推送失败则不创建审阅并返回原因」
			So(err.Error(), ShouldContainSubstring, "remote rejected")
		})

		Convey("When 源分支在宿主上不存在时，Then 拒绝发起并在错误里说明原因", func() {
			env := newReviewTestEnv(t)
			env.host.target = review_svc.Target{Kind: sharedreview.HostMachine, DeviceFingerprint: "sha256:self", Path: "/repo"}
			env.host.rngErr = &review_svc.HostUnavailableError{Reason: review_svc.HostUnavailableMissing, Detail: `ref "feat/gone" not found`}

			_, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID:    3,
				Title:        "源分支不存在",
				SourceBranch: "feat/gone",
				BaseBranch:   "main",
				Reviewers:    []sharedreview.Reviewer{{Kind: sharedreview.ActorUser}},
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewHostUnavailableDetail)
			So(err.Error(), ShouldContainSubstring, `ref "feat/gone" not found`)
		})

		Convey("When 既没指定项目、来源会话也不属于任何项目时，Then 拒绝发起（审阅必须属于一个项目）", func() {
			env := newReviewTestEnv(t)
			env.sessions.EXPECT().Find(env.ctx, int64(12)).Return(&chat_entity.Session{
				ID: 12, ConversationID: "conv-12", Title: "无项目会话",
			}, nil)
			env.links.EXPECT().ListBySession(env.ctx, int64(12)).Return(nil, nil).AnyTimes()
			_, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				Title:           "无项目",
				Note:            "看看这份说明",
				OriginKind:      sharedreview.OriginSession,
				OriginSessionID: 12,
				Reviewers:       []sharedreview.Reviewer{{Kind: sharedreview.ActorUser}},
			})
			So(errCodeOf(err), ShouldEqual, code.InvalidParameter)
		})

		Convey("When 发起无代码审阅且没有交付内容时，Then 返回 ReviewNothingToReview", func() {
			env := newReviewTestEnv(t)
			_, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID: 3,
				Title:     "空审阅",
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewNothingToReview)
		})
	})
}

func TestReady_NextRoundAndHostingPushFailure(t *testing.T) {
	Convey("Given review_svc.Ready", t, func() {
		Convey("When 请求重审进入第 2 轮且审阅者已有会话时，Then 向原审阅者会话发 NextRoundPrompt 并把任务推回 review", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusChanges, false, []sharedreview.Reviewer{
				{Kind: sharedreview.ActorUser},
				{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev", Conversation: "conv-rev-1"},
			})
			env.messenger.exists = map[string]bool{"conv-rev-1": true}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1, Note: "第一轮"},
			}, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-rev": 5}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 5, Name: "Rev"}, nil).AnyTimes()

			res, err := env.svc.Ready(env.ctx, &review_svc.ReadyRequest{
				ReviewID: 1,
				Note:     "第二轮已修改",
			})
			So(err, ShouldBeNil)
			So(res.Review.Round, ShouldEqual, 2)
			So(res.Review.Status, ShouldEqual, sharedreview.StatusPending)
			So(env.issueMover.moves, ShouldHaveLength, 1)
			So(env.issueMover.moves[0][1], ShouldEqual, sharedreview.StageReview)
			So(res.Deliveries, ShouldHaveLength, 1)
			So(res.Deliveries[0].Conversation, ShouldEqual, "conv-rev-1")
			So(env.messenger.delivered[0].text, ShouldContainSubstring, "第 2 轮")
		})

		Convey("When 托管项目 Ready 推送源分支失败时，Then 返回 ReviewPushFailed", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusChanges, true, nil)
			row.HostKind = sharedreview.HostServer
			env.host.pushErr = errors.New("network")
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.sessions.EXPECT().FindByConversationID(env.ctx, "conv-origin").Return(nil, nil)

			_, err := env.svc.Ready(env.ctx, &review_svc.ReadyRequest{
				ReviewID: 1,
				Note:     "更新",
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewPushFailed)
			So(err.Error(), ShouldContainSubstring, "network")
		})

		Convey("When 托管项目的审阅还在待审（或已合并）时请求重审，Then 先按状态拒绝，不把源分支推到托管仓库", func() {
			for _, st := range []string{sharedreview.StatusPending, sharedreview.StatusMerged} {
				env := newReviewTestEnv(t)
				row := makeReviewEntity(1, st, true, nil)
				row.HostKind = sharedreview.HostServer
				env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
				env.sessions.EXPECT().FindByConversationID(env.ctx, "conv-origin").Return(nil, nil).AnyTimes()

				_, err := env.svc.Ready(env.ctx, &review_svc.ReadyRequest{ReviewID: 1, Note: "更新"})
				So(err, ShouldNotBeNil)
				So(errCodeOf(err), ShouldBeIn, []int{code.ReviewWrongStatus, code.ReviewNotOpen})
				So(env.host.pushed, ShouldBeEmpty)
			}
		})
	})
}

func TestSubmit_Matrix_Fixer_MultiReviewer_NoCode_DraftMarks(t *testing.T) {
	Convey("Given review_svc.Submit 覆盖各状态、操作者、修复人与无代码分支", t, func() {
		Convey("When 来源会话已删且未指定修复人时提交需修改，Then 返回 ReviewNeedsFixer", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			env.messenger.exists = map[string]bool{"conv-origin": false}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)

			_, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID: 1,
				Verdict:  sharedreview.VerdictChanges,
				Summary:  "请修",
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewNeedsFixer)
		})

		Convey("When 指定了修复人（即便原会话仍在），Then 始终为该修复人新开会话并覆盖审阅来源会话与设备", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.agents.EXPECT().Find(env.ctx, int64(7)).Return(&agent_entity.Agent{
				ID: 7, Name: "Fixer", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-fixer"},
			}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{
				ID: 2, Name: "Origin", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-origin"},
			}, nil).AnyTimes()
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1},
			}, nil)
			env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil).Times(2) // 一次状态，一次写回新来源会话
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-fixer": 7}, nil).AnyTimes()

			res, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID:   1,
				Verdict:    sharedreview.VerdictChanges,
				Summary:    "交给 Fixer 修",
				FixAgentID: 7,
			})
			So(err, ShouldBeNil)
			So(res.Delivery, ShouldNotBeNil)
			So(res.Delivery.Conversation, ShouldEqual, "conv-new-ag-fixer")
			So(res.Review.OriginConversation, ShouldEqual, "conv-new-ag-fixer")
			So(res.Review.OriginAgentSyncID, ShouldEqual, "ag-fixer")
			So(env.messenger.delivered[0].target.Conversation, ShouldEqual, "")
		})

		Convey("When agent 发起、没有会话的审阅提交需修改且未另选修复人，Then 为发起 agent 新开会话投递并记为来源会话", func() {
			// 规格「修改人（有来源会话或发起 agent 时直接显示…）」：发起 agent 就是修改人，消息不能被丢掉。
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			row.OriginKind = sharedreview.OriginAgent
			row.OriginConversation = ""
			row.OriginTitle = ""
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{
				ID: 2, Name: "Origin", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-origin"},
			}, nil).AnyTimes()
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1},
			}, nil)
			env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil).Times(2)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-origin": 2}, nil).AnyTimes()

			res, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID: 1,
				Verdict:  sharedreview.VerdictChanges,
				Summary:  "请修",
			})
			So(err, ShouldBeNil)
			So(res.Delivery, ShouldNotBeNil)
			So(env.messenger.delivered, ShouldHaveLength, 1)
			So(env.messenger.delivered[0].target.AgentSyncID, ShouldEqual, "ag-origin")
			So(env.messenger.delivered[0].target.Conversation, ShouldEqual, "")
			So(res.Review.OriginConversation, ShouldEqual, "conv-new-ag-origin")
		})

		Convey("When 投递失败时，Then 审阅状态变更仍保留不回滚且返回 DeliveryStateFailed", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.messenger.deliverFn = func(target review_svc.DeliveryTarget, _ string, _ []chat_svc.SendImage) review_svc.DeliveryResult {
				return review_svc.DeliveryResult{Role: target.Role, State: review_svc.DeliveryStateFailed, Err: "daemon offline"}
			}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1},
			}, nil)
			env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil).AnyTimes()

			res, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID: 1,
				Verdict:  sharedreview.VerdictChanges,
				Summary:  "需要修改",
			})
			So(err, ShouldBeNil)
			So(res.Review.Status, ShouldEqual, sharedreview.StatusChanges)
			So(res.Delivery.State, ShouldEqual, review_svc.DeliveryStateFailed)
			So(res.Delivery.Err, ShouldEqual, "daemon offline")
		})

		Convey("When 无代码审阅通过时，Then 联动任务进 done 并向来源会话发 ApprovedMessage；后续改需修改时任务回 doing", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil).Times(2)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1, Note: "报告"},
			}, nil).Times(2)
			env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
			env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
			env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil).Times(2)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil).Times(2)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil).AnyTimes()

			res1, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID:    1,
				Verdict:     sharedreview.VerdictApprove,
				ViewedRound: 1,
			})
			So(err, ShouldBeNil)
			So(res1.Review.Status, ShouldEqual, sharedreview.StatusApproved)
			So(env.issueMover.moves, ShouldHaveLength, 1)
			So(env.issueMover.moves[0][1], ShouldEqual, sharedreview.StageDone)
			So(env.messenger.delivered, ShouldHaveLength, 1)
			So(env.messenger.delivered[0].text, ShouldContainSubstring, "通过")

			res2, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID: 1,
				Verdict:  sharedreview.VerdictChanges,
				Summary:  "补一页图表",
			})
			So(err, ShouldBeNil)
			So(res2.Review.Status, ShouldEqual, sharedreview.StatusChanges)
			So(env.issueMover.moves, ShouldHaveLength, 2)
			So(env.issueMover.moves[1][1], ShouldEqual, sharedreview.StageDoing)
		})

		Convey("When 跨轮留下的草稿清单标记在提交时：未变条目沿用到当前轮发布，已变条目丢弃删除", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			row.Round = 2
			r1 := &review_entity.Activity{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1}
			_ = r1.SetChecklist([]sharedreview.ChecklistItem{
				{ID: "i1", Title: "项1", State: sharedreview.ItemDone},
				{ID: "i2", Title: "项2旧", State: sharedreview.ItemDone},
			})
			r2 := &review_entity.Activity{ID: 2, ReviewID: 1, Kind: sharedreview.ActivityPushed, Round: 2}
			_ = r2.SetChecklist([]sharedreview.ChecklistItem{
				{ID: "i1", Title: "项1", State: sharedreview.ItemDone},
				{ID: "i2", Title: "项2新内容", State: sharedreview.ItemDone},
			})
			dmCarry := &review_entity.Mark{
				ID: 11, ReviewID: 1, Round: 1, ItemID: "i1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkApproved, Draft: true,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "m-carry"},
			}
			dmDiscard := &review_entity.Mark{
				ID: 12, ReviewID: 1, Round: 1, ItemID: "i2", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkChanges, Draft: true,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "m-discard"},
			}

			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{r1, r2}, nil)
			env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
			env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Mark{dmCarry, dmDiscard}, nil)
			env.marks.EXPECT().Update(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, m *review_entity.Mark) error {
				So(m.ID, ShouldEqual, int64(11))
				So(m.Round, ShouldEqual, 2)
				So(m.Draft, ShouldBeFalse)
				return nil
			})
			env.marks.EXPECT().Delete(env.ctx, int64(12)).Return(nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil).AnyTimes()

			// 因为 i2 的「要改」草稿已随内容变更被丢弃，所以本次 approve 允许通过！
			res, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				ReviewID:    1,
				Verdict:     sharedreview.VerdictApprove,
				ViewedRound: 2,
			})
			So(err, ShouldBeNil)
			So(res.Review.Status, ShouldEqual, sharedreview.StatusApproved)
		})

		Convey("When agent 审阅者提交结论：改变状态为需修改时发送消息；用户已给过结论后 agent 结论仅记录不发消息", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, []sharedreview.Reviewer{
				{Kind: sharedreview.ActorUser},
				{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev"},
			})
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil).Times(2)
			env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1},
			}, nil).Times(2)
			env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
			env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
			env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil).Times(2)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil).Times(2)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-rev": 5}, nil).AnyTimes()
			env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 5, Name: "Rev"}, nil).AnyTimes()

			// 1) agent 审阅者先要求修改 → 状态从 pending 变为 changes → 发 ChangesMessage。
			res1, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				Actor:    review_svc.Actor{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev"},
				ReviewID: 1,
				Verdict:  sharedreview.VerdictChanges,
				Summary:  "agent 发现 bug",
			})
			So(err, ShouldBeNil)
			So(res1.Review.Status, ShouldEqual, sharedreview.StatusChanges)
			So(env.messenger.delivered, ShouldHaveLength, 1)

			// 2) 用户已通过后，agent 再提交 changes → 仅记录不改变状态也不发消息。
			row.ReviewStatus = sharedreview.StatusApproved
			row.HumanVerdict = sharedreview.VerdictApprove
			row.HumanVerdictRound = 1
			res2, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
				Actor:    review_svc.Actor{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev"},
				ReviewID: 1,
				Verdict:  sharedreview.VerdictChanges,
				Summary:  "迟到的意见",
			})
			So(err, ShouldBeNil)
			So(res2.Review.Status, ShouldEqual, sharedreview.StatusApproved)
			So(env.messenger.delivered, ShouldHaveLength, 1) // 没有新投递
		})
	})
}

func TestRemoveReviewer_StopsSessionAndTriggersApprovedFollowUp(t *testing.T) {
	Convey("Given 两名审阅者（用户已通过、agent 尚未裁决）的无代码审阅", t, func() {
		env := newReviewTestEnv(t)
		row := makeReviewEntity(1, sharedreview.StatusPending, false, []sharedreview.Reviewer{
			{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev1", Verdict: sharedreview.VerdictApprove, VerdictRound: 1},
			{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev2", Conversation: "conv-rev2"},
		})
		env.messenger.exists = map[string]bool{"conv-origin": true}
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
		env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
		env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
		env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil).AnyTimes()

		res, err := env.svc.RemoveReviewer(env.ctx, &review_svc.RemoveReviewerRequest{
			ReviewID:    1,
			Kind:        sharedreview.ActorAgent,
			AgentSyncID: "ag-rev2",
		})
		So(err, ShouldBeNil)
		So(env.messenger.stopped, ShouldResemble, []string{"conv-rev2"})
		So(res.Review.Status, ShouldEqual, sharedreview.StatusApproved)
		So(env.issueMover.moves, ShouldHaveLength, 1)
		So(env.issueMover.moves[0][1], ShouldEqual, sharedreview.StageDone)
		So(env.messenger.delivered, ShouldHaveLength, 1)
	})
}

func TestRemoveReviewer_RefusedRemovalKeepsSessionRunning(t *testing.T) {
	Convey("Given 一位已给出结论、会话仍在运行的 agent 审阅者和一位尚未裁决的审阅者", t, func() {
		env := newReviewTestEnv(t)
		row := makeReviewEntity(1, sharedreview.StatusPending, true, []sharedreview.Reviewer{
			{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev1", Verdict: sharedreview.VerdictApprove, VerdictRound: 1, Conversation: "conv-rev1"},
			{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev2", Conversation: "conv-rev2"},
		})
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)

		Convey("When 移开已给结论的审阅者被拒绝，Then 返回错误且不停止它的会话", func() {
			_, err := env.svc.RemoveReviewer(env.ctx, &review_svc.RemoveReviewerRequest{
				ReviewID:    1,
				Kind:        sharedreview.ActorAgent,
				AgentSyncID: "ag-rev1",
			})
			So(err, ShouldNotBeNil)
			So(env.messenger.stopped, ShouldBeEmpty)
		})
	})
}

func TestClose_MovesNoIssue(t *testing.T) {
	Convey("Given Close 不移动任务", t, func() {
		env := newReviewTestEnv(t)
		env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
		env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil).AnyTimes()

		Convey("When Close 关闭审阅时，Then 不移动关联任务阶段", func() {
			openRow := makeReviewEntity(2, sharedreview.StatusPending, true, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(2)).Return(openRow, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)

			res, err := env.svc.Close(env.ctx, &review_svc.CloseRequest{ReviewID: 2})
			So(err, ShouldBeNil)
			So(res.Review.Status, ShouldEqual, sharedreview.StatusClosed)
			So(env.issueMover.moves, ShouldBeEmpty)
		})
	})
}

func TestGet_DraftVisibility_UserVsAgent(t *testing.T) {
	Convey("Given 包含草稿对话串与草稿标记的审阅", t, func() {
		env := newReviewTestEnv(t)
		row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
		r1 := &review_entity.Activity{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1}
		_ = r1.SetChecklist([]sharedreview.ChecklistItem{{ID: "c1", Title: "项1", State: sharedreview.ItemDone}})
		threads := []*review_entity.Thread{
			{ID: 10, ReviewID: 1, Round: 1, Anchor: sharedreview.AnchorCode, Path: "a.go", Draft: true, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "th-draft"}},
			{ID: 11, ReviewID: 1, Round: 1, Anchor: sharedreview.AnchorCode, Path: "b.go", Draft: false, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "th-pub"}},
		}
		marks := []*review_entity.Mark{
			{ID: 20, ReviewID: 1, Round: 1, ItemID: "c1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkChanges, Draft: true},
		}

		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil).Times(2)
		env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{r1}, nil).Times(2)
		env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(threads, nil).Times(2)
		env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil).Times(2)
		env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(marks, nil).Times(2)
		env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-rev": 5}, nil).AnyTimes()
		env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 5, Name: "Rev"}, nil).AnyTimes()

		userDetail, err := env.svc.Get(env.ctx, &review_svc.GetRequest{ReviewID: 1, Actor: review_svc.Actor{Kind: sharedreview.ActorUser}})
		So(err, ShouldBeNil)
		So(userDetail.Threads, ShouldHaveLength, 2)
		So(userDetail.Review.DraftCount, ShouldEqual, 1)
		So(userDetail.Checklist[0].EffectiveMark, ShouldEqual, sharedreview.MarkChanges)

		agentDetail, err := env.svc.Get(env.ctx, &review_svc.GetRequest{
			ReviewID: 1,
			Actor:    review_svc.Actor{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev"},
		})
		So(err, ShouldBeNil)
		So(agentDetail.Threads, ShouldHaveLength, 1)
		So(agentDetail.Threads[0].SyncID, ShouldEqual, "th-pub")
		So(agentDetail.Checklist[0].EffectiveMark, ShouldEqual, sharedreview.MarkNone)
	})
}

func TestConcurrency_SameReviewSerialized(t *testing.T) {
	Convey("Given 同一篇审阅上的两个并发写动作", t, func() {
		env := newReviewTestEnv(t)
		var inFlight atomic.Int32
		var overlap atomic.Int32

		env.reviews.EXPECT().Find(env.ctx, int64(1)).DoAndReturn(func(_ context.Context, _ int64) (*review_entity.Review, error) {
			if inFlight.Add(1) > 1 {
				overlap.Add(1)
			}
			time.Sleep(15 * time.Millisecond)
			return makeReviewEntity(1, sharedreview.StatusPending, false, nil), nil
		}).Times(2)
		env.reviews.EXPECT().Update(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, _ *review_entity.Review) error {
			inFlight.Add(-1)
			return nil
		}).Times(2)
		env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil).Times(2)
		env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
		env.agents.EXPECT().Find(env.ctx, gomock.Any()).Return(&agent_entity.Agent{ID: 2, Name: "Coder"}, nil).AnyTimes()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = env.svc.Close(env.ctx, &review_svc.CloseRequest{ReviewID: 1})
		}()
		go func() {
			defer wg.Done()
			_, _ = env.svc.Close(env.ctx, &review_svc.CloseRequest{ReviewID: 1})
		}()
		wg.Wait()

		So(overlap.Load(), ShouldEqual, int32(0))
	})
}

func TestCreate_LocalSessionOriginDeviceFingerprint(t *testing.T) {
	Convey("Given review_svc.Create 从会话发起无代码审阅", t, func() {
		env := newReviewTestEnv(t)
		mockRD := mock_remote_device_svc.NewMockRemoteDeviceSvc(env.ctrl)
		prevRD := remote_device_svc.Default()
		remote_device_svc.SetDefault(mockRD)
		t.Cleanup(func() { remote_device_svc.SetDefault(prevRD) })

		Convey("When 来源会话运行在本机桌面（ExecDeviceFingerprint 为空）时，Then 回填本机设备指纹作为 OriginDeviceFingerprint", func() {
			mockRD.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:desktop-self"), nil).AnyTimes()
			env.sessions.EXPECT().Find(env.ctx, int64(5)).Return(&chat_entity.Session{
				ID:             5,
				ProjectID:      3,
				AgentID:        2,
				ConversationID: "conv-local-5",
				Title:          "设计文档",
			}, nil)
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{
				ID: 2, Name: "Coder", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-coder"},
			}, nil).AnyTimes()
			env.links.EXPECT().ListBySession(env.ctx, int64(5)).Return(nil, nil)
			var saved *review_entity.Review
			env.reviews.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, r *review_entity.Review) error {
				r.ID = 5
				r.EnsureSyncID()
				saved = r
				return nil
			})
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-coder": 2}, nil).AnyTimes()

			res, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID:       3,
				Title:           "Export command design doc",
				Note:            "请审阅设计文档",
				OriginKind:      sharedreview.OriginSession,
				OriginSessionID: 5,
			})
			So(err, ShouldBeNil)
			So(saved.OriginDeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:desktop-self"))
			So(res.Review.OriginDeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:desktop-self"))
		})

		Convey("When 来源会话运行在远端 agentred（ExecDeviceFingerprint 非空）时，Then 保留远端设备指纹", func() {
			env.sessions.EXPECT().Find(env.ctx, int64(6)).Return(&chat_entity.Session{
				ID:                    6,
				ProjectID:             3,
				AgentID:               2,
				ConversationID:        "conv-remote-6",
				Title:                 "远端会话",
				ExecDeviceFingerprint: devicefp.Carrier("sha256:agentred-box"),
			}, nil)
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{
				ID: 2, Name: "Coder", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-coder"},
			}, nil).AnyTimes()
			env.links.EXPECT().ListBySession(env.ctx, int64(6)).Return(nil, nil)
			var saved *review_entity.Review
			env.reviews.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, r *review_entity.Review) error {
				r.ID = 6
				r.EnsureSyncID()
				saved = r
				return nil
			})
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-coder": 2}, nil).AnyTimes()

			res, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID:       3,
				Title:           "Remote review",
				Note:            "请审阅",
				OriginKind:      sharedreview.OriginSession,
				OriginSessionID: 6,
			})
			So(err, ShouldBeNil)
			So(saved.OriginDeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:agentred-box"))
			So(res.Review.OriginDeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:agentred-box"))
		})
	})
}

func TestPendingCommits_TellsWhereMergeWillPush(t *testing.T) {
	Convey("Given 已通过的审阅，When 查源分支状态，Then 一并说明合并会推到哪里：托管看上游，机器看 origin 有没有基线", t, func() {
		for _, c := range []struct {
			name, status, hostKind, upstream string
			upstreamUnknown                  bool
			originHeads                      []string
			want                             string
			known                            bool
		}{
			{"托管有上游", sharedreview.StatusApproved, sharedreview.HostServer, "https://github.com/org/repo.git", false, nil, "https://github.com/org/repo.git", true},
			{"托管没有上游", sharedreview.StatusApproved, sharedreview.HostServer, "", false, nil, "", true},
			{"托管仓库列表没读到", sharedreview.StatusApproved, sharedreview.HostServer, "", true, nil, "", false},
			{"origin 有基线", sharedreview.StatusApproved, sharedreview.HostMachine, "", false, []string{"main"}, "origin", true},
			{"origin 没有基线", sharedreview.StatusApproved, sharedreview.HostMachine, "", false, []string{"dev"}, "", true},
			{"还没通过", sharedreview.StatusPending, sharedreview.HostMachine, "", false, []string{"main"}, "", false},
		} {
			Convey(c.name, func() {
				env := newReviewTestEnv(t)
				env.host.upURL, env.host.upURLUnknown = c.upstream, c.upstreamUnknown
				env.host.heads = review_svc.HostHeads{
					Heads:       []gitkit.Head{{Name: "feat/demo", SHA: "bbbbbbb2"}},
					OriginHeads: c.originHeads,
				}
				row := makeReviewEntity(1, c.status, true, nil)
				row.ProjectID = 0
				row.HostKind = c.hostKind
				env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)

				res, err := env.svc.PendingCommits(env.ctx, &review_svc.PendingCommitsRequest{ReviewID: 1})
				So(err, ShouldBeNil)
				So(res.PushTarget, ShouldEqual, c.want)
				So(res.PushTargetKnown, ShouldEqual, c.known)
			})
		}
	})
}
