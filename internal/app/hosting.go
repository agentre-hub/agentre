package app

import (
	"context"

	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/hosting_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
)

func invalidateReviewHostingCache() {
	if svc := review_svc.Default(); svc != nil {
		svc.InvalidateHostingCache()
	}
}

func invalidateHostingCaches() {
	if svc := hosting_svc.Default(); svc != nil {
		svc.InvalidateCache()
	}
	invalidateReviewHostingCache()
}

// registerHostingService 在 Startup 中装配托管服务与 ctl_svc 的短期 git 凭据换取器。
func (a *App) registerHostingService() {
	hosting_svc.Register(hosting_svc.New(hosting_svc.Deps{
		InvalidateReviewCache: invalidateReviewHostingCache,
	}))
	ctl_svc.Default().RegisterGitCredentials(ctl_svc.ServerGitCredentialMinter())
}

// ProjectHostingGet 读取指定项目的 Agentre 托管状态（按需刷新）。
func (a *App) ProjectHostingGet(projectID int64) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().Status(a.ctx, projectID, true)
	return v, codedError(err)
}

// ProjectHostingEnable 为项目启用 Agentre 托管，并在各可达机器上配置 agentre remote。
func (a *App) ProjectHostingEnable(projectID int64, upstreamURL string, token *string) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().Enable(a.ctx, projectID, upstreamURL, token)
	return v, codedError(err)
}

// ProjectHostingPushBase 为已启用但仍为空的无上游托管仓库重试推送基线分支。
func (a *App) ProjectHostingPushBase(projectID int64) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().PushBase(a.ctx, projectID)
	return v, codedError(err)
}

// ProjectHostingUpdateUpstream 更新托管项目的上游地址或令牌（token 为 nil 保留原令牌）。
func (a *App) ProjectHostingUpdateUpstream(projectID int64, upstreamURL string, token *string) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().UpdateUpstream(a.ctx, projectID, upstreamURL, token)
	return v, codedError(err)
}

// ProjectHostingClearToken 清除托管项目已保存的上游令牌。
func (a *App) ProjectHostingClearToken(projectID int64) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().ClearToken(a.ctx, projectID)
	return v, codedError(err)
}

// ProjectHostingSync 立即触发一次上游基线分支同步。
func (a *App) ProjectHostingSync(projectID int64) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().SyncNow(a.ctx, projectID)
	return v, codedError(err)
}

// ProjectHostingDisable 停用托管（不动各机器上的 git remote）。
func (a *App) ProjectHostingDisable(projectID int64) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().Disable(a.ctx, projectID)
	return v, codedError(err)
}

// ProjectHostingDelete 永久删除托管仓库（不动各机器上的 git remote）。
func (a *App) ProjectHostingDelete(projectID int64) (*hosting_svc.HostingView, error) {
	v, err := hosting_svc.Default().DeleteRepo(a.ctx, projectID)
	return v, codedError(err)
}

// ensureProjectRemotesAsync 在项目路径新增/变更后异步补齐 agentre remote，不阻塞调用方。
func ensureProjectRemotesAsync(projectID int64) {
	if projectID <= 0 {
		return
	}
	svc := hosting_svc.Default()
	if svc == nil {
		return
	}
	go svc.EnsureRemotesForProject(context.Background(), projectID, false)
}

// ensureDeviceRemotesAsync 在某台 agentred 上线后异步补齐该设备上所有托管项目的 agentre remote。
func ensureDeviceRemotesAsync(deviceID int64) {
	if deviceID <= 0 {
		return
	}
	svc := hosting_svc.Default()
	if svc == nil {
		return
	}
	go svc.EnsureRemotesForDevice(context.Background(), deviceID)
}
