package gitkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	minGitMajor = 2
	minGitMinor = 38

	defaultMaxStdout = 32 * 1024 * 1024 // 32 MiB
	defaultMaxStderr = 64 * 1024        // 64 KiB
	maxFileAtBytes   = 5 * 1024 * 1024  // 5 MiB
	maxChangesFiles  = 3000
)

type gitVersionCacheKey struct {
	path    string
	size    int64
	modTime int64
}

type gitVersionCacheVal struct {
	version string
	ok      bool
}

var gitVersionCache sync.Map // map[gitVersionCacheKey]gitVersionCacheVal

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return b.buf.Write(p)
	}
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		b.truncated = true
		_, _ = b.buf.Write(p[:rem])
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }

type runOpts struct {
	readOnly            bool
	allowUserRemoteAuth bool
	cred                *Credential
	credScopeURL        string
	extraEnv            []string
	stdin               []byte
	maxStdout           int
	maxStderr           int
}

type runResult struct {
	stdout          []byte
	stderr          string
	stdoutTruncated bool
	exitCode        int
	err             error
}

// buildEnv 合并基础环境、安全兜底环境变量与凭据配置环境变量。
// 基础环境：调用方给了 Repo.Env 时只用它（不继承进程环境里的 GIT_* / 代理等会改变 git
// 行为的变量）；没给时继承进程环境。后写入的同名键覆盖前者。
func buildEnv(repoEnv, extraEnv []string, cred *Credential, credScopeURL string) []string {
	var base []string
	if len(repoEnv) == 0 {
		base = os.Environ()
	}
	merged := make([]string, 0, len(base)+len(repoEnv)+len(extraEnv)+10)
	merged = append(merged, base...)
	merged = append(merged, repoEnv...)
	merged = append(merged,
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GCM_INTERACTIVE=never",
	)
	merged = append(merged, extraEnv...)

	if cred != nil && (cred.Username != "" || cred.Password != "") {
		token := base64.StdEncoding.EncodeToString([]byte(cred.Username + ":" + cred.Password))
		headerKey := "http.extraHeader"
		if scope := httpCredentialScope(credScopeURL); scope != "" {
			headerKey = "http." + scope + ".extraHeader"
		}
		count := existingGitConfigCount(merged)
		merged = append(merged,
			fmt.Sprintf("GIT_CONFIG_COUNT=%d", count+1),
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", count, headerKey),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=Authorization: Basic %s", count, token),
		)
	}
	return merged
}

func existingGitConfigCount(env []string) int {
	val := envLookup(env, "GIT_CONFIG_COUNT")
	if val == "" {
		return 0
	}
	n, err := strconv.Atoi(val)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func envLookup(env []string, key string) string {
	prefix := key + "="
	// 取最后一个匹配项，与 exec.Cmd 覆盖语义一致。
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return env[i][len(prefix):]
		}
	}
	return ""
}

// httpCredentialScope 从远端 URL 提取 scheme://host/ 作为 http.<url>.extraHeader 作用域，
// 既允许同源重定向继续携带认证头，又防止凭据泄漏到其他主机。
func httpCredentialScope(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	if u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/"
}

// lookupGitPath 按 env 中的 PATH（若未指定则回退到当前进程 PATH）定位 git 可执行文件。
func lookupGitPath(env []string) (string, error) {
	pathVal := envLookup(env, "PATH")
	if pathVal == "" && !envHasKey(env, "PATH") {
		return exec.LookPath("git")
	}
	if pathVal == "" {
		return "", exec.ErrNotFound
	}
	names := []string{"git"}
	if runtime.GOOS == "windows" {
		names = []string{"git.exe", "git.cmd", "git.bat", "git"}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			dir = "."
		}
		for _, name := range names {
			cand := filepath.Join(dir, name)
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS == "windows" || info.Mode()&0o111 != 0 {
				return cand, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func envHasKey(env []string, key string) bool {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

// ensureGit 定位 git 二进制并验证版本 >= 2.38；缺失或版本过低时返回 ErrCodeGitMissing。
func (r Repo) ensureGit(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	gitPath, err := lookupGitPath(r.Env)
	if err != nil {
		return "", &Error{Code: ErrCodeGitMissing, Detail: "git not found"}
	}
	info, statErr := os.Stat(gitPath)
	var key gitVersionCacheKey
	canCache := statErr == nil
	if canCache {
		key = gitVersionCacheKey{
			path:    gitPath,
			size:    info.Size(),
			modTime: info.ModTime().UnixNano(),
		}
		if cached, ok := gitVersionCache.Load(key); ok {
			val := cached.(gitVersionCacheVal)
			if !val.ok {
				return "", &Error{Code: ErrCodeGitMissing, Detail: val.version}
			}
			return gitPath, nil
		}
	}

	cmd := exec.CommandContext(ctx, gitPath, "--version") //nolint:gosec // git 路径来自 PATH 解析，参数固定。
	applyNoConsoleWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = buildEnv(r.Env, nil, nil, "")
	outBuf := &limitedBuffer{limit: 4096}
	errBuf := &limitedBuffer{limit: 4096}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &Error{Code: ErrCodeGitMissing, Detail: strings.TrimSpace(errBuf.String())}
	}

	verStr, major, minor, parsed := parseGitVersion(outBuf.String())
	if !parsed || major < minGitMajor || (major == minGitMajor && minor < minGitMinor) {
		detail := verStr
		if detail == "" {
			detail = strings.TrimSpace(outBuf.String())
		}
		if canCache {
			gitVersionCache.Store(key, gitVersionCacheVal{version: detail, ok: false})
		}
		return "", &Error{Code: ErrCodeGitMissing, Detail: detail}
	}
	if canCache {
		gitVersionCache.Store(key, gitVersionCacheVal{version: verStr, ok: true})
	}
	return gitPath, nil
}

// parseGitVersion 从 `git version 2.47.3 ...` 提取版本串与主次版本号。
func parseGitVersion(raw string) (verStr string, major, minor int, ok bool) {
	fields := strings.Fields(raw)
	for i, f := range fields {
		if f == "version" && i+1 < len(fields) {
			verStr = fields[i+1]
			break
		}
	}
	if verStr == "" && len(fields) > 0 {
		verStr = fields[len(fields)-1]
	}
	parts := strings.Split(verStr, ".")
	if len(parts) < 2 {
		return verStr, 0, 0, false
	}
	maj, err1 := strconv.Atoi(leadingDigits(parts[0]))
	minor, err2 := strconv.Atoi(leadingDigits(parts[1]))
	if err1 != nil || err2 != nil {
		return verStr, 0, 0, false
	}
	return verStr, maj, minor, true
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

// run 执行带安全加固参数与有界输出的 git 子命令。
func (r Repo) run(ctx context.Context, opts runOpts, args ...string) (runResult, error) {
	gitPath, err := r.ensureGit(ctx)
	if err != nil {
		return runResult{}, err
	}
	if r.Dir == "" {
		return runResult{}, &Error{Code: ErrCodeNotARepo, Detail: "empty repository path"}
	}
	if _, statErr := os.Stat(r.Dir); statErr != nil {
		return runResult{}, &Error{Code: ErrCodeNotARepo, Detail: statErr.Error()}
	}

	fullArgs := make([]string, 0, len(args)+20)
	if opts.readOnly {
		fullArgs = append(fullArgs, "--no-optional-locks")
	}
	// 禁用恶意仓库配置中的钩子、fsmonitor、外部 diff 与过滤器驱动。
	fullArgs = append(fullArgs,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "diff.external=",
		"-c", "core.attributesFile="+os.DevNull,
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.clean=",
		"-c", "filter.lfs.process=",
	)
	if !opts.allowUserRemoteAuth {
		fullArgs = append(fullArgs,
			"-c", "credential.helper=",
			"-c", "core.sshCommand=false",
		)
	}
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, gitPath, fullArgs...) //nolint:gosec // 参数均经白名单校验且禁用外部命令配置。
	applyNoConsoleWindow(cmd)
	cmd.Dir = r.Dir
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = buildEnv(r.Env, opts.extraEnv, opts.cred, opts.credScopeURL)
	if opts.stdin != nil {
		cmd.Stdin = bytes.NewReader(opts.stdin)
	}

	maxOut := opts.maxStdout
	if maxOut <= 0 {
		maxOut = defaultMaxStdout
	}
	maxErr := opts.maxStderr
	if maxErr <= 0 {
		maxErr = defaultMaxStderr
	}
	outBuf := &limitedBuffer{limit: maxOut}
	errBuf := &limitedBuffer{limit: maxErr}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf

	runErr := cmd.Run()
	res := runResult{
		stdout:          outBuf.Bytes(),
		stderr:          scrubCredential(errBuf.String(), opts.cred),
		stdoutTruncated: outBuf.truncated,
		err:             runErr,
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.exitCode = exitErr.ExitCode()
		} else {
			res.exitCode = -1
		}
	}
	return res, nil
}

// isRepo 检查 r.Dir 是否为有效的 git 仓库（工作树或裸仓库）。
func (r Repo) isRepo(ctx context.Context) (bool, error) {
	res, err := r.run(ctx, runOpts{readOnly: true}, "rev-parse", "--git-dir")
	if err != nil {
		return false, err
	}
	return res.err == nil, nil
}

func isNotARepoStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "not a git repository")
}

// scrubCredential 确保凭据明文与 Base64 编码形式绝不出现在任何错误文本里。
func scrubCredential(s string, cred *Credential) string {
	if cred == nil || s == "" {
		return s
	}
	if cred.Password != "" {
		s = strings.ReplaceAll(s, cred.Password, "[REDACTED]")
	}
	if cred.Username != "" || cred.Password != "" {
		encoded := base64.StdEncoding.EncodeToString([]byte(cred.Username + ":" + cred.Password))
		if encoded != "" {
			s = strings.ReplaceAll(s, encoded, "[REDACTED]")
		}
	}
	return s
}

// classifyRemoteError 按 LC_ALL=C 下的 stderr 分类 fetch / push 失败原因。
func classifyRemoteError(stderr string, cred *Credential, isPush bool) *Error {
	detail := strings.TrimSpace(scrubCredential(stderr, cred))
	lower := strings.ToLower(detail)

	if isNotARepoStderr(detail) {
		return &Error{Code: ErrCodeNotARepo, Detail: detail}
	}
	// 认证失败优先于网络失败判定，避免 "unable to access ... The requested URL returned error: 401" 被误归类。
	if strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "could not read username") ||
		strings.Contains(lower, "could not read password") ||
		strings.Contains(lower, "invalid username or") ||
		strings.Contains(lower, "returned error: 401") ||
		strings.Contains(lower, "returned error: 403") ||
		strings.Contains(lower, "permission denied (publickey") ||
		strings.Contains(lower, "terminal prompts disabled") {
		return &Error{Code: ErrCodeAuthFailed, Detail: detail}
	}
	if !isPush && (strings.Contains(lower, "couldn't find remote ref") ||
		strings.Contains(lower, "no such ref was fetched")) {
		return &Error{Code: ErrCodeNoRemoteBase, Detail: detail}
	}
	if strings.Contains(lower, "could not resolve host") ||
		strings.Contains(lower, "failed to connect") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "connection timed out") ||
		strings.Contains(lower, "operation timed out") ||
		strings.Contains(lower, "network is unreachable") ||
		strings.Contains(lower, "unable to access") ||
		strings.Contains(lower, "could not read from remote repository") ||
		strings.Contains(lower, "the remote end hung up") ||
		strings.Contains(lower, "early eof") {
		return &Error{Code: ErrCodeNetwork, Detail: detail}
	}
	if isPush {
		return &Error{Code: ErrCodePushRejected, Detail: detail}
	}
	return &Error{Code: ErrCodeNetwork, Detail: detail}
}

// validateRefArg 拦截空值、以 '-' 开头的参数注入以及控制字符。
func validateRefArg(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return &Error{Code: ErrCodeRefNotFound, Detail: "invalid ref"}
	}
	if strings.ContainsAny(ref, "\x00\r\n \t") {
		return &Error{Code: ErrCodeRefNotFound, Detail: "invalid ref"}
	}
	return nil
}

// validateBranchName 用 git check-ref-format 校验本地分支名合法性。
func (r Repo) validateBranchName(ctx context.Context, name string) error {
	if err := validateRefArg(name); err != nil {
		return err
	}
	res, err := r.run(ctx, runOpts{readOnly: true}, "check-ref-format", "refs/heads/"+name)
	if err != nil {
		return err
	}
	if res.err != nil {
		if isNotARepoStderr(res.stderr) {
			return &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(res.stderr)}
		}
		return &Error{Code: ErrCodeRefNotFound, Detail: fmt.Sprintf("invalid branch name %q", name)}
	}
	return nil
}

func validateRemote(remote string) error {
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\x00\r\n") {
		return &Error{Code: ErrCodeNetwork, Detail: "invalid remote"}
	}
	return nil
}

func validateRefspec(refspec string, isPush bool) error {
	if refspec == "" || strings.HasPrefix(refspec, "-") || strings.ContainsAny(refspec, "\x00\r\n") {
		if isPush {
			return &Error{Code: ErrCodePushRejected, Detail: "invalid refspec"}
		}
		return &Error{Code: ErrCodeRefNotFound, Detail: "invalid refspec"}
	}
	if isPush && strings.HasPrefix(refspec, "+") {
		return &Error{Code: ErrCodePushRejected, Detail: "force push refspec is forbidden"}
	}
	return nil
}

func validatePath(path string) error {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return errors.New("gitkit: invalid path")
	}
	return nil
}
