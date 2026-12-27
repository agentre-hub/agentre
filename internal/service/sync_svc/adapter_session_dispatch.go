package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// sessionDispatchAdapter 同步会话派发记录。只有派发它的那台桌面写；任务原文与最后回复不上行。
type sessionDispatchAdapter struct{ baseAdapter }

func (sessionDispatchAdapter) kind() string { return syncwire.KindSessionDispatch }

func (sessionDispatchAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &session_dispatch_entity.SessionDispatch{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindSessionDispatch, syncID, row)
	if err != nil || !found || !row.IsActive() || !row.DispatcherSaved && !row.DispatchedSaved {
		return nil, err
	}
	p := syncwire.SessionDispatchPayload{
		Method: row.Method, Isolated: row.Isolated, Status: row.Status,
		StartedAt: row.Createtime, FinishedAt: row.Finishtime,
	}
	// 没保存到账号的会话，标识也不出本机。
	if row.DispatcherSaved {
		p.DispatcherConversationID = row.DispatcherConversationID
	}
	if row.DispatchedSaved {
		p.DispatchedConversationID = row.DispatchedConversationID
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return &outbound{SyncID: row.SyncID, UpdatedAt: max(row.Createtime, row.Finishtime), Payload: payload}, nil
}

// refs 没有：本机没有这两条会话时记录照样落地，会话出现之后就看得见。
func (sessionDispatchAdapter) refs(*inbound) []ref { return nil }

func (sessionDispatchAdapter) apply(ctx context.Context, in *inbound, _ map[string]int64) error {
	var p syncwire.SessionDispatchPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &session_dispatch_entity.SessionDispatch{SyncMeta: syncmeta_entity.SyncMeta{SyncID: in.SyncID}}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindSessionDispatch, in.SyncID, row)
	if err != nil {
		return err
	}
	// 本机派发的以本机为准：账号里那份缺没保存的一端，重建时整份重拉也不能拿它盖掉本机的。
	if found && !row.Remote {
		return nil
	}
	row.DispatcherConversationID, row.DispatchedConversationID = p.DispatcherConversationID, p.DispatchedConversationID
	row.Method, row.Isolated, row.Status = p.Method, p.Isolated, p.Status
	row.Createtime, row.Finishtime = p.StartedAt, p.FinishedAt
	return session_dispatch_repo.SessionDispatch().SaveFromSync(ctx, row)
}

func (sessionDispatchAdapter) remove(ctx context.Context, in *inbound) error {
	return session_dispatch_repo.SessionDispatch().DeleteBySyncID(ctx, in.SyncID)
}

// ── savedOnly ───────────────────────────────────────────────────────────────

// candidates 的两端按「派发方、被派发方」排，claim 据此认。
func (sessionDispatchAdapter) candidates(ctx context.Context, accountID int64) ([]savedOnlyRow, error) {
	pending, err := session_dispatch_repo.SessionDispatch().ListPending(ctx, accountID)
	if err != nil {
		return nil, err
	}
	rows := make([]savedOnlyRow, 0, len(pending))
	for _, d := range pending {
		row := savedOnlyRow{
			localID: d.ID, syncID: d.SyncID,
			ends: []sessionEnd{{conversationID: d.DispatcherConversationID}, {conversationID: d.DispatchedConversationID}},
		}
		// 在别的账号里确认过的、那套序列里的版本号，在这个账号里都不作数。
		if d.SyncAccountID == accountID {
			row.claimed, row.version, row.changed = true, d.SyncVersion, d.SyncPending
			row.ends[0].saved, row.ends[1].saved = d.DispatcherSaved, d.DispatchedSaved
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (sessionDispatchAdapter) claim(ctx context.Context, accountID int64, rows []savedOnlyRow) error {
	claims := make([]session_dispatch_repo.UploadClaim, 0, len(rows))
	for _, row := range rows {
		claims = append(claims, session_dispatch_repo.UploadClaim{
			ID: row.localID, New: !row.claimed, DispatcherSaved: row.ends[0].saved, DispatchedSaved: row.ends[1].saved,
		})
	}
	return session_dispatch_repo.SessionDispatch().Claim(ctx, accountID, claims)
}

func (sessionDispatchAdapter) releaseUnversioned(ctx context.Context, accountID int64) error {
	return session_dispatch_repo.SessionDispatch().ReleaseUnversioned(ctx, accountID)
}
