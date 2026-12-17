// Package workspacefs 是 agentred daemon 端 workspacefs.* RPC 的 handler 实现。
// 薄封装 internal/pkg/workspacefs 的 ListDir / GitChanges / GitBranches /
// ReadFile / GitFileContent / GitState(设计决策 4:核心逻辑放叶子包,host 的
// 本机分支与 daemon handler 共用同一份实现),把 sentinel 错误映射到 wire 层,
// 由 register 把 sentinel 翻成 *rpc.Error 返给 dispatcher。
package workspacefs

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agrctlinstall"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
	pkgworkspacefs "github.com/agentre-hub/agentre/internal/pkg/workspacefs"
)

// Options 注入测试 hook。生产用 NewHandlers(Options{}) 全用默认。
type Options struct {
	MaxEntries    int    // 默认 pkgworkspacefs.DefaultMaxEntries(2000)
	MaxSearchHits int    // 默认 pkgworkspacefs.DefaultMaxSearchHits(500)
	MaxSearchDirs int    // 默认 pkgworkspacefs.DefaultMaxSearchDirs(20000)
	AgrctlPath    string // 空时按 AGENTRE_AGRCTL_PATH → agrctlinstall.InstalledPath(paths.AppDataDir()) 解析
	// MintGitCredential 在 agentred 已登录账号且请求未携带令牌、且目标 URL 与本机登录的服务端
	// 同源时，用自己的设备凭据换取短期 git 凭据；请求带令牌或异源时绝不自换。
	MintGitCredential func(ctx context.Context) (string, error)
	// ServerURL 返回本机 agentred 当前登录的账号服务端基址，用于校验目标 URL 同源性。
	ServerURL func() string
}

// Handlers 持有 workspacefs RPC 方法集合,便于将来注入 dependency。
type Handlers struct {
	maxEntries        int
	maxSearchHits     int
	maxSearchDirs     int
	agrctlPath        string
	mintGitCredential func(ctx context.Context) (string, error)
	serverURL         func() string
}

// NewHandlers 构造 Handlers,未填字段使用安全默认值。
func NewHandlers(opts Options) *Handlers {
	h := &Handlers{
		maxEntries:        opts.MaxEntries,
		maxSearchHits:     opts.MaxSearchHits,
		maxSearchDirs:     opts.MaxSearchDirs,
		agrctlPath:        opts.AgrctlPath,
		mintGitCredential: opts.MintGitCredential,
		serverURL:         opts.ServerURL,
	}
	if h.maxEntries <= 0 {
		h.maxEntries = pkgworkspacefs.DefaultMaxEntries
	}
	if h.maxSearchHits <= 0 {
		h.maxSearchHits = pkgworkspacefs.DefaultMaxSearchHits
	}
	if h.maxSearchDirs <= 0 {
		h.maxSearchDirs = pkgworkspacefs.DefaultMaxSearchDirs
	}
	return h
}

func (h *Handlers) resolveAgrctlPath() string {
	if p := strings.TrimSpace(h.agrctlPath); p != "" {
		return p
	}
	if override := strings.TrimSpace(os.Getenv("AGENTRE_AGRCTL_PATH")); override != "" {
		if !filepath.IsAbs(override) {
			if abs, err := filepath.Abs(override); err == nil {
				return abs
			}
		}
		return override
	}
	if appData, err := paths.AppDataDir(); err == nil && appData != "" {
		return agrctlinstall.InstalledPath(appData)
	}
	return ""
}
