package pluginhost

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Skills 返回指定插件附带的技能摘要列表（仅包含名称与描述）。
func (h *Host) Skills(syncID string) []Skill {
	entry := h.getEntry(syncID)
	if entry == nil {
		return nil
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if !entry.def.Enabled || entry.resolved == nil || len(entry.resolved.Skills) == 0 {
		return nil
	}
	out := make([]Skill, 0, len(entry.resolved.Skills))
	for _, sk := range entry.resolved.Skills {
		out = append(out, Skill{
			Name:           sk.Name,
			Description:    sk.Description,
			RequiresClaims: slices.Clone(sk.RequiresClaims),
		})
	}
	return out
}

// ReadSkill 只读读取插件技能目录内的文本文件，严格拦截路径越界、符号链接逃逸、二进制内容与超限文件。
func (h *Host) ReadSkill(syncID, skill, relPath string) (string, error) {
	entry := h.getEntry(syncID)
	if entry == nil {
		return "", ErrNotFound
	}
	entry.mu.Lock()
	enabled := entry.def.Enabled
	dir := entry.def.Dir
	resolved := entry.resolved
	entry.mu.Unlock()

	if !enabled || dir == "" || resolved == nil {
		return "", ErrSkillNotFound
	}
	if skill == "" || strings.ContainsAny(skill, `/\`) || skill == "." || skill == ".." {
		return "", ErrSkillPathEscape
	}

	found := false
	for _, sk := range resolved.Skills {
		if sk.Name == skill {
			found = true
			break
		}
	}
	if !found {
		return "", ErrSkillNotFound
	}

	if relPath == "" {
		relPath = "SKILL.md"
	}
	cleaned, err := cleanRelativeSkillPath(relPath)
	if err != nil {
		return "", err
	}

	pluginRootReal, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSkillNotFound, err)
	}
	skillRootPath := filepath.Join(pluginRootReal, "skills", skill)
	skillRootReal, err := filepath.EvalSymlinks(skillRootPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSkillNotFound, err)
	}
	if !isPathWithinDir(pluginRootReal, skillRootReal) {
		return "", ErrSkillPathEscape
	}

	targetPath := filepath.Join(skillRootReal, cleaned)
	if err := checkSkillTargetWithin(skillRootReal, targetPath); err != nil {
		return "", err
	}

	resolvedTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrSkillNotFound
		}
		return "", err
	}
	if !isStrictlyInsideDir(skillRootReal, resolvedTarget) {
		return "", ErrSkillPathEscape
	}

	info, err := os.Stat(resolvedTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrSkillNotFound
		}
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: not a regular file", ErrSkillNotFound)
	}

	f, err := os.Open(resolvedTarget)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxSkillReadBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxSkillReadBytes {
		return "", ErrSkillTooLarge
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("pluginhost: skill file is not valid UTF-8 text")
	}
	return string(data), nil
}

func cleanRelativeSkillPath(rel string) (string, error) {
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || isDrivePath(rel) {
		return "", ErrSkillPathEscape
	}
	normalized := strings.ReplaceAll(rel, `\`, "/")
	cleaned := filepath.Clean(filepath.FromSlash(normalized))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", ErrSkillPathEscape
	}
	return cleaned, nil
}

func isDrivePath(p string) bool {
	if len(p) < 2 {
		return false
	}
	c := p[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) && p[1] == ':'
}

func isPathWithinDir(root, target string) bool {
	if target == root {
		return true
	}
	return isStrictlyInsideDir(root, target)
}

func isStrictlyInsideDir(root, target string) bool {
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(target, prefix)
}

// checkSkillTargetWithin 提前检查悬空符号链接是否指向技能目录外部。
func checkSkillTargetWithin(skillRootReal, targetPath string) error {
	linfo, err := os.Lstat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if linfo.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	linkTarget, err := os.Readlink(targetPath)
	if err != nil {
		return err
	}
	var candidate string
	if filepath.IsAbs(linkTarget) {
		candidate = filepath.Clean(linkTarget)
	} else {
		candidate = filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
	}
	if !isStrictlyInsideDir(skillRootReal, candidate) {
		return ErrSkillPathEscape
	}
	return nil
}
