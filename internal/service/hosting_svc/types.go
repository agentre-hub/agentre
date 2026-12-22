// Package hosting_svc 管理桌面端项目的 Agentre Git 托管状态、启停、上游同步与各机器上的 agentre remote 配置。
package hosting_svc

import (
	"context"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
)

const (
	// RemoteName 是启用托管后在各机器项目目录中自动配置的 git remote 名称。
	RemoteName = "agentre"

	StateSignedOut = "signedOut"
	StateDisabled  = "disabled"
	StateEnabled   = "enabled"

	RemoteStatusOK       = "ok"
	RemoteStatusConflict = "conflict"
	RemoteStatusMissing  = "missing"

	// 初始基线推送失败的原因码，由共享 UI 按语言翻译展示。
	BasePushProblemNoMachine  = "no_machine"
	BasePushProblemNoCommits  = "no_commits"
	BasePushProblemNotARepo   = "not_a_repo"
	BasePushProblemConflict   = "conflict"
	BasePushProblemAuthFailed = "auth_failed"
	BasePushProblemNetwork    = "network"
	//nolint:gosec // G101: 这是错误原因码常量，不是凭据明文
	BasePushProblemCredentialFailed = "credential_failed"
	BasePushProblemPushFailed       = "push_failed"
	BasePushProblemInspectFailed    = "inspect_failed"
)

// 上游同步失败的原因码，由共享 UI 按语言翻译展示；前四个沿用服务端的分类。
const (
	SyncFailDiverged       = "diverged"
	SyncFailAuth           = "auth_failed"
	SyncFailNetwork        = "network"
	SyncFailRejected       = "rejected"
	SyncFailQuota          = "quota_exceeded"
	SyncFailPrivateAddress = "private_address"
	SyncFailBaseMissing    = "base_missing"
)

// SyncStatus 描述最近一次上游同步结果。
type SyncStatus struct {
	At int64 `json:"at"`
	OK bool  `json:"ok"`
	// Code 是失败原因码（SyncFail*），服务端没给分类时为空。
	Code string `json:"code,omitempty"`
	// Reason 是服务端记录的原文，只供排查。
	Reason string `json:"reason,omitempty"`
}

// UsageView 描述托管仓库存储用量与账号配额（字节）。
type UsageView struct {
	Bytes      int64 `json:"bytes"`
	QuotaBytes int64 `json:"quotaBytes"`
}

// MachineView 描述单台机器上该项目的 agentre remote 状态。
// Remote 为空表示该机器离线且尚无已知状态，前端不显示「未配置」标签。
type MachineView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Online    bool   `json:"online"`
	Remote    string `json:"remote,omitempty"`
	RemoteURL string `json:"remoteUrl,omitempty"`
}

// BasePushProblem 描述某台机器尝试推送初始基线分支时遇到的问题。
type BasePushProblem struct {
	Machine string `json:"machine"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
}

// BasePushView 在无上游且托管仓库仍为空时出现，引导用户推送或重试推送基线分支。
type BasePushView struct {
	Problems []BasePushProblem `json:"problems,omitempty"`
}

// HostingView 是前端「Agentre 托管」设置节渲染所需的完整视图。
type HostingView struct {
	State       string        `json:"state"`
	RepoURL     string        `json:"repoUrl,omitempty"`
	UpstreamURL string        `json:"upstreamUrl,omitempty"`
	TokenSet    bool          `json:"tokenSet,omitempty"`
	LastSync    *SyncStatus   `json:"lastSync,omitempty"`
	Usage       *UsageView    `json:"usage,omitempty"`
	Machines    []MachineView `json:"machines,omitempty"`
	BasePush    *BasePushView `json:"basePush,omitempty"`
	Empty       bool          `json:"empty,omitempty"`
	// RepoExists 仅停用态使用：停用不删仓库，仓库还在时界面可单独确认删除。
	RepoExists bool `json:"repoExists,omitempty"`
}

// HostingSvc 是桌面端 Git 托管应用服务接口。
type HostingSvc interface {
	Status(ctx context.Context, projectID int64, refresh bool) (*HostingView, error)
	Enable(ctx context.Context, projectID int64, upstreamURL string, token *string) (*HostingView, error)
	PushBase(ctx context.Context, projectID int64) (*HostingView, error)
	UpdateUpstream(ctx context.Context, projectID int64, upstreamURL string, token *string) (*HostingView, error)
	ClearToken(ctx context.Context, projectID int64) (*HostingView, error)
	SyncNow(ctx context.Context, projectID int64) (*HostingView, error)
	Disable(ctx context.Context, projectID int64) (*HostingView, error)
	DeleteRepo(ctx context.Context, projectID int64) (*HostingView, error)
	EnsureRemotesForProject(ctx context.Context, projectID int64, force bool)
	EnsureRemotesForDevice(ctx context.Context, deviceID int64)
	InvalidateCache()
}

// Deps 是 hosting_svc 的可注入依赖集合（DIP）；缺省字段在生产环境回落到各包默认单例。
type Deps struct {
	ServerState       func(ctx context.Context) (*server_state_entity.ServerState, error)
	ServerAdmin       server_svc.GitHostingAdminClient
	Projects          project_repo.ProjectRepo
	ProjectLocations  project_location_repo.ProjectLocationRepo
	ListRemoteDevices func(ctx context.Context) ([]*remote_device_svc.DeviceView, error)
	MachineGit        workspace_fs_svc.GitReview
	// InspectLocalRemote 只读检查本机目录中同名 remote 的当前 URL，不改动仓库。
	InspectLocalRemote    func(ctx context.Context, dir, remoteName string) (url string, exists bool, isRepo bool)
	InvalidateReviewCache func()
	LocalMachineName      string
	CacheTTL              time.Duration
	EnsureCooldown        time.Duration
	RemoteOpTimeout       time.Duration
	Now                   func() time.Time
}
