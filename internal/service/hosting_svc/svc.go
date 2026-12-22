package hosting_svc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
)

const (
	defaultCacheTTL        = 30 * time.Second
	defaultEnsureCooldown  = 30 * time.Second
	defaultRemoteOpTimeout = 8 * time.Second
	localMachineKey        = "local"
)

type machineRemoteState struct {
	status    string
	remoteURL string
}

type hostingSvc struct {
	deps Deps

	mu               sync.Mutex
	repos            map[string]server_svc.GitRepoInfo
	fetchedAt        time.Time
	lastEnsured      map[string]time.Time
	remoteStates     map[string]machineRemoteState
	basePushProblems map[string][]BasePushProblem
}

var (
	defaultMu  sync.RWMutex
	defaultSvc HostingSvc = New(Deps{})
)

// Default 返回全局托管服务单例。
func Default() HostingSvc {
	defaultMu.RLock()
	s := defaultSvc
	defaultMu.RUnlock()
	return s
}

// Register 替换全局托管服务单例（用于启动接线或单测）。
func Register(s HostingSvc) {
	defaultMu.Lock()
	defaultSvc = s
	defaultMu.Unlock()
}

// New 构造托管服务实例。
func New(deps Deps) HostingSvc {
	if deps.CacheTTL <= 0 {
		deps.CacheTTL = defaultCacheTTL
	}
	if deps.EnsureCooldown <= 0 {
		deps.EnsureCooldown = defaultEnsureCooldown
	}
	if deps.RemoteOpTimeout <= 0 {
		deps.RemoteOpTimeout = defaultRemoteOpTimeout
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &hostingSvc{
		deps:             deps,
		lastEnsured:      make(map[string]time.Time),
		remoteStates:     make(map[string]machineRemoteState),
		basePushProblems: make(map[string][]BasePushProblem),
	}
}

func (s *hostingSvc) serverState(ctx context.Context) (*server_state_entity.ServerState, error) {
	if s.deps.ServerState != nil {
		return s.deps.ServerState(ctx)
	}
	if srv := server_svc.Server(); srv != nil {
		return srv.GetState(ctx)
	}
	return nil, nil
}

func (s *hostingSvc) serverAdmin() server_svc.GitHostingAdminClient {
	if s.deps.ServerAdmin != nil {
		return s.deps.ServerAdmin
	}
	if srv := server_svc.Server(); srv != nil {
		if c, ok := srv.(server_svc.GitHostingAdminClient); ok {
			return c
		}
	}
	return nil
}

func (s *hostingSvc) projects() project_repo.ProjectRepo {
	if s.deps.Projects != nil {
		return s.deps.Projects
	}
	return project_repo.Project()
}

func (s *hostingSvc) locations() project_location_repo.ProjectLocationRepo {
	if s.deps.ProjectLocations != nil {
		return s.deps.ProjectLocations
	}
	return project_location_repo.ProjectLocation()
}

func (s *hostingSvc) listRemoteDevices(ctx context.Context) ([]*remote_device_svc.DeviceView, error) {
	if s.deps.ListRemoteDevices != nil {
		return s.deps.ListRemoteDevices(ctx)
	}
	if rd := remote_device_svc.Default(); rd != nil {
		return rd.List(ctx)
	}
	return nil, nil
}

func (s *hostingSvc) machineGit() workspace_fs_svc.GitReview {
	if s.deps.MachineGit != nil {
		return s.deps.MachineGit
	}
	return workspace_fs_svc.NewGitReview(nil, "")
}

func (s *hostingSvc) inspectLocalRemote(ctx context.Context, dir, remoteName string) (string, bool, bool) {
	if s.deps.InspectLocalRemote != nil {
		return s.deps.InspectLocalRemote(ctx, dir, remoteName)
	}
	return workspacefs.InspectGitRemote(ctx, dir, remoteName)
}

func (s *hostingSvc) localMachineName() string {
	if name := strings.TrimSpace(s.deps.LocalMachineName); name != "" {
		return name
	}
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		return host
	}
	return "Local"
}

func (s *hostingSvc) invalidateAllCaches() {
	s.InvalidateCache()
	if s.deps.InvalidateReviewCache != nil {
		s.deps.InvalidateReviewCache()
	}
}

// InvalidateCache 清空托管仓库列表缓存（登录、登出或托管变更时调用）。
func (s *hostingSvc) InvalidateCache() {
	s.mu.Lock()
	s.repos = nil
	s.fetchedAt = time.Time{}
	s.mu.Unlock()
}

func (s *hostingSvc) listRepos(ctx context.Context, refresh bool) (map[string]server_svc.GitRepoInfo, error) {
	cli := s.serverAdmin()
	if cli == nil {
		return nil, server_svc.ErrNotLoggedIn
	}
	now := s.deps.Now()
	if !refresh {
		s.mu.Lock()
		if s.repos != nil && now.Sub(s.fetchedAt) < s.deps.CacheTTL {
			cp := cloneReposMap(s.repos)
			s.mu.Unlock()
			return cp, nil
		}
		s.mu.Unlock()
	}

	items, err := cli.ListGitRepos(ctx)
	if errors.Is(err, server_svc.ErrNotLoggedIn) {
		s.invalidateAllCaches()
		return nil, server_svc.ErrNotLoggedIn
	}
	if err != nil {
		// 服务端暂时不可达不清空上次缓存的托管清单，避免把已托管项目误判为未启用。
		s.mu.Lock()
		if s.repos != nil {
			cp := cloneReposMap(s.repos)
			s.mu.Unlock()
			return cp, nil
		}
		s.mu.Unlock()
		return nil, err
	}

	next := make(map[string]server_svc.GitRepoInfo, len(items))
	for _, it := range items {
		if sid := strings.TrimSpace(it.ProjectSyncID); sid != "" {
			next[sid] = it
		}
	}
	s.mu.Lock()
	s.repos = next
	s.fetchedAt = now
	cp := cloneReposMap(next)
	s.mu.Unlock()
	return cp, nil
}

func cloneReposMap(src map[string]server_svc.GitRepoInfo) map[string]server_svc.GitRepoInfo {
	out := make(map[string]server_svc.GitRepoInfo, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (s *hostingSvc) Status(ctx context.Context, projectID int64, refresh bool) (*HostingView, error) {
	st, err := s.serverState(ctx)
	if err != nil {
		return nil, err
	}
	if st == nil || !st.IsLoggedIn() || strings.TrimSpace(st.ServerURL) == "" {
		return &HostingView{State: StateSignedOut}, nil
	}
	proj, err := s.requireProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	repos, err := s.listRepos(ctx, refresh)
	if errors.Is(err, server_svc.ErrNotLoggedIn) {
		return &HostingView{State: StateSignedOut}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.buildView(ctx, st.ServerURL, proj, repos), nil
}

func (s *hostingSvc) Enable(ctx context.Context, projectID int64, upstreamURL string, token *string) (*HostingView, error) {
	proj, cli, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	upstreamURL = strings.TrimSpace(upstreamURL)
	repo, err := cli.EnableGitRepo(ctx, proj.SyncID, server_svc.EnableGitRepoRequest{
		UpstreamURL:   upstreamURL,
		UpstreamToken: token,
	})
	if err != nil {
		return nil, mapServerErr(ctx, err)
	}
	s.invalidateAllCaches()

	// 启用后并发为本机与所有在线 agentred 配置 agentre remote（单机限超时，互不阻塞）。
	s.ensureRemotesForProjectWithURL(ctx, proj, repo.URL, true)

	// 无上游且仓库为空时尝试把基线分支推上去；启用本身已经成功，推失败时把问题写进视图而非报错，
	// 让界面保持「已启用」状态并提供「推送」重试按钮。
	if upstreamURL == "" && repo.Empty {
		problems := s.tryPushInitialBaseBranch(ctx, proj, repo.URL)
		s.setBasePushProblems(proj.SyncID, problems)
		s.invalidateAllCaches()
	} else {
		s.setBasePushProblems(proj.SyncID, nil)
	}

	return s.Status(ctx, projectID, true)
}

// PushBase 为已启用且仍为空的无上游托管仓库重试推送基线分支，结果写回视图的 BasePush 字段。
func (s *hostingSvc) PushBase(ctx context.Context, projectID int64) (*HostingView, error) {
	proj, _, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	repos, err := s.listRepos(ctx, true)
	if err != nil {
		return nil, mapServerErr(ctx, err)
	}
	repo, ok := repos[proj.SyncID]
	if !ok || !repo.Enabled {
		return nil, i18n.NewError(ctx, code.HostingNotEnabled)
	}
	if repo.Empty && strings.TrimSpace(repo.UpstreamURL) == "" {
		problems := s.tryPushInitialBaseBranch(ctx, proj, repo.URL)
		s.setBasePushProblems(proj.SyncID, problems)
		s.invalidateAllCaches()
	} else {
		s.setBasePushProblems(proj.SyncID, nil)
	}
	return s.Status(ctx, projectID, true)
}

func (s *hostingSvc) UpdateUpstream(ctx context.Context, projectID int64, upstreamURL string, token *string) (*HostingView, error) {
	proj, cli, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	_, err = cli.EnableGitRepo(ctx, proj.SyncID, server_svc.EnableGitRepoRequest{
		UpstreamURL:   strings.TrimSpace(upstreamURL),
		UpstreamToken: token,
	})
	if err != nil {
		return nil, mapServerErr(ctx, err)
	}
	s.invalidateAllCaches()
	return s.Status(ctx, projectID, true)
}

func (s *hostingSvc) ClearToken(ctx context.Context, projectID int64) (*HostingView, error) {
	proj, cli, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var currentUpstream string
	if repos, lerr := s.listRepos(ctx, false); lerr == nil {
		if info, ok := repos[proj.SyncID]; ok {
			currentUpstream = info.UpstreamURL
		}
	}
	empty := ""
	_, err = cli.EnableGitRepo(ctx, proj.SyncID, server_svc.EnableGitRepoRequest{
		UpstreamURL:   currentUpstream,
		UpstreamToken: &empty,
	})
	if err != nil {
		return nil, mapServerErr(ctx, err)
	}
	s.invalidateAllCaches()
	return s.Status(ctx, projectID, true)
}

func (s *hostingSvc) SyncNow(ctx context.Context, projectID int64) (*HostingView, error) {
	proj, cli, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if _, err := cli.SyncGitRepo(ctx, proj.SyncID); err != nil {
		return nil, mapServerErr(ctx, err)
	}
	s.invalidateAllCaches()
	// 撞名的 remote 要用户自己改名或移除；改完点「立即同步」就在这里补上。
	s.EnsureRemotesForProject(ctx, projectID, true)
	return s.Status(ctx, projectID, true)
}

func (s *hostingSvc) Disable(ctx context.Context, projectID int64) (*HostingView, error) {
	proj, cli, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	// 停用托管只停止同步与新审阅使用托管，不动各机器上的 git remote。
	if err := cli.DisableGitRepo(ctx, proj.SyncID); err != nil {
		return nil, mapServerErr(ctx, err)
	}
	s.setBasePushProblems(proj.SyncID, nil)
	s.invalidateAllCaches()
	return s.Status(ctx, projectID, true)
}

func (s *hostingSvc) DeleteRepo(ctx context.Context, projectID int64) (*HostingView, error) {
	proj, cli, err := s.requireProjectAndAdmin(ctx, projectID)
	if err != nil {
		return nil, err
	}
	// 删除托管仓库后不动各机器上的 git remote。
	if err := cli.DeleteGitRepo(ctx, proj.SyncID); err != nil {
		return nil, mapServerErr(ctx, err)
	}
	s.setBasePushProblems(proj.SyncID, nil)
	s.invalidateAllCaches()
	return s.Status(ctx, projectID, true)
}

// EnsureRemotesForProject 为单个已启用托管的项目补齐本机与各在线 agentred 上的 agentre remote。
// 幂等、限频且不返回阻塞错误，供项目路径变更等钩子后台调用。
func (s *hostingSvc) EnsureRemotesForProject(ctx context.Context, projectID int64, force bool) {
	proj, err := s.requireProject(ctx, projectID)
	if err != nil {
		return
	}
	repos, err := s.listRepos(ctx, false)
	if err != nil {
		return
	}
	repo, ok := repos[proj.SyncID]
	if !ok || !repo.Enabled || strings.TrimSpace(repo.URL) == "" {
		return
	}
	s.ensureRemotesForProjectWithURL(ctx, proj, repo.URL, force)
}

// EnsureRemotesForDevice 在某台配对 agentred 上线时，为该设备上所有已启用托管的项目补齐 agentre remote。
// 幂等且按 (projectSyncID, device) 限频，避免设备抖动触发 RPC 风暴。
func (s *hostingSvc) EnsureRemotesForDevice(ctx context.Context, deviceID int64) {
	if deviceID <= 0 {
		return
	}
	repos, err := s.listRepos(ctx, false)
	if err != nil || len(repos) == 0 {
		return
	}
	devs, err := s.listRemoteDevices(ctx)
	if err != nil {
		return
	}
	var target *remote_device_svc.DeviceView
	for _, d := range devs {
		if d != nil && d.ID == deviceID && d.Online {
			target = d
			break
		}
	}
	if target == nil {
		return
	}
	projects, err := s.projects().List(ctx)
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, proj := range projects {
		if proj == nil || strings.TrimSpace(proj.SyncID) == "" {
			continue
		}
		repo, ok := repos[proj.SyncID]
		if !ok || !repo.Enabled || strings.TrimSpace(repo.URL) == "" {
			continue
		}
		locs, err := s.locations().ListByProject(ctx, proj.ID)
		if err != nil {
			continue
		}
		for _, loc := range locs {
			if loc == nil || strings.TrimSpace(loc.Path) == "" {
				continue
			}
			if !locationMatchesDevice(loc, target) {
				continue
			}
			pSyncID, mKey, devID, root, repoURL := proj.SyncID, machineKeyForDevice(target), target.ID, loc.Path, repo.URL
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.ensureRemoteOnMachine(ctx, pSyncID, mKey, devID, root, repoURL, false)
			}()
		}
	}
	wg.Wait()
}

type remoteTarget struct {
	machineKey string
	deviceID   int64
	root       string
}

func (s *hostingSvc) ensureRemotesForProjectWithURL(ctx context.Context, proj *project_entity.Project, repoURL string, force bool) {
	var targets []remoteTarget
	if !proj.LocalPathMissing && strings.TrimSpace(proj.Path) != "" {
		targets = append(targets, remoteTarget{
			machineKey: localMachineKey,
			deviceID:   0,
			root:       proj.Path,
		})
	}
	if locs, err := s.locations().ListByProject(ctx, proj.ID); err == nil && len(locs) > 0 {
		if devs, derr := s.listRemoteDevices(ctx); derr == nil && len(devs) > 0 {
			for _, loc := range locs {
				if loc == nil || strings.TrimSpace(loc.Path) == "" {
					continue
				}
				if dev := findOnlineDevice(devs, loc); dev != nil {
					targets = append(targets, remoteTarget{
						machineKey: machineKeyForDevice(dev),
						deviceID:   dev.ID,
						root:       loc.Path,
					})
				}
			}
		}
	}
	s.ensureRemoteTargetsParallel(ctx, proj.SyncID, repoURL, targets, force)
}

func (s *hostingSvc) ensureRemoteTargetsParallel(ctx context.Context, projectSyncID, repoURL string, targets []remoteTarget, force bool) {
	if len(targets) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(target remoteTarget) {
			defer wg.Done()
			s.ensureRemoteOnMachine(ctx, projectSyncID, target.machineKey, target.deviceID, target.root, repoURL, force)
		}(t)
	}
	wg.Wait()
}

func (s *hostingSvc) ensureRemoteOnMachine(ctx context.Context, projectSyncID, machineKey string, deviceID int64, root, repoURL string, force bool) {
	rateKey := projectSyncID + "|" + machineKey
	now := s.deps.Now()
	s.mu.Lock()
	if !force {
		if last, ok := s.lastEnsured[rateKey]; ok && now.Sub(last) < s.deps.EnsureCooldown {
			s.mu.Unlock()
			return
		}
	}
	s.lastEnsured[rateKey] = now
	s.mu.Unlock()

	opCtx, cancel := context.WithTimeout(ctx, s.deps.RemoteOpTimeout)
	defer cancel()

	res, err := s.machineGit().GitSyncRemote(opCtx, deviceID, workspacefs.GitSyncRemoteRequest{
		Root:       root,
		RemoteName: RemoteName,
		URL:        repoURL,
	})
	if err != nil {
		logger.Ctx(ctx).Warn("hosting_svc.ensureRemoteOnMachine: sync remote failed",
			zap.String("projectSyncId", projectSyncID), zap.Int64("deviceId", deviceID), zap.Error(err))
		return
	}
	state := machineRemoteState{status: RemoteStatusOK}
	switch {
	case res.Conflict:
		state.status = RemoteStatusConflict
		if deviceID == 0 {
			if existing, ok, _ := s.inspectLocalRemote(opCtx, root, RemoteName); ok {
				state.remoteURL = existing
			}
		}
	case res.ErrorCode != "":
		state.status = RemoteStatusMissing
	}
	s.mu.Lock()
	s.remoteStates[rateKey] = state
	s.mu.Unlock()
}

func (s *hostingSvc) tryPushInitialBaseBranch(ctx context.Context, proj *project_entity.Project, repoURL string) []BasePushProblem {
	type candidate struct {
		deviceID int64
		name     string
		root     string
	}
	var candidates []candidate
	if !proj.LocalPathMissing && strings.TrimSpace(proj.Path) != "" {
		candidates = append(candidates, candidate{deviceID: 0, name: s.localMachineName(), root: proj.Path})
	}
	if locs, err := s.locations().ListByProject(ctx, proj.ID); err == nil {
		if devs, derr := s.listRemoteDevices(ctx); derr == nil {
			for _, loc := range locs {
				if loc == nil || strings.TrimSpace(loc.Path) == "" {
					continue
				}
				if dev := findOnlineDevice(devs, loc); dev != nil {
					candidates = append(candidates, candidate{deviceID: dev.ID, name: dev.Name, root: loc.Path})
				}
			}
		}
	}
	if len(candidates) == 0 {
		return []BasePushProblem{{
			Machine: s.localMachineName(),
			Code:    BasePushProblemNoMachine,
		}}
	}

	var problems []BasePushProblem
	var cachedToken string
	for _, c := range candidates {
		heads, err := s.machineGit().GitHeads(ctx, c.deviceID, c.root)
		if err != nil {
			problems = append(problems, BasePushProblem{
				Machine: c.name,
				Code:    BasePushProblemInspectFailed,
			})
			continue
		}
		if heads.ErrorCode != "" {
			problems = append(problems, BasePushProblem{
				Machine: c.name,
				Code:    mapGitkitProblemCode(heads.ErrorCode),
				Detail:  heads.Detail,
			})
			continue
		}
		branch := pickBaseBranch(heads)
		if branch == "" {
			problems = append(problems, BasePushProblem{
				Machine: c.name,
				Code:    BasePushProblemNoCommits,
			})
			continue
		}
		if cachedToken == "" {
			cred, cerr := s.serverAdmin().MintGitCredentials(ctx)
			if cerr != nil || cred == nil || cred.Password == "" {
				return append(problems, BasePushProblem{
					Machine: c.name,
					Code:    BasePushProblemCredentialFailed,
				})
			}
			cachedToken = cred.Password
		}
		res, err := s.machineGit().GitSyncRemote(ctx, c.deviceID, workspacefs.GitSyncRemoteRequest{
			Root:       c.root,
			RemoteName: RemoteName,
			URL:        repoURL,
			PushBranch: branch,
			GitToken:   cachedToken,
		})
		if err != nil {
			problems = append(problems, BasePushProblem{
				Machine: c.name,
				Code:    BasePushProblemPushFailed,
			})
			continue
		}
		if res.Conflict {
			problems = append(problems, BasePushProblem{
				Machine: c.name,
				Code:    BasePushProblemConflict,
			})
			continue
		}
		if res.ErrorCode != "" {
			problems = append(problems, BasePushProblem{
				Machine: c.name,
				Code:    mapGitkitProblemCode(res.ErrorCode),
				Detail:  res.Detail,
			})
			continue
		}
		// 任意一台机器成功把基线推上去即完成初始化。
		return nil
	}
	return problems
}

func mapGitkitProblemCode(gitCode string) string {
	switch gitCode {
	case gitkit.ErrCodeNotARepo:
		return BasePushProblemNotARepo
	case gitkit.ErrCodeAuthFailed:
		return BasePushProblemAuthFailed
	case gitkit.ErrCodeNetwork:
		return BasePushProblemNetwork
	case gitkit.ErrCodeRefNotFound:
		return BasePushProblemNoCommits
	default:
		return BasePushProblemPushFailed
	}
}

func (s *hostingSvc) setBasePushProblems(projectSyncID string, problems []BasePushProblem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(problems) == 0 {
		delete(s.basePushProblems, projectSyncID)
		return
	}
	cp := make([]BasePushProblem, len(problems))
	copy(cp, problems)
	s.basePushProblems[projectSyncID] = cp
}

func (s *hostingSvc) getBasePushProblems(projectSyncID string) []BasePushProblem {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.basePushProblems[projectSyncID]
	if len(src) == 0 {
		return nil
	}
	cp := make([]BasePushProblem, len(src))
	copy(cp, src)
	return cp
}

func pickBaseBranch(heads *workspacefs.GitHeadsResult) string {
	if heads == nil {
		return ""
	}
	if b := strings.TrimSpace(heads.DefaultBase); b != "" {
		for _, h := range heads.Heads {
			if h.Name == b {
				return b
			}
		}
	}
	for _, h := range heads.Heads {
		if h.Current && strings.TrimSpace(h.Name) != "" {
			return h.Name
		}
	}
	for _, h := range heads.Heads {
		if strings.TrimSpace(h.Name) != "" {
			return h.Name
		}
	}
	return ""
}

func (s *hostingSvc) buildView(ctx context.Context, serverURL string, proj *project_entity.Project, repos map[string]server_svc.GitRepoInfo) *HostingView {
	fallbackURL := strings.TrimRight(strings.TrimSpace(serverURL), "/") + "/git/" + proj.SyncID + ".git"
	info, ok := repos[proj.SyncID]
	if !ok || !info.Enabled {
		repoURL := fallbackURL
		if ok && strings.TrimSpace(info.URL) != "" {
			repoURL = info.URL
		}
		view := &HostingView{
			State:   StateDisabled,
			RepoURL: repoURL,
		}
		// 停用不删仓库：仓库还在时带上原来的上游配置（重新启用原样带回），并允许单独删除。
		if ok {
			view.UpstreamURL = info.UpstreamURL
			view.TokenSet = info.UpstreamTokenSet
			view.RepoExists = true
		}
		return view
	}
	repoURL := info.URL
	if strings.TrimSpace(repoURL) == "" {
		repoURL = fallbackURL
	}
	view := &HostingView{
		State:       StateEnabled,
		RepoURL:     repoURL,
		UpstreamURL: info.UpstreamURL,
		TokenSet:    info.UpstreamTokenSet,
		Empty:       info.Empty,
	}
	if info.LastSyncAt > 0 {
		view.LastSync = &SyncStatus{
			At:     info.LastSyncAt,
			OK:     info.LastSyncOK,
			Reason: info.LastSyncError,
		}
		if !info.LastSyncOK {
			view.LastSync.Code = syncFailureCode(info.LastSyncErrorCode, info.LastSyncError)
		}
	}
	if info.QuotaBytes > 0 || info.SizeBytes > 0 {
		view.Usage = &UsageView{
			Bytes:      info.SizeBytes,
			QuotaBytes: info.QuotaBytes,
		}
	}
	if info.Empty && strings.TrimSpace(info.UpstreamURL) == "" {
		view.BasePush = &BasePushView{
			Problems: s.getBasePushProblems(proj.SyncID),
		}
	} else {
		s.setBasePushProblems(proj.SyncID, nil)
	}
	view.Machines = s.buildMachineViews(ctx, proj, repoURL)
	return view
}

func (s *hostingSvc) buildMachineViews(ctx context.Context, proj *project_entity.Project, repoURL string) []MachineView {
	var machines []MachineView
	if !proj.LocalPathMissing && strings.TrimSpace(proj.Path) != "" {
		mv := MachineView{
			ID:     localMachineKey,
			Name:   s.localMachineName(),
			Online: true,
			Remote: RemoteStatusMissing,
		}
		existingURL, exists, isRepo := s.inspectLocalRemote(ctx, proj.Path, RemoteName)
		if isRepo && exists {
			if existingURL == repoURL {
				mv.Remote = RemoteStatusOK
			} else {
				mv.Remote = RemoteStatusConflict
				mv.RemoteURL = existingURL
			}
		}
		machines = append(machines, mv)
	}

	locs, err := s.locations().ListByProject(ctx, proj.ID)
	if err != nil || len(locs) == 0 {
		return machines
	}
	devs, _ := s.listRemoteDevices(ctx)

	// 重启后内存中没有其它机器的 remote 记录：对在线但状态未知的 agentred 并发执行一次幂等限频检查，
	// 避免把已配置好的机器误标成「未配置」；离线且未知的机器保持 Remote 为空。
	var unknownOnline []remoteTarget
	for _, loc := range locs {
		if loc == nil || strings.TrimSpace(loc.Path) == "" {
			continue
		}
		dev := findOnlineDevice(devs, loc)
		if dev == nil {
			continue
		}
		key := machineKeyForDevice(dev)
		s.mu.Lock()
		_, known := s.remoteStates[proj.SyncID+"|"+key]
		s.mu.Unlock()
		if !known {
			unknownOnline = append(unknownOnline, remoteTarget{
				machineKey: key,
				deviceID:   dev.ID,
				root:       loc.Path,
			})
		}
	}
	if len(unknownOnline) > 0 {
		s.ensureRemoteTargetsParallel(ctx, proj.SyncID, repoURL, unknownOnline, false)
	}

	for _, loc := range locs {
		if loc == nil || strings.TrimSpace(loc.Path) == "" {
			continue
		}
		dev := findAnyDevice(devs, loc)
		id := string(loc.DeviceFingerprint)
		name := id
		online := false
		if dev != nil {
			id = machineKeyForDevice(dev)
			if strings.TrimSpace(dev.Name) != "" {
				name = dev.Name
			}
			online = dev.Online
		}
		mv := MachineView{
			ID:     id,
			Name:   name,
			Online: online,
		}
		s.mu.Lock()
		if st, ok := s.remoteStates[proj.SyncID+"|"+id]; ok && st.status != "" {
			mv.Remote = st.status
			mv.RemoteURL = st.remoteURL
		}
		s.mu.Unlock()
		machines = append(machines, mv)
	}
	return machines
}

func (s *hostingSvc) requireProject(ctx context.Context, projectID int64) (*project_entity.Project, error) {
	if projectID <= 0 {
		return nil, i18n.NewError(ctx, code.HostingInvalidProject)
	}
	proj, err := s.projects().Find(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if proj == nil || strings.TrimSpace(proj.SyncID) == "" {
		return nil, i18n.NewError(ctx, code.HostingInvalidProject)
	}
	return proj, nil
}

func (s *hostingSvc) requireProjectAndAdmin(ctx context.Context, projectID int64) (*project_entity.Project, server_svc.GitHostingAdminClient, error) {
	proj, err := s.requireProject(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	cli := s.serverAdmin()
	if cli == nil {
		return nil, nil, i18n.NewError(ctx, code.HostingNotLoggedIn)
	}
	return proj, cli, nil
}

func mapServerErr(ctx context.Context, err error) error {
	if errors.Is(err, server_svc.ErrNotLoggedIn) {
		return i18n.NewError(ctx, code.HostingNotLoggedIn)
	}
	if errors.Is(err, server_svc.ErrServerUnreachable) {
		return i18n.NewError(ctx, code.ServerUnreachable)
	}
	return err
}

// syncFailureCode 把服务端笼统的「被拒绝」再分开：空间满、内网地址、分支不在，各自的处理办法
// 完全不同，而服务端只在详情里用固定的英文短句区分它们。
func syncFailureCode(serverCode, detail string) string {
	if serverCode != SyncFailRejected {
		return serverCode
	}
	switch detail {
	case "git storage quota exceeded":
		return SyncFailQuota
	case "private upstream address blocked":
		return SyncFailPrivateAddress
	case "upstream base branch not found":
		return SyncFailBaseMissing
	default:
		return SyncFailRejected
	}
}

func machineKeyForDevice(dev *remote_device_svc.DeviceView) string {
	if fp := strings.TrimSpace(string(dev.DaemonFingerprint)); fp != "" {
		return fp
	}
	return fmt.Sprintf("device:%d", dev.ID)
}

func locationMatchesDevice(loc *project_location_entity.ProjectLocation, dev *remote_device_svc.DeviceView) bool {
	if loc == nil || dev == nil {
		return false
	}
	if loc.DeviceFingerprint != "" && dev.DaemonFingerprint != "" {
		return loc.DeviceFingerprint == dev.DaemonFingerprint
	}
	return loc.DeviceID != "" && loc.DeviceID == strconv.FormatInt(dev.ID, 10)
}

func findOnlineDevice(devs []*remote_device_svc.DeviceView, loc *project_location_entity.ProjectLocation) *remote_device_svc.DeviceView {
	for _, d := range devs {
		if d != nil && d.Online && locationMatchesDevice(loc, d) {
			return d
		}
	}
	return nil
}

func findAnyDevice(devs []*remote_device_svc.DeviceView, loc *project_location_entity.ProjectLocation) *remote_device_svc.DeviceView {
	for _, d := range devs {
		if d != nil && locationMatchesDevice(loc, d) {
			return d
		}
	}
	return nil
}
