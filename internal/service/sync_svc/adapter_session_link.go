package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// sessionIssueLinkAdapter 同步会话 ↔ 任务的关联。账号内自然键是（会话, 任务），由载荷算出、
// 放在 scope 列（syncwire.SessionIssueLinkKey）。
type sessionIssueLinkAdapter struct{ baseAdapter }

func (sessionIssueLinkAdapter) kind() string { return syncwire.KindSessionIssueLink }

func (sessionIssueLinkAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &session_issue_link_entity.SessionIssueLink{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindSessionIssueLink, syncID, row)
	if err != nil || !found || !row.IsActive() {
		return nil, err
	}
	issue, err := issue_repo.Issue().Find(ctx, row.IssueID)
	if err != nil || issue == nil {
		return nil, err
	}
	issueSyncID := syncIDOf(issue.SyncMeta)
	payload, err := json.Marshal(syncwire.SessionIssueLinkPayload{
		ConversationID: row.ConversationID, IssueSyncID: issueSyncID,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID: row.SyncID, UpdatedAt: row.Createtime,
		ScopeSyncID: syncwire.SessionIssueLinkKey(row.ConversationID, issueSyncID), Payload: payload,
	}, nil
}

// refs 只有任务是引用。会话不是：本机没有它时关联照样落地，它出现之后就看得见。
func (sessionIssueLinkAdapter) refs(in *inbound) []ref {
	var p syncwire.SessionIssueLinkPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID}}
}

func (sessionIssueLinkAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.SessionIssueLinkPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	issueID := resolvedID(resolved, ref{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID})
	if p.ConversationID == "" || issueID == 0 {
		return errRefMissing
	}
	held := &session_issue_link_entity.SessionIssueLink{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindSessionIssueLink, in.SyncID, held)
	if err != nil || found {
		// 关联没有可改的内容。本机已经取消、删除还没送达的那条不救活：版本号照常跟上，补墓碑
		// 那一步（reconcileLostTombstones）据此把删除送出去。
		return err
	}
	return session_issue_link_repo.SessionIssueLink().UpsertFromSync(ctx, &session_issue_link_entity.SessionIssueLink{
		ConversationID: p.ConversationID, IssueID: issueID, Createtime: in.UpdatedAt,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: in.SyncID},
	})
}

func (sessionIssueLinkAdapter) remove(ctx context.Context, in *inbound) error {
	return session_issue_link_repo.SessionIssueLink().DeleteBySyncID(ctx, in.SyncID)
}

// ── savedOnly ───────────────────────────────────────────────────────────────

func (sessionIssueLinkAdapter) candidates(ctx context.Context, accountID int64) ([]savedOnlyRow, error) {
	links, err := session_issue_link_repo.SessionIssueLink().ListUnclaimed(ctx, accountID)
	if err != nil {
		return nil, err
	}
	rows := make([]savedOnlyRow, 0, len(links))
	for _, link := range links {
		rows = append(rows, savedOnlyRow{
			localID: link.ID, syncID: link.SyncID, ends: []sessionEnd{{conversationID: link.ConversationID}},
		})
	}
	return rows, nil
}

func (sessionIssueLinkAdapter) claim(ctx context.Context, accountID int64, rows []savedOnlyRow) error {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.localID)
	}
	return session_issue_link_repo.SessionIssueLink().Claim(ctx, accountID, ids)
}

func (sessionIssueLinkAdapter) releaseUnversioned(ctx context.Context, accountID int64) error {
	return session_issue_link_repo.SessionIssueLink().ReleaseUnversioned(ctx, accountID)
}
