package workspace_fs_svc

import (
	"context"
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// GitReview 封装审阅模块对本机或远端 agentred 机器宿主的 git 操作。
// deviceID == 0 时在进程内直调 internal/pkg/workspacefs；deviceID > 0 时借用
// remote_device_svc 连接池租约走 wirecall RPC，保留原始 protorpc / borrow 错误供上层分类。
type GitReview interface {
	GitHeads(ctx context.Context, deviceID int64, root string) (*workspacefs.GitHeadsResult, error)
	GitRange(ctx context.Context, deviceID int64, root, base, head string, direct bool) (*workspacefs.GitRangeResult, error)
	GitFileAt(ctx context.Context, deviceID int64, root, commit, path string) (*workspacefs.GitFileAtResult, error)
	GitMerge(ctx context.Context, deviceID int64, req workspacefs.GitMergeRequest) (*workspacefs.GitMergeResult, error)
	GitSyncRemote(ctx context.Context, deviceID int64, req workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error)
}

type gitReviewClient struct {
	rdSvc      remote_device_svc.RemoteDeviceSvc
	agrctlPath string
}

// NewGitReview 构造审阅机器宿主 git 客户端。rdSvc 为 nil 时惰性取 remote_device_svc.Default()；
// agrctlPath 为空时惰性取 agentruntime.AgrctlPath()。
func NewGitReview(rdSvc remote_device_svc.RemoteDeviceSvc, agrctlPath string) GitReview {
	return &gitReviewClient{rdSvc: rdSvc, agrctlPath: agrctlPath}
}

func (c *gitReviewClient) deviceSvc() remote_device_svc.RemoteDeviceSvc {
	if c.rdSvc != nil {
		return c.rdSvc
	}
	return remote_device_svc.Default()
}

func (c *gitReviewClient) resolvedAgrctlPath() string {
	if c.agrctlPath != "" {
		return c.agrctlPath
	}
	return agentruntime.AgrctlPath()
}

func callGitReviewRPC[Req proto.Message, Resp proto.Message](
	ctx context.Context, c *gitReviewClient, deviceID int64,
	method func(context.Context, wirecall.Caller, Req) (Resp, error), req Req,
) (Resp, error) {
	var zero Resp
	rd := c.deviceSvc()
	if rd == nil {
		return zero, errors.New("workspace_fs_svc: remote device pool unavailable")
	}
	pool := rd.Pool()
	if pool == nil {
		return zero, errors.New("workspace_fs_svc: remote device pool unavailable")
	}
	lease, err := pool.Borrow(ctx, deviceID)
	if err != nil {
		return zero, err
	}
	defer lease.Release()
	return method(ctx, lease.Client(), req)
}

func (c *gitReviewClient) GitHeads(ctx context.Context, deviceID int64, root string) (*workspacefs.GitHeadsResult, error) {
	if deviceID == 0 {
		return workspacefs.GitHeads(ctx, root)
	}
	resp, err := callGitReviewRPC(ctx, c, deviceID, wirecall.WorkspaceFsGitHeads, &agentrewire.WorkspaceFsGitHeadsRequest{
		Root: root,
	})
	if err != nil {
		return nil, err
	}
	heads := make([]gitkit.Head, 0, len(resp.GetHeads()))
	for _, h := range resp.GetHeads() {
		heads = append(heads, gitkit.Head{
			Name:    h.GetName(),
			SHA:     h.GetSha(),
			Current: h.GetCurrent(),
		})
	}
	return &workspacefs.GitHeadsResult{
		Heads:                heads,
		DefaultBase:          resp.GetDefaultBase(),
		OriginHeads:          resp.GetOriginHeads(),
		OriginHasDefaultBase: resp.GetOriginHasDefaultBase(),
		ErrorCode:            resp.GetErrorCode(),
		Detail:               resp.GetDetail(),
	}, nil
}

func (c *gitReviewClient) GitRange(ctx context.Context, deviceID int64, root, base, head string, direct bool) (*workspacefs.GitRangeResult, error) {
	if deviceID == 0 {
		return workspacefs.GitRange(ctx, root, base, head, direct)
	}
	resp, err := callGitReviewRPC(ctx, c, deviceID, wirecall.WorkspaceFsGitRange, &agentrewire.WorkspaceFsGitRangeRequest{
		Root:   root,
		Base:   base,
		Head:   head,
		Direct: direct,
	})
	if err != nil {
		return nil, err
	}
	files := make([]gitkit.FileChange, 0, len(resp.GetFiles()))
	for _, f := range resp.GetFiles() {
		files = append(files, gitkit.FileChange{
			Path:    f.GetPath(),
			OldPath: f.GetOldPath(),
			Status:  f.GetStatus(),
			Added:   int(f.GetAdded()),
			Deleted: int(f.GetDeleted()),
			Binary:  f.GetBinary(),
			OldSize: f.GetOldSize(),
			NewSize: f.GetNewSize(),
		})
	}
	commits := make([]gitkit.Commit, 0, len(resp.GetCommits()))
	for _, cm := range resp.GetCommits() {
		commits = append(commits, gitkit.Commit{
			SHA:     cm.GetSha(),
			Subject: cm.GetSubject(),
			Author:  cm.GetAuthor(),
			At:      cm.GetAt(),
		})
	}
	return &workspacefs.GitRangeResult{
		MergeBase: resp.GetMergeBase(),
		Head:      resp.GetHead(),
		BaseSHA:   resp.GetBaseSha(),
		Files:     files,
		Commits:   commits,
		Truncated: resp.GetTruncated(),
		ErrorCode: resp.GetErrorCode(),
		Detail:    resp.GetDetail(),
	}, nil
}

func (c *gitReviewClient) GitFileAt(ctx context.Context, deviceID int64, root, commit, path string) (*workspacefs.GitFileAtResult, error) {
	if deviceID == 0 {
		return workspacefs.GitFileAt(ctx, root, commit, path)
	}
	resp, err := callGitReviewRPC(ctx, c, deviceID, wirecall.WorkspaceFsGitFileAt, &agentrewire.WorkspaceFsGitFileAtRequest{
		Root:   root,
		Commit: commit,
		Path:   path,
	})
	if err != nil {
		return nil, err
	}
	return &workspacefs.GitFileAtResult{
		Content:   resp.GetContent(),
		Exists:    resp.GetExists(),
		TooLarge:  resp.GetTooLarge(),
		ErrorCode: resp.GetErrorCode(),
		Detail:    resp.GetDetail(),
	}, nil
}

func (c *gitReviewClient) GitMerge(ctx context.Context, deviceID int64, req workspacefs.GitMergeRequest) (*workspacefs.GitMergeResult, error) {
	if deviceID == 0 {
		return workspacefs.GitMerge(ctx, req)
	}
	resp, err := callGitReviewRPC(ctx, c, deviceID, wirecall.WorkspaceFsGitMerge, &agentrewire.WorkspaceFsGitMergeRequest{
		Root:           req.Root,
		Base:           req.Base,
		Source:         req.Source,
		ExpectedSource: req.ExpectedSource,
		Method:         req.Method,
		Title:          req.Title,
		Body:           req.Body,
		AuthorName:     req.AuthorName,
		AuthorEmail:    req.AuthorEmail,
	})
	if err != nil {
		return nil, err
	}
	return &workspacefs.GitMergeResult{
		MergedSHA: resp.GetMergedSha(),
		Pushed:    resp.GetPushed(),
		ErrorCode: resp.GetErrorCode(),
		Detail:    resp.GetDetail(),
		Files:     resp.GetFiles(),
	}, nil
}

func (c *gitReviewClient) GitSyncRemote(ctx context.Context, deviceID int64, req workspacefs.GitSyncRemoteRequest) (*workspacefs.GitSyncRemoteResult, error) {
	if deviceID == 0 {
		return workspacefs.GitSyncRemote(ctx, req, c.resolvedAgrctlPath())
	}
	resp, err := callGitReviewRPC(ctx, c, deviceID, wirecall.WorkspaceFsGitSyncRemote, &agentrewire.WorkspaceFsGitSyncRemoteRequest{
		Root:       req.Root,
		RemoteName: req.RemoteName,
		Url:        req.URL,
		PushBranch: req.PushBranch,
		GitToken:   req.GitToken,
	})
	if err != nil {
		return nil, err
	}
	return &workspacefs.GitSyncRemoteResult{
		HeadSHA:   resp.GetHeadSha(),
		Conflict:  resp.GetConflict(),
		ErrorCode: resp.GetErrorCode(),
		Detail:    resp.GetDetail(),
	}, nil
}
