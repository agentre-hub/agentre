package apphost

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// resolveCommand 把 app.json 的 run[0] 解析为适合交给 supervise 的命令。
// 带路径分隔符的相对命令按应用目录解析，并严格校验解析后的真实路径不逃逸应用目录。
func resolveCommand(appDir, rawCmd string) (string, error) {
	cmd := strings.TrimSpace(rawCmd)
	if cmd == "" {
		return "", fmt.Errorf("%w: empty command", ErrInvalidCommand)
	}
	// 裸命令名（如 node、python3）与绝对路径直接交给 supervise 按白名单 PATH 或路径执行。
	if filepath.IsAbs(cmd) || !strings.ContainsAny(cmd, `/\`) {
		return cmd, nil
	}

	rootReal, err := filepath.EvalSymlinks(appDir)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidCommand, err)
	}
	candidate := filepath.Join(rootReal, filepath.FromSlash(cmd))
	if !pathWithinRoot(rootReal, candidate) {
		return "", fmt.Errorf("%w: relative command escapes app directory", ErrInvalidCommand)
	}
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrInvalidCommand, cmd)
	}
	resolvedReal, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidCommand, err)
	}
	if !pathWithinRoot(rootReal, resolvedReal) {
		return "", fmt.Errorf("%w: command symlink escapes app directory", ErrInvalidCommand)
	}
	return resolvedReal, nil
}

// pathWithinRoot 判断 target 是否位于 root 目录之内（不允许 ".." 逃逸）。
func pathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isStrictlyInsideRoot 判断 target 是否是 root 的严格子路径（用于删除受管目录前的安全护栏）。
func isStrictlyInsideRoot(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	cleanTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// copyDirTree 将市场拉取的应用目录完整复制到受管目录，保留文件可执行权限与安全相对符号链接。
// pluginspec.ParseApp 已先校验源目录不存在越界符号链接，这里再次以 Lstat 逐项复制避免跟随外部目标。
func copyDirTree(srcDir, dstDir string) error {
	srcReal, err := filepath.EvalSymlinks(srcDir)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return err
	}
	if dstReal, statErr := filepath.EvalSymlinks(absDst); statErr == nil && dstReal == srcReal {
		return nil
	}

	if err := os.RemoveAll(absDst); err != nil {
		return err
	}
	if err := os.MkdirAll(absDst, 0o755); err != nil {
		return err
	}

	err = filepath.WalkDir(srcReal, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcReal, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(absDst, rel)

		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		mode := info.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(linkTarget) || !pathWithinRoot(absDst, filepath.Join(filepath.Dir(target), linkTarget)) {
				return fmt.Errorf("apphost: symlink escapes app directory: %s", rel)
			}
			return os.Symlink(linkTarget, target) //nolint:gosec // G122: 已校验相对链接目标留在受管目录 absDst 内
		case info.IsDir():
			return os.MkdirAll(target, (mode.Perm()|0o700)&0o777)
		case mode.IsRegular():
			return copyFile(path, target, mode.Perm())
		default:
			return nil
		}
	})
	if err != nil {
		_ = os.RemoveAll(absDst)
		return err
	}
	return nil
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src) //nolint:gosec // G304: 仅复制已经过 pluginspec 校验的源目录文件
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm&0o777) //nolint:gosec // G304: 目标在受管目录内
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// allocateLoopbackPort 优先复用 preferredPort（若空闲且未被其他应用占用），否则向内核申请新回环端口。
func allocateLoopbackPort(preferredPort int, isReservedByOther func(int) bool) (int, error) {
	if preferredPort > 0 && (isReservedByOther == nil || !isReservedByOther(preferredPort)) {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferredPort)); err == nil {
			_ = ln.Close()
			return preferredPort, nil
		}
	}

	const maxAttempts = 16
	for range maxAttempts {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		addr, ok := ln.Addr().(*net.TCPAddr)
		_ = ln.Close()
		if !ok || addr.Port <= 0 {
			continue
		}
		if isReservedByOther != nil && isReservedByOther(addr.Port) {
			continue
		}
		return addr.Port, nil
	}
	return 0, errors.New("apphost: failed to allocate free loopback port")
}
