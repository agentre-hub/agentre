package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 看板的三个适配器（规格 2026-08-27-issues-board-project-scope「数据与迁移 ›
// 同步（跨仓）」）。任务随账号走：标签目录、任务本身与它们之间的关联各是一个
// 账号级同步对象，引用方向是 label ← issue_label → issue。

// ── 标签目录 ────────────────────────────────────────────────────────────────

type labelAdapter struct{ baseAdapter }

func (labelAdapter) kind() string { return syncwire.KindLabel }

func (labelAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &issue_entity.Label{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindLabel, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.LabelPayload{
		Name:   row.Name,
		Tone:   row.Tone,
		Status: row.Status,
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

// refs 标签不引用任何别的对象：它是目录的根，任务与关联行都指向它。
func (labelAdapter) refs(*inbound) []ref { return nil }

func (labelAdapter) apply(ctx context.Context, in *inbound, _ map[string]int64) error {
	var p syncwire.LabelPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &issue_entity.Label{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindLabel, in.SyncID, row)
	if err != nil {
		return err
	}
	if !found {
		// 两端各自建了同名标签，带着两个不同的同步标识落在同一个自然键上：本机那
		// 一行还占着 uniq_labels_name_active，硬插会撞唯一索引抛一个原始的 SQLite
		// 错误，把这一行推进暂缓队列后每一轮重放都再撞一次。名字就是身份——接管
		// 本机那一行，让它跟随账号里胜出的同步标识，不为同一件事再插一行（兄弟
		// 适配器 projectAgentAdapter / projectLocationAdapter 早就这么处理同类冲突）。
		//
		// 内置的五个种子标签不走这条路：它们的标识按名字确定性派生
		// （issue_entity.SeedLabelSyncID），两端天然收敛成同一个对象。
		held, ferr := issue_repo.Label().FindByName(ctx, p.Name)
		if ferr != nil {
			return ferr
		}
		if held != nil {
			row = held
			found = true
		}
	}
	row.Name, row.Tone = p.Name, p.Tone
	// 新建的行落成存活。已经在本机软删的行，下面那条 Update 的 WHERE 里带着
	// status = ACTIVE，命中 0 行——这不是漏洞：本机的软删自己会以墓碑上行，server
	// 从此把这个对象当墓碑，绝不会再发一条活着的下行项过来（删除不复活，R6）。
	row.Status = consts.ACTIVE
	row.SyncID = in.SyncID
	if !found {
		return issue_repo.Label().Create(ctx, row)
	}
	return issue_repo.Label().Update(ctx, row)
}

// remove 墓碑到达（R6）：标签软删，并从全部任务上摘掉——留着关联行就等于在本机
// 留下一串指向已消失标签的悬空引用，本地删除路径（issue_svc）也是这两步。
func (labelAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindLabel, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	if err := issue_repo.Label().Delete(ctx, id); err != nil {
		return err
	}
	return issue_repo.IssueLabel().DeleteByLabel(ctx, id)
}

// ── 任务 ────────────────────────────────────────────────────────────────────

type issueAdapter struct{ baseAdapter }

func (issueAdapter) kind() string { return syncwire.KindIssue }

func (issueAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &issue_entity.Issue{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindIssue, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	projectSyncID := ""
	if row.ProjectID > 0 {
		project, ferr := project_repo.Project().Find(ctx, row.ProjectID)
		if ferr != nil {
			return nil, ferr
		}
		if project != nil {
			projectSyncID = syncIDOf(project.SyncMeta)
		}
	}
	agentSyncID, err := agentSyncIDOfLocalID(ctx, row.AssigneeAgentID)
	if err != nil {
		return nil, err
	}
	engineSyncID := ""
	if row.EngineProfileID > 0 {
		profile, ferr := engine_profile_repo.EngineProfile().Find(ctx, row.EngineProfileID)
		if ferr != nil {
			return nil, ferr
		}
		if profile != nil {
			engineSyncID = syncIDOf(profile.SyncMeta)
		}
	}
	payload, err := json.Marshal(syncwire.IssuePayload{
		Title:               row.Title,
		Description:         row.Body,
		Stage:               row.Stage,
		Position:            row.Position,
		ProjectSyncID:       projectSyncID,
		AgentSyncID:         agentSyncID,
		EngineProfileSyncID: engineSyncID,
		LLMProviderKey:      row.LLMProviderKey,
		LLMModelKey:         row.LLMModelKey,
		ClosedAt:            row.ClosedAt,
		DeviceFingerprint:   string(row.DeviceFingerprint),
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

// refs 三个引用都是阻塞的（R2a）：任务落地前项目 / Agent / 引擎配置必须都已经在本机
// 有行，否则写下去就是三个悬空引用。空引用（未归属项目、没指定执行归属）不参与
// 解析，resolveRefs 直接跳过。
func (issueAdapter) refs(in *inbound) []ref {
	var p syncwire.IssuePayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.AgentSyncID},
		{Kind: syncwire.KindEngineProfile, SyncID: p.EngineProfileSyncID},
	}
}

func (issueAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.IssuePayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &issue_entity.Issue{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindIssue, in.SyncID, row)
	if err != nil {
		return err
	}
	row.Title, row.Body = p.Title, p.Description
	row.Stage, row.Position = p.Stage, p.Position
	row.ProjectID = resolvedID(resolved, ref{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID})
	row.AssigneeAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.AgentSyncID})
	row.EngineProfileID = resolvedID(resolved,
		ref{Kind: syncwire.KindEngineProfile, SyncID: p.EngineProfileSyncID})
	row.LLMProviderKey, row.LLMModelKey = p.LLMProviderKey, p.LLMModelKey
	row.DeviceFingerprint = devicefp.Carrier(p.DeviceFingerprint)
	// 状态轴消失之后 state 只是 stage 的投影，两端各自推导即可，不进载荷。
	row.State = issue_entity.StateOpen
	if p.Stage == issue_entity.StageDone {
		row.State = issue_entity.StateClosed
	}
	row.ClosedAt = p.ClosedAt
	// 与标签同理：软删的行由它自己的墓碑上行表达，server 不会再发活着的下行项。
	row.Status = consts.ACTIVE
	if !found {
		// 同步进来的任务在本机没有会话，运行态从零起（这台机器还没跑过它）。
		row.SyncID = in.SyncID
		row.SessionID = 0
		row.AgentStatus = issue_entity.AgentStatusIdle
		row.Source = issue_entity.SourceManual
		return issue_repo.Issue().Create(ctx, row)
	}
	// 已有的行：session_id 与 agent_status 是本机独有状态，一律不动。
	return issue_repo.Issue().Update(ctx, row)
}

func (issueAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindIssue, in.SyncID)
	if err != nil {
		return err
	}
	// 任务被删：审阅上的关联清掉、审阅本身留着。远端墓碑只清本地、不再入队推送
	// （由发起删除的那一端把审阅更新推上账号）。本机 ID 与源端的同步标识两侧都覆盖
	// ——另一台机器上有这篇审阅、却从没有这个任务时，按本地 ID 找不到任何行。
	if _, err := review_repo.Review().ClearIssueLink(ctx, id, in.SyncID); err != nil {
		return err
	}
	if id == 0 {
		return nil
	}
	// 会话 ↔ 任务关联只存本机、不同步:任务在本机一旦消失,指向它的关联随之清掉
	// (与 issue_svc.Delete 同口径)。先清再删,清理失败时任务还在,重放能走完。
	if err := session_issue_link_repo.SessionIssueLink().DeleteByIssue(ctx, id); err != nil {
		return err
	}
	return issue_repo.Issue().Delete(ctx, id)
}

// cascadeLocal 本机删任务：清掉审阅上的关联，并返回受影响的审阅以 OpUpdate 排入出站，
// 避免账号里的审阅副本继续指向已删任务。
func (issueAdapter) cascadeLocal(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindIssue, syncID)
	if err != nil {
		return nil, err
	}
	affected, err := review_repo.Review().ClearIssueLink(ctx, id, syncID)
	if err != nil || len(affected) == 0 {
		return nil, err
	}
	out := make([]relatedRow, 0, len(affected))
	for _, row := range affected {
		if row.SyncID == "" {
			continue
		}
		out = append(out, relatedRow{
			Kind:    syncwire.KindReview,
			LocalID: row.ID,
			SyncID:  row.SyncID,
			Version: row.SyncVersion,
		})
	}
	return out, nil
}

// children 删一个任务时它挂着的关联行一并落墓碑（R6）。
//
// 没有这一步，server 与别的机器上会留下一批指向已删任务的活关联行：本机这一侧
// issue_repo.Issue().Delete 只把 issues.status 置 DELETE、不摘关联，对端的 remove
// 同样不摘，而 server 收到一条任务墓碑也不会去清关联行（它的级联只长在 web 的写
// 通道上）。那些孤儿行在新设备全量拉取时两个引用都解析不出，按 R2a 暂缓 30 天后
// 以「引用丢失」进「没能同步的改动」——用户看到一批自己从没动过的失败记录。
//
// 墓碑凭**关联行自己的**同步标识上行，LocalID 交 0：关联表是联合主键，本地 ID 在
// 另一台机器上指向完全不同的两行（与 project_agent 的成员关系同形）。
//
// 标签那一侧不在这里：issue_svc.DeleteLabel 先硬删关联行再交出标签的删除，等这里
// 去取时那些行已经不在库里了，因此快照由那条路径在硬删之前自己取（见它的注释）。
func (issueAdapter) children(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindIssue, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	rows, err := issue_repo.IssueLabel().ListRowsByIssue(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]relatedRow, 0, len(rows))
	for _, row := range rows {
		// 已经落过墓碑的行不再落第二条：那一列非 0 的意思就是「这条删除已经送达过
		// server」（applyPushResult / saveInboundMeta 写它，ListUnsyncedTombstones 靠它
		// 筛掉送达过的）。任务软删不摘关联行，那些行会带着这个标记继续留在
		// issue_labels 里被 ListRowsByIssue 取到；而任务自己的墓碑若被单条拒，
		// reconcileLostTombstones 每一轮都会重新入队它、每一轮走到这里——不看这一列
		// 就每一轮往「没能同步的改动」里堆一条用户从没动过的关联行。
		if row.SyncID == "" || row.SyncDeletedAt != 0 {
			continue
		}
		out = append(out, relatedRow{
			Kind: syncwire.KindIssueLabel, SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	return out, nil
}

// ── 任务 ↔ 标签 ─────────────────────────────────────────────────────────────

type issueLabelAdapter struct{ baseAdapter }

func (issueLabelAdapter) kind() string { return syncwire.KindIssueLabel }

func (issueLabelAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &issue_entity.IssueLabel{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindIssueLabel, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	issue, err := issue_repo.Issue().Find(ctx, row.IssueID)
	if err != nil {
		return nil, err
	}
	label, err := issue_repo.Label().Find(ctx, row.LabelID)
	if err != nil {
		return nil, err
	}
	if issue == nil || label == nil {
		// 两端之一在本机已经不存在：这条关联没有可表达的跨机引用，交给它自己的
		// 删除路径去落墓碑，这里不发一条带空引用的上行（与 projectAgentAdapter
		// 同一口径）。
		return nil, nil
	}
	payload, err := json.Marshal(syncwire.IssueLabelPayload{
		IssueSyncID: syncIDOf(issue.SyncMeta),
		LabelSyncID: syncIDOf(label.SyncMeta),
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID: row.SyncID,
		// 关联行没有自己的业务时间列：它要么在、要么不在，改动只有增删两种。
		UpdatedAt: row.SyncUpdatedAt,
		Payload:   payload,
	}, nil
}

func (issueLabelAdapter) refs(in *inbound) []ref {
	var p syncwire.IssueLabelPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID},
		{Kind: syncwire.KindLabel, SyncID: p.LabelSyncID},
	}
}

func (issueLabelAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.IssueLabelPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	issueID := resolvedID(resolved, ref{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID})
	labelID := resolvedID(resolved, ref{Kind: syncwire.KindLabel, SyncID: p.LabelSyncID})
	if issueID == 0 || labelID == 0 {
		return errRefMissing
	}
	row := &issue_entity.IssueLabel{IssueID: issueID, LabelID: labelID}
	row.SyncID = in.SyncID
	return issue_repo.IssueLabel().UpsertFromSync(ctx, row)
}

// remove 关联表是硬删（没有 status 软删列），联合主键也指认不了它——按同步标识删。
func (issueLabelAdapter) remove(ctx context.Context, in *inbound) error {
	return issue_repo.IssueLabel().DeleteBySyncID(ctx, in.SyncID)
}
