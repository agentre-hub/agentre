package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultPluginFetchConcurrency = 4
	defaultPluginFetchRetryBase   = 2 * time.Second
	defaultPluginFetchRetryMax    = 5 * time.Minute
)

type pluginFetchTask struct {
	sourceKey string
	inFlight  bool
	attempts  int
	cancel    context.CancelFunc
	retryStop func()
	snapshot  syncwire.SnapshotPlugin
}

func snapshotToStoreSource(sp syncwire.SnapshotPlugin) pluginstore.Source {
	return pluginstore.Source{
		ID:      sp.Key,
		Kind:    pluginstore.KindPlugin,
		Type:    sp.Source.Type,
		URL:     sp.Source.URL,
		Ref:     sp.Source.Ref,
		Commit:  sp.Source.Commit,
		Version: sp.Version,
		Path:    sp.Source.Path,
		Archive: sp.Source.Archive,
		SHA256:  sp.Source.SHA256,
	}
}

func pluginSourceKey(sp syncwire.SnapshotPlugin) string {
	raw, _ := json.Marshal(snapshotToStoreSource(sp))
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func isExistingDir(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

var (
	localStoreCommitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}([0-9a-fA-F]{24})?$`)
	localStoreSHA256Pattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// lookupLocalStore 在不发起任何网络或 git 调用的前提下检查插件文件是否已落盘在本地存储中。
func (dp *daemonPlugins) lookupLocalStore(sp syncwire.SnapshotPlugin) (pluginstore.Fetched, bool) {
	if sp.Key == "" || dp.dataDir == "" {
		return pluginstore.Fetched{}, false
	}
	if err := pluginspec.ValidateKey(sp.Key); err != nil {
		return pluginstore.Fetched{}, false
	}
	var rev, commit, sha string
	switch sp.Source.Type {
	case pluginstore.SourceTypeGit:
		commit = strings.ToLower(strings.TrimSpace(sp.Source.Commit))
		if !localStoreCommitPattern.MatchString(commit) {
			return pluginstore.Fetched{}, false
		}
		rev = commit
	case pluginstore.SourceTypeIndex:
		sha = strings.ToLower(strings.TrimSpace(sp.Source.SHA256))
		if !localStoreSHA256Pattern.MatchString(sha) {
			return pluginstore.Fetched{}, false
		}
		rev = sha
	default:
		return pluginstore.Fetched{}, false
	}
	dest := filepath.Join(dp.dataDir, "plugins", sp.Key, rev)
	if !isExistingDir(dest) {
		return pluginstore.Fetched{}, false
	}
	parsed, warnings, err := pluginspec.ParsePlugin(dest)
	if err != nil {
		return pluginstore.Fetched{}, false
	}
	return pluginstore.Fetched{
		ID:       sp.Key,
		Kind:     pluginstore.KindPlugin,
		Dir:      dest,
		Commit:   commit,
		SHA256:   sha,
		Plugin:   parsed,
		Warnings: warnings,
	}, true
}

func (dp *daemonPlugins) ensureBackgroundFetch(sp syncwire.SnapshotPlugin, srcKey string) {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	if dp.closed {
		return
	}
	if cur, ok := dp.fetchTasks[sp.SyncID]; ok {
		if cur.sourceKey == srcKey {
			cur.snapshot = sp
			if cur.inFlight || cur.retryStop != nil {
				return
			}
			dp.launchFetchLocked(sp.SyncID, cur)
			return
		}
		stopFetchTask(cur)
	}
	task := &pluginFetchTask{
		sourceKey: srcKey,
		snapshot:  sp,
	}
	dp.fetchTasks[sp.SyncID] = task
	dp.launchFetchLocked(sp.SyncID, task)
}

func (dp *daemonPlugins) retryFetchNow(syncID string) bool {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	if dp.closed {
		return false
	}
	task, ok := dp.fetchTasks[syncID]
	if !ok {
		return false
	}
	if task.inFlight {
		return true
	}
	if task.retryStop != nil {
		task.retryStop()
		task.retryStop = nil
	}
	task.attempts = 0
	dp.launchFetchLocked(syncID, task)
	return true
}

func (dp *daemonPlugins) launchFetchLocked(syncID string, task *pluginFetchTask) {
	if dp.closed {
		return
	}
	fetchCtx, cancel := context.WithCancel(dp.bgCtx)
	task.cancel = cancel
	task.inFlight = true
	task.retryStop = nil
	sp := task.snapshot
	srcKey := task.sourceKey
	dp.broadcastStateLocked()

	dp.bgWG.Add(1)
	go func() {
		defer dp.bgWG.Done()
		defer cancel()

		select {
		case dp.fetchSem <- struct{}{}:
		case <-fetchCtx.Done():
			return
		}
		defer func() { <-dp.fetchSem }()

		fetched, err := dp.store.Fetch(fetchCtx, snapshotToStoreSource(sp))

		dp.mu.Lock()
		if dp.closed || dp.fetchTasks[syncID] != task || fetchCtx.Err() != nil {
			dp.mu.Unlock()
			return
		}
		if err == nil {
			dp.fetched[syncID] = fetched
			dp.fetchedSourceKeys[syncID] = srcKey
			delete(dp.fetchErrors, syncID)
			delete(dp.fetchTasks, syncID)
			// 必须在同一把锁内把 reconcile 排进队列，否则等待者醒来时会看到“既不在拉取也不在收敛”。
			dp.syncSnapshotAsyncLocked()
			dp.mu.Unlock()

			dp.triggerFactsChanged()
			return
		}

		logger.Ctx(fetchCtx).Warn("daemon.plugins: fetch plugin source failed",
			zap.String("pluginSyncId", sp.SyncID),
			zap.String("pluginKey", sp.Key),
			zap.Int("attempt", task.attempts+1),
			zap.Error(err))

		dp.fetchErrors[syncID] = err
		task.inFlight = false
		task.attempts++
		delay := dp.fetchBackoffDelay(task.attempts)
		timer := time.AfterFunc(delay, func() {
			dp.mu.Lock()
			defer dp.mu.Unlock()
			if dp.closed || dp.fetchTasks[syncID] != task || task.inFlight {
				return
			}
			dp.launchFetchLocked(syncID, task)
		})
		task.retryStop = func() { timer.Stop() }
		dp.broadcastStateLocked()
		dp.mu.Unlock()

		dp.triggerFactsChanged()
	}()
}

func (dp *daemonPlugins) fetchBackoffDelay(attempts int) time.Duration {
	base := dp.fetchRetryBase
	if base <= 0 {
		base = defaultPluginFetchRetryBase
	}
	maxDelay := dp.fetchRetryMax
	if maxDelay <= 0 {
		maxDelay = defaultPluginFetchRetryMax
	}
	delay := base
	for i := 1; i < attempts; i++ {
		if delay >= maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

func (dp *daemonPlugins) isPluginFetching(syncID string) bool {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	task, ok := dp.fetchTasks[syncID]
	return ok && task.inFlight
}

func (dp *daemonPlugins) cancelFetchLocked(syncID string) {
	if task, ok := dp.fetchTasks[syncID]; ok {
		stopFetchTask(task)
		delete(dp.fetchTasks, syncID)
	}
}

func (dp *daemonPlugins) cancelAllFetchesLocked() {
	for id, task := range dp.fetchTasks {
		stopFetchTask(task)
		delete(dp.fetchTasks, id)
	}
}

func stopFetchTask(task *pluginFetchTask) {
	if task == nil {
		return
	}
	if task.retryStop != nil {
		task.retryStop()
		task.retryStop = nil
	}
	if task.cancel != nil {
		task.cancel()
		task.cancel = nil
	}
	task.inFlight = false
}
