package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/procattr"
	"github.com/agentre-hub/agentre/pkg/gitkit"
)

// ErrNotFound 表示请求的 root 目录在磁盘上不存在。
var ErrNotFound = errors.New("workspacefs: not found")

// ErrInvalidInput 表示请求参数形态不合法（例如空 ref、非法合并方式或含 userinfo 的 URL）。
var ErrInvalidInput = errors.New("workspacefs: invalid input")

// GitNetworkTimeout 是被调端执行涉及远端网络的 git 操作（fetch / push）的截止预算。
const GitNetworkTimeout = 2 * time.Minute

// maxGitRangeCommits 是 GitRange 单次返回提交列表的上限（取最新的 1000 条并置 Truncated=true）。
const maxGitRangeCommits = 1000

// GitHeadsResult 是 GitHeads 的返回结果。
type GitHeadsResult struct {
	Heads                []gitkit.Head
	DefaultBase          string
	OriginHeads          []string
	OriginHasDefaultBase bool
	ErrorCode            string
	Detail               string
}

// GitRangeResult 是 GitRange 的返回结果。
type GitRangeResult struct {
	MergeBase string
	Head      string
	BaseSHA   string
	Files     []gitkit.FileChange
	Commits   []gitkit.Commit
	Truncated bool
	ErrorCode string
	Detail    string
}

// GitFileAtResult 是 GitFileAt 的返回结果。
type GitFileAtResult struct {
	Content   []byte
	Exists    bool
	TooLarge  bool
	ErrorCode string
	Detail    string
}

// GitMergeRequest 是 GitMerge 的输入。
type GitMergeRequest struct {
	Root           string
	Base           string
	Source         string
	ExpectedSource string
	Method         string // squash | merge
	Title          string
	Body           string
	AuthorName     string
	AuthorEmail    string
}

// GitMergeResult 是 GitMerge 的返回结果。
type GitMergeResult struct {
	MergedSHA string
	Pushed    bool
	ErrorCode string
	Detail    string
	Files     []string
}

// GitSyncRemoteRequest 是 GitSyncRemote 的输入。
type GitSyncRemoteRequest struct {
	Root       string
	RemoteName string
	URL        string
	PushBranch string
	GitToken   string
}

// GitSyncRemoteResult 是 GitSyncRemote 的返回结果。
type GitSyncRemoteResult struct {
	HeadSHA   string
	Conflict  bool
	ErrorCode string
	Detail    string
}

// GitHeads 列出 root 所属仓库的本地分支、默认基线及 refs/remotes/origin 下已知分支（纯本地，不联网）。
func GitHeads(ctx context.Context, root string) (*GitHeadsResult, error) {
	if err := validateGitRoot(root); err != nil {
		return nil, err
	}
	repo := gitkit.Repo{Dir: root}
	heads, err := repo.Heads(ctx)
	if err != nil {
		return gitkitResult(err, func(ge *gitkit.Error) *GitHeadsResult {
			return &GitHeadsResult{ErrorCode: ge.Code, Detail: ge.Detail}
		})
	}

	originHeads := listOriginHeads(ctx, root)
	defaultBase := resolveDefaultBaseBranch(ctx, root, heads)
	originHasDefaultBase := defaultBase != "" && slices.Contains(originHeads, defaultBase)

	return &GitHeadsResult{
		Heads:                heads,
		DefaultBase:          defaultBase,
		OriginHeads:          originHeads,
		OriginHasDefaultBase: originHasDefaultBase,
	}, nil
}

// GitRange 计算 base 与 head 之间的文件变更与提交列表。
// direct=false 走 merge-base 视角，direct=true 直接比较 base..head。
func GitRange(ctx context.Context, root, base, head string, direct bool) (*GitRangeResult, error) {
	if err := validateGitRoot(root); err != nil {
		return nil, err
	}
	if strings.TrimSpace(base) == "" || strings.TrimSpace(head) == "" {
		return nil, ErrInvalidInput
	}

	repo := gitkit.Repo{Dir: root}
	baseSHA, err := repo.Resolve(ctx, base)
	if err != nil {
		return gitkitResult(err, func(ge *gitkit.Error) *GitRangeResult {
			return &GitRangeResult{ErrorCode: ge.Code, Detail: ge.Detail}
		})
	}

	mode := gitkit.RangeMergeBase
	if direct {
		mode = gitkit.RangeDirect
	}
	rng, err := repo.Changes(ctx, base, head, mode)
	if err != nil {
		return gitkitResult(err, func(ge *gitkit.Error) *GitRangeResult {
			return &GitRangeResult{ErrorCode: ge.Code, Detail: ge.Detail}
		})
	}

	commits, err := repo.Commits(ctx, rng.MergeBase, rng.Head)
	if err != nil {
		return gitkitResult(err, func(ge *gitkit.Error) *GitRangeResult {
			return &GitRangeResult{ErrorCode: ge.Code, Detail: ge.Detail}
		})
	}

	truncated := rng.Truncated
	if len(commits) > maxGitRangeCommits {
		commits = commits[:maxGitRangeCommits]
		truncated = true
	}

	return &GitRangeResult{
		MergeBase: rng.MergeBase,
		Head:      rng.Head,
		BaseSHA:   baseSHA,
		Files:     rng.Files,
		Commits:   commits,
		Truncated: truncated,
	}, nil
}

// GitFileAt 读取指定提交下仓库相对路径的单个文件内容（上限 5 MiB，远低于 10 MiB 载荷上限）。
func GitFileAt(ctx context.Context, root, commit, path string) (*GitFileAtResult, error) {
	if err := validateGitRoot(root); err != nil {
		return nil, err
	}
	if strings.TrimSpace(commit) == "" {
		return nil, ErrInvalidInput
	}
	if err := validateRepoRelPath(path); err != nil {
		return nil, err
	}

	repo := gitkit.Repo{Dir: root}
	content, exists, tooLarge, err := repo.FileAt(ctx, commit, path)
	if err != nil {
		return gitkitResult(err, func(ge *gitkit.Error) *GitFileAtResult {
			return &GitFileAtResult{ErrorCode: ge.Code, Detail: ge.Detail}
		})
	}
	return &GitFileAtResult{
		Content:  content,
		Exists:   exists,
		TooLarge: tooLarge,
	}, nil
}

// GitMerge 在不触碰工作区与检出的前提下合并源分支到基线分支。
// 若 origin 存在且拥有该基线，经 MergeAndPush 推到 origin；仅在无 origin 或 origin 不含该基线时回退到本地 MergeIntoRef。
func GitMerge(ctx context.Context, req GitMergeRequest) (*GitMergeResult, error) {
	if err := validateGitRoot(req.Root); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Base) == "" ||
		strings.TrimSpace(req.Source) == "" ||
		strings.TrimSpace(req.ExpectedSource) == "" ||
		(req.Method != gitkit.MergeMethodSquash && req.Method != gitkit.MergeMethodMerge) {
		return nil, ErrInvalidInput
	}
	if !isGitRepo(ctx, req.Root) {
		return &GitMergeResult{ErrorCode: gitkit.ErrCodeNotARepo, Detail: "not a git repository"}, nil
	}

	repo := gitkit.Repo{Dir: req.Root}
	spec := gitkit.MergeSpec{
		Base:           req.Base,
		Source:         req.Source,
		ExpectedSource: req.ExpectedSource,
		Method:         req.Method,
		Title:          req.Title,
		Body:           req.Body,
		Author: gitkit.Ident{
			Name:  req.AuthorName,
			Email: req.AuthorEmail,
		},
	}

	if hasRemote(ctx, req.Root, "origin") {
		netCtx, cancel := withNetworkTimeout(ctx)
		defer cancel()

		res, err := repo.MergeAndPush(netCtx, spec, "origin", nil)
		if err == nil {
			return &GitMergeResult{MergedSHA: res.SHA, Pushed: true}, nil
		}
		if !errors.Is(err, gitkit.ErrNoRemoteBase) {
			if ge := asGitkitError(err); ge != nil {
				return &GitMergeResult{ErrorCode: ge.Code, Detail: ge.Detail, Files: ge.Files}, nil
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return &GitMergeResult{ErrorCode: gitkit.ErrCodeNetwork, Detail: "git network operation timed out"}, nil
			}
			return nil, err
		}
	}

	res, err := repo.MergeIntoRef(ctx, spec)
	if err != nil {
		return gitkitResult(err, func(ge *gitkit.Error) *GitMergeResult {
			return &GitMergeResult{ErrorCode: ge.Code, Detail: ge.Detail, Files: ge.Files}
		})
	}
	return &GitMergeResult{MergedSHA: res.SHA, Pushed: false}, nil
}

// GitSyncRemote 为仓库配置托管 remote 与仅作用于该 URL 源站的本地 credential helper，并按需推送指定分支。
// 令牌只经 gitkit.Credential 走环境变量，绝不进入 git config、命令行参数、日志或错误文案。
func GitSyncRemote(ctx context.Context, req GitSyncRemoteRequest, agrctlPath string) (*GitSyncRemoteResult, error) {
	if err := validateGitRoot(req.Root); err != nil {
		return nil, err
	}
	if err := validateRemoteName(req.RemoteName); err != nil {
		return nil, err
	}
	origin, cleanURL, err := validateHTTPRemoteURL(req.URL)
	if err != nil {
		return nil, err
	}
	if req.PushBranch != "" && (!isRefName(req.PushBranch) || strings.ContainsAny(req.PushBranch, " \t\r\n\x00")) {
		return nil, ErrInvalidInput
	}
	if !isGitRepo(ctx, req.Root) {
		return &GitSyncRemoteResult{ErrorCode: gitkit.ErrCodeNotARepo, Detail: "not a git repository"}, nil
	}

	existingURL, exists := getRemoteURL(ctx, req.Root, req.RemoteName)
	if exists {
		if existingURL != cleanURL {
			return &GitSyncRemoteResult{Conflict: true}, nil
		}
	} else {
		if _, addErr := runGitWrite(ctx, req.Root, "remote", "add", "--", req.RemoteName, cleanURL); addErr != nil {
			return nil, fmt.Errorf("workspacefs: git remote add: %w", addErr)
		}
	}

	if strings.TrimSpace(agrctlPath) != "" {
		helperKey := "credential." + origin + ".helper"
		usePathKey := "credential." + origin + ".useHttpPath"
		helperVal := formatGitCredentialHelper(agrctlPath)
		// 先写入空值清空全局/系统继承的 credential.helper 链（如 osxkeychain / manager），
		// 再追加本机 agrctl helper，避免短期令牌被写入全局钥匙串并在过期后抢先应答。
		// --replace-all "" + --add 保证重复调用幂等且能修复半写入状态。
		if _, cfgErr := runGitWrite(ctx, req.Root, "config", "--local", "--replace-all", helperKey, ""); cfgErr != nil {
			return nil, fmt.Errorf("workspacefs: git config helper reset: %w", cfgErr)
		}
		if _, cfgErr := runGitWrite(ctx, req.Root, "config", "--local", "--add", helperKey, helperVal); cfgErr != nil {
			return nil, fmt.Errorf("workspacefs: git config helper: %w", cfgErr)
		}
		if _, cfgErr := runGitWrite(ctx, req.Root, "config", "--local", usePathKey, "true"); cfgErr != nil {
			return nil, fmt.Errorf("workspacefs: git config useHttpPath: %w", cfgErr)
		}
	}

	if req.PushBranch == "" {
		return &GitSyncRemoteResult{}, nil
	}

	netCtx, cancel := withNetworkTimeout(ctx)
	defer cancel()

	repo := gitkit.Repo{Dir: req.Root}
	headSHA, err := repo.Resolve(netCtx, "refs/heads/"+req.PushBranch)
	if err != nil {
		if ge := asGitkitError(err); ge != nil {
			return &GitSyncRemoteResult{ErrorCode: ge.Code, Detail: scrubSecret(ge.Detail, req.GitToken)}, nil
		}
		return nil, errors.New(scrubSecret(err.Error(), req.GitToken))
	}

	var cred *gitkit.Credential
	if req.GitToken != "" {
		cred = &gitkit.Credential{
			Username: "agentre",
			Password: req.GitToken,
		}
	}
	refspec := fmt.Sprintf("refs/heads/%s:refs/heads/%s", req.PushBranch, req.PushBranch)
	if err := repo.Push(netCtx, req.RemoteName, []string{refspec}, cred); err != nil {
		if ge := asGitkitError(err); ge != nil {
			return &GitSyncRemoteResult{ErrorCode: ge.Code, Detail: scrubSecret(ge.Detail, req.GitToken)}, nil
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return &GitSyncRemoteResult{ErrorCode: gitkit.ErrCodeNetwork, Detail: "git network operation timed out"}, nil
		}
		return nil, errors.New(scrubSecret(err.Error(), req.GitToken))
	}
	return &GitSyncRemoteResult{HeadSHA: headSHA}, nil
}

func validateGitRoot(root string) error {
	if root == "" {
		return ErrNoCwd
	}
	if !filepath.IsAbs(root) {
		return ErrPathRefused
	}
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if !info.IsDir() {
		return ErrPathRefused
	}
	return nil
}

func validateRepoRelPath(path string) error {
	if path == "" {
		return ErrInvalidInput
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return ErrPathRefused
	}
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) {
		return ErrPathRefused
	}
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return ErrPathRefused
		}
	}
	return nil
}

func validateRemoteName(name string) error {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t\r\n\x00/\\:") {
		return ErrInvalidInput
	}
	return nil
}

func validateHTTPRemoteURL(raw string) (origin, cleanURL string, err error) {
	cleanURL = strings.TrimSpace(raw)
	if cleanURL == "" || strings.ContainsAny(cleanURL, " \t\r\n\x00") {
		return "", "", ErrInvalidInput
	}
	u, parseErr := url.Parse(cleanURL)
	if parseErr != nil {
		return "", "", ErrInvalidInput
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", ErrInvalidInput
	}
	if u.Host == "" || u.User != nil {
		return "", "", ErrInvalidInput
	}
	return scheme + "://" + u.Host, cleanURL, nil
}

func formatGitCredentialHelper(agrctlPath string) string {
	p := filepath.ToSlash(strings.TrimSpace(agrctlPath))
	quoted := "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
	return "!" + quoted + " git-credential"
}

func withNetworkTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= GitNetworkTimeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, GitNetworkTimeout)
}

func isGitRepo(ctx context.Context, dir string) bool {
	_, err := runGit(ctx, dir, nil, "rev-parse", "--git-dir")
	return err == nil
}

func hasRemote(ctx context.Context, dir, remote string) bool {
	_, ok := getRemoteURL(ctx, dir, remote)
	return ok
}

// InspectGitRemote 只读检查目录是否为 git 仓库以及指定 remote 的原始配置 URL。
// 复用 runGit（带 procattr.ApplyNoConsoleWindow 与 --no-optional-locks），不改动工作区或配置。
func InspectGitRemote(ctx context.Context, root, remoteName string) (rawURL string, exists bool, isRepo bool) {
	if validateGitRoot(root) != nil || validateRemoteName(remoteName) != nil {
		return "", false, false
	}
	if !isGitRepo(ctx, root) {
		return "", false, false
	}
	u, ok := getRemoteURL(ctx, root, remoteName)
	return u, ok, true
}

func getRemoteURL(ctx context.Context, dir, remote string) (string, bool) {
	// 读取原始配置的 remote.<name>.url，不走 remote get-url，避免用户全局 url.insteadOf 改写后误报冲突。
	out, err := runGit(ctx, dir, nil, "config", "--local", "--get", "--", "remote."+remote+".url")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(out), true
}

func listOriginHeads(ctx context.Context, dir string) []string {
	out, err := runGit(ctx, dir, nil, "for-each-ref", "--format=%(refname:short)", "refs/remotes/origin")
	if err != nil {
		return nil
	}
	var res []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		name, ok := strings.CutPrefix(line, "origin/")
		if !ok || name == "" || name == "HEAD" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		res = append(res, name)
	}
	sort.Strings(res)
	return res
}

// resolveDefaultBaseBranch 复用 DefaultBaseline 的优先级（origin/HEAD → main → master），
// 但要求返回确实存在于本地分支列表里的分支名（不含 "origin/" 前缀）。
func resolveDefaultBaseBranch(ctx context.Context, dir string, heads []gitkit.Head) string {
	local := make(map[string]struct{}, len(heads))
	for _, h := range heads {
		local[h.Name] = struct{}{}
	}
	if out, err := runGit(ctx, dir, nil, "symbolic-ref", "refs/remotes/origin/HEAD"); err == nil {
		if name, ok := strings.CutPrefix(strings.TrimSpace(out), "refs/remotes/origin/"); ok {
			if _, exists := local[name]; exists {
				return name
			}
		}
	}
	for _, candidate := range [...]string{"main", "master"} {
		if _, exists := local[candidate]; exists {
			return candidate
		}
	}
	return ""
}

func runGitWrite(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: controlled git subcommands with validated args
	procattr.ApplyNoConsoleWindow(cmd)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(errBuf.String())
		if detail != "" {
			return "", fmt.Errorf("%w: %s", err, detail)
		}
		return "", err
	}
	return out.String(), nil
}

// gitkitResult 把 gitkit 的业务错误装进响应（调用方要看到原因与冲突文件），其余错误原样返回。
func gitkitResult[T any](err error, wrap func(*gitkit.Error) *T) (*T, error) {
	if ge := asGitkitError(err); ge != nil {
		return wrap(ge), nil
	}
	return nil, err
}

func asGitkitError(err error) *gitkit.Error {
	var ge *gitkit.Error
	if errors.As(err, &ge) {
		return ge
	}
	return nil
}

func scrubSecret(text, secret string) string {
	if secret == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "***")
}
