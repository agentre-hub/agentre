package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是供应商（载荷带密钥的对象）那组用例的舞台：一个按真实规则应答的账号
// （版本序列、游标、冲突时后到者胜）、一台本机（真的 llmProviderAdapter，加上内存里的
// 供应商行、钥匙串与队列）。断言因此落在「账号里这把 key 还在不在」这类结果上。

// accountServer 是 server 那一侧：只保留每一行的当前版本，按版本升序增量应答。
type accountServer struct {
	*fakeTransport
	rows map[string]*syncwire.PullItem
	head int64
	// pulls 是每一次下行的 (游标, 条数)；onPull 可以让某一次失败。
	pulls  []pullCall
	onPull func(pullCall) error
}

type pullCall struct {
	cursor int64
	limit  int
}

func newAccountServer() *accountServer {
	return &accountServer{fakeTransport: &fakeTransport{}, rows: map[string]*syncwire.PullItem{}}
}

// put 写入一行的新版本，返回版本号。
func (a *accountServer) put(kind, syncID, payload string) int64 {
	a.head++
	a.rows[kind+":"+syncID] = &syncwire.PullItem{
		Kind: kind, SyncID: syncID, Payload: json.RawMessage(payload),
		Version: a.head, UpdatedAt: 1, OriginFingerprint: "fp-other",
	}
	return a.head
}

// tombstone 落一条墓碑。server 上的墓碑留着最后一版正文。
func (a *accountServer) tombstone(kind, syncID string) int64 {
	a.head++
	row := a.rows[kind+":"+syncID]
	row.Version, row.DeletedAt = a.head, 1700
	return a.head
}

func (a *accountServer) SyncPull(_ context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	call := pullCall{cursor: cursor, limit: limit}
	a.pulls = append(a.pulls, call)
	if a.onPull != nil {
		if err := a.onPull(call); err != nil {
			return nil, err
		}
	}
	page := &syncwire.PullPage{Items: []syncwire.PullItem{}, NextCursor: cursor}
	for _, row := range a.rows {
		if row.Version > cursor {
			page.Items = append(page.Items, *row)
		}
	}
	sort.Slice(page.Items, func(i, j int) bool { return page.Items[i].Version < page.Items[j].Version })
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
	}
	page.HasMore = len(page.Items) == limit
	if len(page.Items) == 0 {
		if cursor > a.head {
			return nil, localsync.ErrCursorUnknown
		}
		return page, nil
	}
	page.NextCursor = page.Items[len(page.Items)-1].Version
	return page, nil
}

func (a *accountServer) SyncPush(ctx context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	if a.results != nil {
		return a.fakeTransport.SyncPush(ctx, items)
	}
	a.pushed = append(a.pushed, append([]syncwire.PushItem(nil), items...))
	out := make([]syncwire.PushResult, 0, len(items))
	for _, it := range items {
		key := it.Kind + ":" + it.SyncID
		res := syncwire.PushResult{SyncID: it.SyncID, Kind: it.Kind, Status: syncwire.PushStatusAccepted}
		if old := a.rows[key]; old != nil {
			if old.DeletedAt > 0 && it.DeletedAt == 0 {
				res.Status, res.Reason, res.Version = syncwire.PushStatusRejected, syncwire.PushRejectReasonDeleted, old.Version
				out = append(out, res)
				continue
			}
			if it.BaseVersion == 0 || it.BaseVersion != old.Version {
				res.Status, res.OverwrittenVersion = syncwire.PushStatusConflict, old.Version
				res.OverwrittenPayload = old.Payload
			}
		}
		a.head++
		a.rows[key] = &syncwire.PullItem{
			Kind: it.Kind, SyncID: it.SyncID, Payload: it.Payload, Version: a.head,
			UpdatedAt: it.UpdatedAt, DeletedAt: it.DeletedAt, OriginFingerprint: "fp-me",
		}
		res.Version = a.head
		out = append(out, res)
	}
	return out, nil
}

// provider 是账号里这家供应商现在的样子。
func (a *accountServer) provider(t *testing.T, syncID string) syncwire.LLMProviderPayload {
	t.Helper()
	row := a.rows[syncwire.KindLLMProvider+":"+syncID]
	require.NotNil(t, row, "账号里没有 %s", syncID)
	var p syncwire.LLMProviderPayload
	require.NoError(t, json.Unmarshal(row.Payload, &p))
	return p
}

// pushedProvider 报告这家供应商有没有被推过。
func (a *accountServer) pushedProvider(syncID string) bool {
	for _, batch := range a.pushed {
		for _, it := range batch {
			if it.Kind == syncwire.KindLLMProvider && it.SyncID == syncID {
				return true
			}
		}
	}
	return false
}

// errLocked 是钥匙串读写失败。
var errLocked = errors.New("keychain locked")

// flakyKeychain 可以按操作失败；failSetFor 非空时只有写那个槽位失败。
type flakyKeychain struct {
	keychain.Keychain
	failGet, failSet bool
	failSetFor       string
}

func (k *flakyKeychain) Get(account string) (string, error) {
	if k.failGet {
		return "", errLocked
	}
	return k.Keychain.Get(account)
}

func (k *flakyKeychain) Set(account, secret string) error {
	if k.failSet || k.failSetFor != "" && strings.Contains(account, k.failSetFor) {
		return errLocked
	}
	return k.Keychain.Set(account, secret)
}

// crashed 是模拟「应用在这一步停掉」的 panic 值。
type crashed struct{}

// memProviders 是供应商仓储的内存替身。钥匙串与行的先后次序与真仓储的 UpsertFromSync
// 一致（那个次序由 llm_provider_repo 自己的用例钉着）：读旧 key → 写行 → 提交前删旧 key
// → 提交 → 写新 key。
type memProviders struct {
	llm_provider_repo.LLMProviderRepo
	rows   map[string]llm_provider_entity.LLMProvider
	models map[string][]*llm_provider_model_entity.LLMProviderModel
	kc     *flakyKeychain
	state  *fakeSyncState
	nextID int64
	// crashAt 指定 UpsertFromSync 停在哪一步，停一次就清掉；upserts 记调用次数。
	crashAt string
	upserts int
	// upsertErr 非 nil 时写库失败（还没碰钥匙串）。
	upsertErr error
}

func (m *memProviders) crash(at string) {
	if m.crashAt == at {
		m.crashAt = ""
		panic(crashed{})
	}
}

func (m *memProviders) key(providerKey string) (string, error) {
	v, err := m.kc.Get(keychain.LLMProviderAPIKeyAccount(providerKey))
	if errors.Is(err, keychain.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", errors.Join(llm_provider_repo.ErrKeychainUnavailable, err)
	}
	return v, nil
}

func (m *memProviders) CheckKeyStore(_ context.Context, providerKey string) error {
	_, err := m.key(providerKey)
	return err
}

func (m *memProviders) FindByKey(_ context.Context, providerKey string) (*llm_provider_entity.LLMProvider, error) {
	row, ok := m.rows[providerKey]
	if !ok {
		return nil, nil
	}
	key, err := m.key(providerKey)
	if err != nil {
		return nil, err
	}
	row.APIKey = key
	return &row, nil
}

func (m *memProviders) ListModels(_ context.Context, id int64) ([]*llm_provider_model_entity.LLMProviderModel, error) {
	for key, row := range m.rows {
		if row.ID == id {
			return m.models[key], nil
		}
	}
	return nil, nil
}

func (m *memProviders) UpsertFromSync(
	_ context.Context, p *llm_provider_entity.LLMProvider,
	models []*llm_provider_model_entity.LLMProviderModel, reachMode, reachDevicesJSON string,
) error {
	m.upserts++
	if _, err := m.key(p.ProviderKey); err != nil {
		return err
	}
	if m.upsertErr != nil {
		return m.upsertErr
	}
	slot := keychain.LLMProviderAPIKeyAccount(p.ProviderKey)
	_ = m.kc.Delete(slot)
	m.crash("after-delete")
	m.store(*p, reachMode, reachDevicesJSON, models)
	m.crash("after-commit")
	if p.APIKey != "" {
		if err := m.kc.Set(slot, p.APIKey); err != nil {
			return errors.Join(llm_provider_repo.ErrKeychainUnavailable, err)
		}
	}
	m.crash("after-set")
	return nil
}

// store 写入一行（不含 key），新行的同步元数据是零值。
func (m *memProviders) store(
	row llm_provider_entity.LLMProvider, reachMode, reachDevicesJSON string,
	models []*llm_provider_model_entity.LLMProviderModel,
) {
	if old, ok := m.rows[row.ProviderKey]; ok {
		row.ID = old.ID
	} else {
		m.nextID++
		row.ID = m.nextID
	}
	row.APIKey, row.SyncID = "", row.ProviderKey
	row.ReachMode, row.ReachDevicesJSON = reachMode, reachDevicesJSON
	m.rows[row.ProviderKey], m.models[row.ProviderKey] = row, models
	stateKey := m.state.key(syncwire.KindLLMProvider, row.ProviderKey)
	if _, ok := m.state.meta[stateKey]; !ok {
		m.state.meta[stateKey] = syncmeta_entity.SyncMeta{SyncID: row.ProviderKey}
	}
}

func (m *memProviders) DeleteWithModels(_ context.Context, id int64) error {
	for key, row := range m.rows {
		if row.ID == id {
			row.Status = consts.DELETE
			m.rows[key] = row
			m.state.softDeleted[m.state.key(syncwire.KindLLMProvider, key)] = true
			_ = m.kc.Delete(keychain.LLMProviderAPIKeyAccount(key))
		}
	}
	return nil
}

// providerState 让同步元数据替身认得内存里的供应商行。
type providerState struct {
	*fakeSyncState
	providers *memProviders
	// crashAfterSave 让下一次写同步元数据之后停掉；saveErr 让它失败。
	crashAfterSave bool
	saveErr        error
}

func (s *providerState) FindRow(_ context.Context, kind, syncID string, dest any) (bool, error) {
	row, ok := s.providers.rows[syncID]
	if kind != syncwire.KindLLMProvider || !ok {
		return false, nil
	}
	*dest.(*llm_provider_entity.LLMProvider) = row
	return true, nil
}

func (s *providerState) SaveMeta(ctx context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	if err := s.fakeSyncState.SaveMeta(ctx, kind, syncID, meta); err != nil {
		return err
	}
	if s.crashAfterSave {
		s.crashAfterSave = false
		panic(crashed{})
	}
	return nil
}

// ClaimForAccount 与真仓储一样也收「行在、还没有归属」的供应商（落地到一半的新行）。
func (s *providerState) ClaimForAccount(ctx context.Context, kind string, accountID int64, except ...string) ([]syncstate_repo.ClaimedRow, error) {
	for key, meta := range s.meta {
		if kind == syncwire.KindLLMProvider && strings.HasPrefix(key, kind+":") &&
			meta.SyncAccountID == 0 && meta.SyncDeletedAt == 0 && !s.softDeleted[key] {
			s.unowned[kind] = append(s.unowned[kind], syncstate_repo.ClaimedRow{SyncID: meta.SyncID, Version: meta.SyncVersion})
			meta.SyncAccountID = accountID
			s.meta[key] = meta
		}
	}
	return s.fakeSyncState.ClaimForAccount(ctx, kind, accountID, except...)
}

// 下面三个替身把每一次写进 SQLite 的文本都记下来。
type tracedInbound struct {
	*fakeInboundQueue
	w *providerWorld
}

func (q *tracedInbound) ReplaceForEntity(ctx context.Context, row *syncqueue_entity.InboundQueueItem) error {
	if q.w.queueErr != nil {
		return q.w.queueErr
	}
	q.w.trace(row)
	return q.fakeInboundQueue.ReplaceForEntity(ctx, row)
}

func (q *tracedInbound) DiscardToLostChanges(ctx context.Context, ids []int64, lost []*syncqueue_entity.LostChange) error {
	for _, row := range lost {
		q.w.trace(row)
	}
	return q.fakeInboundQueue.DiscardToLostChanges(ctx, ids, lost)
}

type tracedLost struct {
	*fakeLostChange
	w *providerWorld
}

func (l *tracedLost) Create(ctx context.Context, row *syncqueue_entity.LostChange) error {
	l.w.trace(row)
	return l.fakeLostChange.Create(ctx, row)
}

// providerWorld 是一台登录着账号 7 的本机，加上它的账号。
type providerWorld struct {
	*harness
	t         *testing.T
	ctx       context.Context
	account   *accountServer
	providers *memProviders
	kc        *flakyKeychain
	meta      *providerState
	logs      *observer.ObservedLogs
	settings  *fakeSettings
	// persisted 是写进 SQLite 的每一段文本；emitted 是推给界面的通知。
	persisted []string
	emitted   [][]string
	// queueErr 让写暂缓队列失败。
	queueErr error
}

func newProviderWorld(t *testing.T) *providerWorld {
	t.Helper()
	h := newHarness(t, true)
	w := &providerWorld{harness: h, t: t, account: newAccountServer(), settings: newFakeSettings()}
	w.kc = &flakyKeychain{Keychain: keychain.NewMemory()}
	w.providers = &memProviders{
		rows: map[string]llm_provider_entity.LLMProvider{}, kc: w.kc, state: h.state,
		models: map[string][]*llm_provider_model_entity.LLMProviderModel{},
	}
	w.meta = &providerState{fakeSyncState: h.state, providers: w.providers}

	prev := llm_provider_repo.LLMProvider()
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
	llm_provider_repo.RegisterLLMProvider(w.providers)
	syncstate_repo.RegisterSyncState(w.meta)
	syncqueue_repo.RegisterInboundQueue(&tracedInbound{fakeInboundQueue: h.inbound, w: w})
	syncqueue_repo.RegisterLostChange(&tracedLost{fakeLostChange: h.lost, w: w})
	app_setting_repo.RegisterAppSetting(w.settings)

	core, logs := observer.New(zapcore.DebugLevel)
	w.logs = logs
	w.ctx = logger.WithContextLogger(context.Background(), zap.New(core))
	w.restart()
	return w
}

func (w *providerWorld) trace(row any) {
	body, err := json.Marshal(row)
	require.NoError(w.t, err)
	w.persisted = append(w.persisted, string(body))
}

// restart 换一个新的引擎，落盘的东西（行、队列、设置、钥匙串）原样留着。
func (w *providerWorld) restart() {
	w.svc = &service{
		adapters: map[string]adapter{
			w.adapter.kind():         w.adapter,
			syncwire.KindLLMProvider: &llmProviderAdapter{},
		},
		now:        func() int64 { return w.nowMs },
		background: func(f func()) { f() },
		transport:  w.account,
	}
	w.svc.SetEmitter(func(kinds []string) { w.emitted = append(w.emitted, kinds) })
}

// poll 跑一轮轮询。
func (w *providerWorld) poll() error { return w.svc.SyncOnce(w.ctx) }

// crashDuring 跑 f，要求它停在预设的那一步，然后重启引擎。
func (w *providerWorld) crashDuring(f func()) {
	w.t.Helper()
	func() {
		defer func() {
			w.t.Helper()
			require.Equal(w.t, crashed{}, recover(), "应该停在预设的那一步")
		}()
		f()
	}()
	w.restart()
}

// offline 在这段时间里让一切请求失败。
func (w *providerWorld) offline(f func()) {
	w.account.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) { return nil, errors.New("offline") }
	w.account.onPull = func(pullCall) error { return errors.New("offline") }
	f()
	w.account.results, w.account.onPull = nil, nil
}

// edit 是一次本地编辑：改 base URL，newKey 非空时连 key 一起换（与 llm_provider_svc.Update 同义）。
func (w *providerWorld) edit(syncID, baseURL, newKey string) {
	w.t.Helper()
	w.editLocally(syncID, baseURL, newKey)
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: syncwire.KindLLMProvider, Op: OpUpdate,
		Meta: w.state.meta[w.state.key(syncwire.KindLLMProvider, syncID)],
	})
}

func (w *providerWorld) editLocally(syncID, baseURL, newKey string) {
	w.t.Helper()
	row, ok := w.providers.rows[syncID]
	require.True(w.t, ok, "本机没有 %s", syncID)
	row.BaseURL = baseURL
	w.providers.rows[syncID] = row
	if newKey != "" {
		w.setKey(syncID, newKey)
	}
}

// remove 是一次本地删除。
func (w *providerWorld) remove(syncID string) {
	w.t.Helper()
	require.NoError(w.t, w.providers.DeleteWithModels(w.ctx, w.providers.rows[syncID].ID))
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: syncwire.KindLLMProvider, Op: OpDelete,
		Meta: w.state.meta[w.state.key(syncwire.KindLLMProvider, syncID)],
	})
}

func (w *providerWorld) setKey(syncID, key string) {
	w.t.Helper()
	require.NoError(w.t, w.kc.Keychain.Set(keychain.LLMProviderAPIKeyAccount(syncID), key))
}

// localKey 是这家供应商在钥匙串里的 key，没有就是空串。
func (w *providerWorld) localKey(syncID string) string {
	w.t.Helper()
	v, err := w.kc.Keychain.Get(keychain.LLMProviderAPIKeyAccount(syncID))
	if !errors.Is(err, keychain.ErrNotFound) {
		require.NoError(w.t, err)
	}
	return v
}

func (w *providerWorld) version(syncID string) int64 {
	return w.state.meta[w.state.key(syncwire.KindLLMProvider, syncID)].SyncVersion
}

// requireSynced 断言本机已经是账号那一版：设置、key、版本都对，也没有等着重取的行。
func (w *providerWorld) requireSynced(syncID, baseURL, key string) {
	w.t.Helper()
	row, ok := w.providers.rows[syncID]
	require.True(w.t, ok)
	assert.Equal(w.t, baseURL, row.BaseURL)
	assert.Equal(w.t, key, w.localKey(syncID))
	assert.Equal(w.t, w.account.rows[syncwire.KindLLMProvider+":"+syncID].Version, w.version(syncID))
	assert.Empty(w.t, w.queuedInbound(syncID))
}

func (w *providerWorld) queuedInbound(syncID string) []*syncqueue_entity.InboundQueueItem {
	var out []*syncqueue_entity.InboundQueueItem
	for _, row := range w.inbound.rows {
		if row.EntityType == syncwire.KindLLMProvider && row.EntitySyncID == syncID {
			out = append(out, row)
		}
	}
	return out
}

// requireNoKeyAnywhere 断言写进 SQLite 的文本、日志、通知与 Status 都不含任何 key。
// 每一把测试 key 都带 sk- 前缀。
func (w *providerWorld) requireNoKeyAnywhere() {
	w.t.Helper()
	var texts []string
	texts = append(texts, w.persisted...)
	for _, row := range w.settings.rows {
		texts = append(texts, row.Value)
	}
	for _, text := range texts {
		assert.NotContains(w.t, text, "api_key")
	}
	for _, entry := range w.logs.All() {
		body, err := json.Marshal(entry.ContextMap())
		require.NoError(w.t, err)
		texts = append(texts, entry.Message+string(body))
	}
	for _, kinds := range w.emitted {
		texts = append(texts, kinds...)
	}
	status, err := w.svc.Status(w.ctx)
	require.NoError(w.t, err)
	body, err := json.Marshal(status)
	require.NoError(w.t, err)
	for _, text := range append(texts, string(body)) {
		assert.NotContains(w.t, text, "sk-")
	}
}

// providerJSON 是一份完整的供应商载荷。
func providerJSON(t *testing.T, baseURL, key string) string {
	t.Helper()
	body, err := json.Marshal(syncwire.LLMProviderPayload{
		Name: "Primary", Type: string(llm_provider_entity.TypeAnthropic), BaseURL: baseURL, APIKey: key,
		Enabled: true, Models: []syncwire.LLMProviderModel{}, Reach: syncwire.LLMProviderReach{Mode: syncwire.ReachAny},
	})
	require.NoError(t, err)
	return string(body)
}

// putProvider 在账号里写入 prov 的新一版。
func (w *providerWorld) putProvider(syncID, baseURL, key string) int64 {
	w.t.Helper()
	return w.account.put(syncwire.KindLLMProvider, syncID, providerJSON(w.t, baseURL, key))
}

// seedProvider 让账号与本机都有这家供应商的同一版。
func (w *providerWorld) seedProvider(syncID, baseURL, key string) int64 {
	w.t.Helper()
	version := w.putProvider(syncID, baseURL, key)
	require.NoError(w.t, w.poll())
	w.requireSynced(syncID, baseURL, key)
	return version
}
