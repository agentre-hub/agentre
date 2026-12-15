package gitkit

import "fmt"

// 错误码常量，对应跨任务契约 C1 中的 Error.Code。
const (
	ErrCodeConflict       = "conflict"
	ErrCodeBaseCheckedOut = "base_checked_out"
	ErrCodeSourceMoved    = "source_moved"
	ErrCodeRefNotFound    = "ref_not_found"
	ErrCodeNotARepo       = "not_a_repo"
	ErrCodeNoRemoteBase   = "no_remote_base"
	ErrCodePushRejected   = "push_rejected"
	ErrCodeAuthFailed     = "auth_failed"
	ErrCodeNetwork        = "network"
	ErrCodeGitMissing     = "git_missing"
)

// 合并方式常量。
const (
	MergeMethodSquash = "squash"
	MergeMethodMerge  = "merge"
)

// 哨兵错误，配合 errors.Is 使用；Error.Is 按 Code 匹配。
var (
	ErrConflict       = &Error{Code: ErrCodeConflict}
	ErrBaseCheckedOut = &Error{Code: ErrCodeBaseCheckedOut}
	ErrSourceMoved    = &Error{Code: ErrCodeSourceMoved}
	ErrRefNotFound    = &Error{Code: ErrCodeRefNotFound}
	ErrNotARepo       = &Error{Code: ErrCodeNotARepo}
	ErrNoRemoteBase   = &Error{Code: ErrCodeNoRemoteBase}
	ErrPushRejected   = &Error{Code: ErrCodePushRejected}
	ErrAuthFailed     = &Error{Code: ErrCodeAuthFailed}
	ErrNetwork        = &Error{Code: ErrCodeNetwork}
	ErrGitMissing     = &Error{Code: ErrCodeGitMissing}
)

// RangeMode 控制 Changes 的比较起点。
type RangeMode int

const (
	// RangeMergeBase 比较 merge-base(base, head) 到 head（PR 视角）。
	RangeMergeBase RangeMode = iota
	// RangeDirect 直接比较 base 到 head（轮次间增量视角）。
	RangeDirect
)

// Repo 表示一个本地工作树仓库或裸仓库。
type Repo struct {
	Dir string
	// Env 非空时是 git 子进程的完整基础环境（替代进程环境，不叠加）；为空时继承进程环境。
	Env []string
}

// Head 表示一个本地分支头引用。
type Head struct {
	Name    string
	SHA     string
	Current bool
}

// Commit 表示一条提交记录；At 为 Unix 毫秒时间戳。
type Commit struct {
	SHA     string
	Subject string
	Author  string
	At      int64
}

// FileChange 表示一次 diff 中的单文件变更；Status 为 A / M / D / R。
type FileChange struct {
	Path    string
	OldPath string
	Status  string
	Added   int
	Deleted int
	Binary  bool
	OldSize int64
	NewSize int64
}

// Range 表示 Changes 的结果。
type Range struct {
	MergeBase string
	Head      string
	Files     []FileChange
	Truncated bool
}

// Ident 表示提交作者/提交者身份。
type Ident struct {
	Name  string
	Email string
}

// MergeSpec 描述一次无工作区合并的输入。
type MergeSpec struct {
	Base           string
	Source         string
	ExpectedSource string
	Method         string // squash | merge
	Title          string
	Body           string
	Author         Ident
}

// MergeResult 描述合并后的新提交。
type MergeResult struct {
	SHA string
}

// Credential 携带 HTTP 远端访问凭据；仅通过环境变量传递给 git，绝不进入命令行、URL、配置或错误文本。
type Credential struct {
	Username string
	Password string
}

// Error 是 gitkit 对外暴露的结构化错误。
type Error struct {
	Code   string
	Files  []string
	Detail string
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Detail != "" {
		return fmt.Sprintf("gitkit: %s: %s", e.Code, e.Detail)
	}
	return fmt.Sprintf("gitkit: %s", e.Code)
}

// Is 支持 errors.Is(err, ErrRefNotFound) 按错误码匹配。
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return e.Code != "" && e.Code == t.Code
}
