package pluginstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/procattr"
)

var (
	gitCommitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}([0-9a-fA-F]{24})?$`)
	scpGitPattern    = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:[^-\s].*$`)
)

func (s *Store) fetchGit(ctx context.Context, src Source) (Fetched, error) {
	if err := s.validateGitURL(src.URL); err != nil {
		return Fetched{}, err
	}
	if err := validateGitRef(src.Ref); err != nil {
		return Fetched{}, err
	}
	subPath, err := validateGitSubPath(src.Path)
	if err != nil {
		return Fetched{}, err
	}

	commit := ""
	if src.Commit != "" {
		commit, err = normalizeGitCommit(src.Commit)
		if err != nil {
			return Fetched{}, err
		}
	}

	// 已知 id 与版本且目标目录已落盘时直接复用，不触发任何网络调用。
	if src.ID != "" {
		for _, rev := range src.LocalRevisions() {
			if dest := filepath.Join(s.root, src.ID, rev); isDir(dest) {
				return validateMaterializedDir(dest, src.ID, src.Kind, commit, strings.ToLower(src.SHA256))
			}
		}
	}
	if !src.Published() {
		return Fetched{}, fmt.Errorf("%w: %s", ErrNotPublished, src.Path)
	}

	if commit == "" {
		commit, err = s.resolveGitCommit(ctx, src.URL, src.Ref)
		if err != nil {
			return Fetched{}, err
		}
		if src.ID != "" {
			dest := filepath.Join(s.root, src.ID, commit)
			if isDir(dest) {
				return validateMaterializedDir(dest, src.ID, src.Kind, commit, "")
			}
		}
	}

	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return Fetched{}, fmt.Errorf("create store root: %w", err)
	}

	repoTmp, err := os.MkdirTemp(s.root, tempDirPrefix+"git-repo-")
	if err != nil {
		return Fetched{}, fmt.Errorf("create git temp repo: %w", err)
	}
	defer func() { _ = os.RemoveAll(repoTmp) }()

	if err := s.checkoutGitCommit(ctx, repoTmp, src.URL, commit, subPath); err != nil {
		return Fetched{}, err
	}

	srcDir := repoTmp
	if subPath != "" {
		srcDir = filepath.Join(repoTmp, filepath.FromSlash(subPath))
		if !isDir(srcDir) {
			return Fetched{}, fmt.Errorf("%w: subpath %q not found in repository", ErrInvalidSource, src.Path)
		}
		if err := ensureParentWithinRoot(repoTmp, srcDir); err != nil {
			return Fetched{}, fmt.Errorf("%w: subpath escapes repository", ErrInvalidSource)
		}
	}

	stagingDir, err := os.MkdirTemp(s.root, tempDirPrefix+"git-stage-")
	if err != nil {
		return Fetched{}, fmt.Errorf("create staging dir: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	if err := copyTreeWithoutGit(srcDir, stagingDir); err != nil {
		return Fetched{}, err
	}

	// 先在临时目录中完成 pluginspec 校验，失败时不触碰正式目录。
	validated, err := validateMaterializedDir(stagingDir, src.ID, src.Kind, commit, "")
	if err != nil {
		return Fetched{}, err
	}

	dest, err := s.commitStagingDir(stagingDir, validated.ID, commit)
	if err != nil {
		return Fetched{}, err
	}
	committed = true
	validated.Dir = dest
	return validated, nil
}

// readGitManifestVersion 浅层稀疏检出目标提交的指定子目录并解析清单版本，供 CheckUpdate 判定是否真正升级。
func (s *Store) readGitManifestVersion(ctx context.Context, src Source, commit, subPath string) (string, error) {
	if src.ID != "" {
		dest := filepath.Join(s.root, src.ID, commit)
		if isDir(dest) {
			validated, err := validateMaterializedDir(dest, src.ID, src.Kind, commit, "")
			if err != nil {
				return "", err
			}
			return fetchedVersion(validated), nil
		}
	}

	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", fmt.Errorf("create store root: %w", err)
	}
	repoTmp, err := os.MkdirTemp(s.root, tempDirPrefix+"git-check-")
	if err != nil {
		return "", fmt.Errorf("create git check temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(repoTmp) }()

	if err := s.checkoutGitCommit(ctx, repoTmp, src.URL, commit, subPath); err != nil {
		return "", err
	}

	srcDir := repoTmp
	if subPath != "" {
		srcDir = filepath.Join(repoTmp, filepath.FromSlash(subPath))
		if !isDir(srcDir) {
			return "", fmt.Errorf("%w: subpath %q not found in repository", ErrInvalidSource, src.Path)
		}
		if err := ensureParentWithinRoot(repoTmp, srcDir); err != nil {
			return "", fmt.Errorf("%w: subpath escapes repository", ErrInvalidSource)
		}
	}

	validated, err := validateMaterializedDir(srcDir, src.ID, src.Kind, commit, "")
	if err != nil {
		return "", err
	}
	return fetchedVersion(validated), nil
}

func fetchedVersion(f Fetched) string {
	if f.Plugin != nil {
		return f.Plugin.Version
	}
	if f.App != nil {
		return f.App.Version
	}
	return ""
}

// resolveGitCommit 通过 git ls-remote 解析 ref（留空时取 HEAD）对应的确切提交哈希。
func (s *Store) resolveGitCommit(ctx context.Context, repoURL, ref string) (string, error) {
	patterns := []string{"HEAD"}
	if ref != "" {
		if strings.HasPrefix(ref, "refs/") {
			patterns = []string{ref, ref + "^{}"}
		} else {
			patterns = []string{
				"refs/heads/" + ref,
				"refs/tags/" + ref,
				"refs/tags/" + ref + "^{}",
				ref,
			}
		}
	}

	args := append([]string{"ls-remote", "--", repoURL}, patterns...)
	out, err := s.runGit(ctx, "", args...)
	if err != nil {
		return "", err
	}

	refs := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sha, name := fields[0], fields[1]
		if !gitCommitPattern.MatchString(sha) {
			continue
		}
		refs[name] = strings.ToLower(sha)
	}

	if ref == "" {
		if sha, ok := refs["HEAD"]; ok {
			return sha, nil
		}
		return "", fmt.Errorf("%w: remote HEAD not found", ErrGitFailed)
	}

	// 优先选择带注释标签解引用后的提交（^{}），其次标签本身与分支。
	candidates := []string{
		ref + "^{}",
		ref,
		"refs/tags/" + ref + "^{}",
		"refs/tags/" + ref,
		"refs/heads/" + ref,
	}
	for _, cand := range candidates {
		if sha, ok := refs[cand]; ok {
			return sha, nil
		}
	}
	return "", fmt.Errorf("%w: ref %q not found on remote", ErrGitFailed, ref)
}

// checkoutGitCommit 在空目录中浅抓取指定提交；指定 subPath 时启用锥形稀疏检出仅拉取该子目录。
func (s *Store) checkoutGitCommit(ctx context.Context, repoDir, repoURL, commit, subPath string) error {
	if _, err := s.runGit(ctx, repoDir, "init", "-q"); err != nil {
		return err
	}
	if _, err := s.runGit(ctx, repoDir, "remote", "add", "origin", "--", repoURL); err != nil {
		return err
	}
	if subPath != "" {
		if _, err := s.runGit(ctx, repoDir, "sparse-checkout", "init", "--cone"); err != nil {
			return err
		}
		if _, err := s.runGit(ctx, repoDir, "sparse-checkout", "set", "--", subPath); err != nil {
			return err
		}
	}
	if _, err := s.runGit(ctx, repoDir, "fetch", "--depth=1", "--no-tags", "--no-recurse-submodules", "origin", commit); err != nil {
		return err
	}
	if _, err := s.runGit(ctx, repoDir, "checkout", "--detach", "--quiet", "FETCH_HEAD"); err != nil {
		return err
	}
	return nil
}

// runGit 直接通过 exec 参数调用系统 git（绝不经过 shell），强制禁用交互、钩子、子模块与 LFS smudge。
func (s *Store) runGit(ctx context.Context, dir string, args ...string) (string, error) {
	gitPath, err := exec.LookPath(s.gitBinary)
	if err != nil {
		return "", ErrMissingRuntime{Name: "git"}
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if s.gitTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, s.gitTimeout)
		defer cancel()
	}

	fileAllow := "never"
	if s.allowFileGit {
		fileAllow = "always"
	}

	// 在所有命令前注入安全配置，屏蔽仓库内钩子、子模块、LFS smudge 与未放行协议。
	fullArgs := make([]string, 0, 20+len(args))
	fullArgs = append(fullArgs,
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "submodule.recurse=false",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"-c", "filter.lfs.required=false",
		"-c", "protocol.ext.allow=never",
		"-c", "protocol.http.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always",
		"-c", "protocol.file.allow="+fileAllow,
	)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(runCtx, gitPath, fullArgs...) //nolint:gosec // G204: 固定使用参数数组调用 git，URL/ref/path 已严格校验
	if dir != "" {
		cmd.Dir = dir
	}
	procattr.ApplyNoConsoleWindow(cmd)
	cmd.Env = sanitizedGitEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("%w: git timed out: %v", ErrGitFailed, runCtx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%w: %s", ErrGitFailed, msg)
	}
	return stdout.String(), nil
}

// sanitizedGitEnv 清除可能干扰临时仓库的 GIT_* 变量并禁用终端提示与 LFS smudge。
func sanitizedGitEnv() []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "GIT_DIR=") ||
			strings.HasPrefix(kv, "GIT_WORK_TREE=") ||
			strings.HasPrefix(kv, "GIT_INDEX_FILE=") ||
			strings.HasPrefix(kv, "GIT_OBJECT_DIRECTORY=") ||
			strings.HasPrefix(kv, "GIT_ALTERNATE_OBJECT_DIRECTORIES=") ||
			strings.HasPrefix(kv, "GIT_TERMINAL_PROMPT=") ||
			strings.HasPrefix(kv, "GIT_LFS_SKIP_SMUDGE=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	return out
}

// validateGitURL 严格执行 git 协议白名单，拒绝 ext::、前导 "-"、控制字符与未授权协议。
func (s *Store) validateGitURL(raw string) error {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("%w: empty or padded git url", ErrInvalidSource)
	}
	if strings.HasPrefix(raw, "-") {
		return fmt.Errorf("%w: git url must not start with '-'", ErrInvalidSource)
	}
	if hasControlChar(raw) {
		return fmt.Errorf("%w: git url contains control characters", ErrInvalidSource)
	}
	if strings.Contains(raw, "::") {
		return fmt.Errorf("%w: transport helper syntax is forbidden", ErrInvalidSource)
	}

	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("%w: invalid git url: %v", ErrInvalidSource, err)
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "ssh":
			if u.Host == "" {
				return fmt.Errorf("%w: git url missing host", ErrInvalidSource)
			}
			return nil
		case "file":
			if !s.allowFileGit {
				return fmt.Errorf("%w: file:// protocol is not allowed", ErrInvalidSource)
			}
			if u.Path == "" {
				return fmt.Errorf("%w: file:// url missing path", ErrInvalidSource)
			}
			return nil
		default:
			return fmt.Errorf("%w: unsupported git protocol %q", ErrInvalidSource, u.Scheme)
		}
	}

	// 允许标准 SCP 风格 SSH 地址（如 git@github.com:org/repo.git）。
	if scpGitPattern.MatchString(raw) {
		return nil
	}
	return fmt.Errorf("%w: unsupported git url %q", ErrInvalidSource, raw)
}

func validateGitRef(ref string) error {
	if ref == "" {
		return nil
	}
	if strings.HasPrefix(ref, "-") || hasControlChar(ref) {
		return fmt.Errorf("%w: invalid git ref %q", ErrInvalidSource, ref)
	}
	if strings.ContainsAny(ref, " \t~^:?*[\\") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") {
		return fmt.Errorf("%w: invalid git ref %q", ErrInvalidSource, ref)
	}
	return nil
}

func normalizeGitCommit(commit string) (string, error) {
	if !gitCommitPattern.MatchString(commit) {
		return "", fmt.Errorf("%w: invalid git commit %q", ErrInvalidSource, commit)
	}
	return strings.ToLower(commit), nil
}

func validateGitSubPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if strings.HasPrefix(p, "-") || hasControlChar(p) {
		return "", fmt.Errorf("%w: invalid subpath %q", ErrInvalidSource, p)
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || strings.Contains(p, `\`) {
		return "", fmt.Errorf("%w: subpath must be relative: %q", ErrInvalidSource, p)
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	if clean == "." {
		return "", nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: subpath escapes root: %q", ErrInvalidSource, p)
	}
	return clean, nil
}

// copyTreeWithoutGit 复制检出目录到落盘暂存目录，剔除 .git 且不跟随符号链接。
func copyTreeWithoutGit(srcRoot, dstRoot string) error {
	entries, err := os.ReadDir(srcRoot)
	if err != nil {
		return fmt.Errorf("read checkout dir: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" {
			continue
		}
		srcPath := filepath.Join(srcRoot, name)
		dstPath := filepath.Join(dstRoot, name)

		linfo, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		mode := linfo.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(srcPath)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, dstPath); err != nil {
				return err
			}
		case mode.IsDir():
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return err
			}
			if err := copyTreeWithoutGit(srcPath, dstPath); err != nil {
				return err
			}
		case mode.IsRegular():
			if err := copyRegularFile(srcPath, dstPath, sanitizeFileMode(mode)); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyRegularFile(srcPath, dstPath string, perm fs.FileMode) error {
	in, err := os.Open(srcPath) //nolint:gosec // G304: 仅在内部检出临时目录间复制文件
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm) //nolint:gosec // G304: 目标在受控暂存目录内
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// sanitizeFileMode 保留可执行位并确保属主可读写，同时清除 setuid/setgid/sticky 位。
func sanitizeFileMode(mode fs.FileMode) fs.FileMode {
	perm := mode.Perm()
	return 0o600 | (perm & 0o755)
}
