package daemon

import (
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// bundledFiles 交回能替 sp 顶上的附带文件，需要时才解开；wantSame 只接受版本相同的。
// 有没有装、启不启用由账号的快照决定，附带的文件从不改变它；「同一个插件」的判断见 bundled 包。
func (dp *daemonPlugins) bundledFiles(sp syncwire.SnapshotPlugin, wantSame bool) (pluginstore.Fetched, bool) {
	i := slices.IndexFunc(dp.bundled, func(p bundled.Plugin) bool { return p.SamePlugin(sp.Key, sp.Source) })
	if i < 0 || (wantSame && !dp.bundled[i].SameVersion(sp.Key, sp.Source)) {
		return pluginstore.Fetched{}, false
	}
	fetched, err := dp.store.Bundled(dp.bundled[i])
	if err != nil {
		logger.Ctx(dp.bgCtx).Error("daemon.plugins: bundled plugin files unavailable",
			zap.String("pluginSyncId", sp.SyncID), zap.String("pluginKey", sp.Key), zap.Error(err))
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

// isStandingIn 报告插件此刻由附带的版本顶着：不必等选定的版本下载，取不到它也不算出错。
func (dp *daemonPlugins) isStandingIn(syncID string) bool {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	return dp.standingIn[syncID]
}
