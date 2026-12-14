package data_svc

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"
)

// ApplyImport 按 actions 写入,整批事务。
func (s *dataSvc) ApplyImport(ctx context.Context, req *ApplyImportRequest) (*ApplyImportResult, error) {
	var b BundleV1
	if err := json.Unmarshal(req.Raw, &b); err != nil {
		return nil, i18n.NewError(ctx, code.DataBundleFormatInvalid)
	}
	if b.Format != BundleFormat {
		return nil, i18n.NewError(ctx, code.DataBundleFormatInvalid)
	}
	if b.Version != BundleVersion {
		return nil, i18n.NewError(ctx, code.DataBundleVersionUnsupported)
	}

	// 重跑 PreviewImport:它校验范围与文件形状(此时还没有写入),并给出 items + 默认 action,
	// 然后用 req.Actions 覆盖
	preview, err := s.PreviewImport(ctx, req.Raw)
	if err != nil {
		return nil, err
	}
	actions := mergeActions(preview.Items, req.Actions, req.FallbackStrategy)

	counts := map[string]int{"created": 0, "overwrote": 0, "skipped": 0, "duplicated": 0}
	km := newKeyMap()

	err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)

		if err := applyProviders(txCtx, b, actions, km, counts, s.now()); err != nil {
			return err
		}
		if err := applyRemoteDevices(txCtx, b, actions, counts, s.now()); err != nil {
			return err
		}
		if err := applyEngineProfiles(txCtx, b, actions, km, counts, s.now()); err != nil {
			return err
		}
		if err := applyDepartments(txCtx, b, actions, km, counts, s.now()); err != nil {
			return err
		}
		if err := applyAgents(txCtx, b, actions, km, counts, s.now()); err != nil {
			return err
		}
		if err := backfillOrg(txCtx, b, km, s.now()); err != nil {
			return err
		}
		return applyDevicePrefs(txCtx, b, actions, counts, s.now())
	})
	if err != nil {
		logger.Ctx(ctx).Error("data_svc.ApplyImport: txn rollback", zap.Error(err))
		return nil, err
	}
	logger.Ctx(ctx).Info("data_svc.ApplyImport: committed", zap.Any("counts", counts))
	return &ApplyImportResult{Counts: counts}, nil
}

// mergeActions 把 PreviewImport 的 default action 与用户传入的 req.Actions 合并。
// fallback 用于用户没显式指定的冲突项。
func mergeActions(items []ImportItem, override map[string]ItemAction, fallback ItemAction) map[string]ItemAction {
	out := make(map[string]ItemAction, len(items))
	for _, it := range items {
		key := it.Scope + ":" + it.SourceKey
		if a, ok := override[key]; ok && a != "" {
			out[key] = a
		} else if it.Conflict && fallback != "" {
			out[key] = fallback
		} else {
			out[key] = it.DefaultAction
		}
		// dangling 强制 skip
		if it.Dangling {
			out[key] = ActionSkip
		}
	}
	return out
}

func actionKey(scope, source string) string { return scope + ":" + source }

func applyProviders(ctx context.Context, b BundleV1, actions map[string]ItemAction, km *keyMap, counts map[string]int, now int64) error {
	existing, err := llm_provider_repo.LLMProvider().List(ctx)
	if err != nil {
		return err
	}
	byKey := map[string]*llm_provider_entity.LLMProvider{}
	for _, p := range existing {
		byKey[p.ProviderKey] = p
	}

	for _, p := range b.Items.LLMProviders {
		act := actions[actionKey(string(ScopeLLMProviders), p.ProviderKey)]
		local := byKey[p.ProviderKey]

		switch act {
		case ActionSkip:
			counts["skipped"]++
			if local != nil {
				km.providers[p.ProviderKey] = local.ID
			}
		case ActionOverwrite:
			if local == nil {
				return i18n.NewError(ctx, code.DataImportInvalidAction)
			}
			assignProviderFields(local, p, now)
			if err := llm_provider_repo.LLMProvider().Update(ctx, local); err != nil {
				return err
			}
			if err := upsertProviderModels(ctx, local.ID, p.Models, now); err != nil {
				return err
			}
			if err := applyProviderReach(ctx, local.ID, p); err != nil {
				return err
			}
			km.providers[p.ProviderKey] = local.ID
			counts["overwrote"]++
		case ActionDuplicate:
			row := newProviderEntity(p, now)
			row.ProviderKey = uuid.NewString()
			row.Name = uniqueName(p.Name, func(n string) bool {
				for _, e := range existing {
					if e.Name == n {
						return true
					}
				}
				return false
			})
			// 本地已有同 key 模型(unique index),duplicate 必须重 mint 新 ModelKey,
			// 默认模型 key 一并重映射到新 key。
			models, defaultKey := modelEntitiesFromBundle(p, true)
			if err := llm_provider_repo.LLMProvider().CreateWithModels(ctx, row, models, defaultKey); err != nil {
				return err
			}
			if err := applyProviderReach(ctx, row.ID, p); err != nil {
				return err
			}
			km.providers[p.ProviderKey] = row.ID
			counts["duplicated"]++
		case ActionCreate:
			if local != nil {
				return i18n.NewError(ctx, code.DataImportInvalidAction)
			}
			row := newProviderEntity(p, now)
			models, defaultKey := modelEntitiesFromBundle(p, false)
			if err := llm_provider_repo.LLMProvider().CreateWithModels(ctx, row, models, defaultKey); err != nil {
				return err
			}
			if err := applyProviderReach(ctx, row.ID, p); err != nil {
				return err
			}
			km.providers[p.ProviderKey] = row.ID
			counts["created"]++
		default:
			return i18n.NewError(ctx, code.DataImportInvalidAction)
		}
	}
	return nil
}

func newProviderEntity(p BundleLLMProvider, now int64) *llm_provider_entity.LLMProvider {
	return &llm_provider_entity.LLMProvider{
		ProviderKey:     p.ProviderKey,
		Type:            p.Type,
		Name:            p.Name,
		BaseURL:         p.BaseURL,
		APIKey:          p.APIKey,
		Enabled:         boolToEnabled(p.Enabled),
		DefaultModelKey: p.DefaultModelKey,
		Status:          consts.ACTIVE,
		Createtime:      now,
		Updatetime:      now,
	}
}

// assignProviderFields 覆盖已有 Provider 的连接配置 + enabled + 默认模型 key。
// APIKey 留空沿用本地已保存的 key(与创建 / 更新请求同一约定)。Status 不覆盖。
func assignProviderFields(local *llm_provider_entity.LLMProvider, p BundleLLMProvider, now int64) {
	local.Type = p.Type
	local.Name = p.Name
	local.BaseURL = p.BaseURL
	local.Enabled = boolToEnabled(p.Enabled)
	local.DefaultModelKey = p.DefaultModelKey
	if p.APIKey != "" {
		local.APIKey = p.APIKey
	}
	local.Updatetime = now
}

// upsertProviderModels 覆盖一个已有 Provider 时同步其子模型:bundle 里的模型按稳定
// ModelKey 做 upsert——本地已有则更新可编辑字段(token 元数据 / ModelID / enabled),缺失则
// 新建并挂到该 Provider。本地多出的模型保留不删(它们可能正被引用)。
func upsertProviderModels(ctx context.Context, providerID int64, models []BundleLLMProviderModel, now int64) error {
	for _, m := range models {
		row, err := llm_provider_repo.LLMProvider().FindModelByKey(ctx, m.ModelKey)
		if err != nil {
			return err
		}
		if row == nil {
			if err := llm_provider_repo.LLMProvider().CreateModel(ctx, &llm_provider_model_entity.LLMProviderModel{
				ProviderID:    providerID,
				ModelKey:      m.ModelKey,
				ModelID:       m.ModelID,
				Name:          m.Name,
				ContextWindow: m.ContextWindow,
				MaxOutput:     m.MaxOutput,
				TextOnly:      m.TextOnly,
				Enabled:       boolToEnabled(m.Enabled),
				Status:        consts.ACTIVE,
				Createtime:    now,
				Updatetime:    now,
			}); err != nil {
				return err
			}
			continue
		}
		if row.ProviderID != providerID {
			// 这个 model_key 已属于另一个 Provider(全局唯一),不跨供应商改写。
			continue
		}
		row.ModelID = m.ModelID
		row.Name = m.Name
		row.ContextWindow = m.ContextWindow
		row.MaxOutput = m.MaxOutput
		row.TextOnly = m.TextOnly
		row.Enabled = boolToEnabled(m.Enabled)
		row.Updatetime = now
		if err := llm_provider_repo.LLMProvider().UpdateModel(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// modelEntitiesFromBundle 把 bundle 的 Models 转成实体列表。
// mintNewKeys=true 时给每个模型重新 mint 稳定 ModelKey(duplicate 场景:本地已有同
// key 模型,唯一索引不允许复用),并把 defaultModelKey 重映射到对应新 key。
func modelEntitiesFromBundle(p BundleLLMProvider, mintNewKeys bool) ([]*llm_provider_model_entity.LLMProviderModel, string) {
	models := make([]*llm_provider_model_entity.LLMProviderModel, 0, len(p.Models))
	keyRemap := map[string]string{}
	for _, m := range p.Models {
		key := m.ModelKey
		if mintNewKeys {
			key = uuid.NewString()
			keyRemap[m.ModelKey] = key
		}
		models = append(models, &llm_provider_model_entity.LLMProviderModel{
			ModelKey:      key,
			ModelID:       m.ModelID,
			Name:          m.Name,
			ContextWindow: m.ContextWindow,
			MaxOutput:     m.MaxOutput,
			TextOnly:      m.TextOnly,
			Enabled:       boolToEnabled(m.Enabled),
			Status:        consts.ACTIVE,
		})
	}
	defaultKey := p.DefaultModelKey
	if mintNewKeys && defaultKey != "" {
		if k, ok := keyRemap[defaultKey]; ok {
			defaultKey = k
		}
	}
	return models, defaultKey
}

func boolToEnabled(b bool) int {
	if b {
		return llm_provider_entity.EnabledOn
	}
	return llm_provider_entity.EnabledOff
}

func applyRemoteDevices(ctx context.Context, b BundleV1, actions map[string]ItemAction, counts map[string]int, now int64) error {
	existing, err := remote_device_repo.PairedAgentred().List(ctx)
	if err != nil {
		return err
	}
	byKey := map[string]*paired_agentred_entity.PairedAgentred{}
	for _, d := range existing {
		byKey[d.InstanceUUID] = d
	}

	for _, d := range b.Items.RemoteDevices {
		act := actions[actionKey(string(ScopeRemoteDevices), d.InstanceUUID)]
		local := byKey[d.InstanceUUID]

		switch act {
		case ActionSkip:
			counts["skipped"]++
		case ActionOverwrite:
			if local == nil {
				return i18n.NewError(ctx, code.DataImportInvalidAction)
			}
			local.Name = d.Name
			local.URL = d.URL
			local.DaemonFingerprint = d.DaemonFingerprint
			local.TLSMode = d.TLSMode
			if d.TLSCertPEM != "" {
				local.TLSCertPEM = d.TLSCertPEM
			}
			local.Updatetime = now
			if err := updateRemoteDevice(ctx, local); err != nil {
				return err
			}
			counts["overwrote"]++
		case ActionDuplicate:
			row := newDeviceEntity(d, now)
			row.InstanceUUID = uuid.NewString()
			row.Name = uniqueName(d.Name, func(n string) bool {
				for _, e := range existing {
					if e.Name == n {
						return true
					}
				}
				return false
			})
			if err := remote_device_repo.PairedAgentred().Create(ctx, row); err != nil {
				return err
			}
			counts["duplicated"]++
		case ActionCreate:
			if local != nil {
				return i18n.NewError(ctx, code.DataImportInvalidAction)
			}
			row := newDeviceEntity(d, now)
			if err := remote_device_repo.PairedAgentred().Create(ctx, row); err != nil {
				return err
			}
			counts["created"]++
		default:
			return i18n.NewError(ctx, code.DataImportInvalidAction)
		}
	}
	return nil
}

func newDeviceEntity(d BundleRemoteDevice, now int64) *paired_agentred_entity.PairedAgentred {
	return &paired_agentred_entity.PairedAgentred{
		InstanceUUID:      d.InstanceUUID,
		Name:              d.Name,
		URL:               d.URL,
		DaemonFingerprint: d.DaemonFingerprint,
		TLSMode:           d.TLSMode,
		TLSCertPEM:        d.TLSCertPEM,
		PairedAt:          d.PairedAt,
		LastSeenAt:        0,
		LastError:         "",
		Status:            consts.ACTIVE,
		Createtime:        now,
		Updatetime:        now,
	}
}

// updateRemoteDevice — repo 没有通用 Update,组合 UpdateTLS + UpdateEndpoint + Rename。
func updateRemoteDevice(ctx context.Context, d *paired_agentred_entity.PairedAgentred) error {
	if err := remote_device_repo.PairedAgentred().UpdateTLS(ctx, d.ID, d.TLSMode, d.TLSCertPEM); err != nil {
		return err
	}
	if err := remote_device_repo.PairedAgentred().UpdateEndpoint(ctx, d.ID, d.URL, d.DaemonFingerprint); err != nil {
		return err
	}
	return remote_device_repo.PairedAgentred().Rename(ctx, d.ID, d.Name)
}

// uniqueName 给同名记录加 (copy) / (copy 2) 后缀直到不冲突。
func uniqueName(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	candidate := base + " (copy)"
	for i := 2; taken(candidate); i++ {
		candidate = base + " (copy " + strconv.Itoa(i) + ")"
	}
	return candidate
}

// applyDepartments 第一遍:按 parentKey 拓扑排序(根优先),lead_agent_id=0,留待 backfillOrg。
func applyDepartments(ctx context.Context, b BundleV1, actions map[string]ItemAction, km *keyMap, counts map[string]int, now int64) error {
	pending := append([]BundleDepartment(nil), b.Items.Departments...)
	resolved := map[string]bool{} // exportKey → 已处理
	for len(pending) > 0 {
		progress := false
		next := pending[:0]
		for _, d := range pending {
			if d.ParentKey != "" && !resolved[d.ParentKey] {
				next = append(next, d)
				continue
			}
			if err := applyOneDepartment(ctx, d, actions, km, counts, now); err != nil {
				return err
			}
			resolved[d.ExportKey] = true
			progress = true
		}
		pending = next
		if !progress {
			// 引用环或孤儿,跳过剩余
			break
		}
	}
	return nil
}

// applyOneDepartment 创建/跳过/覆盖一条部门记录。LeadAgentID 留待 backfillOrg 填写。
func applyOneDepartment(ctx context.Context, d BundleDepartment, actions map[string]ItemAction, km *keyMap, counts map[string]int, now int64) error {
	parentID := int64(0)
	if d.ParentKey != "" {
		parentID = km.depts[d.ParentKey]
	}

	existing, err := department_repo.Department().FindByName(ctx, d.Name, parentID)
	if err != nil {
		return err
	}

	act := actions[actionKey(string(ScopeOrganization), d.ExportKey)]
	switch act {
	case ActionSkip:
		counts["skipped"]++
		if existing != nil {
			km.depts[d.ExportKey] = existing.ID
		}
	case ActionOverwrite:
		if existing == nil {
			return i18n.NewError(ctx, code.DataImportInvalidAction)
		}
		existing.Name = d.Name
		existing.Description = d.Description
		existing.Icon = d.Icon
		existing.AccentColor = d.AccentColor
		existing.SortOrder = d.SortOrder
		existing.ParentID = parentID
		existing.Updatetime = now
		// LeadAgentID 留待 backfill 阶段
		if err := department_repo.Department().Update(ctx, existing); err != nil {
			return err
		}
		if err := applyDepartmentEngine(ctx, existing.ID, d, km); err != nil {
			return err
		}
		km.depts[d.ExportKey] = existing.ID
		counts["overwrote"]++
	case ActionDuplicate:
		row := &department_entity.Department{
			Name:        d.Name,
			Description: d.Description,
			Icon:        d.Icon,
			AccentColor: d.AccentColor,
			ParentID:    parentID,
			SortOrder:   d.SortOrder,
			Status:      consts.ACTIVE,
			Createtime:  now,
			Updatetime:  now,
		}
		if existing != nil {
			row.Name = uniqueName(d.Name, func(n string) bool {
				ex, _ := department_repo.Department().FindByName(ctx, n, parentID)
				return ex != nil
			})
		}
		if err := department_repo.Department().Create(ctx, row); err != nil {
			return err
		}
		if err := applyDepartmentEngine(ctx, row.ID, d, km); err != nil {
			return err
		}
		km.depts[d.ExportKey] = row.ID
		counts["duplicated"]++
	case ActionCreate:
		if existing != nil {
			// V1: preview can't detect dept conflict when parent resolves at apply-time.
			// Treat create-with-existing as skip; keymap still wires to existing.
			km.depts[d.ExportKey] = existing.ID
			counts["skipped"]++
			return nil
		}
		row := &department_entity.Department{
			Name:        d.Name,
			Description: d.Description,
			Icon:        d.Icon,
			AccentColor: d.AccentColor,
			ParentID:    parentID,
			SortOrder:   d.SortOrder,
			Status:      consts.ACTIVE,
			Createtime:  now,
			Updatetime:  now,
		}
		if err := department_repo.Department().Create(ctx, row); err != nil {
			return err
		}
		if err := applyDepartmentEngine(ctx, row.ID, d, km); err != nil {
			return err
		}
		km.depts[d.ExportKey] = row.ID
		counts["created"]++
	default:
		return i18n.NewError(ctx, code.DataImportInvalidAction)
	}
	return nil
}

// applyAgents 第一遍:创建/匹配 agent,parent_agent_id=0,department / 引擎配置用 keymap 解析。
func applyAgents(ctx context.Context, b BundleV1, actions map[string]ItemAction, km *keyMap, counts map[string]int, now int64) error {
	for _, a := range b.Items.Agents {
		deptID := int64(0)
		if a.DepartmentKey != "" {
			deptID = km.depts[a.DepartmentKey]
		}
		// 找 (deptID, name) 匹配
		list, err := agent_repo.Agent().ListByDepartment(ctx, deptID)
		if err != nil {
			return err
		}
		var existing *agent_entity.Agent
		for _, row := range list {
			if row.Name == a.Name {
				existing = row
				break
			}
		}

		act := actions[actionKey(string(ScopeOrganization), a.ExportKey)]
		// written 是这一轮真正写过的 Agent 行（跳过的没有）：执行设置在它落库之后经窄写口补上。
		var written *agent_entity.Agent
		switch act {
		case ActionSkip:
			counts["skipped"]++
			if existing != nil {
				km.agents[a.ExportKey] = existing.ID
			}
		case ActionOverwrite:
			if existing == nil {
				return i18n.NewError(ctx, code.DataImportInvalidAction)
			}
			existing.Name = a.Name
			existing.Description = a.Description
			existing.AvatarColor = a.AvatarColor
			existing.AvatarIcon = a.AvatarIcon
			existing.AvatarDataURL = a.AvatarDataURL
			existing.SystemBadge = a.SystemBadge
			existing.DepartmentID = deptID
			existing.SortOrder = a.SortOrder
			existing.PromptJSON = a.PromptJSON
			existing.Updatetime = now
			// ParentAgentID 留待 backfill；执行设置在下面经窄写口补上。
			if err := agent_repo.Agent().UpdateRow(ctx, existing); err != nil {
				return err
			}
			km.agents[a.ExportKey] = existing.ID
			counts["overwrote"]++
			written = existing
		case ActionDuplicate:
			row := &agent_entity.Agent{
				Name:          a.Name,
				Description:   a.Description,
				AvatarColor:   a.AvatarColor,
				AvatarIcon:    a.AvatarIcon,
				AvatarDataURL: a.AvatarDataURL,
				SystemBadge:   a.SystemBadge,
				DepartmentID:  deptID,
				SortOrder:     a.SortOrder,
				PromptJSON:    a.PromptJSON,
				Status:        consts.ACTIVE,
				MemoryEnabled: true,
				Createtime:    now,
				Updatetime:    now,
			}
			if existing != nil {
				row.Name = uniqueName(a.Name, func(n string) bool {
					for _, e := range list {
						if e.Name == n {
							return true
						}
					}
					return false
				})
			}
			if err := agent_repo.Agent().Create(ctx, row); err != nil {
				return err
			}
			km.agents[a.ExportKey] = row.ID
			counts["duplicated"]++
			written = row
		case ActionCreate:
			if existing != nil {
				// V1: preview can't detect agent conflict because dept resolution requires apply-time keymap.
				// Treat create-with-existing as skip; keymap still wires to existing.
				km.agents[a.ExportKey] = existing.ID
				counts["skipped"]++
				continue
			}
			row := &agent_entity.Agent{
				Name:          a.Name,
				Description:   a.Description,
				AvatarColor:   a.AvatarColor,
				AvatarIcon:    a.AvatarIcon,
				AvatarDataURL: a.AvatarDataURL,
				SystemBadge:   a.SystemBadge,
				DepartmentID:  deptID,
				SortOrder:     a.SortOrder,
				PromptJSON:    a.PromptJSON,
				Status:        consts.ACTIVE,
				MemoryEnabled: true,
				Createtime:    now,
				Updatetime:    now,
			}
			if err := agent_repo.Agent().Create(ctx, row); err != nil {
				return err
			}
			km.agents[a.ExportKey] = row.ID
			counts["created"]++
			written = row
		default:
			return i18n.NewError(ctx, code.DataImportInvalidAction)
		}

		if written != nil {
			if err := applyAgentEngineSettings(ctx, written, a, km); err != nil {
				return err
			}
		}
	}
	return nil
}

// backfillOrg 第二遍:用 keymap 把 department.LeadAgentID 和 agent.ParentAgentID 填回去。
func backfillOrg(ctx context.Context, b BundleV1, km *keyMap, now int64) error {
	for _, d := range b.Items.Departments {
		if d.LeadAgentKey == "" {
			continue
		}
		localID, ok := km.depts[d.ExportKey]
		if !ok {
			continue
		}
		leadID, ok := km.agents[d.LeadAgentKey]
		if !ok {
			continue
		}
		row, err := department_repo.Department().Find(ctx, localID)
		if err != nil || row == nil {
			return err
		}
		row.LeadAgentID = leadID
		row.Updatetime = now
		if err := department_repo.Department().Update(ctx, row); err != nil {
			return err
		}
	}
	for _, a := range b.Items.Agents {
		if a.ParentAgentKey == "" {
			continue
		}
		localID, ok := km.agents[a.ExportKey]
		if !ok {
			continue
		}
		parentID, ok := km.agents[a.ParentAgentKey]
		if !ok {
			continue
		}
		row, err := agent_repo.Agent().Find(ctx, localID)
		if err != nil || row == nil {
			return err
		}
		row.ParentAgentID = parentID
		row.Updatetime = now
		// UpdateRow 不碰执行设置四列:第一遍已经按 bundle 落好。
		if err := agent_repo.Agent().UpdateRow(ctx, row); err != nil {
			return err
		}
	}
	return nil
}
