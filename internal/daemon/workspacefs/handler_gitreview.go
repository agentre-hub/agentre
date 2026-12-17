package workspacefs

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"

	pkgworkspacefs "github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func mapGitReviewError(err error) error {
	switch {
	case errors.Is(err, pkgworkspacefs.ErrNoCwd):
		return wire.ErrNoCwd
	case errors.Is(err, pkgworkspacefs.ErrPathRefused):
		return wire.ErrPathRefused
	case errors.Is(err, pkgworkspacefs.ErrNotFound):
		return wire.ErrNotFound
	case errors.Is(err, pkgworkspacefs.ErrInvalidInput):
		return rpcerror.ErrInvalidParams
	default:
		return err
	}
}

// GitHeads 列出本地分支、默认基线与 refs/remotes/origin 下已知分支。
func (h *Handlers) GitHeads(ctx context.Context, req *agentrewire.WorkspaceFsGitHeadsRequest) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
	res, err := pkgworkspacefs.GitHeads(ctx, req.GetRoot())
	if err != nil {
		return nil, mapGitReviewError(err)
	}
	heads := make([]*agentrewire.WorkspaceFsGitHead, len(res.Heads))
	for i, hd := range res.Heads {
		heads[i] = &agentrewire.WorkspaceFsGitHead{
			Name:    hd.Name,
			Sha:     hd.SHA,
			Current: hd.Current,
		}
	}
	return &agentrewire.WorkspaceFsGitHeadsResponse{
		Heads:                heads,
		DefaultBase:          res.DefaultBase,
		OriginHeads:          res.OriginHeads,
		OriginHasDefaultBase: res.OriginHasDefaultBase,
		ErrorCode:            res.ErrorCode,
		Detail:               res.Detail,
	}, nil
}

// GitRange 计算两个提交/分支之间的文件变更与提交列表。
func (h *Handlers) GitRange(ctx context.Context, req *agentrewire.WorkspaceFsGitRangeRequest) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
	res, err := pkgworkspacefs.GitRange(ctx, req.GetRoot(), req.GetBase(), req.GetHead(), req.GetDirect())
	if err != nil {
		return nil, mapGitReviewError(err)
	}
	files := make([]*agentrewire.WorkspaceFsGitRangeFile, len(res.Files))
	for i, f := range res.Files {
		files[i] = &agentrewire.WorkspaceFsGitRangeFile{
			Path:    f.Path,
			OldPath: f.OldPath,
			Status:  f.Status,
			Added:   int32(f.Added),
			Deleted: int32(f.Deleted),
			Binary:  f.Binary,
			OldSize: f.OldSize,
			NewSize: f.NewSize,
		}
	}
	commits := make([]*agentrewire.WorkspaceFsGitCommit, len(res.Commits))
	for i, c := range res.Commits {
		commits[i] = &agentrewire.WorkspaceFsGitCommit{
			Sha:     c.SHA,
			Subject: c.Subject,
			Author:  c.Author,
			At:      c.At,
		}
	}
	return &agentrewire.WorkspaceFsGitRangeResponse{
		MergeBase: res.MergeBase,
		Head:      res.Head,
		BaseSha:   res.BaseSHA,
		Files:     files,
		Commits:   commits,
		Truncated: res.Truncated,
		ErrorCode: res.ErrorCode,
		Detail:    res.Detail,
	}, nil
}

// GitFileAt 读取指定提交下单个文件的 blob 内容。
func (h *Handlers) GitFileAt(ctx context.Context, req *agentrewire.WorkspaceFsGitFileAtRequest) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
	res, err := pkgworkspacefs.GitFileAt(ctx, req.GetRoot(), req.GetCommit(), req.GetPath())
	if err != nil {
		return nil, mapGitReviewError(err)
	}
	return &agentrewire.WorkspaceFsGitFileAtResponse{
		Content:   res.Content,
		Exists:    res.Exists,
		TooLarge:  res.TooLarge,
		ErrorCode: res.ErrorCode,
		Detail:    res.Detail,
	}, nil
}

// GitMerge 无工作区合并源分支到基线分支（优先推 origin，缺 origin/基线时回落本地）。
func (h *Handlers) GitMerge(ctx context.Context, req *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
	res, err := pkgworkspacefs.GitMerge(ctx, pkgworkspacefs.GitMergeRequest{
		Root:           req.GetRoot(),
		Base:           req.GetBase(),
		Source:         req.GetSource(),
		ExpectedSource: req.GetExpectedSource(),
		Method:         req.GetMethod(),
		Title:          req.GetTitle(),
		Body:           req.GetBody(),
		AuthorName:     req.GetAuthorName(),
		AuthorEmail:    req.GetAuthorEmail(),
	})
	if err != nil {
		return nil, mapGitReviewError(err)
	}
	return &agentrewire.WorkspaceFsGitMergeResponse{
		MergedSha: res.MergedSHA,
		Pushed:    res.Pushed,
		ErrorCode: res.ErrorCode,
		Detail:    res.Detail,
		Files:     res.Files,
	}, nil
}

// GitSyncRemote 配置托管 remote 与 credential helper，按需推送分支。
// 凭据安全规则：
//   - 请求中桌面端已传入 GitToken 时直接使用请求令牌，绝不自换；
//   - 仅当需要推送、请求未携带令牌、且目标 URL 与本机 agentred 登录的账号服务端完全同源时，
//     才由本机自换短期 git 凭据，防止把本机账号凭据发往其它服务端或其它账号；
//   - 其余情况不带凭据执行推送。
func (h *Handlers) GitSyncRemote(ctx context.Context, req *agentrewire.WorkspaceFsGitSyncRemoteRequest) (*agentrewire.WorkspaceFsGitSyncRemoteResponse, error) {
	gitToken := req.GetGitToken()
	if req.GetPushBranch() != "" && gitToken == "" && h.mintGitCredential != nil && h.serverURL != nil {
		if sameOriginURL(req.GetUrl(), h.serverURL()) {
			if minted, err := h.mintGitCredential(ctx); err == nil && minted != "" {
				gitToken = minted
			}
		}
	}
	res, err := pkgworkspacefs.GitSyncRemote(ctx, pkgworkspacefs.GitSyncRemoteRequest{
		Root:       req.GetRoot(),
		RemoteName: req.GetRemoteName(),
		URL:        req.GetUrl(),
		PushBranch: req.GetPushBranch(),
		GitToken:   gitToken,
	}, h.resolveAgrctlPath())
	if err != nil {
		return nil, mapGitReviewError(err)
	}
	return &agentrewire.WorkspaceFsGitSyncRemoteResponse{
		HeadSha:   res.HeadSHA,
		Conflict:  res.Conflict,
		ErrorCode: res.ErrorCode,
		Detail:    res.Detail,
	}, nil
}

func sameOriginURL(rawTarget, rawServer string) bool {
	tu, err := url.Parse(strings.TrimSpace(rawTarget))
	if err != nil || tu.Scheme == "" || tu.Host == "" {
		return false
	}
	su, err := url.Parse(strings.TrimSpace(rawServer))
	if err != nil || su.Scheme == "" || su.Host == "" {
		return false
	}
	tScheme := strings.ToLower(tu.Scheme)
	sScheme := strings.ToLower(su.Scheme)
	if tScheme != sScheme || (tScheme != "http" && tScheme != "https") {
		return false
	}
	tHost, tPort := splitHostPortWithDefault(tu.Host, tScheme)
	sHost, sPort := splitHostPortWithDefault(su.Host, sScheme)
	return tHost != "" && strings.EqualFold(tHost, sHost) && tPort == sPort
}

func splitHostPortWithDefault(hostport, scheme string) (string, string) {
	defPort := "443"
	if scheme == "http" {
		defPort = "80"
	}
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		if p == "" {
			p = defPort
		}
		return strings.Trim(h, "[]"), p
	}
	return strings.Trim(hostport, "[]"), defPort
}
