package gitkit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// beforeUpdateRefHook 仅供包内并发竞态单测注入，生产路径始终为 nil。
var beforeUpdateRefHook func(attempt int)

// MergeIntoRef 在不触碰工作区、暂存区与 HEAD 的前提下，将 Source 合并到 refs/heads/<Base>。
// 使用原子 ref 事务做 compare-and-swap：Source 移动返回 source_moved，Base 移动重试一次。
func (r Repo) MergeIntoRef(ctx context.Context, spec MergeSpec) (MergeResult, error) {
	if err := r.validateMergeSpec(ctx, spec); err != nil {
		return MergeResult{}, err
	}

	baseRef := "refs/heads/" + spec.Base
	sourceRef := "refs/heads/" + spec.Source

	for attempt := range 2 {
		// 拒绝更新已在任意工作树中检出的基线分支（裸仓库无检出分支）。
		checkedOut, err := r.isBranchCheckedOut(ctx, spec.Base)
		if err != nil {
			return MergeResult{}, err
		}
		if checkedOut {
			return MergeResult{}, &Error{Code: ErrCodeBaseCheckedOut, Detail: fmt.Sprintf("branch %q is checked out", spec.Base)}
		}

		sourceSHA, err := r.Resolve(ctx, sourceRef)
		if err != nil {
			return MergeResult{}, err
		}
		if sourceSHA != spec.ExpectedSource {
			return MergeResult{}, &Error{Code: ErrCodeSourceMoved, Detail: fmt.Sprintf("expected %s, got %s", spec.ExpectedSource, sourceSHA)}
		}

		baseSHA, err := r.Resolve(ctx, baseRef)
		if err != nil {
			return MergeResult{}, err
		}

		mergedSHA, err := r.computeMergeCommit(ctx, baseSHA, sourceSHA, spec)
		if err != nil {
			return MergeResult{}, err
		}

		if beforeUpdateRefHook != nil {
			beforeUpdateRefHook(attempt)
		}

		// 用单个 update-ref --stdin 事务同时校验 Source 与 Base 的期望 SHA。
		tx := fmt.Sprintf("verify %s %s\nupdate %s %s %s\n", sourceRef, spec.ExpectedSource, baseRef, mergedSHA, baseSHA)
		upRes, err := r.run(ctx, runOpts{stdin: []byte(tx)}, "update-ref", "--stdin")
		if err != nil {
			return MergeResult{}, err
		}
		if upRes.err == nil {
			return MergeResult{SHA: mergedSHA}, nil
		}

		// 事务失败：先判断是不是 Source 移动了。
		curSource, sErr := r.Resolve(ctx, sourceRef)
		if sErr != nil {
			return MergeResult{}, sErr
		}
		if curSource != spec.ExpectedSource {
			return MergeResult{}, &Error{Code: ErrCodeSourceMoved, Detail: fmt.Sprintf("expected %s, got %s", spec.ExpectedSource, curSource)}
		}
		// Base 发生并发移动：最多重试一次。
		if attempt == 0 {
			continue
		}
		return MergeResult{}, fmt.Errorf("git update-ref %s: %s", baseRef, strings.TrimSpace(upRes.stderr))
	}

	return MergeResult{}, fmt.Errorf("git update-ref %s: retry exhausted", baseRef)
}

// MergeAndPush 将远端基线拉取到私有引用 refs/agentre/review/<rand>，在其上计算合并提交并
// 非强制推送到 <remote> 的 refs/heads/<Base>，结束后清理私有引用。
// 推送成功后，若本地 refs/heads/<Base> 存在、未被检出且是结果的祖先，则将其快进。
func (r Repo) MergeAndPush(ctx context.Context, spec MergeSpec, remote string, cred *Credential) (MergeResult, error) {
	if err := validateRemote(remote); err != nil {
		return MergeResult{}, err
	}
	if err := r.validateMergeSpec(ctx, spec); err != nil {
		return MergeResult{}, err
	}

	sourceRef := "refs/heads/" + spec.Source
	sourceSHA, err := r.Resolve(ctx, sourceRef)
	if err != nil {
		return MergeResult{}, err
	}
	if sourceSHA != spec.ExpectedSource {
		return MergeResult{}, &Error{Code: ErrCodeSourceMoved, Detail: fmt.Sprintf("expected %s, got %s", spec.ExpectedSource, sourceSHA)}
	}

	privRef, err := newPrivateReviewRef()
	if err != nil {
		return MergeResult{}, err
	}
	// 无论成功与否都清理私有引用；使用独立无取消上下文确保清理能执行。
	defer func() {
		_, _ = r.run(context.Background(), runOpts{}, "update-ref", "-d", privRef)
	}()

	remoteURL := r.resolveRemoteURL(ctx, remote)
	fetchSpec := fmt.Sprintf("+refs/heads/%s:%s", spec.Base, privRef)
	fetchRes, err := r.run(ctx, runOpts{
		allowUserRemoteAuth: cred == nil,
		cred:                cred,
		credScopeURL:        remoteURL,
	}, "fetch", "--no-tags", "--no-recurse-submodules", "--", remote, fetchSpec)
	if err != nil {
		return MergeResult{}, err
	}
	if fetchRes.err != nil {
		return MergeResult{}, classifyRemoteError(fetchRes.stderr, cred, false)
	}

	remoteBaseSHA, err := r.Resolve(ctx, privRef)
	if err != nil {
		return MergeResult{}, &Error{Code: ErrCodeNoRemoteBase, Detail: fmt.Sprintf("remote base %q not found", spec.Base)}
	}

	mergedSHA, err := r.computeMergeCommit(ctx, remoteBaseSHA, sourceSHA, spec)
	if err != nil {
		return MergeResult{}, err
	}

	// 推送前再确认一次 Source 未移动。
	curSource, err := r.Resolve(ctx, sourceRef)
	if err != nil {
		return MergeResult{}, err
	}
	if curSource != spec.ExpectedSource {
		return MergeResult{}, &Error{Code: ErrCodeSourceMoved, Detail: fmt.Sprintf("expected %s, got %s", spec.ExpectedSource, curSource)}
	}

	// 显式关掉 push.followTags / push.recurseSubmodules：一次合并只允许动基线分支，
	// 用户自己的 git 配置不能让它顺带推出标签或子模块。
	pushSpec := fmt.Sprintf("%s:refs/heads/%s", mergedSHA, spec.Base)
	pushRes, err := r.run(ctx, runOpts{
		allowUserRemoteAuth: cred == nil,
		cred:                cred,
		credScopeURL:        remoteURL,
	}, "push", "--no-follow-tags", "--no-recurse-submodules", "--", remote, pushSpec)
	if err != nil {
		return MergeResult{}, err
	}
	if pushRes.err != nil {
		return MergeResult{}, classifyRemoteError(pushRes.stderr, cred, true)
	}

	// 推送成功后按条件快进本地基线分支（失败不影响已成功的远端合并）。
	r.tryFastForwardLocalBase(ctx, spec.Base, mergedSHA)

	return MergeResult{SHA: mergedSHA}, nil
}

// Fetch 从指定远端拉取 refspecs。cred 为 nil 时保留用户自身的 credential.helper 与 ssh 配置。
func (r Repo) Fetch(ctx context.Context, remote string, refspecs []string, cred *Credential) error {
	if err := validateRemote(remote); err != nil {
		return err
	}
	for _, rs := range refspecs {
		if err := validateRefspec(rs, false); err != nil {
			return err
		}
	}

	remoteURL := r.resolveRemoteURL(ctx, remote)
	args := make([]string, 0, 4+len(refspecs))
	args = append(args, "fetch", "--no-recurse-submodules", "--", remote)
	args = append(args, refspecs...)

	res, err := r.run(ctx, runOpts{
		allowUserRemoteAuth: cred == nil,
		cred:                cred,
		credScopeURL:        remoteURL,
	}, args...)
	if err != nil {
		return err
	}
	if res.err != nil {
		return classifyRemoteError(res.stderr, cred, false)
	}
	return nil
}

// Push 向指定远端推送 refspecs；永远不使用 --force，也拒绝带 '+' 强制前缀的 refspec。
func (r Repo) Push(ctx context.Context, remote string, refspecs []string, cred *Credential) error {
	if err := validateRemote(remote); err != nil {
		return err
	}
	if len(refspecs) == 0 {
		return &Error{Code: ErrCodePushRejected, Detail: "empty refspecs"}
	}
	for _, rs := range refspecs {
		if err := validateRefspec(rs, true); err != nil {
			return err
		}
	}

	remoteURL := r.resolveRemoteURL(ctx, remote)
	args := make([]string, 0, 5+len(refspecs))
	args = append(args, "push", "--no-follow-tags", "--no-recurse-submodules", "--", remote)
	args = append(args, refspecs...)

	res, err := r.run(ctx, runOpts{
		allowUserRemoteAuth: cred == nil,
		cred:                cred,
		credScopeURL:        remoteURL,
	}, args...)
	if err != nil {
		return err
	}
	if res.err != nil {
		return classifyRemoteError(res.stderr, cred, true)
	}
	return nil
}

func (r Repo) validateMergeSpec(ctx context.Context, spec MergeSpec) error {
	if spec.Method != MergeMethodSquash && spec.Method != MergeMethodMerge {
		return fmt.Errorf("gitkit: unsupported merge method %q", spec.Method)
	}
	if err := r.validateBranchName(ctx, spec.Base); err != nil {
		return err
	}
	if err := r.validateBranchName(ctx, spec.Source); err != nil {
		return err
	}
	return nil
}

// isBranchCheckedOut 解析 `git worktree list --porcelain` 判断分支是否在任一工作树中检出。
// 裸仓库只有 bare 条目、没有 branch 行，因此恒返回 false。
func (r Repo) isBranchCheckedOut(ctx context.Context, branch string) (bool, error) {
	res, err := r.run(ctx, runOpts{readOnly: true}, "worktree", "list", "--porcelain")
	if err != nil {
		return false, err
	}
	if res.err != nil {
		if isNotARepoStderr(res.stderr) {
			return false, &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(res.stderr)}
		}
		return false, fmt.Errorf("git worktree list: %s", strings.TrimSpace(res.stderr))
	}

	want := "branch refs/heads/" + branch
	for _, line := range strings.Split(string(res.stdout), "\n") {
		if strings.TrimSpace(line) == want {
			return true, nil
		}
	}
	return false, nil
}

// computeMergeCommit 使用 `git merge-tree --write-tree` + `git commit-tree` 在对象库中生成合并提交。
// fallbackMergeAuthor* 是调用方没指定作者时合并提交用的身份。它必须是一个 git 接受的
// 非空身份，又不能冒充任何真人：保留 .invalid 顶级域，任何回复都到不了人。
const (
	fallbackMergeAuthorName  = "Agentre"
	fallbackMergeAuthorEmail = "agentre@merge.invalid"
)

func (r Repo) computeMergeCommit(ctx context.Context, baseSHA, sourceSHA string, spec MergeSpec) (string, error) {
	mtRes, err := r.run(ctx, runOpts{}, "merge-tree", "--write-tree", "--name-only", "-z", baseSHA, sourceSHA)
	if err != nil {
		return "", err
	}
	if mtRes.err != nil {
		if mtRes.exitCode == 1 {
			files := parseMergeTreeConflictFilesZ(mtRes.stdout)
			return "", &Error{
				Code:   ErrCodeConflict,
				Files:  files,
				Detail: "merge conflict",
			}
		}
		// 退出码 1 才是内容冲突；其余（无共同历史、对象缺失等）不是用户能解决的冲突。
		detail := strings.TrimSpace(mtRes.stderr)
		if detail == "" {
			detail = "merge-tree failed"
		}
		return "", fmt.Errorf("git merge-tree: %s", detail)
	}

	treeSHA := parseMergeTreeSHA(mtRes.stdout)
	if treeSHA == "" {
		return "", fmt.Errorf("git merge-tree: empty tree sha")
	}

	// 合并结果与基线内容完全相同，说明改动早已在基线里（例如上次合并成功但调用方没来得及
	// 记录）。直接返回基线提交，重试才是幂等的，也不会留下空提交。
	baseTree, err := r.run(ctx, runOpts{readOnly: true}, "rev-parse", "--verify", "--quiet", "--end-of-options", baseSHA+"^{tree}")
	if err != nil {
		return "", err
	}
	if baseTree.err == nil && strings.TrimSpace(string(baseTree.stdout)) == treeSHA {
		return baseSHA, nil
	}

	commitArgs := []string{"commit-tree", treeSHA, "-p", baseSHA}
	if spec.Method == MergeMethodMerge {
		commitArgs = append(commitArgs, "-p", sourceSHA)
	}

	var extraEnv []string
	author := spec.Author
	// 调用方没给作者时由本包兑底：合并提交不能依赖进程环境或全局 git 配置里的身份
	// （全新安装的桌面、CI runner、只在仓库里配了身份的克隆都没有），否则 commit-tree 直接
	// 报「Author identity unknown」。兑底身份不落在任何真人上，只说明这次提交由 Agentre 造出。
	if author.Name == "" {
		author.Name = fallbackMergeAuthorName
	}
	if author.Email == "" {
		author.Email = fallbackMergeAuthorEmail
	}
	extraEnv = append(extraEnv,
		"GIT_AUTHOR_NAME="+author.Name,
		"GIT_COMMITTER_NAME="+author.Name,
		"GIT_AUTHOR_EMAIL="+author.Email,
		"GIT_COMMITTER_EMAIL="+author.Email,
	)

	msg := spec.Title
	if spec.Body != "" {
		if msg != "" {
			msg += "\n\n" + spec.Body
		} else {
			msg = spec.Body
		}
	}

	ctRes, err := r.run(ctx, runOpts{
		extraEnv: extraEnv,
		stdin:    []byte(msg + "\n"),
	}, commitArgs...)
	if err != nil {
		return "", err
	}
	if ctRes.err != nil {
		return "", fmt.Errorf("git commit-tree: %s", strings.TrimSpace(ctRes.stderr))
	}
	return strings.TrimSpace(string(ctRes.stdout)), nil
}

func parseMergeTreeSHA(stdout []byte) string {
	if idx := bytes.IndexByte(stdout, 0); idx >= 0 {
		return strings.TrimSpace(string(stdout[:idx]))
	}
	if idx := bytes.IndexByte(stdout, '\n'); idx >= 0 {
		return strings.TrimSpace(string(stdout[:idx]))
	}
	return strings.TrimSpace(string(stdout))
}

// parseMergeTreeConflictFilesZ 解析 `git merge-tree --write-tree --name-only -z` 冲突时的输出：
// `<treeSHA>\x00<file1>\x00<file2>\x00\x00<info messages...>`。
func parseMergeTreeConflictFilesZ(stdout []byte) []string {
	idx := bytes.IndexByte(stdout, 0)
	if idx < 0 {
		return nil
	}
	rest := stdout[idx+1:]
	var files []string
	seen := make(map[string]struct{})
	for len(rest) > 0 {
		next := bytes.IndexByte(rest, 0)
		if next < 0 {
			break
		}
		if next == 0 {
			// 双 NUL 表示冲突文件列表结束，后面是信息性消息。
			break
		}
		f := string(rest[:next])
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			files = append(files, f)
		}
		rest = rest[next+1:]
	}
	return files
}

func (r Repo) resolveRemoteURL(ctx context.Context, remote string) string {
	if strings.Contains(remote, "://") {
		return remote
	}
	res, err := r.run(ctx, runOpts{readOnly: true}, "remote", "get-url", "--", remote)
	if err != nil || res.err != nil {
		return ""
	}
	return strings.TrimSpace(string(res.stdout))
}

func (r Repo) tryFastForwardLocalBase(ctx context.Context, base, mergedSHA string) {
	baseRef := "refs/heads/" + base
	localBaseSHA, err := r.Resolve(ctx, baseRef)
	if err != nil {
		return
	}
	checkedOut, err := r.isBranchCheckedOut(ctx, base)
	if err != nil || checkedOut {
		return
	}
	ancRes, err := r.run(ctx, runOpts{readOnly: true}, "merge-base", "--is-ancestor", localBaseSHA, mergedSHA)
	if err != nil || ancRes.err != nil {
		return
	}
	_, _ = r.run(ctx, runOpts{}, "update-ref", baseRef, mergedSHA, localBaseSHA)
}

func newPrivateReviewRef() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("gitkit: generate private ref: %w", err)
	}
	return "refs/agentre/review/" + hex.EncodeToString(b[:]), nil
}
