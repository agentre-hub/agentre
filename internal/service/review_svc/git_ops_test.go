package review_svc_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	mockProject "github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type passThroughTx = passTx

// dynamicHost 允许按调用参数自定义返回值，用于测试 FilesOf / FileAt / Merge / RetryUpstream 等复杂交互。
type dynamicHost struct {
	resolveFn      func(ctx context.Context, projectID, sessionID int64) (review_svc.Target, error)
	headsFn        func(ctx context.Context, target review_svc.Target) (review_svc.HostHeads, error)
	rangeFn        func(ctx context.Context, target review_svc.Target, base, head string, direct bool) (review_svc.HostRange, error)
	fileAtFn       func(ctx context.Context, target review_svc.Target, commit, path string) (review_svc.HostFile, error)
	mergeFn        func(ctx context.Context, target review_svc.Target, req review_svc.HostMergeRequest) (review_svc.HostMergeResult, error)
	pushSourceFn   func(ctx context.Context, target review_svc.Target, branch string) error
	pushUpstreamFn func(ctx context.Context, target review_svc.Target, base string) (review_svc.HostUpstreamResult, error)

	calls int
}

func (d *dynamicHost) UpstreamURL(context.Context, review_svc.Target) (string, bool) {
	return "", false
}

func (d *dynamicHost) ResolveTarget(ctx context.Context, projectID, sessionID int64) (review_svc.Target, error) {
	d.calls++
	if d.resolveFn != nil {
		return d.resolveFn(ctx, projectID, sessionID)
	}
	return review_svc.Target{}, nil
}
func (d *dynamicHost) Heads(ctx context.Context, target review_svc.Target) (review_svc.HostHeads, error) {
	d.calls++
	if d.headsFn != nil {
		return d.headsFn(ctx, target)
	}
	return review_svc.HostHeads{}, nil
}
func (d *dynamicHost) Range(ctx context.Context, target review_svc.Target, base, head string, direct bool) (review_svc.HostRange, error) {
	d.calls++
	if d.rangeFn != nil {
		return d.rangeFn(ctx, target, base, head, direct)
	}
	return review_svc.HostRange{}, nil
}
func (d *dynamicHost) FileAt(ctx context.Context, target review_svc.Target, commit, path string) (review_svc.HostFile, error) {
	d.calls++
	if d.fileAtFn != nil {
		return d.fileAtFn(ctx, target, commit, path)
	}
	return review_svc.HostFile{}, nil
}
func (d *dynamicHost) Merge(ctx context.Context, target review_svc.Target, req review_svc.HostMergeRequest) (review_svc.HostMergeResult, error) {
	d.calls++
	if d.mergeFn != nil {
		return d.mergeFn(ctx, target, req)
	}
	return review_svc.HostMergeResult{}, nil
}
func (d *dynamicHost) PushSource(ctx context.Context, target review_svc.Target, branch string) error {
	d.calls++
	if d.pushSourceFn != nil {
		return d.pushSourceFn(ctx, target, branch)
	}
	return nil
}
func (d *dynamicHost) PushUpstream(ctx context.Context, target review_svc.Target, base string) (review_svc.HostUpstreamResult, error) {
	d.calls++
	if d.pushUpstreamFn != nil {
		return d.pushUpstreamFn(ctx, target, base)
	}
	return review_svc.HostUpstreamResult{}, nil
}

func TestNoCodeReview_NeverTouchesHost(t *testing.T) {
	Convey("Given 无代码审阅", t, func() {
		env := newReviewTestEnv(t)
		dh := &dynamicHost{}
		env.svc = review_svc.New(review_svc.Options{
			Host:      dh,
			Messenger: env.messenger,
			Issues:    env.issueMover,
			Tx:        passThroughTx{},
			Now:       func() int64 { return 1700000000000 },
		})

		row := makeReviewEntity(1, sharedreview.StatusApproved, false, nil)
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil).AnyTimes()

		_, err := env.svc.FilesOf(env.ctx, &review_svc.FilesOfRequest{ReviewID: 1})
		So(errCodeOf(err), ShouldEqual, code.ReviewNoCode)

		_, err = env.svc.FileAt(env.ctx, &review_svc.FileAtRequest{ReviewID: 1, Commit: "aaa", Path: "a.go"})
		So(errCodeOf(err), ShouldEqual, code.ReviewNoCode)

		_, err = env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 1, Method: sharedreview.MergeSquash})
		So(errCodeOf(err), ShouldEqual, code.ReviewNoCode)

		_, err = env.svc.RetryUpstream(env.ctx, &review_svc.RetryUpstreamRequest{ReviewID: 1})
		So(errCodeOf(err), ShouldEqual, code.ReviewNoCode)

		pend, err := env.svc.PendingCommits(env.ctx, &review_svc.PendingCommitsRequest{ReviewID: 1})
		So(err, ShouldBeNil)
		So(pend.Count, ShouldEqual, 0)
		So(dh.calls, ShouldEqual, 0)
	})
}

func TestCreateAndReady_HostValuesWinUnlessUnreadable(t *testing.T) {
	Convey("Given Create 与 Ready 对 BaseSHA/HeadSHA 的可信边界", t, func() {
		Convey("When 宿主可读，Then 宿主返回的 BaseSHA/HeadSHA 覆盖调用方传入值", func() {
			env := newReviewTestEnv(t)
			dh := &dynamicHost{
				resolveFn: func(_ context.Context, _, _ int64) (review_svc.Target, error) {
					return review_svc.Target{Kind: sharedreview.HostMachine, DeviceFingerprint: "sha256:self", Path: "/repo"}, nil
				},
				rangeFn: func(_ context.Context, _ review_svc.Target, _, _ string, _ bool) (review_svc.HostRange, error) {
					return review_svc.HostRange{
						MergeBase: "host-mb",
						BaseSHA:   "host-base",
						Head:      "host-head",
						Commits:   []sharedreview.CommitInfo{{SHA: "host-head", Subject: "real commit"}},
					}, nil
				},
			}
			env.svc = review_svc.New(review_svc.Options{
				Host:      dh,
				Messenger: env.messenger,
				Issues:    env.issueMover,
				Tx:        passThroughTx{},
				Now:       func() int64 { return 1700000000000 },
			})

			var savedRow *review_entity.Review
			var savedAct *review_entity.Activity
			env.reviews.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, r *review_entity.Review) error {
				r.ID = 10
				savedRow = r
				return nil
			})
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *review_entity.Activity) error {
				savedAct = a
				return nil
			})

			res, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
				ProjectID:    1,
				Title:        "Host wins",
				SourceBranch: "feat",
				BaseBranch:   "main",
				HeadSHA:      "caller-spoofed-head",
				BaseSHA:      "caller-spoofed-base",
				Commits:      []sharedreview.CommitInfo{{SHA: "caller-spoofed-head", Subject: "fake"}},
			})
			So(err, ShouldBeNil)
			So(res.Review.HeadSHA, ShouldEqual, "host-head")
			So(savedRow.HeadSHA, ShouldEqual, "host-head")
			So(savedAct.BaseSHA, ShouldEqual, "host-base")
		})

		Convey("When 托管审阅请求重审，Then 从来源会话所在的机器 / 目录推送源分支（不是项目默认目录）", func() {
			env := newReviewTestEnv(t)
			var resolvedSession int64
			var pushedFrom review_svc.Target
			dh := &dynamicHost{
				resolveFn: func(_ context.Context, _, sessionID int64) (review_svc.Target, error) {
					resolvedSession = sessionID
					return review_svc.Target{
						Kind: sharedreview.HostServer, ProjectSyncID: "proj-sync-3", ProjectID: 3,
						PushDeviceFingerprint: "sha256:box", PushPath: "/box/worktree",
					}, nil
				},
				pushSourceFn: func(_ context.Context, target review_svc.Target, _ string) error {
					pushedFrom = target
					return nil
				},
				rangeFn: func(_ context.Context, _ review_svc.Target, _, _ string, _ bool) (review_svc.HostRange, error) {
					return review_svc.HostRange{Head: "new-head", BaseSHA: "base"}, nil
				},
			}
			env.svc = review_svc.New(review_svc.Options{
				Host:      dh,
				Messenger: env.messenger,
				Issues:    env.issueMover,
				Tx:        passThroughTx{},
				Now:       func() int64 { return 1700000000000 },
			})

			row := makeReviewEntity(4, sharedreview.StatusChanges, true, nil)
			row.HeadSHA = "old-head"
			row.HostKind = sharedreview.HostServer
			env.reviews.EXPECT().Find(env.ctx, int64(4)).Return(row, nil)
			env.sessions.EXPECT().FindByConversationID(gomock.Any(), "conv-origin").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-origin", ProjectID: 3,
			}, nil)
			env.reviews.EXPECT().ResolveAgentIDs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			env.activities.EXPECT().ListByReview(env.ctx, int64(4)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 4, Kind: sharedreview.ActivityCreated, Round: 1, HeadSHA: "old-head", BaseSHA: "base"},
			}, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)

			_, err := env.svc.Ready(env.ctx, &review_svc.ReadyRequest{ReviewID: 4})
			So(err, ShouldBeNil)
			So(resolvedSession, ShouldEqual, 10)
			So(pushedFrom.PushPath, ShouldEqual, "/box/worktree")
			So(string(pushedFrom.PushDeviceFingerprint), ShouldEqual, "sha256:box")
		})

		Convey("When 宿主在另一台桌面端（other_desktop），Then 信任调用方传入的 BaseSHA/HeadSHA", func() {
			env := newReviewTestEnv(t)
			dh := &dynamicHost{
				rangeFn: func(_ context.Context, _ review_svc.Target, _, _ string, _ bool) (review_svc.HostRange, error) {
					return review_svc.HostRange{}, &review_svc.HostUnavailableError{Reason: review_svc.HostUnavailableOtherDesktop}
				},
			}
			env.svc = review_svc.New(review_svc.Options{
				Host:      dh,
				Messenger: env.messenger,
				Issues:    env.issueMover,
				Tx:        passThroughTx{},
				Now:       func() int64 { return 1700000000000 },
			})

			row := makeReviewEntity(2, sharedreview.StatusChanges, true, nil)
			row.HeadSHA = "old-head"
			row.HostKind = sharedreview.HostMachine
			row.HostDeviceFingerprint = "sha256:other-desktop"
			row.HostPath = "/other/repo"

			env.reviews.EXPECT().Find(env.ctx, int64(2)).Return(row, nil)
			env.reviews.EXPECT().ResolveAgentIDs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			env.activities.EXPECT().ListByReview(env.ctx, int64(2)).Return([]*review_entity.Activity{
				{ID: 1, ReviewID: 2, Kind: sharedreview.ActivityCreated, Round: 1, HeadSHA: "old-head", BaseSHA: "old-base"},
			}, nil)
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil)

			res, err := env.svc.Ready(env.ctx, &review_svc.ReadyRequest{
				ReviewID: 2,
				HeadSHA:  "caller-head-2",
				BaseSHA:  "caller-base-2",
				Commits:  []sharedreview.CommitInfo{{SHA: "caller-head-2", Subject: "fix"}},
			})
			So(err, ShouldBeNil)
			So(res.Review.HeadSHA, ShouldEqual, "caller-head-2")
			So(res.Review.Round, ShouldEqual, 2)
		})
	})
}

func TestDiffAPI_FilesOf_FileAt_PendingCommits_Branches(t *testing.T) {
	Convey("Given review_svc 的 Diff API", t, func() {
		env := newReviewTestEnv(t)
		var fileAtCalls int
		dh := &dynamicHost{
			resolveFn: func(_ context.Context, _, _ int64) (review_svc.Target, error) {
				return review_svc.Target{Kind: sharedreview.HostMachine, DeviceFingerprint: "sha256:self", Path: "/repo"}, nil
			},
			headsFn: func(_ context.Context, _ review_svc.Target) (review_svc.HostHeads, error) {
				return review_svc.HostHeads{
					Heads:       []gitkit.Head{{Name: "main", SHA: "base-2"}, {Name: "feat", SHA: "live-head-3"}},
					DefaultBase: "main",
				}, nil
			},
			rangeFn: func(_ context.Context, _ review_svc.Target, base, head string, direct bool) (review_svc.HostRange, error) {
				switch {
				case base == "base-1" && head == "head-1" && !direct:
					return review_svc.HostRange{MergeBase: "mb-1", BaseSHA: "base-1", Head: "head-1", Files: []gitkit.FileChange{{Path: "a.go", Status: "A"}}}, nil
				case base == "base-2" && head == "head-2" && !direct:
					return review_svc.HostRange{MergeBase: "mb-2", BaseSHA: "base-2", Head: "head-2", Files: []gitkit.FileChange{{Path: "a.go", Status: "A"}, {Path: "b.go", Status: "M"}}}, nil
				case base == "head-1" && head == "head-2" && direct:
					return review_svc.HostRange{MergeBase: "head-1", BaseSHA: "head-1", Head: "head-2", Files: []gitkit.FileChange{{Path: "b.go", Status: "M"}}}, nil
				case base == "head-2" && head == "live-head-3" && direct:
					return review_svc.HostRange{
						MergeBase: "head-2",
						Head:      "live-head-3",
						Commits:   []sharedreview.CommitInfo{{SHA: "live-head-3", Subject: "extra"}},
					}, nil
				default:
					return review_svc.HostRange{}, errors.New("unexpected range call: " + base + ".." + head)
				}
			},
			fileAtFn: func(_ context.Context, _ review_svc.Target, commit, path string) (review_svc.HostFile, error) {
				fileAtCalls++
				return review_svc.HostFile{Content: []byte("content@" + commit + ":" + path), Exists: true}, nil
			},
		}
		env.svc = review_svc.New(review_svc.Options{
			Host:      dh,
			Messenger: env.messenger,
			Issues:    env.issueMover,
			Tx:        passThroughTx{},
			Now:       func() int64 { return 1700000000000 },
		})

		row := makeReviewEntity(5, sharedreview.StatusPending, true, nil)
		row.Round = 2
		row.HeadSHA = "head-2"
		row.SourceBranch = "feat"
		row.BaseBranch = "main"
		acts := []*review_entity.Activity{
			{ID: 1, ReviewID: 5, Kind: sharedreview.ActivityCreated, Round: 1, BaseSHA: "base-1", HeadSHA: "head-1"},
			{ID: 2, ReviewID: 5, Kind: sharedreview.ActivityPushed, Round: 2, BaseSHA: "base-2", HeadSHA: "head-2"},
		}
		env.reviews.EXPECT().Find(env.ctx, int64(5)).Return(row, nil).AnyTimes()
		env.activities.EXPECT().ListByReview(env.ctx, int64(5)).Return(acts, nil).AnyTimes()

		Convey("When FilesOf 查询 since_previous 且两轮 merge-base 不同，Then 使用直连 diff 并置 BaseMoved=true", func() {
			res, err := env.svc.FilesOf(env.ctx, &review_svc.FilesOfRequest{ReviewID: 5, Range: review_svc.DiffRangeSincePrevious})
			So(err, ShouldBeNil)
			So(res.BaseMoved, ShouldBeTrue)
			So(res.BaseCommit, ShouldEqual, "head-1")
			So(res.HeadCommit, ShouldEqual, "head-2")
			So(res.Files, ShouldHaveLength, 1)
			So(res.Files[0].Path, ShouldEqual, "b.go")
		})

		Convey("When FilesOf 查询指定轮次 round 1，Then 返回第 1 轮的 merge-base 差异", func() {
			res, err := env.svc.FilesOf(env.ctx, &review_svc.FilesOfRequest{ReviewID: 5, Range: review_svc.DiffRangeRound, Round: 1})
			So(err, ShouldBeNil)
			So(res.BaseMoved, ShouldBeFalse)
			So(res.MergeBase, ShouldEqual, "mb-1")
			So(res.Files, ShouldHaveLength, 1)
			So(res.Files[0].Path, ShouldEqual, "a.go")
		})

		Convey("When FileAt 访问允许的提交（轮次头、merge-base、源分支头）放行，访问无关提交被拒", func() {
			f1, err := env.svc.FileAt(env.ctx, &review_svc.FileAtRequest{ReviewID: 5, Commit: "head-1", Path: "a.go"})
			So(err, ShouldBeNil)
			So(string(f1.Content), ShouldEqual, "content@head-1:a.go")

			f2, err := env.svc.FileAt(env.ctx, &review_svc.FileAtRequest{ReviewID: 5, Commit: "mb-1", Path: "a.go"})
			So(err, ShouldBeNil)
			So(string(f2.Content), ShouldEqual, "content@mb-1:a.go")

			f3, err := env.svc.FileAt(env.ctx, &review_svc.FileAtRequest{ReviewID: 5, Commit: "live-head-3", Path: "a.go"})
			So(err, ShouldBeNil)
			So(string(f3.Content), ShouldEqual, "content@live-head-3:a.go")

			before := fileAtCalls
			_, err = env.svc.FileAt(env.ctx, &review_svc.FileAtRequest{ReviewID: 5, Commit: "arbitrary-other-commit", Path: "secret.txt"})
			So(errCodeOf(err), ShouldEqual, code.InvalidParameter)
			So(fileAtCalls, ShouldEqual, before)
		})

		Convey("When 打开文件列表后逐个读文件的原始侧，Then 不再为每个文件重算合并基点", func() {
			res, err := env.svc.FilesOf(env.ctx, &review_svc.FilesOfRequest{ReviewID: 5})
			So(err, ShouldBeNil)
			before := dh.calls
			for _, f := range res.Files {
				_, err := env.svc.FileAt(env.ctx, &review_svc.FileAtRequest{ReviewID: 5, Commit: res.BaseCommit, Path: f.Path})
				So(err, ShouldBeNil)
			}
			So(dh.calls-before, ShouldEqual, len(res.Files))
		})

		Convey("When PendingCommits 查询源分支新增提交数，Then 返回已审 head 之后的提交数", func() {
			pend, err := env.svc.PendingCommits(env.ctx, &review_svc.PendingCommitsRequest{ReviewID: 5})
			So(err, ShouldBeNil)
			So(pend.Count, ShouldEqual, 1)
			So(pend.CompareFrom, ShouldEqual, "head-2")
			So(pend.CurrentHead, ShouldEqual, "live-head-3")
		})

		Convey("When Branches 查询项目分支，Then 返回宿主目标与分支清单", func() {
			br, err := env.svc.Branches(env.ctx, &review_svc.BranchesRequest{ProjectID: 1})
			So(err, ShouldBeNil)
			So(br.DefaultBase, ShouldEqual, "main")
			So(br.Heads, ShouldHaveLength, 2)
		})
	})
}

func TestMergeAndRetryUpstream_MockedPorts(t *testing.T) {
	Convey("Given review_svc.Merge 与 RetryUpstream", t, func() {
		Convey("When 托管宿主合并成功但上游推送失败，Then 审阅变为已合并且记录上游失败，RetryUpstream 可重试成功", func() {
			env := newReviewTestEnv(t)
			var gotMergeReq review_svc.HostMergeRequest
			var gotPushBase string
			callCtx, cancel := context.WithCancel(env.ctx)
			defer cancel()
			dh := &dynamicHost{
				// 第一轮的提交在重写历史后已不在分支上：正文只列真正要合入的提交。
				rangeFn: func(_ context.Context, _ review_svc.Target, base, head string, direct bool) (review_svc.HostRange, error) {
					if base != "main" || head != "head-approved" || direct {
						return review_svc.HostRange{}, errors.New("unexpected range: " + base + ".." + head)
					}
					return review_svc.HostRange{Commits: []sharedreview.CommitInfo{{SHA: "c2", Subject: "feat: first"}, {SHA: "c3", Subject: "fix: second"}}}, nil
				},
				headsFn: func(_ context.Context, _ review_svc.Target) (review_svc.HostHeads, error) {
					return review_svc.HostHeads{Heads: []gitkit.Head{{Name: "feat", SHA: "head-approved"}}}, nil
				},
				mergeFn: func(_ context.Context, _ review_svc.Target, req review_svc.HostMergeRequest) (review_svc.HostMergeResult, error) {
					gotMergeReq = req
					cancel() // 宿主已合并后调用方断开：结果仍必须落库
					return review_svc.HostMergeResult{
						MergedSHA:         "merged-sha-1",
						Pushed:            true,
						HasUpstreamResult: true,
						UpstreamOK:        false,
						UpstreamError:     "non-fast-forward",
					}, nil
				},
				pushUpstreamFn: func(_ context.Context, _ review_svc.Target, base string) (review_svc.HostUpstreamResult, error) {
					gotPushBase = base
					return review_svc.HostUpstreamResult{OK: true}, nil
				},
			}
			env.svc = review_svc.New(review_svc.Options{
				Host:      dh,
				Messenger: env.messenger,
				Issues:    env.issueMover,
				Tx:        passThroughTx{},
				Now:       func() int64 { return 1700000000000 },
			})

			row := makeReviewEntity(8, sharedreview.StatusApproved, true, nil)
			row.Title = "重构宿主层"
			row.HostKind = sharedreview.HostServer
			row.SourceBranch = "feat"
			row.BaseBranch = "main"
			row.HeadSHA = "head-approved"
			row.ApprovedHead = "head-approved"
			row.IssueID = 42
			row.OriginConversation = "conv-origin"
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.reviews.EXPECT().ResolveAgentIDs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

			recordCtx := func(ctx context.Context) error { return ctx.Err() }
			env.reviews.EXPECT().Find(gomock.Any(), int64(8)).Return(row, nil).Times(2)
			env.reviews.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ *review_entity.Review) error { return recordCtx(ctx) }).Times(2)
			env.activities.EXPECT().Append(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ *review_entity.Activity) error { return recordCtx(ctx) }).Times(3) // merged + upstream fail + retry upstream ok

			res, err := env.svc.Merge(callCtx, &review_svc.MergeRequest{
				ReviewID: 8,
				Method:   sharedreview.MergeSquash,
			})
			So(err, ShouldBeNil)
			So(res.Merged, ShouldBeTrue)
			So(gotMergeReq.Title, ShouldEqual, "重构宿主层")
			So(gotMergeReq.Body, ShouldEqual, "feat: first\nfix: second")
			So(res.Review.Status, ShouldEqual, sharedreview.StatusMerged)
			So(res.Review.UpstreamState, ShouldEqual, sharedreview.UpstreamFailed)
			So(res.Review.UpstreamError, ShouldEqual, "non-fast-forward")
			So(env.issueMover.moves, ShouldHaveLength, 1)
			So(env.issueMover.moves[0][1], ShouldEqual, sharedreview.StageDone)
			So(env.messenger.delivered, ShouldHaveLength, 1)

			// RetryUpstream
			upRes, err := env.svc.RetryUpstream(env.ctx, &review_svc.RetryUpstreamRequest{ReviewID: 8})
			So(err, ShouldBeNil)
			So(upRes.Review.UpstreamState, ShouldEqual, sharedreview.UpstreamOK)
			So(upRes.Review.UpstreamError, ShouldEqual, "")
			So(gotPushBase, ShouldEqual, "main")
		})

		Convey("When merge 方式为 merge commit，Then 提交标题为「合并审阅：<title>」", func() {
			env := newReviewTestEnv(t)
			var gotTitle string
			dh := &dynamicHost{
				headsFn: func(_ context.Context, _ review_svc.Target) (review_svc.HostHeads, error) {
					return review_svc.HostHeads{Heads: []gitkit.Head{{Name: "feat", SHA: "head-ok"}}}, nil
				},
				mergeFn: func(_ context.Context, _ review_svc.Target, req review_svc.HostMergeRequest) (review_svc.HostMergeResult, error) {
					gotTitle = req.Title
					return review_svc.HostMergeResult{MergedSHA: "m-1"}, nil
				},
			}
			env.svc = review_svc.New(review_svc.Options{
				Host: dh, Messenger: env.messenger, Issues: env.issueMover, Tx: passThroughTx{}, Now: func() int64 { return 1700000000000 },
			})
			row := makeReviewEntity(9, sharedreview.StatusApproved, true, nil)
			row.Title = "新增 diff"
			row.SourceBranch = "feat"
			row.BaseBranch = "main"
			row.HeadSHA = "head-ok"
			row.ApprovedHead = "head-ok"
			env.reviews.EXPECT().Find(env.ctx, int64(9)).Return(row, nil)
			env.reviews.EXPECT().ResolveAgentIDs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			env.reviews.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(gomock.Any(), gomock.Any()).Return(nil)

			res, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 9, Method: sharedreview.MergeCommit})
			So(err, ShouldBeNil)
			So(res.Merged, ShouldBeTrue)
			So(gotTitle, ShouldEqual, "合并审阅：新增 diff")
		})

		Convey("When 宿主合并成功后落库失败，Then 重试 Merge 收敛为已合并", func() {
			env := newReviewTestEnv(t)
			dh := &dynamicHost{
				headsFn: func(_ context.Context, _ review_svc.Target) (review_svc.HostHeads, error) {
					return review_svc.HostHeads{Heads: []gitkit.Head{{Name: "feat", SHA: "head-ok"}}}, nil
				},
				mergeFn: func(_ context.Context, _ review_svc.Target, _ review_svc.HostMergeRequest) (review_svc.HostMergeResult, error) {
					return review_svc.HostMergeResult{MergedSHA: "tip-sha"}, nil
				},
			}
			env.svc = review_svc.New(review_svc.Options{
				Host: dh, Messenger: env.messenger, Issues: env.issueMover, Tx: passThroughTx{}, Now: func() int64 { return 1700000000000 },
			})
			row := makeReviewEntity(10, sharedreview.StatusApproved, true, nil)
			row.SourceBranch = "feat"
			row.BaseBranch = "main"
			row.HeadSHA = "head-ok"
			row.ApprovedHead = "head-ok"

			env.reviews.EXPECT().Find(env.ctx, int64(10)).Return(row, nil).Times(2)
			env.reviews.EXPECT().ResolveAgentIDs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
			env.agents.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			// 第一次落库失败（注意 row 不能在失败时留下脏状态；实际 DB 事务回滚，这里还原 row）
			env.reviews.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("db lock timeout"))
			_, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 10, Method: sharedreview.MergeSquash})
			So(err, ShouldNotBeNil)

			// 模拟事务回滚后 row 保持 approved，再次调用 Merge 收敛成功
			row.ReviewStatus = sharedreview.StatusApproved
			row.MergedSHA = ""
			row.MergeMethod = ""
			env.reviews.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			env.activities.EXPECT().Append(gomock.Any(), gomock.Any()).Return(nil)

			res, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 10, Method: sharedreview.MergeSquash})
			So(err, ShouldBeNil)
			So(res.Merged, ShouldBeTrue)
			So(res.Review.Status, ShouldEqual, sharedreview.StatusMerged)
			So(res.Review.MergedSHA, ShouldEqual, "tip-sha")
		})
	})
}

// ── Real temporary git repository end-to-end tests ──────────────────────────

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // G204: 测试在临时仓库内执行固定 git 子命令
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v in %s: %s", args, dir, string(out))
	return strings.TrimSpace(string(out))
}

func setupLocalE2EEnv(t *testing.T, repoDir string) (*reviewTestEnv, *review_svc.DefaultHost) {
	t.Helper()
	env := newReviewTestEnv(t)
	projects := mockProject.NewMockProjectRepo(env.ctrl)
	proj := &project_entity.Project{ID: 100, Path: repoDir}
	projects.EXPECT().Find(gomock.Any(), int64(100)).Return(proj, nil).AnyTimes()

	host := review_svc.NewHost(review_svc.HostDeps{
		LocalFingerprint: func() (devicefp.Carrier, error) { return "sha256:local-e2e", nil },
		Projects:         projects,
		MachineGit:       workspace_fs_svc.NewGitReview(nil, ""),
	})
	env.reviews.EXPECT().ResolveAgentIDs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil).AnyTimes()
	env.agents.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	env.svc = review_svc.New(review_svc.Options{
		Host:      host,
		Messenger: env.messenger,
		Issues:    env.issueMover,
		Tx:        passThroughTx{},
		Now:       func() int64 { return 1700000000000 },
	})
	return env, host
}

func TestLocalRepo_EndToEnd_LifecycleAndRefusals(t *testing.T) {
	t.Run("create -> changes -> ready -> approve -> merge without origin", func(t *testing.T) {
		dir := t.TempDir()
		runGitCmd(t, dir, "init", "-b", "main")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v0\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "initial")

		runGitCmd(t, dir, "checkout", "-b", "feat/e2e")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "feat: step 1")

		env, _ := setupLocalE2EEnv(t, dir)
		var storedRow *review_entity.Review
		var storedActs []*review_entity.Activity

		env.reviews.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *review_entity.Review) error {
			r.ID = 1
			cp := *r
			storedRow = &cp
			return nil
		})
		env.reviews.EXPECT().Find(gomock.Any(), int64(1)).DoAndReturn(func(_ context.Context, _ int64) (*review_entity.Review, error) {
			cp := *storedRow
			return &cp, nil
		}).AnyTimes()
		env.reviews.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *review_entity.Review) error {
			cp := *r
			storedRow = &cp
			return nil
		}).AnyTimes()
		env.activities.EXPECT().Append(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, a *review_entity.Activity) error {
			a.ID = int64(len(storedActs) + 1)
			cp := *a
			storedActs = append(storedActs, &cp)
			return nil
		}).AnyTimes()
		env.activities.EXPECT().ListByReview(gomock.Any(), int64(1)).DoAndReturn(func(_ context.Context, _ int64) ([]*review_entity.Activity, error) {
			return storedActs, nil
		}).AnyTimes()
		env.threads.EXPECT().ListByReview(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()
		env.comments.EXPECT().ListByReview(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()
		env.marks.EXPECT().ListByReview(gomock.Any(), int64(1)).Return(nil, nil).AnyTimes()

		// 1. Create
		created, err := env.svc.Create(env.ctx, &review_svc.CreateRequest{
			ProjectID:    100,
			Title:        "E2E 本地审阅",
			SourceBranch: "feat/e2e",
			BaseBranch:   "main",
		})
		require.NoError(t, err)
		assert.Equal(t, sharedreview.StatusPending, created.Review.Status)

		// 2. Submit changes（设置 OriginConversation 且存活，模拟从会话发起的完整闭环）
		storedRow.OriginConversation = "conv-e2e"
		env.messenger.exists = map[string]bool{"conv-e2e": true}
		sub1, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
			ReviewID: 1,
			Verdict:  sharedreview.VerdictChanges,
			Summary:  "请补充 v2",
		})
		require.NoError(t, err)
		assert.Equal(t, sharedreview.StatusChanges, sub1.Review.Status)

		// 3. New commit on feat/e2e -> Ready
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v2\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "feat: step 2")

		ready, err := env.svc.Ready(env.ctx, &review_svc.ReadyRequest{
			ReviewID: 1,
			Note:     "已补充 v2",
		})
		require.NoError(t, err)
		assert.Equal(t, 2, ready.Review.Round)

		// FilesOf since_previous
		diff, err := env.svc.FilesOf(env.ctx, &review_svc.FilesOfRequest{ReviewID: 1, Range: review_svc.DiffRangeSincePrevious})
		require.NoError(t, err)
		assert.False(t, diff.BaseMoved)
		require.Len(t, diff.Files, 1)
		assert.Equal(t, "app.txt", diff.Files[0].Path)

		// 4. Approve
		approved, err := env.svc.Submit(env.ctx, &review_svc.SubmitRequest{
			ReviewID:    1,
			Verdict:     sharedreview.VerdictApprove,
			ViewedRound: 2,
		})
		require.NoError(t, err)
		assert.Equal(t, sharedreview.StatusApproved, approved.Review.Status)

		// 5. Merge (current checkout is feat/e2e, NOT main, so local MergeIntoRef succeeds)
		merged, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{
			ReviewID: 1,
			Method:   sharedreview.MergeSquash,
		})
		require.NoError(t, err)
		assert.True(t, merged.Merged)
		assert.False(t, merged.Pushed)
		assert.Equal(t, sharedreview.StatusMerged, merged.Review.Status)

		// main 分支已更新为合并提交，工作区检出仍停留在 feat/e2e
		assert.Equal(t, "feat/e2e", runGitCmd(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
		assert.Equal(t, merged.Review.MergedSHA, runGitCmd(t, dir, "rev-parse", "refs/heads/main"))
		assert.Equal(t, "v2", runGitCmd(t, dir, "show", "main:app.txt"))
	})

	t.Run("checked-out base without origin is refused with base_checked_out", func(t *testing.T) {
		dir := t.TempDir()
		runGitCmd(t, dir, "init", "-b", "main")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a0\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "init")
		runGitCmd(t, dir, "checkout", "-b", "feat")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a1\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "feat")
		featSHA := runGitCmd(t, dir, "rev-parse", "feat")
		// 切回 main，令基线分支处于被检出状态
		runGitCmd(t, dir, "checkout", "main")

		env, _ := setupLocalE2EEnv(t, dir)
		row := makeReviewEntity(2, sharedreview.StatusApproved, true, nil)
		row.ProjectID = 100
		row.HostKind = sharedreview.HostMachine
		row.HostDeviceFingerprint = "sha256:local-e2e"
		row.HostPath = dir
		row.BaseBranch = "main"
		row.SourceBranch = "feat"
		row.HeadSHA = featSHA
		row.ApprovedHead = featSHA

		env.reviews.EXPECT().Find(gomock.Any(), int64(2)).Return(row, nil)

		res, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 2, Method: sharedreview.MergeSquash})
		require.NoError(t, err)
		assert.False(t, res.Merged)
		require.NotNil(t, res.Refusal)
		assert.Equal(t, gitkit.ErrCodeBaseCheckedOut, res.Refusal.Code)
		assert.Equal(t, sharedreview.StatusApproved, res.Review.Status)
	})

	t.Run("origin push rejected keeps review approved with push_rejected", func(t *testing.T) {
		origin := t.TempDir()
		runGitCmd(t, origin, "init", "--bare", "-b", "main")
		// 安装 pre-receive 钩子拒绝推送，稳定复现 push_rejected
		hookPath := filepath.Join(origin, "hooks", "pre-receive")
		require.NoError(t, os.WriteFile(hookPath, []byte("#!/bin/sh\necho 'rejected by policy' >&2\nexit 1\n"), 0o755))

		dir := t.TempDir()
		runGitCmd(t, dir, "init", "-b", "main")
		runGitCmd(t, dir, "remote", "add", "origin", origin)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("0\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "init")
		// 先临时移除钩子推一次 main，再恢复钩子
		require.NoError(t, os.Remove(hookPath))
		runGitCmd(t, dir, "push", "-u", "origin", "main")
		require.NoError(t, os.WriteFile(hookPath, []byte("#!/bin/sh\necho 'rejected by policy' >&2\nexit 1\n"), 0o755))

		runGitCmd(t, dir, "checkout", "-b", "feat")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("1\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "feat")
		featSHA := runGitCmd(t, dir, "rev-parse", "feat")

		env, _ := setupLocalE2EEnv(t, dir)
		row := makeReviewEntity(3, sharedreview.StatusApproved, true, nil)
		row.ProjectID = 100
		row.HostKind = sharedreview.HostMachine
		row.HostDeviceFingerprint = "sha256:local-e2e"
		row.HostPath = dir
		row.BaseBranch = "main"
		row.SourceBranch = "feat"
		row.HeadSHA = featSHA
		row.ApprovedHead = featSHA

		env.reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(row, nil)

		res, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 3, Method: sharedreview.MergeSquash})
		require.NoError(t, err)
		assert.False(t, res.Merged)
		require.NotNil(t, res.Refusal)
		assert.Equal(t, gitkit.ErrCodePushRejected, res.Refusal.Code)
		assert.Equal(t, sharedreview.StatusApproved, res.Review.Status)
	})

	t.Run("conflict keeps review approved and lists conflicting files", func(t *testing.T) {
		dir := t.TempDir()
		runGitCmd(t, dir, "init", "-b", "main")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "conflict.txt"), []byte("base\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "init")

		runGitCmd(t, dir, "checkout", "-b", "feat")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "conflict.txt"), []byte("feat-side\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "feat change")
		featSHA := runGitCmd(t, dir, "rev-parse", "feat")

		// 在 main 上制造冲突修改，然后切回 feat
		runGitCmd(t, dir, "checkout", "main")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "conflict.txt"), []byte("main-side\n"), 0o644))
		runGitCmd(t, dir, "add", ".")
		runGitCmd(t, dir, "commit", "-m", "main change")
		runGitCmd(t, dir, "checkout", "feat")

		env, _ := setupLocalE2EEnv(t, dir)
		row := makeReviewEntity(4, sharedreview.StatusApproved, true, nil)
		row.ProjectID = 100
		row.HostKind = sharedreview.HostMachine
		row.HostDeviceFingerprint = "sha256:local-e2e"
		row.HostPath = dir
		row.BaseBranch = "main"
		row.SourceBranch = "feat"
		row.HeadSHA = featSHA
		row.ApprovedHead = featSHA

		env.reviews.EXPECT().Find(gomock.Any(), int64(4)).Return(row, nil)

		res, err := env.svc.Merge(env.ctx, &review_svc.MergeRequest{ReviewID: 4, Method: sharedreview.MergeSquash})
		require.NoError(t, err)
		assert.False(t, res.Merged)
		require.NotNil(t, res.Refusal)
		assert.Equal(t, gitkit.ErrCodeConflict, res.Refusal.Code)
		assert.Contains(t, res.Refusal.Files, "conflict.txt")
		assert.Equal(t, sharedreview.StatusApproved, res.Review.Status)
	})
}

// 规格「发起审阅」：项目、机器、目录、源分支从会话推断；启用托管时先推源分支。
// 托管裸仓库的 HEAD 是默认分支，不能当成会话当前分支；会话本地的分支要能被选为源分支。
func TestBranches_HostedFromSession_UsesSessionCheckout(t *testing.T) {
	Convey("Given 启用托管的项目从会话列分支", t, func() {
		env := newReviewTestEnv(t)
		var headsTargets []review_svc.Target
		dh := &dynamicHost{
			resolveFn: func(_ context.Context, _, sessionID int64) (review_svc.Target, error) {
				tg := review_svc.Target{Kind: sharedreview.HostServer, ProjectSyncID: "proj-sync", ProjectID: 3}
				if sessionID > 0 {
					tg.PushDeviceFingerprint = "sha256:self"
					tg.PushPath = "/repo/wt"
				}
				return tg, nil
			},
			headsFn: func(_ context.Context, target review_svc.Target) (review_svc.HostHeads, error) {
				headsTargets = append(headsTargets, target)
				if target.Kind == sharedreview.HostServer {
					return review_svc.HostHeads{
						Heads:       []gitkit.Head{{Name: "main", SHA: "srv-main", Current: true}, {Name: "old", SHA: "srv-old"}},
						DefaultBase: "main",
					}, nil
				}
				return review_svc.HostHeads{
					Heads:       []gitkit.Head{{Name: "main", SHA: "loc-main"}, {Name: "feat/x", SHA: "loc-feat", Current: true}},
					DefaultBase: "main",
				}, nil
			},
		}
		env.svc = review_svc.New(review_svc.Options{
			Host:      dh,
			Messenger: env.messenger,
			Issues:    env.issueMover,
			Tx:        passThroughTx{},
			Now:       func() int64 { return 1700000000000 },
		})

		Convey("When 带会话列分支，Then 当前分支取会话检出的分支、会话本地分支并入列表、默认基线仍取托管仓库", func() {
			res, err := env.svc.Branches(env.ctx, &review_svc.BranchesRequest{ProjectID: 3, SessionID: 9})
			So(err, ShouldBeNil)
			So(res.DefaultBase, ShouldEqual, "main")
			var current []string
			names := map[string]bool{}
			for _, h := range res.Heads {
				names[h.Name] = true
				if h.Current {
					current = append(current, h.Name)
				}
			}
			So(current, ShouldResemble, []string{"feat/x"})
			So(names["feat/x"], ShouldBeTrue)
			So(names["old"], ShouldBeTrue)
			So(names["main"], ShouldBeTrue)
			So(len(res.Heads), ShouldEqual, 3)
			So(len(headsTargets), ShouldEqual, 2)
			So(headsTargets[1].Kind, ShouldEqual, sharedreview.HostMachine)
			So(headsTargets[1].Path, ShouldEqual, "/repo/wt")
		})

		Convey("When 不带会话列分支，Then 只列托管仓库分支", func() {
			res, err := env.svc.Branches(env.ctx, &review_svc.BranchesRequest{ProjectID: 3})
			So(err, ShouldBeNil)
			So(len(res.Heads), ShouldEqual, 2)
			So(len(headsTargets), ShouldEqual, 1)
		})
	})
}
