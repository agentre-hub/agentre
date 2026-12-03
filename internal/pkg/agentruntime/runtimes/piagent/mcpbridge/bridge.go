// Package mcpbridge 把注入给 piagent 的 HTTP MCP server 转成一个 pi 扩展可读的
// 配置 + 一份内嵌的桥接扩展（bridge.mjs）。pi 无原生 MCP，只能用 JS 扩展加工具。
package mcpbridge

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
)

// ConfigEnvVar 是 bridge.mjs 读取配置文件路径的环境变量名。
const ConfigEnvVar = "AGENTRE_PI_MCP_CONFIG"

//go:embed bridge.mjs
var bridgeSource []byte

type bridgeServer struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Tools   []string          `json:"tools,omitempty"`
}

type bridgeConfig struct {
	Servers []bridgeServer `json:"servers"`
}

func extDir() (string, error) {
	root, err := paths.AppDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "piagent", "ext"), nil
}

// Materialize 把内嵌的 bridge.mjs 写到 <AppDataDir>/piagent/ext/，文件名带内容哈希
// （版本隔离 + 幂等：同哈希已存在则不重写），返回绝对路径。
func Materialize() (string, error) {
	dir, err := extDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256(bridgeSource)
	// 取 sha256 前 16 hex 作内容指纹(仅用于版本隔离/缓存失效, 非安全用途, 64bit 足够)。
	name := fmt.Sprintf("agentre-mcp-bridge-%s.mjs", hex.EncodeToString(sum[:])[:16])
	path := filepath.Join(dir, name)
	if _, statErr := os.Stat(path); statErr == nil {
		return path, nil
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}
	if err := os.WriteFile(path, bridgeSource, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// RenderConfig 把注入的 MCPServerSpec 列表渲染成 bridge.mjs 读的 JSON，每次调用写一份
// 进程私有的新文件 <AppDataDir>/piagent/ext/cfg/<sessionID>-<random>.json，返回绝对
// 路径。绝不写用户全局 MCP 配置目录。
//
// 路径每次都不同:会话被替换时旧进程还在后台收尾,它只删自己那份,不会删掉顶替它的新进程
// 刚写的那份。sessionID > 0 时新文件写出前先清掉同一会话更早的文件——它们属于已经被替换、
// 正在关闭的进程,留着就是一份含 token 的垃圾;一次性运行(sessionID <= 0)可能并发,互不清理。
func RenderConfig(specs []agentruntime.MCPServerSpec, sessionID int64) (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	// cfg 目录只存含鉴权 token 的会话私有配置，限制为 0o700（仅本用户）。
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if sessionID > 0 {
		if err := removeSessionConfigs(dir, sessionID); err != nil {
			return "", err
		}
	}
	cfg := bridgeConfig{Servers: make([]bridgeServer, 0, len(specs))}
	for _, s := range specs {
		cfg.Servers = append(cfg.Servers, bridgeServer{Name: s.Name, URL: s.URL, Headers: s.Headers, Tools: s.Tools})
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	// config 内含 Authorization: Bearer <token>，必须 0o600，且从建文件那一刻就是:
	// CreateTemp 以 O_EXCL + 0o600 建新文件,不存在中间态对别人可读。
	file, err := os.CreateTemp(dir, fmt.Sprintf("%d-*.json", sessionID))
	if err != nil {
		return "", err
	}
	path := file.Name()
	if _, writeErr := file.Write(raw); writeErr != nil {
		return "", errors.Join(writeErr, file.Close(), RemoveConfig(path))
	}
	if closeErr := file.Close(); closeErr != nil {
		return "", errors.Join(closeErr, RemoveConfig(path))
	}
	return path, nil
}

// RemoveConfig 删除一份渲染配置（含 token）。进程关掉、pi 子进程退出后调用——bridge.mjs
// 仅在 pi 启动时读一次配置,之后不再读该文件,故进程一没就删,避免含凭证的配置在
// AppDataDir 里堆下去。删的只是传进来的这份路径:会话被替换时旧进程收尾碰不到新进程的
// 配置。文件不存在视为成功（幂等）。
func RemoveConfig(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// configDir 返回渲染配置所在的目录 <AppDataDir>/piagent/ext/cfg。
func configDir() (string, error) {
	dir, err := extDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cfg"), nil
}

// removeSessionConfigs 删掉这条会话更早渲染的配置文件。名字是 <sessionID>-<random>.json,
// 所以会话 1 不会匹配到会话 11、12 的文件。不用 filepath.Glob:它会吞掉读目录的错误,也会
// 把目录名里的通配符当成模式,两种都会悄悄留下含 token 的旧文件。
func removeSessionConfigs(dir string, sessionID int64) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	prefix := fmt.Sprintf("%d-", sessionID)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err := RemoveConfig(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
