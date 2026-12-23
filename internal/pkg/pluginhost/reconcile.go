package pluginhost

import (
	"context"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// Apply 以全量期望集对比当前状态并立即返回：后台按有界并发（8）收敛各插件，
// 新插件在首次连接完成前报告 StateStopped + Reason "starting"，已有插件在结果就绪前保持原状态。
func (h *Host) Apply(defs []Definition) {
	desired := make(map[string]Definition, len(defs))
	orderedIDs := make([]string, 0, len(defs))
	for _, d := range defs {
		if d.SyncID == "" {
			continue
		}
		if _, dup := desired[d.SyncID]; !dup {
			orderedIDs = append(orderedIDs, d.SyncID)
		}
		desired[d.SyncID] = cloneDefinition(d)
	}

	var removed []*pluginEntry
	var toReconcile []*pluginEntry

	h.mu.Lock()
	if h.closed.Load() {
		h.mu.Unlock()
		return
	}
	for id, entry := range h.entries {
		if _, ok := desired[id]; !ok {
			delete(h.entries, id)
			entry.mu.Lock()
			entry.removed = true
			entry.desiredGen++
			entry.stopOpenCallsLocked("plugin removed")
			cancel := entry.connectCancel
			entry.broadcastLocked()
			entry.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			removed = append(removed, entry)
		}
	}
	for _, id := range orderedIDs {
		def := desired[id]
		entry, ok := h.entries[id]
		if !ok {
			entry = newPluginEntry(id)
			initialReason := ""
			if def.Enabled {
				initialReason = "starting"
			}
			entry.status = Status{
				SyncID:     id,
				Key:        def.Key,
				Version:    def.Version,
				State:      StateStopped,
				Reason:     initialReason,
				SecretsSet: h.listSecretsSet(id),
			}
			h.entries[id] = entry
		}
		entry.mu.Lock()
		entry.def = def
		entry.desiredGen++
		entry.reconcilePending = true
		if !def.Enabled {
			entry.stopOpenCallsLocked("plugin disabled")
			// 紧接着的重新启用会与这次停用合并收敛；不能把已停用的连接当作没有变化继续用。
			entry.fingerprint = ""
		}
		entry.mu.Unlock()
		toReconcile = append(toReconcile, entry)
	}
	h.mu.Unlock()

	for _, entry := range removed {
		h.stopEntry(entry, true)
	}
	for _, entry := range toReconcile {
		h.scheduleReconcile(entry)
	}
}

func (h *Host) scheduleReconcile(entry *pluginEntry) {
	entry.mu.Lock()
	if entry.removed || h.isClosed() {
		entry.reconcilePending = false
		entry.broadcastLocked()
		entry.mu.Unlock()
		return
	}
	if entry.reconciling {
		entry.mu.Unlock()
		return
	}
	entry.reconciling = true
	entry.mu.Unlock()

	if !h.goReconcile(func() {
		h.runEntryReconcile(entry)
	}) {
		entry.mu.Lock()
		entry.reconciling = false
		entry.reconcilePending = false
		entry.broadcastLocked()
		entry.mu.Unlock()
	}
}

// runEntryReconcile 串行执行单个插件的全部收敛请求；并发到达的新定义或 Retry 会合并，最新定义胜出。
func (h *Host) runEntryReconcile(entry *pluginEntry) {
	for {
		entry.mu.Lock()
		if !entry.reconcilePending || entry.removed || h.isClosed() {
			entry.reconciling = false
			entry.broadcastLocked()
			entry.mu.Unlock()
			return
		}
		def := cloneDefinition(entry.def)
		gen := entry.desiredGen
		force := entry.forcePending
		entry.reconcilePending = false
		entry.forcePending = false
		entry.mu.Unlock()

		select {
		case h.reconcileSem <- struct{}{}:
		case <-h.hostCtx.Done():
			entry.mu.Lock()
			entry.reconciling = false
			entry.broadcastLocked()
			entry.mu.Unlock()
			return
		}

		h.reconcileEntryOnce(entry, def, gen, force)
		<-h.reconcileSem

		entry.mu.Lock()
		if entry.settledGen < gen {
			entry.settledGen = gen
		}
		if !entry.reconcilePending || entry.removed || h.isClosed() {
			entry.reconciling = false
			entry.broadcastLocked()
			entry.mu.Unlock()
			return
		}
		entry.mu.Unlock()
	}
}

func (h *Host) reconcileEntryOnce(entry *pluginEntry, def Definition, gen uint64, force bool) {
	secretsSet := h.listSecretsSet(def.SyncID)

	if !def.Enabled {
		entry.mu.Lock()
		wasStopped := entry.status.State == StateStopped && entry.status.Reason == "" && entry.active == nil
		entry.fingerprint = ""
		entry.mu.Unlock()
		if wasStopped && !force {
			return
		}
		h.stopEntry(entry, false)
		return
	}

	resolved, resolveErr := resolvePluginForDef(def)
	var configVals map[string]string
	var secretVals []string
	var missing []string
	if resolveErr == nil {
		configVals, secretVals, missing = h.resolveConfigAndSecrets(def.SyncID, resolved, def.Config)
	}
	fp := computeRuntimeFingerprint(def, resolved, configVals, secretsSet, h.oauthFingerprint(def.SyncID))

	entry.mu.Lock()
	if entry.removed || h.isClosed() || entry.desiredGen != gen {
		entry.mu.Unlock()
		return
	}
	// 未变更且已处于稳态（包括 StateFailed，避免 Apply 绕过 4 次崩溃放弃规则）的插件不重连。
	same := !force && entry.fingerprint == fp &&
		(entry.status.State == StateReady ||
			entry.status.State == StateNeedsConfig ||
			entry.status.State == StateNeedsLogin ||
			entry.status.State == StateMissingRuntime ||
			entry.status.State == StateFailed)
	if same {
		entry.resolved = resolved
		entry.mu.Unlock()
		return
	}

	oldCG := entry.active
	hasInFlight := oldCG != nil && entry.activeCalls > 0
	entry.resolved = resolved
	entry.fingerprint = fp
	entry.idleStopped = false
	entry.active = nil
	if hasInFlight {
		entry.draining = true
		entry.drainingCG = oldCG
		entry.broadcastLocked()
	}
	entry.mu.Unlock()

	if oldCG != nil {
		if hasInFlight {
			oldCG.openCalls.retire(retireRestart, "plugin is restarting")
			oldCG.inFlight.Wait()
		}
		oldCG.close(context.Background())
		if hasInFlight {
			entry.mu.Lock()
			entry.draining = false
			entry.drainingCG = nil
			stale := entry.removed || h.isClosed() || entry.desiredGen != gen
			if stale {
				entry.abandonConnectLocked()
			}
			entry.broadcastLocked()
			entry.mu.Unlock()
			if stale {
				return
			}
		}
	}

	h.finishConnect(entry, def, gen, resolved, resolveErr, configVals, secretVals, missing, secretsSet)
}

func (h *Host) finishConnect(
	entry *pluginEntry,
	def Definition,
	gen uint64,
	resolved *pluginspec.Plugin,
	resolveErr error,
	configVals map[string]string,
	secretVals []string,
	missing []string,
	secretsSet []string,
) {
	allSecrets := appendUniqueSecrets(nil, secretVals...)
	if rec, ok, _ := h.loadOAuthRecord(def.SyncID); ok {
		allSecrets = appendUniqueSecrets(allSecrets, rec.AccessToken, rec.RefreshToken, rec.ClientSecret)
	}
	entry.resetLogSecrets(allSecrets)

	baseStatus := Status{
		SyncID:     def.SyncID,
		Key:        def.Key,
		Version:    def.Version,
		SecretsSet: secretsSet,
	}

	commit := func(st Status, cg *connGroup, routes map[string]toolRoute) bool {
		entry.mu.Lock()
		entry.connecting = false
		entry.connectCancel = nil
		if entry.removed || h.isClosed() || entry.desiredGen != gen {
			entry.abandonConnectLocked()
			entry.broadcastLocked()
			entry.mu.Unlock()
			if cg != nil {
				cg.close(context.Background())
			}
			return false
		}
		if entry.active != nil && entry.active != cg {
			old := entry.active
			entry.active = nil
			defer old.close(context.Background())
		}
		entry.status = st
		entry.active = cg
		entry.routes = routes
		entry.idleStopped = false
		entry.lastActivity = h.clock.Now()
		entry.broadcastLocked()
		entry.mu.Unlock()
		h.notifyChange(def.SyncID)
		return true
	}

	// 1. 文件缺失或清单无效 → failed。
	if resolveErr != nil {
		baseStatus.State = StateFailed
		baseStatus.Reason = entry.redact(resolveErr.Error())
		entry.appendLog(baseStatus.Reason)
		commit(baseStatus, nil, nil)
		return
	}

	// 2. 缺少必填配置或密钥 → needs_config（列出缺失键名）。
	if len(missing) > 0 {
		baseStatus.State = StateNeedsConfig
		baseStatus.MissingConfig = missing
		baseStatus.Reason = "missing required config: " + strings.Join(missing, ", ")
		commit(baseStatus, nil, nil)
		return
	}

	// 仅技能、无 MCP server 的插件直接就绪。
	if len(resolved.Servers) == 0 {
		baseStatus.State = StateReady
		commit(baseStatus, nil, nil)
		return
	}

	// 3. 在宿主上下文中建立 MCP 连接并拉取工具列表，允许移除或 Close 立即中断。
	connectCtx, connectCancel := context.WithCancel(h.hostCtx)
	entry.mu.Lock()
	if entry.removed || h.isClosed() || entry.desiredGen != gen {
		entry.abandonConnectLocked()
		entry.mu.Unlock()
		connectCancel()
		return
	}
	entry.gen++
	cgGen := entry.gen
	entry.connecting = true
	entry.connectCancel = connectCancel
	entry.broadcastLocked()
	entry.mu.Unlock()

	cg, tools, routes, st, reason, authMissing := h.connectGroup(connectCtx, entry, cgGen, def, resolved, configVals, allSecrets)
	connectCancel()

	if st != StateReady {
		baseStatus.State = st
		baseStatus.Reason = entry.redact(reason)
		baseStatus.MissingConfig = authMissing
		commit(baseStatus, nil, nil)
		return
	}

	baseStatus.State = StateReady
	baseStatus.Tools = tools
	entry.mu.Lock()
	baseStatus.Account = entry.status.Account
	entry.mu.Unlock()

	if !commit(baseStatus, cg, routes) {
		return
	}

	// 非常驻插件在完成首次工具探测（或唤醒）后启动 10 分钟空闲停止监控。
	if !def.Resident {
		cg.goBG(func() {
			h.runIdleLoop(entry, cg)
		})
	}
}

func (h *Host) stopEntry(entry *pluginEntry, removed bool) {
	entry.mu.Lock()
	if removed {
		entry.removed = true
	}
	oldCG := entry.active
	inFlightNow := entry.activeCalls
	entry.active = nil
	if oldCG != nil && inFlightNow > 0 {
		entry.drainingCG = oldCG
	}
	entry.idleStopped = false
	entry.routes = nil
	if !removed {
		entry.status = Status{
			SyncID:     entry.syncID,
			Key:        entry.def.Key,
			Version:    entry.def.Version,
			State:      StateStopped,
			SecretsSet: h.listSecretsSet(entry.syncID),
		}
	}
	entry.broadcastLocked()
	entry.mu.Unlock()

	if oldCG != nil {
		if inFlightNow > 0 {
			drainFn := func() {
				oldCG.inFlight.Wait()
				oldCG.close(context.Background())
				entry.mu.Lock()
				if entry.drainingCG == oldCG {
					entry.drainingCG = nil
				}
				entry.mu.Unlock()
			}
			if !h.goDrain(drainFn) {
				drainFn()
			}
		} else {
			oldCG.close(context.Background())
		}
	}
	if removed {
		h.clearPendingOAuth(entry.syncID)
	}
	h.notifyChange(entry.syncID)
}

func (h *Host) runIdleLoop(entry *pluginEntry, cg *connGroup) {
	wait := h.idleTimeout
	for {
		timer := h.clock.After(wait)
		select {
		case <-cg.idleStop:
			return
		case <-cg.bgCtx.Done():
			return
		case <-timer:
		}

		entry.mu.Lock()
		if entry.removed || entry.active != cg || entry.def.Resident {
			entry.mu.Unlock()
			return
		}
		if entry.activeCalls > 0 {
			wait = h.idleTimeout
			entry.mu.Unlock()
			continue
		}
		elapsed := h.clock.Now().Sub(entry.lastActivity)
		if elapsed < h.idleTimeout {
			wait = h.idleTimeout - elapsed
			entry.mu.Unlock()
			continue
		}
		// 达到空闲阈值：停止进程/连接，但对外保持 ready 与已缓存工具列表。
		entry.active = nil
		entry.drainingCG = cg
		entry.idleStopped = true
		entry.broadcastLocked()
		entry.mu.Unlock()

		// 不能在 bgWG 内部等待自身退出，因此另起协程关闭连接。
		// 若宿主正在 Close，h.Close 会从 entry.drainingCG 关闭 cg。
		h.goDrain(func() {
			cg.close(context.Background())
			entry.mu.Lock()
			if entry.drainingCG == cg {
				entry.drainingCG = nil
			}
			entry.mu.Unlock()
		})
		return
	}
}
