package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MaxStatCandidates 是单次 Stat 允许探测的候选相对路径上限，防止接口被滥用为批量探测。
const MaxStatCandidates = 16

// StatResult 是 Stat 的返回结果：命中的第一条候选相对路径与它是否为目录。
// Exists 为 false 时 RelPath / IsDir 恒为零值。
type StatResult struct {
	Exists  bool
	RelPath string
	IsDir   bool
}

// Stat 在 root 之内按顺序探测 relPaths，返回第一条存在的条目。
//   - root 为空 → ErrNoCwd；候选数量超限 → ErrPathRefused。
//   - 所有候选先做越界校验（含 ".."、绝对路径或逃出 root），任一条越界即
//     返回 ErrPathRefused，避免排在后面的非法候选被前面命中的条目掩盖。
//   - 跟随符号链接后逃出 root 的候选同样返回 ErrPathRefused；root 内的断链或
//     把常规文件当作目录继续下钻（ENOTDIR）按不存在处理并继续下一条候选。
//   - 候选以 "/" 或 "\" 结尾时表示调用方期望目录：命中常规文件不算匹配。
func Stat(_ context.Context, root string, relPaths []string) (*StatResult, error) {
	if root == "" {
		return nil, ErrNoCwd
	}
	if len(relPaths) > MaxStatCandidates {
		return nil, ErrPathRefused
	}
	if len(relPaths) == 0 {
		return &StatResult{}, nil
	}

	resolvedCandidates := make([]string, len(relPaths))
	for i, rel := range relPaths {
		p, err := resolveRelPath(root, rel)
		if err != nil {
			return nil, err
		}
		resolvedCandidates[i] = p
	}

	rootResolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &StatResult{}, nil
		}
		return nil, fmt.Errorf("workspacefs: resolve cwd: %w", err)
	}

	for i, rel := range relPaths {
		path := resolvedCandidates[i]
		resolved, evalErr := filepath.EvalSymlinks(path)
		if evalErr != nil {
			if errors.Is(evalErr, fs.ErrNotExist) || hasNonDirAncestor(root, path) {
				continue
			}
			return nil, fmt.Errorf("workspacefs: resolve %q: %w", rel, evalErr)
		}
		if !pathWithin(rootResolved, resolved) {
			return nil, ErrPathRefused
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("workspacefs: stat %q: %w", rel, statErr)
		}
		wantDir := strings.HasSuffix(rel, "/") || strings.HasSuffix(rel, `\`)
		if wantDir && !info.IsDir() {
			continue
		}
		return &StatResult{
			Exists:  true,
			RelPath: rel,
			IsDir:   info.IsDir(),
		}, nil
	}

	return &StatResult{}, nil
}

// hasNonDirAncestor 检查 path 在 root 之内的祖先段里是否有非目录条目。
// 各平台对「把常规文件当目录继续下钻」返回的错误不统一（POSIX ENOTDIR / Windows
// ERROR_PATH_NOT_FOUND），不依赖平台专属 syscall 常量即可稳定识别。
func hasNonDirAncestor(root, path string) bool {
	cleanedRoot := filepath.Clean(root)
	cur := filepath.Dir(filepath.Clean(path))
	for cur != cleanedRoot && pathWithin(cleanedRoot, cur) {
		info, err := os.Stat(cur)
		if err == nil {
			return !info.IsDir()
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return false
}
