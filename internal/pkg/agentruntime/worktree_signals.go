package agentruntime

import (
	"encoding/json"
	"strings"
)

// Claude Code 的 worktree 工具及其结果元数据里的位置信号(spec 2026-11-24-chat-right-toolwindows
// 「识别信号」)。执行侧(本机与 agentred 上的 claudecode runtime)据它们给
// 工具结果盖 Cwd,桌面端不再另行推断。
const (
	ToolEnterWorktree = "EnterWorktree"
	ToolExitWorktree  = "ExitWorktree"
)

// WorktreeToolResultLocation 从 EnterWorktree / ExitWorktree 的结果元数据取「跑完之后的目录」,
// ExitWorktree 选择删除时另交回被删的 worktree 路径。其它工具、元数据缺失或解不开时为空。
//
// 形状(Claude Code 2.1.326):EnterWorktree {worktreePath, worktreeBranch?, message};
// ExitWorktree {action:"keep"|"remove", originalCwd, worktreePath, restoredCwd?, …} ——
// restoredCwd 是会话实际回到的目录(originalCwd 不在了时是回落目录),老版本不报时用
// originalCwd。
func WorktreeToolResultLocation(name string, meta json.RawMessage) (cwd, revoke string) {
	if len(meta) == 0 || (name != ToolEnterWorktree && name != ToolExitWorktree) {
		return "", ""
	}
	var m struct {
		Action       string `json:"action"`
		WorktreePath string `json:"worktreePath"`
		OriginalCwd  string `json:"originalCwd"`
		RestoredCwd  string `json:"restoredCwd"`
		Message      string `json:"message"`
	}
	if json.Unmarshal(meta, &m) != nil {
		return "", ""
	}
	if name == ToolEnterWorktree {
		return m.WorktreePath, ""
	}
	cwd = m.RestoredCwd
	if cwd == "" {
		cwd = m.OriginalCwd
	}
	if m.Action == "remove" && !strings.HasPrefix(m.Message, exitKeptDespiteRemove) {
		revoke = m.WorktreePath
	}
	return cwd, revoke
}

// exitKeptDespiteRemove 是 ExitWorktree 选了 remove、CLI 却没能删掉 worktree 时结果的开头
// (「Exited worktree but could not remove it — kept at “…”. …」):worktree 还在盘上,
// 不撤销它的根。
const exitKeptDespiteRemove = "Exited worktree but could not remove it"

// WithRevokeRoot 在结果元数据(一个 JSON 对象)里加上 RevokeRootMetaKey,其余字段原样保留。
// 没有元数据时从一个空对象起。解不开时原样交回:标记丢了只是
// 不撤销,不能把元数据弄坏。
func WithRevokeRoot(meta json.RawMessage, root string) json.RawMessage {
	m := map[string]json.RawMessage{}
	if len(meta) > 0 && (json.Unmarshal(meta, &m) != nil || m == nil) {
		return meta
	}
	v, err := json.Marshal(root)
	if err != nil {
		return meta
	}
	m[RevokeRootMetaKey] = v
	out, err := json.Marshal(m)
	if err != nil {
		return meta
	}
	return out
}
