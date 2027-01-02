package sync_svc

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
)

// 队列与同步元数据这几个仓储在本包的测试里是**有状态的存储**：引擎的行为（折叠、
// 出队、暂缓、重放、30 天回收）恰恰体现在「写进去的东西下一步还在不在」上，用
// mockgen 的期望链表达等于把被测逻辑再写一遍。因此这里用最小的内存替身，
// 只有真正「一次调用一个答案」的 server_state 走 mockgen（见 sync_test.go）。

// fakeOutboundQueue 另记 writes:一次 Create / CreateMany / ReassignAccount 调用
// 都算一条写语句(桌面端一条就是一次 BEGIN IMMEDIATE),给「认领 / 入队是一次批量
// 写入」那几条断言用。
type fakeOutboundQueue struct {
	rows   []*syncqueue_entity.OutboundQueueItem
	nextID int64
	writes int // Create / CreateMany 调用次数
	// reassigns 与 writes 分开计:claimAnonymousQueue 每一轮都跑一次 ReassignAccount
	// (即便这一轮没有匿名行),与「同一 kind 的认领/入队是一次批量写入」是两码事,
	// 混在一起会让「入队只有一次写」的断言被 claimAnonymousQueue 的例行调用抬高。
	reassigns int
}

// resetCounters 清零计数：预置数据走的 Create 不算进被测那一轮。
func (f *fakeOutboundQueue) resetCounters() { f.writes, f.reassigns = 0, 0 }

func (f *fakeOutboundQueue) Create(_ context.Context, row *syncqueue_entity.OutboundQueueItem) error {
	f.writes++
	f.nextID++
	row.ID = f.nextID
	f.rows = append(f.rows, row)
	return nil
}

// CreateMany 与真仓储同一个语义：空切片不发语句、不计入写次数；非空时不论行数
// 多少都只算**一次**写(一条 INSERT ... VALUES (...),(...) 语句)。
func (f *fakeOutboundQueue) CreateMany(_ context.Context, rows []*syncqueue_entity.OutboundQueueItem) error {
	if len(rows) == 0 {
		return nil
	}
	f.writes++
	for _, row := range rows {
		f.nextID++
		row.ID = f.nextID
		f.rows = append(f.rows, row)
	}
	return nil
}

// ReassignAccount 与真仓储同一个语义：一条集合 UPDATE,原行的 id / EntitySyncID /
// Op / QueuedAt 都不变,只有 SyncAccountID 换了主人。
func (f *fakeOutboundQueue) ReassignAccount(_ context.Context, from, to int64) error {
	f.reassigns++
	for _, row := range f.rows {
		if row.SyncAccountID == from {
			row.SyncAccountID = to
		}
	}
	return nil
}

func (f *fakeOutboundQueue) ListByAccount(_ context.Context, accountID int64) ([]*syncqueue_entity.OutboundQueueItem, error) {
	out := make([]*syncqueue_entity.OutboundQueueItem, 0, len(f.rows))
	for _, row := range f.rows {
		if row.SyncAccountID == accountID {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeOutboundQueue) ExistsForEntity(_ context.Context, accountID int64, entityType, syncID string) (bool, error) {
	return slices.ContainsFunc(f.rows, func(row *syncqueue_entity.OutboundQueueItem) bool {
		return row.SyncAccountID == accountID && row.EntityType == entityType && row.EntitySyncID == syncID
	}), nil
}

func (f *fakeOutboundQueue) SetBaseVersion(_ context.Context, ids []int64, version int64) error {
	for _, row := range f.rows {
		if slices.Contains(ids, row.ID) {
			row.BaseVersion = version
		}
	}
	return nil
}

func (f *fakeOutboundQueue) DeleteMany(_ context.Context, ids []int64) error {
	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	kept := f.rows[:0]
	for _, row := range f.rows {
		if _, ok := drop[row.ID]; !ok {
			kept = append(kept, row)
		}
	}
	f.rows = kept
	return nil
}

// fakeInboundQueue 另记三个计数，给「读写次数不随队列行数增长」那几条断言用：
// queries 是读语句条数、rowsRead 是读回来的行数、writes 是写语句（每一条都是
// 桌面端一次 BEGIN IMMEDIATE）条数，deletes 是其中纯删除的那些。
type fakeInboundQueue struct {
	rows   []*syncqueue_entity.InboundQueueItem
	nextID int64

	queries  int
	rowsRead int
	writes   int
	deletes  int

	// dequeueErr 非 nil 时按主键出队的那一步失败、队列原样不动。
	dequeueErr error
	// lost 是同一个 harness 里的丢失列表：DiscardToLostChanges 在「一个事务」里写它。
	lost *fakeLostChange
}

// resetCounters 清零计数：预置数据走的 Create 不算进被测那一轮。
func (f *fakeInboundQueue) resetCounters() {
	f.queries, f.rowsRead, f.writes, f.deletes = 0, 0, 0, 0
}

func (f *fakeInboundQueue) Create(_ context.Context, row *syncqueue_entity.InboundQueueItem) error {
	f.writes++
	f.nextID++
	row.ID = f.nextID
	f.rows = append(f.rows, row)
	return nil
}

func (f *fakeInboundQueue) ListByAccount(_ context.Context, accountID int64) ([]*syncqueue_entity.InboundQueueItem, error) {
	return f.list(func(row *syncqueue_entity.InboundQueueItem) bool { return row.SyncAccountID == accountID }), nil
}

func (f *fakeInboundQueue) ListByTypes(_ context.Context, accountID int64, entityTypes []string) ([]*syncqueue_entity.InboundQueueItem, error) {
	return f.list(func(row *syncqueue_entity.InboundQueueItem) bool {
		return row.SyncAccountID == accountID && slices.Contains(entityTypes, row.EntityType)
	}), nil
}

func (f *fakeInboundQueue) ListExpired(_ context.Context, accountID, cutoff int64) ([]*syncqueue_entity.InboundQueueItem, error) {
	return f.list(func(row *syncqueue_entity.InboundQueueItem) bool {
		return row.SyncAccountID == accountID && row.ReceivedAt <= cutoff
	}), nil
}

func (f *fakeInboundQueue) list(match func(*syncqueue_entity.InboundQueueItem) bool) []*syncqueue_entity.InboundQueueItem {
	f.queries++
	out := make([]*syncqueue_entity.InboundQueueItem, 0, len(f.rows))
	for _, row := range f.rows {
		if match(row) {
			out = append(out, row)
		}
	}
	f.rowsRead += len(out)
	return out
}

// ReplaceForEntity 与真仓储同一个语义：删掉同一个同步标识的旧行，新行沿用其中
// 最早的那个收到时间。真仓储先发一条 SELECT MIN(received_at) 读队列再写，这里同样
// 记一次读，否则「读取次数不随队列行数增长」的断言看不见这条读。
func (f *fakeInboundQueue) ReplaceForEntity(_ context.Context, row *syncqueue_entity.InboundQueueItem) error {
	f.queries++
	for _, old := range f.rows {
		if old.SyncAccountID != row.SyncAccountID || old.EntityType != row.EntityType || old.EntitySyncID != row.EntitySyncID {
			continue
		}
		if old.ReceivedAt > 0 && (row.ReceivedAt == 0 || old.ReceivedAt < row.ReceivedAt) {
			row.ReceivedAt = old.ReceivedAt
		}
	}
	f.drop(func(old *syncqueue_entity.InboundQueueItem) bool {
		return old.SyncAccountID == row.SyncAccountID && old.EntityType == row.EntityType && old.EntitySyncID == row.EntitySyncID
	})
	f.nextID++
	row.ID = f.nextID
	f.rows = append(f.rows, row)
	f.writes++
	return nil
}

// DiscardToLostChanges 与真仓储同一个语义：记录与出队在一个事务里同进同退——任一条
// 记录落不下或出队失败，丢失列表与队列都保持原样。
func (f *fakeInboundQueue) DiscardToLostChanges(
	ctx context.Context, ids []int64, lost []*syncqueue_entity.LostChange,
) error {
	if len(ids) == 0 && len(lost) == 0 {
		return nil
	}
	recorded, nextID := len(f.lost.rows), f.lost.nextID
	rollback := func(err error) error {
		f.lost.rows, f.lost.nextID = f.lost.rows[:recorded], nextID
		return err
	}
	for _, row := range lost {
		if err := f.lost.Create(ctx, row); err != nil {
			return rollback(err)
		}
	}
	if f.dequeueErr != nil {
		return rollback(f.dequeueErr)
	}
	f.writes++
	f.deletes++
	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	f.drop(func(row *syncqueue_entity.InboundQueueItem) bool {
		_, ok := drop[row.ID]
		return ok
	})
	return nil
}

func (f *fakeInboundQueue) DeleteByEntity(_ context.Context, accountID int64, kind, syncID string) error {
	f.writes++
	f.deletes++
	f.drop(func(row *syncqueue_entity.InboundQueueItem) bool {
		return row.SyncAccountID == accountID && row.EntityType == kind && row.EntitySyncID == syncID
	})
	return nil
}

func (f *fakeInboundQueue) DeleteMany(_ context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if f.dequeueErr != nil {
		return f.dequeueErr
	}
	f.writes++
	f.deletes++
	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	f.drop(func(row *syncqueue_entity.InboundQueueItem) bool {
		_, ok := drop[row.ID]
		return ok
	})
	return nil
}

func (f *fakeInboundQueue) drop(match func(*syncqueue_entity.InboundQueueItem) bool) {
	kept := f.rows[:0]
	for _, row := range f.rows {
		if !match(row) {
			kept = append(kept, row)
		}
	}
	f.rows = kept
}

// fakeLostChange 记下读回来的行数与删除语句条数（回收只读过期行、批量删）；
// createErr 非 nil 时 Create 失败（createErrFor 非空则只对那个同步标识失败），
// 用来守「先记录丢失、后删除」。
type fakeLostChange struct {
	rows   []*syncqueue_entity.LostChange
	nextID int64

	rowsRead     int
	deletes      int
	createErr    error
	createErrFor string
}

func (f *fakeLostChange) Create(_ context.Context, row *syncqueue_entity.LostChange) error {
	if f.createErr != nil && (f.createErrFor == "" || f.createErrFor == row.EntitySyncID) {
		return f.createErr
	}
	f.nextID++
	if row.ID == 0 {
		row.ID = f.nextID
	}
	f.rows = append(f.rows, row)
	return nil
}

func (f *fakeLostChange) ListByAccount(_ context.Context, accountID int64) ([]*syncqueue_entity.LostChange, error) {
	return f.list(func(row *syncqueue_entity.LostChange) bool { return row.SyncAccountID == accountID }), nil
}

func (f *fakeLostChange) ListExpired(_ context.Context, accountID, cutoff int64) ([]*syncqueue_entity.LostChange, error) {
	return f.list(func(row *syncqueue_entity.LostChange) bool {
		return row.SyncAccountID == accountID && row.Createtime <= cutoff
	}), nil
}

func (f *fakeLostChange) list(match func(*syncqueue_entity.LostChange) bool) []*syncqueue_entity.LostChange {
	out := make([]*syncqueue_entity.LostChange, 0, len(f.rows))
	for _, row := range f.rows {
		if match(row) {
			out = append(out, row)
		}
	}
	f.rowsRead += len(out)
	return out
}

func (f *fakeLostChange) Delete(_ context.Context, id int64) error {
	f.deletes++
	f.drop(map[int64]struct{}{id: {}})
	return nil
}

func (f *fakeLostChange) DeleteMany(_ context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	f.deletes++
	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	f.drop(drop)
	return nil
}

func (f *fakeLostChange) drop(ids map[int64]struct{}) {
	kept := f.rows[:0]
	for _, row := range f.rows {
		if _, ok := ids[row.ID]; !ok {
			kept = append(kept, row)
		}
	}
	f.rows = kept
}

// fakeSyncState 是七张表同步元数据列的内存替身，键是「对象类型:同步标识」。
type fakeSyncState struct {
	meta map[string]syncmeta_entity.SyncMeta
	ids  map[string]int64
	// unowned 按对象类型放「还没归属任何账号」的行，认领一次即清空；
	// claimedBy 记下它们被收进了哪个账号，供断言。
	unowned   map[string][]syncstate_repo.ClaimedRow
	claimedBy map[string]int64
	// hardDeleted 标出「这一类对象是硬删」（成员关系没有 status
	// 软删列）。真仓储的 SaveMeta 是一条 `UPDATE … WHERE sync_id = ?`：行被硬删之后
	// 那条语句命中 0 行，**同步元数据根本落不下去**。替身要是无条件写，就等于凭空给了
	// 这一类一个真实环境里不存在的版本记忆——版本守卫的漏洞在测试里就全都看不见。
	hardDeleted map[string]bool
	// softDeleted 标出「本机这一行已经软删（status = DELETE）」。替身没有业务列，
	// 补删除那条取数在真仓储里按 status 判定，这里用一个显式集合表达同一件事。
	softDeleted map[string]bool
}

func newFakeSyncState() *fakeSyncState {
	return &fakeSyncState{
		meta:        map[string]syncmeta_entity.SyncMeta{},
		ids:         map[string]int64{},
		unowned:     map[string][]syncstate_repo.ClaimedRow{},
		claimedBy:   map[string]int64{},
		hardDeleted: map[string]bool{},
		softDeleted: map[string]bool{},
	}
}

// ClaimForAccount 收两类行：预置的「还没归属任何账号」的那些，以及
// meta 里**属于别的账号**的存活行。后者的版本号一并清零
// 并按 0 交回去当基版本——那是上一个账号那套序列里的坐标。
func (f *fakeSyncState) ClaimForAccount(_ context.Context, kind string, accountID int64, _ ...string) ([]syncstate_repo.ClaimedRow, error) {
	out := append([]syncstate_repo.ClaimedRow(nil), f.unowned[kind]...)
	delete(f.unowned, kind)

	keys := make([]string, 0, len(f.meta))
	for key := range f.meta {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		meta := f.meta[key]
		if !strings.HasPrefix(key, kind+":") {
			continue
		}
		if meta.SyncAccountID == 0 || meta.SyncAccountID == accountID {
			continue
		}
		// 存活判据：本机已软删的行与墓碑不收——给一个账号推它从没有过的墓碑会
		// 永久占掉那个同步标识。
		if meta.SyncDeletedAt != 0 || f.softDeleted[key] {
			continue
		}
		meta.SyncAccountID = accountID
		meta.SyncVersion = 0
		f.meta[key] = meta
		out = append(out, syncstate_repo.ClaimedRow{SyncID: meta.SyncID, Version: 0})
	}

	if len(out) == 0 {
		return nil, nil
	}
	for _, row := range out {
		f.claimedBy[kind+":"+row.SyncID] = accountID
	}
	return out, nil
}

// ResetVersions 清掉某张表上**存活**行的版本号，不分账号（换了一套 server 或换了
// 账号之后，旧序列的版本号既比不了大小，也会把新序列的快照挡在版本守卫外面）。
//
// 软删行的版本号**不清**：那不是一个待重建的坐标，而是「server 见过这一行」这条
// 事实本身，ListUnsyncedTombstones 靠它找出没送达的删除。
func (f *fakeSyncState) ResetVersions(_ context.Context, kind string) error {
	for key, meta := range f.meta {
		if !strings.HasPrefix(key, kind+":") {
			continue
		}
		if meta.SyncDeletedAt != 0 || f.softDeleted[key] {
			continue
		}
		meta.SyncVersion = 0
		f.meta[key] = meta
	}
	return nil
}

// ListUnversioned 列出「server 从没给过版本号」的存活行：版本号为 0 且不是墓碑。
func (f *fakeSyncState) ListUnversioned(_ context.Context, kind string, accountID int64) ([]string, error) {
	var out []string
	for key, meta := range f.meta {
		if !strings.HasPrefix(key, kind+":") || meta.SyncAccountID != accountID {
			continue
		}
		if meta.SyncVersion != 0 || meta.SyncDeletedAt != 0 || meta.SyncID == "" {
			continue
		}
		out = append(out, meta.SyncID)
	}
	sort.Strings(out)
	return out, nil
}

// ListUnsyncedTombstones 列出「本机已软删、但这条删除从没送达 server」的行：
// 有版本号（server 见过它）、sync_deleted_at 仍为 0（墓碑没送达过）、且本机已软删。
func (f *fakeSyncState) ListUnsyncedTombstones(_ context.Context, kind string, accountID int64) ([]syncstate_repo.ClaimedRow, error) {
	var out []syncstate_repo.ClaimedRow
	for key, meta := range f.meta {
		if !strings.HasPrefix(key, kind+":") || meta.SyncAccountID != accountID {
			continue
		}
		if meta.SyncVersion == 0 || meta.SyncDeletedAt != 0 || !f.softDeleted[key] {
			continue
		}
		out = append(out, syncstate_repo.ClaimedRow{SyncID: meta.SyncID, Version: meta.SyncVersion})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SyncID < out[j].SyncID })
	return out, nil
}

func (f *fakeSyncState) key(kind, syncID string) string { return kind + ":" + syncID }

func (f *fakeSyncState) FindLocalID(_ context.Context, kind, syncID string) (int64, error) {
	return f.ids[f.key(kind, syncID)], nil
}

func (f *fakeSyncState) FindVersion(_ context.Context, kind, syncID string) (int64, bool, bool, error) {
	m, ok := f.meta[f.key(kind, syncID)]
	if !ok {
		return 0, false, false, nil
	}
	return m.SyncVersion, m.SyncDeletedAt > 0, true, nil
}

func (f *fakeSyncState) FindRow(context.Context, string, string, any) (bool, error) {
	return false, nil
}

func (f *fakeSyncState) SaveMeta(_ context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if f.hardDeleted[kind] && meta.SyncDeletedAt > 0 {
		// 行已经被硬删，真仓储那条 UPDATE 命中 0 行：什么都没落下。
		delete(f.meta, f.key(kind, syncID))
		return nil
	}
	f.meta[f.key(kind, syncID)] = meta
	return nil
}

// fakeSyncAccounts 是本地账号表的内存替身：把 (server 地址, 远端用户主键) 映射成
// 本机的账号键。生产实现见 sync_account_repo —— 归属判定用的是这个键，不是 server
// 那边的 user_id（两套自建部署的第一个用户都是 1）。
type fakeSyncAccounts struct {
	keys map[string]int64
	next int64
}

func newFakeSyncAccounts() *fakeSyncAccounts {
	return &fakeSyncAccounts{keys: map[string]int64{}}
}

func (f *fakeSyncAccounts) EnsureKey(_ context.Context, serverURL string, remoteUserID int64) (int64, error) {
	key := serverURL + "|" + strconv.FormatInt(remoteUserID, 10)
	if id, ok := f.keys[key]; ok {
		return id, nil
	}
	f.next++
	f.keys[key] = f.next
	return f.next, nil
}

// fakeSettings 是本地 key-value 设置表的内存替身（游标住在这里）。
type fakeSettings struct {
	rows map[string]*app_setting_entity.AppSetting
}

func newFakeSettings() *fakeSettings {
	return &fakeSettings{rows: map[string]*app_setting_entity.AppSetting{}}
}

func (f *fakeSettings) Get(_ context.Context, key string) (*app_setting_entity.AppSetting, error) {
	row, ok := f.rows[key]
	if !ok {
		return nil, nil
	}
	return row, nil
}

func (f *fakeSettings) Set(_ context.Context, s *app_setting_entity.AppSetting) error {
	f.rows[s.Key] = s
	return nil
}

func (f *fakeSettings) Delete(_ context.Context, key string) (int64, error) {
	if _, ok := f.rows[key]; !ok {
		return 0, nil
	}
	delete(f.rows, key)
	return 1, nil
}

func (f *fakeSettings) List(context.Context) ([]*app_setting_entity.AppSetting, error) {
	out := make([]*app_setting_entity.AppSetting, 0, len(f.rows))
	for _, row := range f.rows {
		out = append(out, row)
	}
	return out, nil
}
