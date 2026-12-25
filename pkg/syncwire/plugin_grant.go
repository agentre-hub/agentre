package syncwire

import "slices"

// IsPluginGrantedToAgent 是桌面端、agentred 与 server 共用的唯一插件授权判断：
//   - agentSyncID 为空时始终返回 false；
//   - autoGrant=true 时除 excludedAgentSyncIDs 外全部可用；
//   - autoGrant=false 时仅 agentSyncIDs 中列出的 agent 可用。
func IsPluginGrantedToAgent(autoGrant bool, agentSyncIDs, excludedAgentSyncIDs []string, agentSyncID string) bool {
	if agentSyncID == "" {
		return false
	}
	if autoGrant {
		return !slices.Contains(excludedAgentSyncIDs, agentSyncID)
	}
	return slices.Contains(agentSyncIDs, agentSyncID)
}

// TogglePluginAutoGrant 计算切换 auto_grant 开关后的 (agentSyncIDs, excludedAgentSyncIDs)，
// 保证 existingAgentSyncIDs 里每个现有 agent 的可用状态保持不变：
//   - 关 → 开：把当前未授权的现有 agent 写入排除列表，清空显式授权列表；
//   - 开 → 关：把当前可用的现有 agent 落入显式授权列表，清空排除列表；
//   - 开关未变：返回现有两份列表的独立拷贝。
func TogglePluginAutoGrant(
	currentAutoGrant bool,
	currentAgentSyncIDs []string,
	currentExcludedAgentSyncIDs []string,
	nextAutoGrant bool,
	existingAgentSyncIDs []string,
) (nextAgentSyncIDs, nextExcludedAgentSyncIDs []string) {
	if currentAutoGrant == nextAutoGrant {
		return nonNilClone(currentAgentSyncIDs), nonNilClone(currentExcludedAgentSyncIDs)
	}
	unique := dedupeNonEmptyStrings(existingAgentSyncIDs)
	if nextAutoGrant {
		excluded := make([]string, 0, len(unique))
		for _, id := range unique {
			if !IsPluginGrantedToAgent(currentAutoGrant, currentAgentSyncIDs, currentExcludedAgentSyncIDs, id) {
				excluded = append(excluded, id)
			}
		}
		return []string{}, excluded
	}
	allowed := make([]string, 0, len(unique))
	for _, id := range unique {
		if IsPluginGrantedToAgent(currentAutoGrant, currentAgentSyncIDs, currentExcludedAgentSyncIDs, id) {
			allowed = append(allowed, id)
		}
	}
	return allowed, []string{}
}

func nonNilClone(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}

func dedupeNonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
