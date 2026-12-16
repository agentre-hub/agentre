package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ── 部门 ────────────────────────────────────────────────────────────────────

type departmentAdapter struct{ baseAdapter }

func (departmentAdapter) kind() string { return syncwire.KindDepartment }

func (departmentAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &department_entity.Department{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindDepartment, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	parentSyncID := ""
	if row.ParentID > 0 {
		parent, ferr := department_repo.Department().Find(ctx, row.ParentID)
		if ferr != nil {
			return nil, ferr
		}
		if parent != nil {
			parentSyncID = syncIDOf(parent.SyncMeta)
		}
	}
	leadSyncID, err := agentSyncIDOfLocalID(ctx, row.LeadAgentID)
	if err != nil {
		return nil, err
	}
	engineSyncID, err := engineProfileSyncIDOf(ctx, row.DefaultEngineProfileID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.DepartmentPayload{
		Name:                       row.Name,
		Description:                row.Description,
		Icon:                       row.Icon,
		AccentColor:                row.AccentColor,
		ParentSyncID:               parentSyncID,
		LeadAgentSyncID:            leadSyncID,
		SortOrder:                  row.SortOrder,
		DefaultEngineProfileSyncID: engineSyncID,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: row.Updatetime,
		Payload:   payload,
	}, nil
}

// refs 刻意**不**把部门负责人列为阻塞引用。
//
// 负责人必须是这个部门的成员（department_svc.Update 强制），所以那个 Agent 自己的
// 落地正等着这个部门（agentAdapter.refs 依赖 department）。两边都阻塞就是死锁：
// resolveRefs 让两行都进入站队列，replayDeferred 又只在「有一条落地成功」时才继续，
// 于是八轮全空转、两行躺满 30 天后被当成「引用丢失」丢掉——接收端一个部门都收不到，
// 连带收不到部门里的每个 Agent。守卫见 adapter_refcycle_test.go。
//
// 负责人改由 apply 自己解析：解析不出就先把部门落下去（打破环），再报 errRefMissing
// 让这一行留在入站队列，等负责人到达后的重放补上 lead_agent_id。
func (departmentAdapter) refs(in *inbound) []ref {
	var p syncwire.DepartmentPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindDepartment, SyncID: p.ParentSyncID},
		{Kind: syncwire.KindEngineProfile, SyncID: p.DefaultEngineProfileSyncID},
	}
}

func (departmentAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.DepartmentPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &department_entity.Department{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindDepartment, in.SyncID, row)
	if err != nil {
		return err
	}
	// 负责人是非阻塞引用（见 refs 的注释）：解析不出时这一轮先落 0，本行照常写下去。
	leadID := int64(0)
	if p.LeadAgentSyncID != "" {
		if leadID, err = syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindAgent, p.LeadAgentSyncID); err != nil {
			return err
		}
	}
	row.Name, row.Description, row.Icon = p.Name, p.Description, p.Icon
	row.AccentColor, row.SortOrder = p.AccentColor, p.SortOrder
	row.ParentID = resolvedID(resolved, ref{Kind: syncwire.KindDepartment, SyncID: p.ParentSyncID})
	row.LeadAgentID = leadID
	row.Status = consts.ACTIVE
	if !found {
		row.SyncID = in.SyncID
		if err := department_repo.Department().Create(ctx, row); err != nil {
			return err
		}
	} else if err := department_repo.Department().Update(ctx, row); err != nil {
		return err
	}
	// 成员默认引擎不在整行写口里：经窄写口落地。空串是明确的「跟随上级」。
	engineID := resolvedID(resolved, ref{Kind: syncwire.KindEngineProfile, SyncID: p.DefaultEngineProfileSyncID})
	if err := department_repo.Department().UpdateDefaultEngineProfile(ctx, row.ID, engineID); err != nil {
		return err
	}
	if p.LeadAgentSyncID != "" && leadID == 0 {
		// 部门已经落地（环就此打破，负责人那一行这一轮即可落地），但 lead_agent_id
		// 还空着：报 errRefMissing 把本行留在入站队列，由随后的重放补齐。
		return errRefMissing
	}
	return nil
}

func (departmentAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindDepartment, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	if err := removeOwnedMemories(ctx, memory_entity.Owner{Kind: memory_entity.OwnerDepartment, ID: id}); err != nil {
		return err
	}
	return department_repo.Department().Delete(ctx, id)
}

// ── Agent ───────────────────────────────────────────────────────────────────

// agentAdapter 的 avatar 字段是头像内容存取的窄接口（R16a）；nil 时（单机模式、
// 或测试直接构造 agentAdapter{}）优雅退化，见 avatarTransport 的文档。
type agentAdapter struct {
	avatar avatarTransport
	// uploaded 记下已经推给对端的头像哈希，同一份正文只推一次（R16a）。
	uploaded avatarUploaded
}

func (*agentAdapter) kind() string { return syncwire.KindAgent }

func (a *agentAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &agent_entity.Agent{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindAgent, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	deptSyncID := ""
	if row.DepartmentID > 0 {
		dept, ferr := department_repo.Department().Find(ctx, row.DepartmentID)
		if ferr != nil {
			return nil, ferr
		}
		if dept != nil {
			deptSyncID = syncIDOf(dept.SyncMeta)
		}
	}
	parentSyncID, err := agentSyncIDOfLocalID(ctx, row.ParentAgentID)
	if err != nil {
		return nil, err
	}
	hash := avatarHash(row.AvatarDataURL)
	if hash != "" {
		if err := a.putAvatarBestEffort(ctx, syncID, hash, row.AvatarDataURL); err != nil {
			return nil, err
		}
	}
	engine, err := agentEnginePayload(ctx, row)
	if err != nil {
		return nil, err
	}
	uiEnabled := row.UIEnabled
	payload, err := json.Marshal(syncwire.AgentPayload{
		Name:              row.Name,
		Description:       row.Description,
		AvatarColor:       row.AvatarColor,
		AvatarIcon:        row.AvatarIcon,
		AvatarHash:        hash,
		SystemBadge:       row.SystemBadge,
		DepartmentSyncID:  deptSyncID,
		ParentAgentSyncID: parentSyncID,
		SortOrder:         row.SortOrder,
		PromptJSON:        row.PromptJSON,
		ToolsJSON:         row.ToolsJSON,
		Pinned:            row.Pinned,
		MemoryEnabled:     row.MemoryEnabled,
		UIEnabled:         &uiEnabled,
		Engine:            engine,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: row.Updatetime,
		Payload:   payload,
	}, nil
}

// putAvatarBestEffort 把本机持有的头像正文按内容哈希推给对端（server）。上传
// 失败不影响 Agent 本身照常同步——load 仍然返回一份带 AvatarHash 的合法载荷，
// 失败只记日志（R16a：头像取不到或传输失败时该 Agent 照常同步）。
func (a *agentAdapter) putAvatarBestEffort(ctx context.Context, syncID, hash, dataURL string) error {
	if a.avatar == nil {
		return nil
	}
	// 同一份正文只推一次（R16a）：对端已经持有这个哈希，再推一遍只是白白重发几 MB。
	if a.uploaded.mark(hash) {
		return nil
	}
	if err := a.avatar.PutAvatar(ctx, hash, avatarContentType(dataURL), dataURL); err != nil {
		// 没推成功就不算推过：撤销标记，下一轮同步再试（不阻塞本次 Agent 上行）。
		a.uploaded.forget(hash)
		if isVersionMismatch(err) {
			// 版本不一致不是「这张图这次没传上去」：这一轮必须停在这里，不能把 Agent
			// 载荷推上去、也不能把它的版本推进到最新，否则那张头像再也不会被下载。
			return err
		}
		logger.Ctx(ctx).Debug("sync_svc.agentAdapter: avatar upload failed, agent still syncs",
			zap.String("syncId", syncID), zap.Error(err))
	}
	return nil
}

func (*agentAdapter) refs(in *inbound) []ref {
	var p syncwire.AgentPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindDepartment, SyncID: p.DepartmentSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.ParentAgentSyncID},
		{Kind: syncwire.KindEngineProfile, SyncID: p.Engine.EngineProfileSyncID},
	}
}

func (a *agentAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.AgentPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &agent_entity.Agent{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindAgent, in.SyncID, row)
	if err != nil {
		return err
	}
	row.Name, row.Description = p.Name, p.Description
	row.AvatarColor, row.AvatarIcon, row.SystemBadge = p.AvatarColor, p.AvatarIcon, p.SystemBadge
	avatarDataURL, err := a.resolveAvatarDataURL(ctx, in.SyncID, row.AvatarDataURL, p.AvatarHash)
	if err != nil {
		return err
	}
	row.AvatarDataURL = avatarDataURL
	row.DepartmentID = resolvedID(resolved, ref{Kind: syncwire.KindDepartment, SyncID: p.DepartmentSyncID})
	row.ParentAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ParentAgentSyncID})
	row.SortOrder, row.PromptJSON, row.ToolsJSON, row.Pinned = p.SortOrder, p.PromptJSON, p.ToolsJSON, p.Pinned
	row.Status = consts.ACTIVE
	row.MemoryEnabled = p.MemoryEnabled
	row.UIEnabled = p.UIEnabledOrDefault()
	// 执行设置先在内存里校验、落进行实体，真正的写在下面经窄写口：整行写口跳过这四列。
	if err := applyAgentEngine(ctx, row, p.Engine, resolved); err != nil {
		return err
	}
	if !found {
		row.SyncID = in.SyncID
		if err := agent_repo.Agent().Create(ctx, row); err != nil {
			return err
		}
	} else if err := agent_repo.Agent().UpdateRow(ctx, row); err != nil {
		return err
	}
	return agent_repo.Agent().UpdateEngineSettings(ctx, row)
}

// agentEnginePayload 把成员的执行设置翻成载荷：引擎配置按同步标识引用，约束里的
// 设备是指纹字符串，技能授权正文原样搬运。
func agentEnginePayload(ctx context.Context, row *agent_entity.Agent) (syncwire.AgentEnginePayload, error) {
	profileSyncID, err := engineProfileSyncIDOf(ctx, row.EngineProfileID)
	if err != nil {
		return syncwire.AgentEnginePayload{}, err
	}
	c := row.GetExecConstraint()
	devices := make([]string, 0, len(c.Devices))
	for _, d := range c.Devices {
		devices = append(devices, string(d))
	}
	if len(devices) == 0 {
		devices = nil
	}
	return syncwire.AgentEnginePayload{
		EngineProfileSyncID: profileSyncID,
		ExecConstraint:      syncwire.ExecConstraintPayload{Mode: c.Mode, Labels: c.Labels, Devices: devices},
		SkillGrantsRuntime:  row.SkillGrantsRuntime,
		SkillGrantsJSON:     row.SkillGrantsJSON,
		MemberOverride:      row.GetMemberOverride(),
	}, nil
}

// applyAgentEngine 把下行的执行设置落进行实体（不写库）。约束过不了实体校验的载荷
// 不落地，本地原值不变。
func applyAgentEngine(ctx context.Context, row *agent_entity.Agent, e syncwire.AgentEnginePayload, resolved map[string]int64) error {
	devices := make([]devicefp.Carrier, 0, len(e.ExecConstraint.Devices))
	for _, d := range e.ExecConstraint.Devices {
		devices = append(devices, devicefp.Carrier(d))
	}
	if err := row.SetExecConstraint(ctx, agent_entity.ExecConstraint{
		Mode: e.ExecConstraint.Mode, Labels: e.ExecConstraint.Labels, Devices: devices,
	}); err != nil {
		return err
	}
	row.EngineProfileID = resolvedID(resolved, ref{Kind: syncwire.KindEngineProfile, SyncID: e.EngineProfileSyncID})
	row.SkillGrantsRuntime = e.SkillGrantsRuntime
	row.SkillGrantsJSON = e.SkillGrantsJSON
	if row.SkillGrantsJSON == "" {
		row.SkillGrantsJSON = "[]"
	}
	// 模型 / 力度覆盖：键不在 = 没有覆盖（整份替换，与技能授权同口径）。
	row.SetMemberOverride(e.MemberOverride)
	return nil
}

// resolveAvatarDataURL 落实 R16a 的下行一侧：
//   - 载荷没有哈希 → 没有自定义头像，清空。
//   - 本机现有内容已经是这份哈希 → 已经持有，不重新取一次正文。
//   - 否则调 avatar.GetAvatar 取一次；取不到（没装配 / 网络失败 / 超时）或者取回来的
//     正文哈希对不上，就**保留本机已有的那份**，不阻塞这一行落地，也不在这次 apply 里
//     反复重试——下一次这份哈希再出现时才会再试一次。本机原本就没有头像时留空，
//     退回 AgentAvatar 的 initials 占位字母头像。
//
// 取不到时保留旧图而不是抹空：抹空是净损失（本机那张图是好的），而且 apply 成功后
// SaveMeta 会把版本推到最新，这一条再也不会重投，用户从此看到占位字母头像。
func (a *agentAdapter) resolveAvatarDataURL(ctx context.Context, syncID, existing, hash string) (string, error) {
	if hash == "" {
		return "", nil
	}
	if existing != "" && avatarHash(existing) == hash {
		return existing, nil
	}
	if a.avatar == nil {
		return existing, nil
	}
	content, _, err := a.avatar.GetAvatar(ctx, hash)
	if err != nil {
		if isVersionMismatch(err) {
			// 版本不一致必须整行停下：写下去就等于把版本推到最新，这个头像再也
			// 不会重投；调用方也不能把它当成一条普通失败去暂缓或推进游标。
			return "", err
		}
		logger.Ctx(ctx).Debug("sync_svc.agentAdapter: avatar fetch failed, keeping the avatar already held",
			zap.String("syncId", syncID), zap.Error(err))
		return existing, nil
	}
	if content == "" {
		logger.Ctx(ctx).Debug("sync_svc.agentAdapter: avatar fetch returned no content, keeping the avatar already held",
			zap.String("syncId", syncID))
		return existing, nil
	}
	// 内容寻址的正文必须验哈希：不验就等于让服务端决定这个 Agent 的头像是什么。
	if avatarHash(content) != hash {
		logger.Ctx(ctx).Warn("sync_svc.agentAdapter: avatar content does not match its hash, discarded",
			zap.String("syncId", syncID))
		return existing, nil
	}
	return content, nil
}

func (*agentAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindAgent, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	if err := removeOwnedMemories(ctx, memory_entity.Owner{Kind: memory_entity.OwnerAgent, ID: id}); err != nil {
		return err
	}
	if err := removeAgentFromPlugins(ctx, in.SyncID); err != nil {
		return err
	}
	return agent_repo.Agent().Delete(ctx, id)
}

// dependents Agent 没有随它一并上行的从属行：执行设置就在 Agent 载荷里。
func (*agentAdapter) dependents(context.Context, string) ([]relatedRow, error) { return nil, nil }

// dependentsOnClaim Agent 这一侧没有要补发的东西：引用它的成员关系在拼载荷时
// （flush）读的就是它**已经被认领之后**的那一行——认领排在每一轮 flush 之前，所以
// 表达不出来的情况根本不会发生；真发生（行被标记删除之类）时那条载荷不会发出去，
// 也就不会在 server 上留下一条引用的孤儿行。
func (*agentAdapter) dependentsOnClaim(context.Context, string) ([]relatedRow, error) {
	return nil, nil
}

// children 删 Agent 时它的成员关系一并落墓碑（R6）。
func (*agentAdapter) children(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindAgent, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	members, err := project_repo.ProjectAgent().ListByAgent(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]relatedRow, 0, len(members))
	for _, row := range members {
		out = append(out, relatedRow{
			Kind: syncwire.KindProjectAgent, SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	return out, nil
}

// agentSyncIDOfLocalID 取某个 Agent 的同步标识；id <= 0 或行已不在时返回空串。
func agentSyncIDOfLocalID(ctx context.Context, id int64) (string, error) {
	if id <= 0 {
		return "", nil
	}
	row, err := agent_repo.Agent().Find(ctx, id)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", nil
	}
	return syncIDOf(row.SyncMeta), nil
}
