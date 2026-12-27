package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是会话关联那组用例的舞台：一个账号，几台各有自己关联表与队列的设备，跑真的
// sessionIssueLinkAdapter。任务 issue-N 在每台设备上的本地主键不同（base+N），会话只以对话
// 标识出现。断言落在「每台设备与账号里最后有哪些关联」上。

// linkAccount 在 priceAccount（自然键只留一行）之上补「哪些会话保存在账号里」。
type linkAccount struct {
	*priceAccount
	saved   map[string]bool
	lookups [][]string
	// lookupErr 非 nil 时问不到。
	lookupErr error
}

func newLinkAccount(saved ...string) *linkAccount {
	a := &linkAccount{priceAccount: newPriceAccount(), saved: map[string]bool{}}
	for _, id := range saved {
		a.saved[id] = true
	}
	return a
}

func (a *linkAccount) SavedConversations(_ context.Context, ids []string) (map[string]bool, error) {
	a.lookups = append(a.lookups, slices.Clone(ids))
	if a.lookupErr != nil {
		return nil, a.lookupErr
	}
	out := map[string]bool{}
	for _, id := range ids {
		if a.saved[id] {
			out[id] = true
		}
	}
	return out, nil
}

// links 是账号里存活的关联：「会话→任务」。
func (a *linkAccount) links(t *testing.T) []string {
	t.Helper()
	out := []string{}
	for _, row := range a.rows {
		if row.Kind != syncwire.KindSessionIssueLink || row.DeletedAt != 0 {
			continue
		}
		var p syncwire.SessionIssueLinkPayload
		require.NoError(t, json.Unmarshal(row.Payload, &p))
		out = append(out, p.ConversationID+"→"+p.IssueSyncID)
	}
	slices.Sort(out)
	return out
}

// memLinks 是内存里的关联表，带着与真表相同的两条唯一约束。
type memLinks struct {
	session_issue_link_repo.SessionIssueLinkRepo
	rows []*session_issue_link_entity.SessionIssueLink
}

func (m *memLinks) live(conversationID string, issueID int64) *session_issue_link_entity.SessionIssueLink {
	for _, row := range m.rows {
		if row.IsActive() && row.ConversationID == conversationID && row.IssueID == issueID {
			return row
		}
	}
	return nil
}

func (m *memLinks) bySyncID(syncID string) *session_issue_link_entity.SessionIssueLink {
	for _, row := range m.rows {
		if row.SyncID == syncID {
			return row
		}
	}
	return nil
}

func (m *memLinks) insert(row *session_issue_link_entity.SessionIssueLink) error {
	if m.live(row.ConversationID, row.IssueID) != nil || m.bySyncID(row.SyncID) != nil {
		return errors.New("UNIQUE constraint failed: session_issue_links")
	}
	row.ID, row.Status = int64(len(m.rows)+1), consts.ACTIVE
	m.rows = append(m.rows, row)
	return nil
}

func (m *memLinks) UpsertFromSync(_ context.Context, row *session_issue_link_entity.SessionIssueLink) error {
	if held := m.live(row.ConversationID, row.IssueID); held != nil {
		held.SyncID = row.SyncID
		return nil
	}
	return m.insert(row)
}

func (m *memLinks) DeleteBySyncID(_ context.Context, syncID string) error {
	if row := m.bySyncID(syncID); row != nil {
		row.Status = consts.DELETE
	}
	return nil
}

func (m *memLinks) ListUnclaimed(_ context.Context, accountID int64) ([]*session_issue_link_entity.SessionIssueLink, error) {
	var out []*session_issue_link_entity.SessionIssueLink
	for _, row := range m.rows {
		if row.IsActive() && row.SyncAccountID != accountID && row.SyncDeletedAt == 0 {
			out = append(out, row)
		}
	}
	return out, nil
}

func (m *memLinks) Claim(_ context.Context, accountID int64, ids []int64) error {
	for _, id := range ids {
		m.rows[id-1].SyncAccountID, m.rows[id-1].SyncVersion = accountID, 0
	}
	return nil
}

func (m *memLinks) ReleaseUnversioned(_ context.Context, accountID int64) error {
	for _, row := range m.rows {
		if row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion == 0 {
			row.SyncAccountID = 0
		}
	}
	return nil
}

// linkState 让关联的同步元数据就住在那张表的行上；别的类型走 fakeSyncState。
type linkState struct {
	*fakeSyncState
	links *memLinks
}

func (s *linkState) FindRow(_ context.Context, kind, syncID string, dest any) (bool, error) {
	row := s.links.bySyncID(syncID)
	if kind != syncwire.KindSessionIssueLink || row == nil {
		return false, nil
	}
	*dest.(*session_issue_link_entity.SessionIssueLink) = *row
	return true, nil
}

func (s *linkState) FindVersion(ctx context.Context, kind, syncID string) (int64, bool, bool, error) {
	if kind != syncwire.KindSessionIssueLink {
		return s.fakeSyncState.FindVersion(ctx, kind, syncID)
	}
	row := s.links.bySyncID(syncID)
	if row == nil {
		return 0, false, false, nil
	}
	return row.SyncVersion, row.SyncDeletedAt > 0, true, nil
}

func (s *linkState) SaveMeta(ctx context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if kind != syncwire.KindSessionIssueLink {
		return s.fakeSyncState.SaveMeta(ctx, kind, syncID, meta)
	}
	if row := s.links.bySyncID(syncID); row != nil {
		row.SyncMeta = meta
	}
	return nil
}

func (s *linkState) ClaimForAccount(ctx context.Context, kind string, accountID int64, except ...string) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindSessionIssueLink {
		return s.fakeSyncState.ClaimForAccount(ctx, kind, accountID, except...)
	}
	rows, _ := s.links.ListUnclaimed(ctx, accountID)
	var out []syncstate_repo.ClaimedRow
	for _, row := range rows {
		row.SyncAccountID, row.SyncVersion = accountID, 0
		out = append(out, syncstate_repo.ClaimedRow{SyncID: row.SyncID})
	}
	return out, nil
}

func (s *linkState) ResetVersions(ctx context.Context, kind string) error {
	if kind != syncwire.KindSessionIssueLink {
		return s.fakeSyncState.ResetVersions(ctx, kind)
	}
	for _, row := range s.links.rows {
		if row.IsActive() && row.SyncDeletedAt == 0 {
			row.SyncVersion = 0
		}
	}
	return nil
}

func (s *linkState) ListUnversioned(ctx context.Context, kind string, accountID int64) ([]string, error) {
	if kind != syncwire.KindSessionIssueLink {
		return s.fakeSyncState.ListUnversioned(ctx, kind, accountID)
	}
	var out []string
	for _, row := range s.links.rows {
		if row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion == 0 {
			out = append(out, row.SyncID)
		}
	}
	return out, nil
}

func (s *linkState) ListUnsyncedTombstones(ctx context.Context, kind string, accountID int64) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindSessionIssueLink {
		return s.fakeSyncState.ListUnsyncedTombstones(ctx, kind, accountID)
	}
	var out []syncstate_repo.ClaimedRow
	for _, row := range s.links.rows {
		if !row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion != 0 && row.SyncDeletedAt == 0 {
			out = append(out, syncstate_repo.ClaimedRow{SyncID: row.SyncID, Version: row.SyncVersion})
		}
	}
	return out, nil
}

// memIssues 是任务仓储里 load 用到的那一个方法：本地主键 → 任务。
type memIssues struct {
	issue_repo.IssueRepo
	rows map[int64]*issue_entity.Issue
}

func (m *memIssues) Find(_ context.Context, id int64) (*issue_entity.Issue, error) {
	return m.rows[id], nil
}

// linkDevice 是一台设备。仓储是包级单例，所以每个动作之前先换成这台的。
type linkDevice struct {
	*harness
	t        *testing.T
	ctx      context.Context
	links    *memLinks
	issues   *memIssues
	settings *fakeSettings
	nextID   int
	name     string
}

// newLinkDevice 造一台已登录的设备；它的任务本地主键从 base 起。
func newLinkDevice(t *testing.T, name string, account Transport, base int64) *linkDevice {
	t.Helper()
	d := &linkDevice{
		harness: newHarness(t, true), t: t, ctx: context.Background(), name: name,
		links: &memLinks{}, issues: &memIssues{rows: map[int64]*issue_entity.Issue{}}, settings: newFakeSettings(),
	}
	for _, syncID := range []string{"issue-1", "issue-2"} {
		base++
		d.addIssue(syncID, base)
	}
	d.svc = &service{
		adapters: map[string]adapter{
			d.adapter.kind():              d.adapter,
			syncwire.KindSessionIssueLink: &sessionIssueLinkAdapter{},
		},
		now:        func() int64 { return d.nowMs },
		background: func(f func()) { f() },
		transport:  account,
		tx:         &countingTx{},
	}
	return d
}

func (d *linkDevice) addIssue(syncID string, localID int64) {
	d.issues.rows[localID] = &issue_entity.Issue{ID: localID, SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID}}
	d.state.ids[syncwire.KindIssue+":"+syncID] = localID
}

func (d *linkDevice) use() {
	session_issue_link_repo.RegisterSessionIssueLink(d.links)
	issue_repo.RegisterIssue(d.issues)
	syncstate_repo.RegisterSyncState(&linkState{fakeSyncState: d.state, links: d.links})
	syncqueue_repo.RegisterOutboundQueue(d.outbound)
	syncqueue_repo.RegisterInboundQueue(d.inbound)
	syncqueue_repo.RegisterLostChange(d.lost)
	app_setting_repo.RegisterAppSetting(d.settings)
}

// poll 是一次周期同步。
func (d *linkDevice) poll() {
	d.t.Helper()
	d.use()
	require.NoError(d.t, d.svc.SyncOnce(d.ctx))
}

func (d *linkDevice) issueID(syncID string) int64 { return d.state.ids[syncwire.KindIssue+":"+syncID] }

// store 只写本机这一行，不通知同步（升级前就有的关联，或离线时写下的）。
func (d *linkDevice) store(conversationID, issueSyncID string) *session_issue_link_entity.SessionIssueLink {
	d.t.Helper()
	d.nextID++
	row := &session_issue_link_entity.SessionIssueLink{ConversationID: conversationID, IssueID: d.issueID(issueSyncID)}
	row.SyncID = d.name + "-" + string(rune('0'+d.nextID))
	require.NoError(d.t, d.links.insert(row))
	return row
}

// link / unlink 是用户在界面上关联、取消（与 issue_svc 同义）。
func (d *linkDevice) link(conversationID, issueSyncID string) {
	d.t.Helper()
	d.use()
	row := d.store(conversationID, issueSyncID)
	d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindSessionIssueLink, LocalID: row.ID, Op: OpCreate, Meta: row.SyncMeta})
}

func (d *linkDevice) unlink(conversationID, issueSyncID string) {
	d.t.Helper()
	d.use()
	row := d.links.live(conversationID, d.issueID(issueSyncID))
	require.NotNil(d.t, row)
	row.Status = consts.DELETE
	d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindSessionIssueLink, LocalID: row.ID, Op: OpDelete, Meta: row.SyncMeta})
}

// list 是本机存活的关联，写法同 linkAccount.links。
func (d *linkDevice) list() []string {
	out := []string{}
	for _, row := range d.links.rows {
		if row.IsActive() {
			out = append(out, row.ConversationID+"→"+d.issues.rows[row.IssueID].SyncID)
		}
	}
	slices.Sort(out)
	return out
}
