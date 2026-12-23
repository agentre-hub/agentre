package plugin_svc

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func (s *Service) requirePlugin(ctx context.Context, syncID string) (*plugin_entity.Plugin, error) {
	if s.pluginsRepo == nil || strings.TrimSpace(syncID) == "" {
		return nil, ErrPluginNotFound
	}
	row, err := s.pluginsRepo.FindBySyncID(ctx, strings.TrimSpace(syncID))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrPluginNotFound
	}
	return row, nil
}

// PatchPlugin 更新插件的启停、非密钥配置、放置、工具档位、agent 授权或事件/回调配置。
func (s *Service) PatchPlugin(ctx context.Context, syncID string, patch PluginPatchInput) (*PluginView, error) {
	if patch.Enabled != nil && *patch.Enabled {
		enabled, err := s.enableForAccount(ctx, syncID, patch.ReplaceSyncIDs)
		if err != nil {
			return nil, err
		}
		if enabled != nil {
			patch.Enabled = nil
			if !patch.changesSettings() {
				return s.buildPluginView(ctx, enabled), nil
			}
		}
	}

	s.rowMu.Lock()
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	manifest, _ := row.GetManifest()
	contextChanged := false
	enabling := patch.Enabled != nil && *patch.Enabled && !row.Enabled
	var occupants []*plugin_entity.Plugin
	if enabling {
		conflicts, occs, cerr := s.findClaimConflicts(ctx, row.SyncID, row.Key, manifest.UI)
		if cerr != nil {
			s.rowMu.Unlock()
			return nil, cerr
		}
		if !allConflictsConfirmed(conflicts, patch.ReplaceSyncIDs) {
			s.rowMu.Unlock()
			return nil, &ClaimConflictError{
				Conflicts:     conflicts,
				LocalOverride: isLocalDirectoryOverride(isDirectoryPlugin(row), occs),
			}
		}
		occupants = occs
	}

	if patch.Enabled != nil {
		row.Enabled = *patch.Enabled
		contextChanged = true
		// 启停由用户自己决定之后，因谁停用的就不再成立。
		state, _ := row.GetDeviceState()
		state.HeldBy = nil
		if err := row.SetDeviceState(state); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	}
	if patch.Config != nil {
		if err := row.SetConfig(patch.Config); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	}
	if patch.Placement != nil {
		pl := plugin_entity.Placement{
			Mode:              strings.TrimSpace(patch.Placement.Mode),
			DeviceFingerprint: strings.TrimSpace(patch.Placement.DeviceFingerprint),
		}
		if manifestRequiresDevicePlacement(manifest) && pl.Mode != syncwire.PluginPlacementDevice {
			s.rowMu.Unlock()
			return nil, ErrDevicePlacementRequired
		}
		if err := row.SetPlacement(pl); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	}
	if patch.ToolModes != nil {
		modes := plugin_entity.ToolModesFromWire(patch.ToolModes)
		if err := row.SetToolModes(modes); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	}
	if patch.AutoGrant != nil && *patch.AutoGrant != row.AutoGrant && patch.AgentSyncIDs == nil && patch.ExcludedAgentSyncIDs == nil {
		// 单独切换 auto_grant 开关时按现有全部 agent 折叠或展开列表，保持既有 agent 的可用状态不变。
		existingAgentIDs, err := s.listAllAgentSyncIDs(ctx)
		if err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
		curAgents, _ := row.GetAgentSyncIDs()
		curExcluded, _ := row.GetExcludedAgentSyncIDs()
		nextAgents, nextExcluded := syncwire.TogglePluginAutoGrant(row.AutoGrant, curAgents, curExcluded, *patch.AutoGrant, existingAgentIDs)
		row.AutoGrant = *patch.AutoGrant
		if err := row.SetAgentSyncIDs(nextAgents); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
		if err := row.SetExcludedAgentSyncIDs(nextExcluded); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	} else {
		if patch.AutoGrant != nil {
			row.AutoGrant = *patch.AutoGrant
		}
		if patch.AgentSyncIDs != nil {
			if err := row.SetAgentSyncIDs(dedupeNonEmpty(*patch.AgentSyncIDs)); err != nil {
				s.rowMu.Unlock()
				return nil, err
			}
		}
		if patch.ExcludedAgentSyncIDs != nil {
			if err := row.SetExcludedAgentSyncIDs(dedupeNonEmpty(*patch.ExcludedAgentSyncIDs)); err != nil {
				s.rowMu.Unlock()
				return nil, err
			}
		}
	}
	if patch.Link != nil {
		existingLink, _ := row.GetLink()
		link := linkFromView(patch.Link)
		// 绑定成员只允许经由绑定/解绑流程变更，绝不接受设置表单传回的陈旧或未校验 people 列表。
		if existingLink != nil {
			link.People = slices.Clone(existingLink.People)
		} else {
			link.People = nil
		}
		if err := row.SetLink(link); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
		contextChanged = true
	}

	if err := row.Check(); err != nil {
		s.rowMu.Unlock()
		return nil, pluginrpc.ErrInvalidParams.WithMessage(err.Error())
	}
	var disabledOccupants []*plugin_entity.Plugin
	isDir := isDirectoryPlugin(row)
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		for _, occ := range occupants {
			if isDir && !isDirectoryPlugin(occ) {
				continue
			}
			occ.Enabled = false
			if err := s.pluginsRepo.Update(txCtx, occ); err != nil {
				return err
			}
			disabledOccupants = append(disabledOccupants, occ)
		}
		return s.pluginsRepo.Update(txCtx, row)
	}); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	s.rowMu.Unlock()

	for _, occ := range disabledOccupants {
		if !occ.LocalOnly {
			s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, occ.ID, occ.SyncMeta)
		}
		s.notifyPluginReadyOrChanged(occ.SyncID, false)
	}
	if !row.LocalOnly {
		s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)

	_ = s.ApplyFromRepo(ctx)
	if contextChanged {
		s.notifyPluginReadyOrChanged(row.SyncID, row.Enabled)
	}
	s.emitPluginsChanged()
	return s.buildPluginView(ctx, row), nil
}

// enableForAccount 在插件停用着、又归账号管理时经 server 启用它，返回启用后的行；不归它管时
// 返回 nil，由调用方在本机启用。
func (s *Service) enableForAccount(ctx context.Context, syncID string, replaceSyncIDs []string) (*plugin_entity.Plugin, error) {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil || row.Enabled {
		return nil, err
	}
	accountID, err := s.rowAccount(ctx, row, row.HasUI())
	if err != nil || accountID == 0 {
		return nil, err
	}
	return s.enableOnServer(ctx, accountID, row, replaceSyncIDs)
}

// persistToolModeAlways 把单个工具档位持久化为 allow（「以后都允许」）并同步。
func (s *Service) persistToolModeAlways(ctx context.Context, syncID, tool string) error {
	s.rowMu.Lock()
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	modes, err := row.GetToolModes()
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	if modes == nil {
		modes = plugin_entity.ToolModes{}
	}
	modes[tool] = plugin_entity.ToolModeAllow
	if err := row.SetToolModes(modes); err != nil {
		s.rowMu.Unlock()
		return err
	}
	if err := row.Check(); err != nil {
		s.rowMu.Unlock()
		return err
	}
	if err := s.pluginsRepo.Update(ctx, row); err != nil {
		s.rowMu.Unlock()
		return err
	}
	s.rowMu.Unlock()
	if !row.LocalOnly {
		s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	s.emitPluginsChanged()
	return nil
}

// ListPlugins 返回全部已安装插件的完整视图（包含各设备状态与可用更新）。
func (s *Service) ListPlugins(ctx context.Context) ([]PluginView, error) {
	if s.pluginsRepo == nil {
		return []PluginView{}, nil
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	snap := s.loadDeviceSnapshot(ctx)
	out := make([]PluginView, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, *s.buildPluginViewWithSnapshot(ctx, row, &snap))
	}
	return out, nil
}

// GetPlugin 按 syncID 返回单个插件视图；不存在时返回 nil。
func (s *Service) GetPlugin(ctx context.Context, syncID string) (*PluginView, error) {
	if s.pluginsRepo == nil || strings.TrimSpace(syncID) == "" {
		return nil, nil
	}
	row, err := s.pluginsRepo.FindBySyncID(ctx, strings.TrimSpace(syncID))
	if err != nil || row == nil {
		return nil, err
	}
	return s.buildPluginView(ctx, row), nil
}

type deviceSnapshot struct {
	devices []PluginDeviceOption
	facts   []*device_facts_svc.DeviceFactsView
}

func (s *Service) loadDeviceSnapshot(ctx context.Context) deviceSnapshot {
	selfFP := s.localFingerprint()
	seen := make(map[string]bool)
	out := make([]PluginDeviceOption, 0)

	if selfFP != "" {
		seen[selfFP] = true
		out = append(out, PluginDeviceOption{
			Fingerprint: selfFP,
			Name:        s.localDeviceName(),
			Kind:        "desktop",
			Online:      true,
			IsCurrent:   true,
		})
	}

	pairedUpgrade := make(map[string]bool)
	if s.remoteDevices != nil {
		if paired, err := s.remoteDevices.List(ctx); err == nil {
			for _, d := range paired {
				if d == nil || d.LeftAccount {
					continue
				}
				fp := strings.TrimSpace(string(d.DaemonFingerprint))
				if fp == "" {
					continue
				}
				needsUpgrade := strings.HasPrefix(d.LastError, "protocol_mismatch")
				pairedUpgrade[fp] = needsUpgrade
				if seen[fp] {
					continue
				}
				seen[fp] = true
				out = append(out, PluginDeviceOption{
					Fingerprint:  fp,
					Name:         d.Name,
					Kind:         "agentred",
					Online:       d.Online,
					NeedsUpgrade: needsUpgrade,
				})
			}
		}
	}

	var facts []*device_facts_svc.DeviceFactsView
	if s.deviceFacts != nil {
		if list, err := s.deviceFacts.List(ctx); err == nil {
			facts = list
			for _, v := range facts {
				if v == nil || v.IsSelf {
					continue
				}
				fp := strings.TrimSpace(string(v.Fingerprint))
				if fp == "" || seen[fp] {
					continue
				}
				seen[fp] = true
				out = append(out, PluginDeviceOption{
					Fingerprint:  fp,
					Name:         v.Name,
					Kind:         v.Kind,
					Online:       v.Reachable,
					NeedsUpgrade: pairedUpgrade[fp],
				})
			}
		}
	}

	// 合并账号服务端上报的中继在线态：另一台桌面或未直连配对的账号 agentred 经此获知在线。
	if acctDevs := s.getAccountDevices(ctx); len(acctDevs) > 0 {
		idxByFP := make(map[string]int, len(out))
		for i := range out {
			idxByFP[out[i].Fingerprint] = i
		}
		for _, ad := range acctDevs {
			fp := strings.TrimSpace(string(ad.Fingerprint))
			if fp == "" || ad.IsThisDevice || fp == selfFP {
				continue
			}
			if idx, ok := idxByFP[fp]; ok {
				if ad.Online {
					out[idx].Online = true
				}
				if out[idx].Name == "" && ad.Name != "" {
					out[idx].Name = ad.Name
				}
				if out[idx].Kind == "" && ad.Kind != "" {
					out[idx].Kind = ad.Kind
				}
				continue
			}
			seen[fp] = true
			idxByFP[fp] = len(out)
			out = append(out, PluginDeviceOption{
				Fingerprint:  fp,
				Name:         ad.Name,
				Kind:         ad.Kind,
				Online:       ad.Online,
				NeedsUpgrade: pairedUpgrade[fp],
			})
		}
	}

	return deviceSnapshot{
		devices: out,
		facts:   facts,
	}
}

// ListDevices 列出可用于插件固定放置与密钥分发的全部设备选项（本机在前）。
func (s *Service) ListDevices(ctx context.Context) ([]PluginDeviceOption, error) {
	return s.loadDeviceSnapshot(ctx).devices, nil
}

func (s *Service) listAllAgentSyncIDs(ctx context.Context) ([]string, error) {
	if s.agentsRepo == nil {
		return nil, nil
	}
	agents, err := s.agentsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		if a != nil && a.SyncID != "" {
			out = append(out, a.SyncID)
		}
	}
	return out, nil
}

// ListAgents 列出可授权插件的全部 agent 及各自后端是否支持 MCP 插件工具。
func (s *Service) ListAgents(ctx context.Context) ([]PluginAgentOption, error) {
	if s.agentsRepo == nil {
		return []PluginAgentOption{}, nil
	}
	agents, err := s.agentsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PluginAgentOption, 0, len(agents))
	for _, a := range agents {
		if a == nil || a.SyncID == "" {
			continue
		}
		backendType := ""
		if s.agentBackendType != nil {
			backendType = s.agentBackendType(ctx, a)
		}
		out = append(out, PluginAgentOption{
			SyncID:           a.SyncID,
			Name:             a.Name,
			AvatarColor:      a.AvatarColor,
			AvatarDataUrl:    a.AvatarDataURL,
			IconKey:          a.AvatarIcon,
			BackendSupported: backendSupportsPlugins(backendType),
			BackendName:      backendType,
		})
	}
	return out, nil
}

func backendSupportsPlugins(backendType string) bool {
	bt := engine_profile_entity.BackendType(strings.TrimSpace(backendType))
	if bt == "" {
		// 继承默认引擎（Claude Code / Codex / Pi 等）时按支持处理。
		return true
	}
	if rt := agentruntime.RuntimeFor(bt); rt != nil {
		return rt.Capabilities().Has(capability.CapMCPTools)
	}
	switch bt {
	case engine_profile_entity.TypeClaudeCode,
		engine_profile_entity.TypeCodex,
		engine_profile_entity.TypePiAgent,
		engine_profile_entity.TypeACP:
		return true
	default:
		return false
	}
}

func (s *Service) buildPluginView(ctx context.Context, row *plugin_entity.Plugin) *PluginView {
	return s.buildPluginViewWithSnapshot(ctx, row, nil)
}

func (s *Service) buildPluginViewWithSnapshot(ctx context.Context, row *plugin_entity.Plugin, snap *deviceSnapshot) *PluginView {
	src, _ := row.GetSource()
	manifest, _ := row.GetManifest()
	cfg, _ := row.GetConfig()
	if cfg == nil {
		cfg = map[string]string{}
	}
	placement, _ := row.GetPlacement()
	modes, _ := row.GetToolModes()
	toolModes := modes.ToWire()
	if toolModes == nil {
		toolModes = map[string]string{}
	}
	agents, _ := row.GetAgentSyncIDs()
	if agents == nil {
		agents = []string{}
	}
	excluded, _ := row.GetExcludedAgentSyncIDs()
	if excluded == nil {
		excluded = []string{}
	}
	link, _ := row.GetLink()

	s.updatesMu.RLock()
	upd := s.updates[row.SyncID]
	s.updatesMu.RUnlock()
	var updateView *PluginUpdateAvailableView
	if upd != nil {
		updateView = &PluginUpdateAvailableView{
			Version:      upd.version,
			Commit:       upd.commit,
			ConfirmToken: upd.confirmToken,
			Changes:      slices.Clone(upd.changes),
		}
	}

	state, _ := row.GetDeviceState()
	var deviceOnlyReason string
	if state.RefusedReason != "" && s.accountSync != nil {
		// 原因说的是那个账号的 server；退出登录或换了账号之后不再适用。
		if id, err := s.accountSync.CurrentAccount(ctx); err == nil && id == state.RefusedBy {
			deviceOnlyReason = state.RefusedReason
		}
	}
	var heldBy []string
	if !row.Enabled {
		heldBy = state.HeldBy
	}

	return &PluginView{
		SyncID:           row.SyncID,
		Key:              row.Key,
		Name:             row.Name,
		Version:          row.Version,
		Description:      row.Description,
		Icon:             row.Icon,
		Enabled:          row.Enabled,
		LocalOnly:        row.LocalOnly,
		DeviceOnlyReason: deviceOnlyReason,
		HeldBy:           heldBy,
		Source: PluginOriginView{
			Type:         src.Type,
			URL:          src.URL,
			Ref:          src.Ref,
			Commit:       src.Commit,
			Path:         src.Path,
			Archive:      src.Archive,
			SHA256:       src.SHA256,
			SourceSyncID: src.SourceSyncID,
			LocalOnly:    row.LocalOnly,
			Official:     src.SourceSyncID == OfficialSourceSyncID || isOfficialURL(src.URL, s.officialSourceURL),
		},
		Manifest:             manifestToView(manifest),
		Config:               cfg,
		Placement:            PluginPlacementView{Mode: placement.Mode, DeviceFingerprint: placement.DeviceFingerprint},
		ToolModes:            toolModes,
		AgentSyncIDs:         agents,
		AutoGrant:            row.AutoGrant,
		ExcludedAgentSyncIDs: excluded,
		Link:                 linkToView(link),
		Devices:              s.buildPluginDevicesViewWithSnapshot(ctx, row, snap),
		UpdateAvailable:      updateView,
		UpdatedAt:            row.Updatetime,
	}
}

func (s *Service) buildPluginDevicesViewWithSnapshot(ctx context.Context, row *plugin_entity.Plugin, snap *deviceSnapshot) []PluginDeviceStateView {
	manifest, _ := row.GetManifest()
	if isUIOnlyManifest(manifest) {
		return []PluginDeviceStateView{}
	}
	selfFP := s.localFingerprint()
	selfName := s.localDeviceName()
	out := make([]PluginDeviceStateView, 0)

	// 本机状态：后台下载中/失败优先于宿主状态；其余直接取自 pluginhost.Host。
	var localState PluginDeviceStateView
	if fs := s.getFetchState(row.SyncID); fs != nil {
		if fs.status == fetchStatusFailed {
			stKind := string(pluginhost.StateFailed)
			if fs.reasonCode == ReasonPluginMissingRuntime {
				stKind = string(pluginhost.StateMissingRuntime)
			}
			localState = PluginDeviceStateView{
				Fingerprint:    selfFP,
				Name:           selfName,
				Kind:           "desktop",
				Online:         true,
				State:          stKind,
				Reason:         fs.reason,
				ReasonCode:     fs.reasonCode,
				MissingCommand: fs.missingCmd,
				SecretsSet:     filterNonOAuthSecretKeys(s.secretStore.Keys(row.SyncID)),
				Version:        row.Version,
			}
		} else {
			localState = PluginDeviceStateView{
				Fingerprint: selfFP,
				Name:        selfName,
				Kind:        "desktop",
				Online:      true,
				State:       string(pluginhost.StateStopped),
				Reason:      "starting",
				ReasonCode:  ReasonPluginStarting,
				SecretsSet:  filterNonOAuthSecretKeys(s.secretStore.Keys(row.SyncID)),
				Version:     row.Version,
			}
		}
	} else if s.host != nil {
		st := s.host.Status(row.SyncID)
		if st.SyncID != "" {
			localState = statusToDeviceView(selfFP, selfName, "desktop", true, st)
			if uf := s.getUpdateFailureState(row.SyncID); uf != nil && localState.State == string(pluginhost.StateReady) {
				localState.Reason = uf.reason
				localState.ReasonCode = uf.reasonCode
				localState.MissingCommand = uf.missingCmd
			}
		}
	}
	if localState.State == "" {
		state := string(pluginhost.StateStopped)
		reasonCode, _ := ReasonCodeForStatus(state, "", true)
		localState = PluginDeviceStateView{
			Fingerprint: selfFP,
			Name:        selfName,
			Kind:        "desktop",
			Online:      true,
			State:       state,
			ReasonCode:  reasonCode,
			SecretsSet:  filterNonOAuthSecretKeys(s.secretStore.Keys(row.SyncID)),
			Version:     row.Version,
		}
	}
	out = append(out, localState)

	if row.LocalOnly {
		return out
	}

	// 其余设备状态取自单次请求共享的设备快照（device_facts_svc 与 remote_device_svc）。
	var resolved deviceSnapshot
	if snap != nil {
		resolved = *snap
	} else {
		resolved = s.loadDeviceSnapshot(ctx)
	}
	devices := resolved.devices
	factsByFP := make(map[string]syncwire.DevicePlugin)
	for _, v := range resolved.facts {
		if v == nil || v.IsSelf || v.Facts == nil {
			continue
		}
		for _, dp := range v.Facts.Plugins {
			if dp.SyncID == row.SyncID {
				factsByFP[string(v.Fingerprint)] = dp
				break
			}
		}
	}

	for _, dev := range devices {
		if dev.IsCurrent || dev.Fingerprint == selfFP {
			continue
		}
		dp, hasFact := factsByFP[dev.Fingerprint]
		if !dev.Online {
			reasonCode, _ := ReasonCodeForStatus("offline", "", false)
			dv := PluginDeviceStateView{
				Fingerprint:  dev.Fingerprint,
				Name:         dev.Name,
				Kind:         dev.Kind,
				Online:       false,
				State:        "offline",
				ReasonCode:   reasonCode,
				NeedsUpgrade: dev.NeedsUpgrade,
			}
			if hasFact {
				dv.SecretsSet = slices.Clone(dp.SecretsSet)
				dv.Account = dp.Account
				dv.Version = dp.Version
				dv.Tools = syncToolsToView(dp.Tools)
			}
			out = append(out, dv)
			continue
		}
		if hasFact {
			rc, missingCmd := ReasonCodeForStatus(dp.State, dp.Reason, true)
			out = append(out, PluginDeviceStateView{
				Fingerprint:    dev.Fingerprint,
				Name:           dev.Name,
				Kind:           dev.Kind,
				Online:         true,
				State:          dp.State,
				Reason:         dp.Reason,
				ReasonCode:     rc,
				MissingConfig:  slices.Clone(dp.MissingConfig),
				MissingCommand: missingCmd,
				SecretsSet:     slices.Clone(dp.SecretsSet),
				Account:        dp.Account,
				Version:        dp.Version,
				Tools:          syncToolsToView(dp.Tools),
				NeedsUpgrade:   dev.NeedsUpgrade,
			})
		} else {
			rc, _ := ReasonCodeForStatus(string(pluginhost.StateStopped), "", true)
			out = append(out, PluginDeviceStateView{
				Fingerprint:  dev.Fingerprint,
				Name:         dev.Name,
				Kind:         dev.Kind,
				Online:       true,
				State:        string(pluginhost.StateStopped),
				ReasonCode:   rc,
				NeedsUpgrade: dev.NeedsUpgrade,
			})
		}
	}

	return out
}

func statusToDeviceView(fp, name, kind string, online bool, st pluginhost.Status) PluginDeviceStateView {
	rc, missingCmd := ReasonCodeForStatus(string(st.State), st.Reason, online)
	tools := make([]PluginToolView, 0, len(st.Tools))
	for _, tl := range st.Tools {
		tools = append(tools, PluginToolView{
			Name:        tl.Name,
			Title:       tl.Title,
			Description: tl.Description,
			ReadOnly:    tl.ReadOnly,
			Hidden:      tl.Hidden,
			HoldOpen:    tl.HoldOpen,
		})
	}
	return PluginDeviceStateView{
		Fingerprint:    fp,
		Name:           name,
		Kind:           kind,
		Online:         online,
		State:          string(st.State),
		Reason:         st.Reason,
		ReasonCode:     rc,
		MissingConfig:  slices.Clone(st.MissingConfig),
		MissingCommand: missingCmd,
		SecretsSet:     slices.Clone(st.SecretsSet),
		Account:        st.Account,
		Version:        st.Version,
		Tools:          tools,
	}
}

func syncToolsToView(in []syncwire.DevicePluginTool) []PluginToolView {
	if len(in) == 0 {
		return nil
	}
	out := make([]PluginToolView, len(in))
	for i, tl := range in {
		out[i] = PluginToolView{
			Name:        tl.Name,
			Title:       tl.Title,
			Description: tl.Description,
			ReadOnly:    tl.ReadOnly,
			Hidden:      tl.Hidden,
			HoldOpen:    tl.HoldOpen,
		}
	}
	return out
}

func manifestToView(m syncwire.PluginManifest) PluginManifestView {
	cfg := make([]PluginConfigFieldSpec, 0, len(m.Config))
	for _, item := range m.Config {
		f := PluginConfigFieldSpec{
			Key:         item.Key,
			Title:       item.Title,
			Description: item.Description,
			Type:        item.Type,
			Options:     slices.Clone(item.Options),
			Secret:      item.Secret,
			Required:    item.Required,
			Default:     item.Default,
		}
		if item.Header != nil {
			f.Header = &PluginConfigHeaderSpec{Name: item.Header.Name, Prefix: item.Header.Prefix}
		}
		cfg = append(cfg, f)
	}
	servers := make([]PluginServerSummary, 0, len(m.Servers))
	hasHTTP := false
	for _, srv := range m.Servers {
		if srv.Type == "http" {
			hasHTTP = true
		}
		servers = append(servers, PluginServerSummary{
			Name:    srv.Name,
			Type:    srv.Type,
			Command: srv.Command,
			Args:    slices.Clone(srv.Args),
			URL:     srv.URL,
		})
	}
	return PluginManifestView{
		DisplayName: m.DisplayName,
		Publisher:   m.Publisher,
		Categories:  slices.Clone(m.Categories),
		Placement:   m.Placement,
		Permissions: slices.Clone(m.Permissions),
		Domains:     slices.Clone(m.Domains),
		Config:      cfg,
		Events:      slices.Clone(m.Events),
		EventBody:   m.EventBody,
		Callbacks:   slices.Clone(m.Callbacks),
		Servers:     servers,
		Skills:      slices.Clone(m.Skills),
		OAuth:       hasHTTP,
		Homepage:    m.Homepage,
		UI:          manifestUIToView(m.UI),
	}
}

func linkToView(link *plugin_entity.Link) *PluginLinkView {
	if link == nil {
		return nil
	}
	events := make(map[string]bool, len(link.Events))
	for k, v := range link.Events {
		events[k] = v
	}
	people := make([]PluginBoundPersonView, 0, len(link.People))
	for _, p := range link.People {
		people = append(people, PluginBoundPersonView{
			ExternalID: p.ExternalID,
			Name:       p.Name,
			BoundAt:    p.BoundAt,
		})
	}
	createAgents := slices.Clone(link.CreateAgentSyncIDs)
	if createAgents == nil {
		createAgents = []string{}
	}
	return &PluginLinkView{
		Events:             events,
		IncludeBody:        link.IncludeBody,
		Can:                PluginLinkCapabilitiesView{Reply: link.Can.Reply, Approve: link.Can.Approve, Create: link.Can.Create},
		CreateAgentSyncIDs: createAgents,
		DefaultAgentSyncID: link.DefaultAgentSyncID,
		People:             people,
	}
}

func linkFromView(v *PluginLinkView) *plugin_entity.Link {
	if v == nil {
		return nil
	}
	events := make(map[string]bool, len(v.Events))
	for k, on := range v.Events {
		events[k] = on
	}
	people := make([]plugin_entity.BoundPerson, 0, len(v.People))
	for _, p := range v.People {
		people = append(people, plugin_entity.BoundPerson{
			ExternalID: p.ExternalID,
			Name:       p.Name,
			BoundAt:    p.BoundAt,
		})
	}
	return &plugin_entity.Link{
		Events:             events,
		IncludeBody:        v.IncludeBody,
		Can:                plugin_entity.LinkCapabilities{Reply: v.Can.Reply, Approve: v.Can.Approve, Create: v.Can.Create},
		CreateAgentSyncIDs: dedupeNonEmpty(v.CreateAgentSyncIDs),
		DefaultAgentSyncID: strings.TrimSpace(v.DefaultAgentSyncID),
		People:             people,
	}
}

func dedupeNonEmpty(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
