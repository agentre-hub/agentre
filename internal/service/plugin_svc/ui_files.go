package plugin_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	uiFileTempPrefix = ".tmp-"
	// uiFileTempAge 之前留下的临时文件是没写完就退出的，清掉不影响正在写的。
	uiFileTempAge = time.Hour
)

// uiFileCache 按内容哈希存放从账号 server 取回的界面文件：<dir>/<sha256>。同一内容只有一份，
// 由引用它的各个插件与版本共用。dir 为空时不落盘。
type uiFileCache struct {
	dir   string
	group singleflight.Group
}

// uiFileIntact 报告内容与清单登记的哈希、大小是否相符。
func uiFileIntact(data []byte, file syncwire.PluginUIFile) bool {
	sum := sha256.Sum256(data)
	return int64(len(data)) == file.Size && strings.EqualFold(hex.EncodeToString(sum[:]), file.SHA256)
}

func (c *uiFileCache) path(file syncwire.PluginUIFile) string {
	return filepath.Join(c.dir, strings.ToLower(file.SHA256))
}

// read 取出缓存里的文件；没有、读不了或内容已经坏掉时报告 false。
func (c *uiFileCache) read(file syncwire.PluginUIFile) ([]byte, bool) {
	if c.dir == "" {
		return nil, false
	}
	f, err := os.Open(c.path(file))
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, file.Size+1))
	if err != nil || !uiFileIntact(data, file) {
		return nil, false
	}
	return data, true
}

// has 报告缓存里有没有这个文件，只看大小；内容在 read 时核对。
func (c *uiFileCache) has(file syncwire.PluginUIFile) bool {
	if c.dir == "" {
		return false
	}
	info, err := os.Stat(c.path(file))
	return err == nil && info.Mode().IsRegular() && info.Size() == file.Size
}

// fetch 用 get 取回文件，核对后存下。同一内容同时只取一次；内容不符时不存，返回
// pluginspec.ErrContentMismatch。
func (c *uiFileCache) fetch(ctx context.Context, file syncwire.PluginUIFile, get func() ([]byte, error)) ([]byte, error) {
	out, err, _ := c.group.Do(strings.ToLower(file.SHA256), func() (any, error) {
		if data, ok := c.read(file); ok {
			return data, nil
		}
		data, err := get()
		if err != nil {
			return nil, err
		}
		if !uiFileIntact(data, file) {
			return nil, pluginspec.ErrContentMismatch
		}
		if err := c.write(file, data); err != nil {
			// 存不下只是下次再取，这一次的内容已经核对过，照常交出。
			logger.Ctx(ctx).Warn("plugin_svc.uiFileCache.fetch: store UI file failed",
				zap.String("sha256", file.SHA256), zap.Error(err))
		}
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	return out.([]byte), nil
}

func (c *uiFileCache) write(file syncwire.PluginUIFile, data []byte) error {
	if c.dir == "" {
		return nil
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, uiFileTempPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.path(file))
}

// sweep 清掉没有任何已安装插件引用的文件；停用着的插件也算引用，重新启用时不必再取。
func (c *uiFileCache) sweep(rows []*plugin_entity.Plugin, now time.Time) {
	if c.dir == "" {
		return
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	referenced := map[string]struct{}{}
	for _, row := range rows {
		if row == nil {
			continue
		}
		manifest, _ := row.GetManifest()
		for _, file := range manifest.UI.Files() {
			referenced[strings.ToLower(file.SHA256)] = struct{}{}
		}
	}
	for _, entry := range entries {
		if _, inUse := referenced[entry.Name()]; inUse {
			continue
		}
		if strings.HasPrefix(entry.Name(), uiFileTempPrefix) {
			if info, err := entry.Info(); err != nil || now.Sub(info.ModTime()) < uiFileTempAge {
				continue
			}
		}
		_ = os.Remove(filepath.Join(c.dir, entry.Name()))
	}
}

// readInstalledUIFile 读一个非本地目录插件的界面文件：先用本机已有的（缓存，其次是下载过的插件
// 目录与附带的文件），再凭账号向 server 取，最后才回到插件来源。同步来的插件在来源不可达时也因此能显示。
func (s *Service) readInstalledUIFile(
	ctx context.Context, row *plugin_entity.Plugin, src plugin_entity.Source, file syncwire.PluginUIFile,
) ([]byte, error) {
	if data, ok := s.uiFiles.read(file); ok {
		return data, nil
	}
	if dir, _, ok := s.lookupCachedPluginFiles(row, src); ok {
		if data, err := pluginspec.ReadUIFile(dir, file); err == nil {
			return data, nil
		}
	}

	if read, ok := s.bundledUIFile(row.Key, src, file.SHA256); ok {
		if data, err := read(); err == nil {
			return data, nil
		}
	}

	data, signedIn, fromServer := s.uiFileFromAccount(ctx, row, file)
	if signedIn && fromServer == nil {
		return data, nil
	}

	dir, err := s.resolvePluginDir(ctx, row, src)
	if err == nil {
		if data, err = pluginspec.ReadUIFile(dir, file); err == nil {
			return data, nil
		}
	}
	if fromServer != nil {
		return nil, fromServer
	}
	return nil, err
}

// uiFileFromAccount 凭账号向 server 取一个界面文件并存进缓存；没有登录时 signedIn 为 false。
func (s *Service) uiFileFromAccount(
	ctx context.Context, row *plugin_entity.Plugin, file syncwire.PluginUIFile,
) (data []byte, signedIn bool, err error) {
	if s.accountSync == nil {
		return nil, false, nil
	}
	account, err := s.accountSync.CurrentAccount(ctx)
	if err != nil || account == 0 {
		return nil, false, err
	}
	data, err = s.uiFiles.fetch(ctx, file, func() ([]byte, error) {
		return s.accountPlugins.GetPluginFile(ctx, strings.ToLower(file.SHA256), file.Size)
	})
	if err == nil {
		return data, true, nil
	}
	err = accountError(err)
	logger.Ctx(ctx).Warn("plugin_svc.uiFileFromAccount: account server did not provide the UI file",
		zap.String("pluginSyncId", row.SyncID), zap.String("sha256", file.SHA256),
		zap.String("reasonCode", ReasonCodeOf(err)))
	return nil, true, err
}
