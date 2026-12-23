package plugin_svc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是随程序附带的插件在桌面端的两件事：第一次启动时预装，以及插件选定的版本取不到时顶上。
// 「同一个插件」「同一个版本」与同步标识的约定见 bundled 包。

// ── 预装 ────────────────────────────────────────────────────────────────────

// preinstallBundled 把附带的、这台设备上还没有预装过的插件装好。每个只做一次，由预装记录决定：
// 之后停用或卸载，重启与升级都不会再装。
//
// 已经登录时不创建，只记下：这一份由账号给出，经同步落到本机。自己创建会多出一份，上传也会被
// server 拒绝（带界面的插件只能经它的接口新增）。
func (s *Service) preinstallBundled(ctx context.Context) error {
	if len(s.bundled) == 0 || s.pluginsRepo == nil || s.preinstalls == nil {
		return nil
	}
	var accountID int64
	if s.accountSync != nil {
		var err error
		if accountID, err = s.accountSync.CurrentAccount(ctx); err != nil {
			return err
		}
	}
	var errs []error
	changed := false
	for _, p := range s.bundled {
		installed, err := s.preinstall(ctx, p, accountID != 0)
		changed = changed || installed
		errs = append(errs, err)
	}
	if changed {
		s.emitPluginsChanged()
	}
	return errors.Join(errs...)
}

func (s *Service) preinstall(ctx context.Context, p bundled.Plugin, signedIn bool) (installed bool, err error) {
	done, err := s.preinstalls.Exists(ctx, p.Key)
	if err != nil || done {
		return false, err
	}
	s.rowMu.Lock()
	defer s.rowMu.Unlock()
	existing, err := s.pluginsRepo.FindByKey(ctx, p.Key)
	if err != nil {
		return false, err
	}
	if signedIn || existing != nil {
		return false, s.preinstalls.Create(ctx, p.Key)
	}

	fetched, err := s.store.Bundled(p)
	if err != nil {
		return false, err
	}
	manifest := pluginspec.Normalize(fetched.Plugin)
	placement, err := s.resolveInitialPlacement(manifest, nil)
	if err != nil {
		return false, err
	}
	row, err := buildPluginRowFromFetched(fetched, manifest, p.Source(), placement, false, "")
	if err != nil {
		return false, err
	}
	conflicts, _, err := s.findClaimConflicts(ctx, "", p.Key, manifest.UI)
	if err != nil {
		return false, err
	}
	row.SyncID = p.SyncID()
	row.AutoGrant = true
	row.Enabled = len(conflicts) == 0
	if err := row.Check(); err != nil {
		return false, err
	}
	if err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.pluginsRepo.Create(ctx, row); err != nil {
			return err
		}
		return s.preinstalls.Create(ctx, p.Key)
	}); err != nil {
		return false, err
	}
	logger.Ctx(ctx).Info("plugin_svc.preinstall: bundled plugin installed",
		zap.String("pluginKey", p.Key), zap.String("version", p.Version), zap.Bool("enabled", row.Enabled))
	// 刚装的就是随程序来的版本，不必在第一次启动时就联网看有没有更新的。
	if s.readLastUpdateCheck().IsZero() {
		s.saveLastUpdateCheck(s.now())
	}
	return true, nil
}

// ── 顶替 ────────────────────────────────────────────────────────────────────

// bundledFor 找出与 key、src 是同一个插件的附带插件，版本可以不同。
func (s *Service) bundledFor(key string, src plugin_entity.Source) (bundled.Plugin, bool) {
	i := slices.IndexFunc(s.bundled, func(p bundled.Plugin) bool { return p.SamePlugin(key, src) })
	if i < 0 {
		return bundled.Plugin{}, false
	}
	return s.bundled[i], true
}

// bundledFiles 交回能替 key、src 顶上的附带文件，需要时才解开；wantSame 只接受版本相同的。
func (s *Service) bundledFiles(key string, src plugin_entity.Source, wantSame bool) (pluginstore.Fetched, bool) {
	p, ok := s.bundledFor(key, src)
	if !ok || (wantSame && !p.SameVersion(key, src)) {
		return pluginstore.Fetched{}, false
	}
	fetched, err := s.store.Bundled(p)
	if err != nil {
		logger.Ctx(s.bgCtx).Error("plugin_svc.bundledFiles: bundled plugin files unavailable",
			zap.String("pluginKey", key), zap.Error(err))
		return pluginstore.Fetched{}, false
	}
	return fetched, true
}

// standInDefinition 把 def 换成附带的那个版本，名字与配置照旧。
func standInDefinition(def pluginhost.Definition, fetched pluginstore.Fetched) pluginhost.Definition {
	manifest := pluginspec.Normalize(fetched.Plugin)
	def.Version, def.Dir, def.Plugin, def.Manifest = fetched.Plugin.Version, fetched.Dir, fetched.Plugin, &manifest
	def.Resident = len(manifest.Events) > 0 || len(manifest.Callbacks) > 0
	return def
}

// surfaceUI 是 row 此刻在本机用来显示内容的界面与它的版本：选定版本的文件不在本机时，用附带的顶上，
// 接管的内容、动作与联网范围都不超出选定版本声明的：用户安装时确认的是那个版本。
func (s *Service) surfaceUI(row *plugin_entity.Plugin) (version string, ui *syncwire.PluginManifestUI) {
	manifest, _ := row.GetManifest()
	src, _ := row.GetSource()
	if src.Type == plugin_entity.SourceDirectory {
		return row.Version, directoryUI(row, src, manifest.UI)
	}
	if len(s.missingUIFiles(row, src, manifest.UI)) == 0 {
		return row.Version, manifest.UI
	}
	spare, ok := s.bundledFiles(row.Key, src, false)
	if !ok || spare.Plugin.Agentre.UI == nil || !spare.Plugin.Agentre.UI.APISupported() {
		return row.Version, manifest.UI
	}
	ui = spare.Plugin.Agentre.UI.Clone()
	ui.Claims = keepDeclared(ui.Claims, manifest.UI.Claims)
	ui.Actions = keepDeclared(ui.Actions, manifest.UI.Actions)
	ui.Domains = keepDeclared(ui.Domains, manifest.UI.Domains)
	return spare.Plugin.Version, ui
}

// keepDeclared 去掉 items 里 declared 没有的，会改写 items。
func keepDeclared[T comparable](items, declared []T) []T {
	return slices.DeleteFunc(items, func(item T) bool { return !slices.Contains(declared, item) })
}

// missingUIFiles 列出能由附带的顶替的插件里，选定版本还不在本机的界面文件；不能顶替、或这个
// Agentre 运行不了选定的版本时为空。
func (s *Service) missingUIFiles(
	row *plugin_entity.Plugin, src plugin_entity.Source, ui *syncwire.PluginManifestUI,
) []syncwire.PluginUIFile {
	if ui == nil || !ui.APISupported() {
		return nil
	}
	if _, ok := s.bundledFor(row.Key, src); !ok {
		return nil
	}
	missing := slices.DeleteFunc(ui.Files(), s.uiFiles.has)
	if len(missing) == 0 {
		return nil
	}
	if _, _, ok := s.lookupCachedPluginFiles(row, src); ok {
		return nil
	}
	return slices.DeleteFunc(missing, func(f syncwire.PluginUIFile) bool {
		_, ok := s.bundledUIFile(row.Key, src, f.SHA256)
		return ok
	})
}

// bundledUIFile 在同一个插件的附带文件里按内容哈希找一个界面文件，交回读它的办法。
func (s *Service) bundledUIFile(key string, src plugin_entity.Source, sha256Hex string) (read func() ([]byte, error), ok bool) {
	spare, ok := s.bundledFiles(key, src, false)
	if !ok {
		return nil, false
	}
	for _, f := range spare.Plugin.Agentre.UI.Files() {
		if strings.EqualFold(f.SHA256, sha256Hex) {
			return func() ([]byte, error) { return pluginspec.ReadUIFile(spare.Dir, f) }, true
		}
	}
	return nil, false
}

// fetchChosenUI 在界面由附带的顶着时，在后台从账号 server 取选定版本缺的文件，取齐后通知界面换过去。
// 来源仓库那一路由取插件文件的后台任务负责，两边谁先到用谁。
func (s *Service) fetchChosenUI(row *plugin_entity.Plugin) {
	manifest, _ := row.GetManifest()
	src, _ := row.GetSource()
	if s.accountSync == nil || !row.Enabled || len(s.missingUIFiles(row, src, manifest.UI)) == 0 {
		return
	}
	s.fetchMu.Lock()
	running := s.chosenUI[row.SyncID]
	s.chosenUI[row.SyncID] = true
	s.fetchMu.Unlock()
	if running {
		return
	}
	stop := func() {
		s.fetchMu.Lock()
		delete(s.chosenUI, row.SyncID)
		s.fetchMu.Unlock()
	}
	if !s.spawnBG(func() {
		defer stop()
		s.runChosenUIFetch(row.SyncID)
	}) {
		stop()
	}
}

func (s *Service) runChosenUIFetch(syncID string) {
	for attempt := 1; ; attempt++ {
		// 每次重新读：等待期间账号里可能换了版本、停用或卸载了它。
		row, err := s.pluginsRepo.FindBySyncID(s.bgCtx, syncID)
		if err != nil || row == nil || !row.Enabled {
			return
		}
		manifest, _ := row.GetManifest()
		src, _ := row.GetSource()
		missing := s.missingUIFiles(row, src, manifest.UI)
		if len(missing) == 0 {
			return
		}
		for _, file := range missing {
			var signedIn bool
			if _, signedIn, err = s.uiFileFromAccount(s.bgCtx, row, file); err != nil {
				break
			}
			if !signedIn {
				return
			}
		}
		if err == nil {
			s.emitPluginsChanged()
			return
		}
		timer := time.NewTimer(s.fetchBackoff(attempt))
		select {
		case <-s.bgCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
