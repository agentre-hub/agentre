package app

import (
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
)

// WorkspaceFsWorkRoots 列出本会话已认领的工作根:会话 cwd 恒是第一项
// (isPrimary),AI 写进同一主仓库的另一个 worktree 时那个 worktree 也在其中。
// 下面几个方法的 root 参数只接受这里给出的路径,其余一律被拒。界面在挂载与轮次结束时
// 取它,已认领的根因此各重验一次:进程里被删掉的 worktree 就此出集合。
//
// 集合之后接着从集合中消失、至今没被认领回来的根(removed=true,不是可用的根;记在认领
// 行的 removed_at 上,重启后照样在):界面没开着这个会话时被移除的 worktree,前端只能
// 从这里知道它曾是一个根(变更窗的「已移除」分组)。
// 移除清单在重验之后读,重验刚发现的移除也在其中。
func (a *App) WorkspaceFsWorkRoots(sessionID int64) ([]workspace_fs_svc.WorkRootView, error) {
	svc := workspace_fs_svc.Default()
	roots, err := svc.RefreshWorkRoots(a.ctx, sessionID)
	if err != nil {
		return nil, err
	}
	removed, err := svc.RemovedWorkRoots(a.ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return append(roots, removed...), nil
}

// WorkspaceFsListDir 列出 root 下 relPath 这一层。
//   - root 空串表示会话 cwd;非空时必须是 WorkspaceFsWorkRoots 给出的某个根
//   - relPath 相对 root,空串表示 root 本身;越界请求由服务层拒绝
//   - includeIgnored=false 时被 git 忽略的条目不出现在结果里
//
// 本地会话与远端(agentred)会话都走这一个方法,路由由服务层按会话解析出的
// deviceID 决定,前端不感知差异。
func (a *App) WorkspaceFsListDir(sessionID int64, root, relPath string, includeIgnored bool) (*workspace_fs_svc.ListDirView, error) {
	return workspace_fs_svc.Default().ListDir(a.ctx, sessionID, root, relPath, includeIgnored)
}

// WorkspaceFsGitChanges 取 root 下的 git 变动(root 空串即会话 cwd)。
//   - scope: "uncommitted"(未提交档)或 "branch"(本分支档)
//   - baseRef: 仅 "branch" 档有意义,空串表示用推断出的默认基线;返回值的
//     BaseRef 是本次实际比较用的那个
func (a *App) WorkspaceFsGitChanges(sessionID int64, root, scope, baseRef string) (*workspace_fs_svc.GitChangesView, error) {
	return workspace_fs_svc.Default().GitChanges(a.ctx, sessionID, root, scope, baseRef)
}

// WorkspaceFsGitState 取只读 git 状态快照:分支 / worktree 短名 / 未提交数 /
// 领先落后 / common git dir。root 为空串时用会话解析出的 cwd;非空时必须是
// WorkspaceFsWorkRoots 给出的某个根,其余一律被服务层拒。本地会话与远端
// (agentred)会话都走这一个方法,路由由服务层按会话解析出的 deviceID 决定,
// 前端不感知差异。
func (a *App) WorkspaceFsGitState(sessionID int64, root string) (*workspace_fs_svc.GitStateView, error) {
	return workspace_fs_svc.Default().GitState(a.ctx, sessionID, root)
}

// WorkspaceFsReadFile 读取 root(空串即会话 cwd)下 relPath 所指文件的内容(会话级文件
// 预览,纯读)。文本返回 UTF-8 正文;图片返回 base64 内容 + contentType;
// binary/tooLarge 是视图标志。本地与远端(agentred)会话都走这一个方法,路由
// 由服务层按会话解析出的 deviceID 决定;路径越界由服务层 / daemon 强制。
func (a *App) WorkspaceFsReadFile(sessionID int64, root, relPath string) (*workspace_fs_svc.ReadFileView, error) {
	return workspace_fs_svc.Default().ReadFile(a.ctx, sessionID, root, relPath)
}

// WorkspaceFsGitFileContent 取同一文件在 git HEAD 的版本(对比档左列)。文件未
// 跟踪 / 不在 HEAD → 空基线(hasHead=false);非 git 仓库 → notARepo。
func (a *App) WorkspaceFsGitFileContent(sessionID int64, root, relPath string) (*workspace_fs_svc.GitFileContentView, error) {
	return workspace_fs_svc.Default().GitFileContent(a.ctx, sessionID, root, relPath)
}

// WorkspaceFsSearchFiles 从 root(空串即会话 cwd)递归搜索 basename 含 query 子串(不区分
// 大小写)的文件与目录。
//   - includeIgnored 取自「显示忽略项」开关:false 时被 git 忽略的目录整棵剪枝、
//     被忽略的文件不计入;".git" 恒不进入
//   - 返回的 truncated=true 表示结果不完整(命中上限或目录数预算),前端需在列表
//     末尾出说明
//
// 本地与远端(agentred)会话都走这一个方法;远端调用失败时按服务层既有的错误
// 分类返回,不再按对端版本改写。
func (a *App) WorkspaceFsSearchFiles(sessionID int64, root, query string, includeIgnored bool) (*workspace_fs_svc.SearchFilesView, error) {
	return workspace_fs_svc.Default().SearchFiles(a.ctx, sessionID, root, query, includeIgnored)
}

// WorkspaceFsClaimPath 是用户点击了一个绝对路径(spec 决策 20):把它当认领候选,
// 落在同一主仓库、尚未认领的 worktree 里时当场认领(规则与自动认领相同),然后交回
// 认领之后的完整工作根集合,前端在其中找包含该路径的最深的根去预览。认领不成立
// (不同仓库、/tmp、git 判定失败)不报错,集合照旧返回。
func (a *App) WorkspaceFsClaimPath(sessionID int64, absPath string) ([]workspace_fs_svc.WorkRootView, error) {
	svc := workspace_fs_svc.Default()
	if _, err := svc.Claim(a.ctx, sessionID, []string{absPath}); err != nil {
		return nil, err
	}
	return svc.WorkRoots(a.ctx, sessionID)
}

// WorkspaceFsStat 在 root（空串即会话 cwd，非空须是 WorkspaceFsWorkRoots 给出的某个根）
// 下按顺序探测 relPaths，返回第一个存在的候选及其目录标志。本地与远端会话走同一条路径。
func (a *App) WorkspaceFsStat(sessionID int64, root string, relPaths []string) (*workspace_fs_svc.StatView, error) {
	return workspace_fs_svc.Default().Stat(a.ctx, sessionID, root, relPaths)
}
