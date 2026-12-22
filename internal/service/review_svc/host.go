package review_svc

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

const (
	hostingCacheTTL = 30 * time.Second
	// 读上游地址只为决定合并前要不要问一句，不值得让详情页久等。
	upstreamLookupTimeout = 3 * time.Second
)

// ErrNoHost 表示项目既未启用托管，在本机或在线 agentred 上也没有可用的仓库路径。
var ErrNoHost = errors.New("review_svc: no available host for project")

// HostUnavailableReasonOf 从错误链中提取宿主不可用的类型化原因与详情。
func HostUnavailableReasonOf(err error) (HostUnavailableReason, string, bool) {
	if err == nil {
		return "", "", false
	}
	var hu *HostUnavailableError
	if errors.As(err, &hu) {
		return hu.Reason, hu.Detail, true
	}
	return "", "", false
}

// HostDeps 是 DefaultHost 的依赖注入集合（DIP）；缺省字段在生产环境回落到各包默认单例。
type HostDeps struct {
	LocalFingerprint  func() (devicefp.Carrier, error)
	Projects          project_repo.ProjectRepo
	ProjectLocations  project_location_repo.ProjectLocationRepo
	ResolveSession    func(ctx context.Context, sessionID int64) (deviceID int64, cwd string, err error)
	ListRemoteDevices func(ctx context.Context) ([]*remote_device_svc.DeviceView, error)
	MachineGit        workspace_fs_svc.GitReview
	ServerGit         server_svc.GitHostingClient
	Now               func() time.Time
}

// DefaultHost 是 review_svc.Host 的生产实现，统一路由本机、agentred 与账号托管服务端三种宿主。
type DefaultHost struct {
	deps HostDeps

	cacheMu          sync.Mutex
	hostingRepos     map[string]server_svc.GitRepoInfo
	hostingFetchedAt time.Time
}

// NewHost 构造审阅 git 宿主路由器。
func NewHost(deps HostDeps) *DefaultHost {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &DefaultHost{deps: deps}
}

// InvalidateHostingCache 清空托管仓库列表的短暂缓存；托管设置变更或登录/登出时调用。
func (h *DefaultHost) InvalidateHostingCache() {
	h.cacheMu.Lock()
	h.hostingRepos = nil
	h.hostingFetchedAt = time.Time{}
	h.cacheMu.Unlock()
}

func (h *DefaultHost) localFP() (devicefp.Carrier, error) {
	if h.deps.LocalFingerprint != nil {
		return h.deps.LocalFingerprint()
	}
	if rd := remote_device_svc.Default(); rd != nil {
		return rd.DeviceFingerprint()
	}
	return "", errors.New("review_svc: local device fingerprint unavailable")
}

func (h *DefaultHost) projects() project_repo.ProjectRepo {
	if h.deps.Projects != nil {
		return h.deps.Projects
	}
	return project_repo.Project()
}

func (h *DefaultHost) locations() project_location_repo.ProjectLocationRepo {
	if h.deps.ProjectLocations != nil {
		return h.deps.ProjectLocations
	}
	return project_location_repo.ProjectLocation()
}

func (h *DefaultHost) resolveSession(ctx context.Context, sessionID int64) (int64, string, error) {
	if h.deps.ResolveSession != nil {
		return h.deps.ResolveSession(ctx, sessionID)
	}
	if d := dispatch_svc.Dispatch(); d != nil {
		return d.ResolveSessionWorkspace(ctx, sessionID)
	}
	return 0, "", errors.New("review_svc: dispatch service unavailable")
}

func (h *DefaultHost) listRemoteDevices(ctx context.Context) ([]*remote_device_svc.DeviceView, error) {
	if h.deps.ListRemoteDevices != nil {
		return h.deps.ListRemoteDevices(ctx)
	}
	if rd := remote_device_svc.Default(); rd != nil {
		return rd.List(ctx)
	}
	return nil, nil
}

func (h *DefaultHost) machineGit() workspace_fs_svc.GitReview {
	if h.deps.MachineGit != nil {
		return h.deps.MachineGit
	}
	return workspace_fs_svc.NewGitReview(nil, "")
}

func (h *DefaultHost) serverGit() server_svc.GitHostingClient {
	if h.deps.ServerGit != nil {
		return h.deps.ServerGit
	}
	if srv := server_svc.Server(); srv != nil {
		if c, ok := srv.(server_svc.GitHostingClient); ok {
			return c
		}
	}
	return nil
}

func (h *DefaultHost) getHostingRepo(ctx context.Context, projectSyncID string) (server_svc.GitRepoInfo, bool) {
	projectSyncID = strings.TrimSpace(projectSyncID)
	if projectSyncID == "" {
		return server_svc.GitRepoInfo{}, false
	}
	cli := h.serverGit()
	if cli == nil {
		return server_svc.GitRepoInfo{}, false
	}

	now := h.deps.Now()
	h.cacheMu.Lock()
	if h.hostingRepos != nil && now.Sub(h.hostingFetchedAt) < hostingCacheTTL {
		repo, ok := h.hostingRepos[projectSyncID]
		h.cacheMu.Unlock()
		return repo, ok && repo.Enabled
	}
	h.cacheMu.Unlock()

	items, err := cli.ListGitRepos(ctx)
	if errors.Is(err, server_svc.ErrNotLoggedIn) {
		h.InvalidateHostingCache()
		return server_svc.GitRepoInfo{}, false
	}
	if err != nil {
		// 暂时读不到列表不等于没启用托管：审阅的宿主在创建时就定死了，沿用上次读到的列表，
		// 免得托管项目的审阅被永久记到本机上。
		logger.Ctx(ctx).Warn("review_svc.DefaultHost.getHostingRepo: list hosted repos failed, using the last known list",
			zap.String("projectSyncId", projectSyncID), zap.Error(err))
		h.cacheMu.Lock()
		defer h.cacheMu.Unlock()
		repo, ok := h.hostingRepos[projectSyncID]
		return repo, ok && repo.Enabled
	}

	next := make(map[string]server_svc.GitRepoInfo, len(items))
	for _, it := range items {
		if sid := strings.TrimSpace(it.ProjectSyncID); sid != "" {
			next[sid] = it
		}
	}
	h.cacheMu.Lock()
	h.hostingRepos = next
	h.hostingFetchedAt = now
	repo, ok := next[projectSyncID]
	h.cacheMu.Unlock()
	return repo, ok && repo.Enabled
}

// ResolveTarget 为项目确定审阅的 git 宿主目标：
//  1. 账号服务端启用了托管（未登录绝不选 server）→ server；
//  2. 从会话发起 → 会话所在机器；若项目路径上当前分支指向与会话 cwd 相同提交则用项目路径，否则用会话 cwd；
//  3. 非会话发起 → 本机项目路径，其次在线 agentred 的项目位置；都无则返回 ErrNoHost。
func (h *DefaultHost) ResolveTarget(ctx context.Context, projectID int64, sessionID int64) (Target, error) {
	var projPath, projSyncID string
	if pRepo := h.projects(); pRepo != nil && projectID > 0 {
		proj, err := pRepo.Find(ctx, projectID)
		if err != nil {
			return Target{}, err
		}
		if proj != nil {
			projPath = strings.TrimSpace(proj.Path)
			projSyncID = strings.TrimSpace(proj.SyncID)
		}
	}

	if _, enabled := h.getHostingRepo(ctx, projSyncID); enabled {
		target := Target{
			Kind:          sharedreview.HostServer,
			ProjectSyncID: projSyncID,
			ProjectID:     projectID,
		}
		if sessionID > 0 {
			if mt, err := h.resolveMachineTarget(ctx, projectID, sessionID, projPath); err == nil {
				target.PushDeviceFingerprint = mt.DeviceFingerprint
				target.PushPath = mt.Path
			}
		}
		return target, nil
	}

	return h.resolveMachineTarget(ctx, projectID, sessionID, projPath)
}

func (h *DefaultHost) resolveMachineTarget(ctx context.Context, projectID int64, sessionID int64, localProjPath string) (Target, error) {
	if sessionID > 0 {
		deviceID, cwd, err := h.resolveSession(ctx, sessionID)
		if err != nil {
			return Target{}, ErrNoHost
		}
		cwd = strings.TrimSpace(cwd)

		var fp devicefp.Carrier
		var machineProjPath string
		if deviceID == 0 {
			selfFP, err := h.localFP()
			if err != nil {
				return Target{}, err
			}
			fp = selfFP
			machineProjPath = localProjPath
		} else {
			devs, _ := h.listRemoteDevices(ctx)
			for _, d := range devs {
				if d != nil && d.ID == deviceID {
					fp = d.DaemonFingerprint
					break
				}
			}
			if fp == "" {
				return Target{}, ErrNoHost
			}
			if lRepo := h.locations(); lRepo != nil && projectID > 0 {
				if loc, lerr := lRepo.FindByProjectAndFingerprint(ctx, projectID, fp); lerr == nil && loc != nil {
					machineProjPath = strings.TrimSpace(loc.Path)
				} else if loc, lerr := lRepo.FindByProjectAndDevice(ctx, projectID, strconv.FormatInt(deviceID, 10)); lerr == nil && loc != nil {
					machineProjPath = strings.TrimSpace(loc.Path)
				}
			}
		}

		chosen := h.pickSessionRepoPath(ctx, deviceID, machineProjPath, cwd)
		if chosen == "" {
			return Target{}, ErrNoHost
		}
		return Target{
			Kind:              sharedreview.HostMachine,
			DeviceFingerprint: fp,
			Path:              chosen,
			ProjectID:         projectID,
		}, nil
	}

	// 无会话：先本机项目路径，再在线 agentred 的项目位置。
	if localProjPath != "" {
		selfFP, err := h.localFP()
		if err != nil {
			return Target{}, err
		}
		return Target{
			Kind:              sharedreview.HostMachine,
			DeviceFingerprint: selfFP,
			Path:              localProjPath,
			ProjectID:         projectID,
		}, nil
	}

	if lRepo := h.locations(); lRepo != nil && projectID > 0 {
		locs, err := lRepo.ListByProject(ctx, projectID)
		if err != nil {
			return Target{}, err
		}
		devs, err := h.listRemoteDevices(ctx)
		if err != nil {
			return Target{}, err
		}
		onlineByFP := make(map[devicefp.Carrier]*remote_device_svc.DeviceView)
		onlineByID := make(map[string]*remote_device_svc.DeviceView)
		for _, d := range devs {
			if d != nil && d.Online {
				onlineByFP[d.DaemonFingerprint] = d
				onlineByID[strconv.FormatInt(d.ID, 10)] = d
			}
		}
		for _, loc := range locs {
			if loc == nil || strings.TrimSpace(loc.Path) == "" {
				continue
			}
			dev := onlineByFP[loc.DeviceFingerprint]
			if dev == nil && loc.DeviceID != "" {
				dev = onlineByID[loc.DeviceID]
			}
			if dev != nil {
				return Target{
					Kind:              sharedreview.HostMachine,
					DeviceFingerprint: dev.DaemonFingerprint,
					Path:              strings.TrimSpace(loc.Path),
					ProjectID:         projectID,
				}, nil
			}
		}
	}

	return Target{}, ErrNoHost
}

// pickSessionRepoPath 实现 worktree 共享 refs 判定：
// 当项目路径上会话当前分支指向的提交与会话 cwd 一致时优先用项目路径，否则退回会话 cwd。
func (h *DefaultHost) pickSessionRepoPath(ctx context.Context, deviceID int64, projectPath, cwd string) string {
	if projectPath == "" {
		return cwd
	}
	if cwd == "" || projectPath == cwd {
		return projectPath
	}
	mGit := h.machineGit()
	cwdHeads, err := mGit.GitHeads(ctx, deviceID, cwd)
	if err != nil || cwdHeads == nil || cwdHeads.ErrorCode != "" {
		return cwd
	}
	var curName, curSHA string
	for _, hd := range cwdHeads.Heads {
		if hd.Current {
			curName = hd.Name
			curSHA = hd.SHA
			break
		}
	}
	if curName == "" || curSHA == "" {
		return cwd
	}
	projHeads, err := mGit.GitHeads(ctx, deviceID, projectPath)
	if err != nil || projHeads == nil || projHeads.ErrorCode != "" {
		return cwd
	}
	for _, hd := range projHeads.Heads {
		if hd.Name == curName && hd.SHA == curSHA {
			return projectPath
		}
	}
	return cwd
}

// resolveDeviceID 把机器宿主指纹解析为本地（0）或配对 agentred 的设备 ID；
// 既非本机又不在已配对 agentred 清单中时，判定为另一台桌面端（other_desktop）。
func (h *DefaultHost) resolveDeviceID(ctx context.Context, fp devicefp.Carrier) (int64, error) {
	trimmed := devicefp.Carrier(strings.TrimSpace(string(fp)))
	if trimmed == "" {
		return 0, nil
	}
	selfFP, err := h.localFP()
	if err == nil && trimmed == selfFP {
		return 0, nil
	}
	devs, err := h.listRemoteDevices(ctx)
	if err != nil {
		return 0, &HostUnavailableError{Reason: HostUnavailableOffline, Detail: err.Error(), Err: err}
	}
	for _, d := range devs {
		if d != nil && d.DaemonFingerprint == trimmed {
			return d.ID, nil
		}
	}
	return 0, &HostUnavailableError{Reason: HostUnavailableOtherDesktop, Detail: "review is hosted on another desktop"}
}

func (h *DefaultHost) Heads(ctx context.Context, target Target) (HostHeads, error) {
	if target.Kind == sharedreview.HostServer {
		cli := h.serverGit()
		if cli == nil || strings.TrimSpace(target.ProjectSyncID) == "" {
			return HostHeads{}, &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "git hosting client unavailable"}
		}
		resp, err := cli.GitRepoHeads(ctx, target.ProjectSyncID)
		if err != nil {
			return HostHeads{}, mapServerHostErr(err)
		}
		heads := make([]gitkit.Head, 0, len(resp.Heads))
		for _, hd := range resp.Heads {
			heads = append(heads, gitkit.Head{Name: hd.Name, SHA: hd.SHA, Current: hd.Current})
		}
		return HostHeads{
			Heads:                heads,
			DefaultBase:          resp.DefaultBase,
			OriginHeads:          resp.OriginHeads,
			OriginHasDefaultBase: resp.OriginHasDefaultBase,
		}, nil
	}

	devID, err := h.resolveDeviceID(ctx, target.DeviceFingerprint)
	if err != nil {
		return HostHeads{}, err
	}
	resp, err := h.machineGit().GitHeads(ctx, devID, target.Path)
	if err != nil {
		return HostHeads{}, mapMachineHostErr(err)
	}
	if resp.ErrorCode != "" {
		return HostHeads{}, mapGitkitErrorCodeToUnavailable(resp.ErrorCode, resp.Detail)
	}
	return HostHeads{
		Heads:                resp.Heads,
		DefaultBase:          resp.DefaultBase,
		OriginHeads:          resp.OriginHeads,
		OriginHasDefaultBase: resp.OriginHasDefaultBase,
	}, nil
}

func (h *DefaultHost) Range(ctx context.Context, target Target, base, head string, direct bool) (HostRange, error) {
	if target.Kind == sharedreview.HostServer {
		cli := h.serverGit()
		if cli == nil || strings.TrimSpace(target.ProjectSyncID) == "" {
			return HostRange{}, &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "git hosting client unavailable"}
		}
		resp, err := cli.GitRepoRange(ctx, target.ProjectSyncID, base, head, direct)
		if err != nil {
			return HostRange{}, mapServerHostErr(err)
		}
		files := make([]gitkit.FileChange, 0, len(resp.Files))
		for _, f := range resp.Files {
			files = append(files, gitkit.FileChange{
				Path: f.Path, OldPath: f.OldPath, Status: f.Status,
				Added: f.Added, Deleted: f.Deleted, Binary: f.Binary,
				OldSize: f.OldSize, NewSize: f.NewSize,
			})
		}
		commits := make([]sharedreview.CommitInfo, 0, len(resp.Commits))
		for _, cm := range resp.Commits {
			commits = append(commits, sharedreview.CommitInfo{SHA: cm.SHA, Subject: cm.Subject})
		}
		baseSHA := resp.BaseSHA
		if baseSHA == "" {
			baseSHA = resp.MergeBase
		}
		return HostRange{
			MergeBase: resp.MergeBase,
			Head:      resp.Head,
			BaseSHA:   baseSHA,
			Files:     files,
			Commits:   commits,
			Truncated: resp.Truncated,
		}, nil
	}

	devID, err := h.resolveDeviceID(ctx, target.DeviceFingerprint)
	if err != nil {
		return HostRange{}, err
	}
	resp, err := h.machineGit().GitRange(ctx, devID, target.Path, base, head, direct)
	if err != nil {
		return HostRange{}, mapMachineHostErr(err)
	}
	if resp.ErrorCode != "" {
		return HostRange{}, mapGitkitErrorCodeToUnavailable(resp.ErrorCode, resp.Detail)
	}
	commits := make([]sharedreview.CommitInfo, 0, len(resp.Commits))
	for _, cm := range resp.Commits {
		commits = append(commits, sharedreview.CommitInfo{SHA: cm.SHA, Subject: cm.Subject})
	}
	baseSHA := resp.BaseSHA
	if baseSHA == "" {
		baseSHA = resp.MergeBase
	}
	return HostRange{
		MergeBase: resp.MergeBase,
		Head:      resp.Head,
		BaseSHA:   baseSHA,
		Files:     resp.Files,
		Commits:   commits,
		Truncated: resp.Truncated,
	}, nil
}

func (h *DefaultHost) FileAt(ctx context.Context, target Target, commit, path string) (HostFile, error) {
	if target.Kind == sharedreview.HostServer {
		cli := h.serverGit()
		if cli == nil || strings.TrimSpace(target.ProjectSyncID) == "" {
			return HostFile{}, &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "git hosting client unavailable"}
		}
		resp, err := cli.GitRepoFile(ctx, target.ProjectSyncID, commit, path)
		if err != nil {
			return HostFile{}, mapServerHostErr(err)
		}
		return HostFile{Content: resp.Content, Exists: resp.Exists, TooLarge: resp.TooLarge}, nil
	}

	devID, err := h.resolveDeviceID(ctx, target.DeviceFingerprint)
	if err != nil {
		return HostFile{}, err
	}
	resp, err := h.machineGit().GitFileAt(ctx, devID, target.Path, commit, path)
	if err != nil {
		return HostFile{}, mapMachineHostErr(err)
	}
	if resp.ErrorCode != "" {
		return HostFile{}, mapGitkitErrorCodeToUnavailable(resp.ErrorCode, resp.Detail)
	}
	return HostFile{Content: resp.Content, Exists: resp.Exists, TooLarge: resp.TooLarge}, nil
}

func (h *DefaultHost) Merge(ctx context.Context, target Target, req HostMergeRequest) (HostMergeResult, error) {
	if target.Kind == sharedreview.HostServer {
		cli := h.serverGit()
		if cli == nil || strings.TrimSpace(target.ProjectSyncID) == "" {
			return HostMergeResult{}, &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "git hosting client unavailable"}
		}
		resp, err := cli.GitRepoMerge(ctx, target.ProjectSyncID, server_svc.GitMergeRequest{
			Review:         req.ReviewSyncID,
			Base:           req.Base,
			Source:         req.Source,
			ExpectedSource: req.ExpectedSource,
			Method:         req.Method,
			Title:          req.Title,
			Body:           req.Body,
		})
		if err != nil {
			var gitErr *server_svc.GitHostingError
			if errors.As(err, &gitErr) && isMergeRefusalCode(gitErr.Code) {
				return HostMergeResult{
					ErrorCode: gitErr.Code,
					Detail:    gitErr.Detail,
					Files:     gitErr.Files,
				}, nil
			}
			return HostMergeResult{}, mapServerHostErr(err)
		}
		out := HostMergeResult{MergedSHA: resp.MergedSHA, Pushed: resp.Pushed}
		if up := resp.Upstream; up.State != "" && up.State != server_svc.GitUpstreamNone {
			out.HasUpstreamResult = true
			out.UpstreamOK, out.UpstreamError = upstreamOutcome(up)
		}
		return out, nil
	}

	devID, err := h.resolveDeviceID(ctx, target.DeviceFingerprint)
	if err != nil {
		return HostMergeResult{}, err
	}
	resp, err := h.machineGit().GitMerge(ctx, devID, workspacefs.GitMergeRequest{
		Root:           target.Path,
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
		return HostMergeResult{}, mapMachineHostErr(err)
	}
	if resp.ErrorCode != "" {
		if resp.ErrorCode == gitkit.ErrCodeNotARepo {
			return HostMergeResult{}, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: resp.Detail}
		}
		return HostMergeResult{
			ErrorCode: resp.ErrorCode,
			Detail:    resp.Detail,
			Files:     resp.Files,
		}, nil
	}
	return HostMergeResult{
		MergedSHA: resp.MergedSHA,
		Pushed:    resp.Pushed,
	}, nil
}

// PushSource 把托管项目的源分支从机器仓库推送到账号服务端的 agentre remote。
func (h *DefaultHost) PushSource(ctx context.Context, target Target, branch string) error {
	if target.Kind != sharedreview.HostServer {
		return nil
	}
	cli := h.serverGit()
	if cli == nil || strings.TrimSpace(target.ProjectSyncID) == "" {
		return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "git hosting client unavailable"}
	}
	repo, ok := h.getHostingRepo(ctx, target.ProjectSyncID)
	if !ok || strings.TrimSpace(repo.URL) == "" {
		// 缓存可能陈旧，清一次再查。
		h.InvalidateHostingCache()
		repo, ok = h.getHostingRepo(ctx, target.ProjectSyncID)
		if !ok || strings.TrimSpace(repo.URL) == "" {
			return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "hosted repository not found"}
		}
	}

	pushFP := target.PushDeviceFingerprint
	pushPath := strings.TrimSpace(target.PushPath)
	if pushPath == "" && target.ProjectID > 0 {
		var localProjPath string
		if pRepo := h.projects(); pRepo != nil {
			if proj, err := pRepo.Find(ctx, target.ProjectID); err == nil && proj != nil {
				localProjPath = strings.TrimSpace(proj.Path)
			}
		}
		if mt, err := h.resolveMachineTarget(ctx, target.ProjectID, 0, localProjPath); err == nil {
			pushFP = mt.DeviceFingerprint
			pushPath = mt.Path
		}
	}
	if pushPath == "" {
		return ErrNoHost
	}
	devID, err := h.resolveDeviceID(ctx, pushFP)
	if err != nil {
		return err
	}

	cred, err := cli.MintGitCredentials(ctx)
	if err != nil {
		return mapServerHostErr(err)
	}
	// 严禁把 cred.Password 写入任何日志。
	res, err := h.machineGit().GitSyncRemote(ctx, devID, workspacefs.GitSyncRemoteRequest{
		Root:       pushPath,
		RemoteName: "agentre",
		URL:        repo.URL,
		PushBranch: branch,
		GitToken:   cred.Password,
	})
	if err != nil {
		logger.Ctx(ctx).Warn("review_svc.DefaultHost.PushSource: sync remote failed",
			zap.String("projectSyncId", target.ProjectSyncID), zap.String("branch", branch))
		return mapMachineHostErr(err)
	}
	if res.Conflict {
		return errors.New("review_svc: existing agentre remote points to a different URL")
	}
	if res.ErrorCode != "" {
		return errors.New(res.ErrorCode + ": " + res.Detail)
	}
	return nil
}

// PushUpstream 让托管端把 base 分支重新推回上游。
func (h *DefaultHost) PushUpstream(ctx context.Context, target Target, base string) (HostUpstreamResult, error) {
	if target.Kind != sharedreview.HostServer {
		return HostUpstreamResult{}, errors.New("review_svc: push-upstream only supported on server host")
	}
	cli := h.serverGit()
	if cli == nil || strings.TrimSpace(target.ProjectSyncID) == "" {
		return HostUpstreamResult{}, &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "git hosting client unavailable"}
	}
	resp, err := cli.GitRepoPushUpstream(ctx, target.ProjectSyncID, server_svc.GitPushUpstreamRequest{Base: base})
	if err != nil {
		return HostUpstreamResult{}, mapServerHostErr(err)
	}
	ok, reason := upstreamOutcome(resp.Upstream)
	return HostUpstreamResult{OK: ok, Reason: reason}, nil
}

// upstreamOutcome 把托管端的上游推送状态换成审阅里保存的「成功 / 失败原因」。
func upstreamOutcome(up server_svc.GitUpstreamPush) (ok bool, reason string) {
	if up.State == server_svc.GitUpstreamOK {
		return true, ""
	}
	return false, sharedreview.UpstreamReason(up.Code, up.Detail)
}

func isMergeRefusalCode(code string) bool {
	switch code {
	case gitkit.ErrCodeConflict,
		gitkit.ErrCodeBaseCheckedOut,
		gitkit.ErrCodeSourceMoved,
		gitkit.ErrCodePushRejected,
		gitkit.ErrCodeAuthFailed,
		gitkit.ErrCodeNetwork,
		gitkit.ErrCodeRefNotFound:
		return true
	default:
		return false
	}
}

func mapGitkitErrorCodeToUnavailable(errCode, detail string) error {
	switch errCode {
	case gitkit.ErrCodeNotARepo, gitkit.ErrCodeRefNotFound:
		return &HostUnavailableError{Reason: HostUnavailableMissing, Detail: detail}
	default:
		return &HostUnavailableError{Reason: HostUnavailableOffline, Detail: detail}
	}
}

func mapServerHostErr(err error) error {
	if err == nil {
		return nil
	}
	var hu *HostUnavailableError
	if errors.As(err, &hu) {
		return err
	}
	var vm *syncwire.VersionMismatchError
	if errors.As(err, &vm) {
		return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: vm.Error(), Err: err}
	}
	var gitErr *server_svc.GitHostingError
	if errors.As(err, &gitErr) {
		if gitErr.Status == 404 || gitErr.Code == gitkit.ErrCodeNotARepo || gitErr.Code == gitkit.ErrCodeRefNotFound {
			return &HostUnavailableError{Reason: HostUnavailableMissing, Detail: gitErr.Detail, Err: err}
		}
		return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: gitErr.Detail, Err: err}
	}
	return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: err.Error(), Err: err}
}

func mapMachineHostErr(err error) error {
	if err == nil {
		return nil
	}
	var hu *HostUnavailableError
	if errors.As(err, &hu) {
		return err
	}
	if errors.Is(err, client.ErrPeerProtocolUnsupported) {
		return &HostUnavailableError{Reason: HostUnavailableOutdated, Detail: "agentred protocol outdated", Err: err}
	}
	var rpcErr *protorpc.Error
	if errors.As(err, &rpcErr) {
		switch {
		case rpcErr.Code == protorpc.CodeMethodNotFound:
			return &HostUnavailableError{Reason: HostUnavailableOutdated, Detail: rpcErr.Message, Err: err}
		case int(rpcErr.Code) == wire.ErrCodeNotFound:
			return &HostUnavailableError{Reason: HostUnavailableMissing, Detail: rpcErr.Message, Err: err}
		default:
			return &HostUnavailableError{Reason: HostUnavailableOffline, Detail: rpcErr.Message, Err: err}
		}
	}
	if errors.Is(err, workspacefs.ErrNotFound) || errors.Is(err, gitkit.ErrNotARepo) || errors.Is(err, gitkit.ErrRefNotFound) {
		return &HostUnavailableError{Reason: HostUnavailableMissing, Detail: err.Error(), Err: err}
	}
	return &HostUnavailableError{Reason: HostUnavailableOffline, Detail: err.Error(), Err: err}
}

var _ Host = (*DefaultHost)(nil)

// UpstreamURL 从托管仓库列表里读上游地址。
func (h *DefaultHost) UpstreamURL(ctx context.Context, target Target) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, upstreamLookupTimeout)
	defer cancel()
	repo, ok := h.getHostingRepo(ctx, target.ProjectSyncID)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(repo.UpstreamURL), true
}
