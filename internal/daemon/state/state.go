package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// CurrentSchemaVersion is the schemaVersion value written to state.json.
// Increment on any incompatible on-disk layout change.
const CurrentSchemaVersion = 1

const stateFileName = "state.json"

func newInstanceUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Load reads <dir>/state.json. When absent, a fresh default state is written and
// returned. When schemaVersion does not match CurrentSchemaVersion the call
// returns an error containing "schemaVersion" rather than silently migrating.
// An existing file is never written here; fields this version does not know are
// ignored and go away with the next write.
func Load(dir string) (*State, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir state dir: %w", err)
	}
	path := filepath.Join(dir, stateFileName)
	b, err := os.ReadFile(path) //nolint:gosec // path is derived from caller-controlled data dir, not request input
	if errors.Is(err, os.ErrNotExist) {
		uuid, err := newInstanceUUID()
		if err != nil {
			return nil, err
		}
		st := NewDefault(uuid)
		st.dir = dir
		if err := st.Save(); err != nil {
			return nil, err
		}
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read state.json: %w", err)
	}

	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("parse state.json: %w", err)
	}
	if st.SchemaVersion != CurrentSchemaVersion {
		return nil, fmt.Errorf(
			"state.json schemaVersion %d does not match expected %d; refusing to auto-migrate",
			st.SchemaVersion, CurrentSchemaVersion,
		)
	}
	if st.PairedPeers == nil {
		st.PairedPeers = map[string]PairedPeer{}
	}
	if st.LLMProviders == nil {
		st.LLMProviders = map[string]LLMProviderMeta{}
	}
	st.dir = dir
	st.mu = &sync.RWMutex{}
	return &st, nil
}

// Mutate calls fn while holding the write lock. fn must not panic (panics leave
// the mutex locked). Do not call Save inside fn.
func (s *State) Mutate(fn func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

// Dir returns the directory that state was loaded from. Useful for co-locating
// sockets, certs, and log files next to state.json.
func (s *State) Dir() string { return s.dir }

// InstanceUUID returns the stable daemon identity UUID written to state.json
// on first boot. Safe for concurrent reads.
func (s *State) InstanceUUID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.DaemonInstanceUUID
}

// IsLoggedIn reports whether this daemon belongs to an account.
func (s *State) IsLoggedIn() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.AccountID != ""
}

// AccountKey 认定这台 daemon 此刻所属的账号,只用来比较是否同一个;空串 = 未登录。
// AccountID 是各 server 自己的用户编号,两台 server 上可能相同,所以连 server 一起认。
func (s *State) AccountKey() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.accountKeyLocked()
}

func (s *State) accountKeyLocked() string {
	if s.AccountID == "" {
		return ""
	}
	return s.AccountServerURL + "\n" + s.AccountID
}

// AccountConnection 交回此刻的账号连接(见类型注释)。刷新凭据不换连接。
func (s *State) AccountConnection() AccountConnection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.accountConnectionLocked()
}

func (s *State) accountConnectionLocked() AccountConnection {
	return AccountConnection{key: s.accountKeyLocked(), logins: s.logins}
}

// GateAccountProviders 装上「账号供应商元数据此刻能不能用」的判断。判断为否时,之后的
// Snapshot 一律查不到账号供应商(内存与盘上的内容都不动),本机添加的不受影响。
func (s *State) GateAccountProviders(usable func() bool) {
	s.Mutate(func(st *State) { st.accountDataUsable = usable })
}

// OnAccountChange 注册账号状态变化观察者（登出、切换账号、新登录或采纳盘上登录）。
// 回调在释放内部锁之后同步执行，回调内可安全读取 State。
func (s *State) OnAccountChange(fn func()) {
	if fn == nil {
		return
	}
	s.Mutate(func(st *State) {
		st.accountObservers = append(st.accountObservers, fn)
	})
}

func (s *State) notifyAccountChange() {
	s.mu.RLock()
	observers := append([]func(){(nil)}[:0], s.accountObservers...)
	s.mu.RUnlock()
	for _, fn := range observers {
		fn()
	}
}

// Login records the opaque account identity and the refreshable credential
// obtained from the device flow. Switching to a different account drops the
// previous account's plugin secrets, ext session owners, and app agent grants.
func (s *State) Login(accountID string, credential AccountCredential) {
	s.Mutate(func(st *State) {
		if st.AccountID != "" && st.AccountID != accountID {
			st.PluginSecrets = nil
			st.ExtSessions = nil
			st.Apps = clearAppAgentGrantsMap(st.Apps)
		}
		st.AccountID = accountID
		st.Credential = credential
		st.logins++
	})
	s.notifyAccountChange()
}

// Logout returns the daemon to its pairing-only state (R19). It is
// intentionally a state-only operation.
//
// 它按「留下什么」写，而不是「删掉什么」——这个方向不是风格问题。逐个列举要清的
// 字段时，**新加的账号绑定字段默认被留下**，而那正是本方法两次漏掉东西的原因：
// accountServerURL（登录时由 login 写入，logout 从没清过，于是 run 的持久化回退会把
// 一台已经离开账号的机器又指回旧 server）与 llmProviders（enginesnapshot 从账号
// 拉下来的整份供应商元数据）。倒过来写之后，往 State 上加字段的默认
// 结局是「跟着登录一起走」，要留下必须在这里明写并说明理由。
//
// 留下的只有与账号无关的本机状态：结构版本、这台机器的身份、监听配置、LAN 配对
// （R19 的「回到只有配对的状态」指的就是它）、本机偏好。
func (s *State) Logout() {
	s.Mutate(func(st *State) {
		kept := State{
			SchemaVersion:      st.SchemaVersion,
			DaemonInstanceUUID: st.DaemonInstanceUUID,
			Listen:             st.Listen,
			PairedPeers:        st.PairedPeers,
			Preferences:        st.Preferences,
			// 本机添加的供应商不来自账号:用户在这台机器上的明确操作,离开账号也留着。
			LocalLLMProviders: st.LocalLLMProviders,
			// 程序应用与它的密钥归属设备而非账号:离开账号继续保留,只清掉属于上一账号的
			// agent 授权(agent_sync_ids 不再有效)。
			Apps:       clearAppAgentGrantsMap(st.Apps),
			AppSecrets: cloneNestedSecrets(st.AppSecrets),
			// 两个未导出字段是这份 State 与磁盘、与自己那把锁的绑定，不属于状态本身。
			// 锁必须是同一个指针：Mutate 正持着它，换掉就解不开了。
			mu:  st.mu,
			dir: st.dir,
			// 这两个归这个进程,不随账号走:登录次数继续往上数,判断账号数据能不能用的
			// 那一个由 daemon 只装一次。
			logins:            st.logins,
			accountDataUsable: st.accountDataUsable,
			accountObservers:  st.accountObservers,
		}
		if kept.PairedPeers == nil {
			kept.PairedPeers = map[string]PairedPeer{}
		}
		// Load 保证这两张表非 nil（调用方直接往里写），清空之后也得守住这条。
		kept.LLMProviders = map[string]LLMProviderMeta{}
		*st = kept
	})
	s.notifyAccountChange()
}

// AdoptLoginFromDisk re-reads state.json and adopts an account claim that
// appeared there while this in-memory state was still logged out. It reports
// whether a claim was adopted.
//
// This exists because `agentred login` is a separate process: it writes the
// credential to state.json and exits, so a daemon that was started before the
// login holds a stale in-memory copy and would otherwise stay logged out — and
// therefore off the relay — until the next restart.
//
// It is deliberately one-way and claim-only: an already-claimed state is left
// untouched (this process owns its own claim, including a refresh rotation it
// has not flushed yet), and nothing outside the claim is read back from disk.
func (s *State) AdoptLoginFromDisk() (bool, error) {
	if s.IsLoggedIn() {
		return false, nil
	}
	dir := s.Dir()
	if dir == "" {
		return false, errors.New("state: dir not bound; load via Load(dir) first")
	}
	// 直接读文件而不是走 Load：Load 在文件缺失时会写一份带**新** UUID 的默认状态，
	// 那会把这个 daemon 的身份换掉。这里只想看一眼盘上有没有登录，不该有任何写入。
	b, err := os.ReadFile(filepath.Join(dir, stateFileName)) //nolint:gosec // 与 Load 同一路径，来自数据目录而非请求输入
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read state.json: %w", err)
	}
	var onDisk State
	if err := json.Unmarshal(b, &onDisk); err != nil {
		return false, fmt.Errorf("parse state.json: %w", err)
	}
	if onDisk.SchemaVersion != CurrentSchemaVersion {
		return false, fmt.Errorf(
			"state.json schemaVersion %d does not match expected %d; refusing to adopt its login",
			onDisk.SchemaVersion, CurrentSchemaVersion,
		)
	}
	// onDisk 是 Unmarshal 出来的，mu 为 nil —— 只能直接读字段，不能调它的方法。
	if onDisk.AccountID == "" {
		return false, nil
	}

	adopted := false
	s.Mutate(func(st *State) {
		// 再查一次：读盘这段时间里本进程可能已经自己完成了登录（比如 RPC 触发的
		// 登录），那份是更新的，不能被盘上这份盖掉。
		if st.AccountID != "" {
			return
		}
		st.AccountID = onDisk.AccountID
		st.AccountServerURL = onDisk.AccountServerURL
		st.Credential = onDisk.Credential
		st.logins++
		adopted = true
	})
	if adopted {
		s.notifyAccountChange()
	}
	return adopted, nil
}

// Snapshot returns a deep copy safe for read-only callers. The returned
// value's internal mutex is nil; calling Mutate or Save on a snapshot will
// panic by design (snapshots are read-only).
func (s *State) Snapshot() State {
	// 先问能不能用再拿锁:判断那一侧会反过来读 state。
	s.mu.RLock()
	usable := s.accountDataUsable
	s.mu.RUnlock()
	hidden := usable != nil && !usable()

	s.mu.RLock()
	defer s.mu.RUnlock()
	out := *s
	out.accountProvidersHidden = hidden
	// Drop the lock pointer on the copy so the snapshot cannot share the
	// live state's mutex. Snapshots are strictly read-only data bags.
	out.mu = nil
	out.PairedPeers = make(map[string]PairedPeer, len(s.PairedPeers))
	for k, v := range s.PairedPeers {
		out.PairedPeers[k] = v
	}
	out.LLMProviders = cloneLLMProviders(s.LLMProviders)
	out.LocalLLMProviders = cloneLocalLLMProviders(s.LocalLLMProviders)
	out.DirectCredentials = maps.Clone(s.DirectCredentials)
	out.BackendCredentials = maps.Clone(s.BackendCredentials)
	out.PluginSecrets = clonePluginSecrets(s.PluginSecrets)
	out.Apps = cloneAppRecords(s.Apps)
	out.AppSecrets = cloneNestedSecrets(s.AppSecrets)
	out.ExtSessions = maps.Clone(s.ExtSessions)
	out.HermesIdentities = maps.Clone(s.HermesIdentities)
	return out
}

// EnsureDirectCredential returns the local direct credential on file for the
// desktop fingerprint under accountID. When none is on file for that account
// it records candidate instead and persists it before returning, so a
// credential is never handed out that a restart would forget; issued reports
// that. It records nothing unless the state still belongs to accountID.
func (s *State) EnsureDirectCredential(fingerprint, accountID, candidate string) (credential string, issued bool, err error) {
	if s.dir == "" {
		return "", false, errors.New("state: dir not bound; load via Load(dir) first")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if accountID == "" || s.AccountID != accountID {
		return "", false, errors.New("state: not logged into the account the credential would be issued for")
	}
	if existing, ok := s.DirectCredentials[fingerprint]; ok && existing.AccountID == accountID {
		return existing.Credential, false, nil
	}
	replacement := maps.Clone(s.DirectCredentials)
	if replacement == nil {
		replacement = map[string]DirectCredential{}
	}
	replacement[fingerprint] = DirectCredential{Credential: candidate, AccountID: accountID}
	if err := s.replaceDirectCredentialsLocked(replacement); err != nil {
		return "", false, err
	}
	return candidate, true, nil
}

// DeleteDirectCredentials removes the local direct credentials of the named
// desktop fingerprints and persists the result. Unknown fingerprints are
// ignored; when nothing is removed nothing is written.
func (s *State) DeleteDirectCredentials(fingerprints ...string) error {
	if s.dir == "" {
		return errors.New("state: dir not bound; load via Load(dir) first")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	replacement := maps.Clone(s.DirectCredentials)
	for _, fingerprint := range fingerprints {
		delete(replacement, fingerprint)
	}
	if len(replacement) == len(s.DirectCredentials) {
		return nil
	}
	return s.replaceDirectCredentialsLocked(replacement)
}

// replaceDirectCredentialsLocked writes state.json with replacement and only
// then swaps it in, so a failed write leaves memory matching disk.
func (s *State) replaceDirectCredentialsLocked(replacement map[string]DirectCredential) error {
	next := *s
	next.DirectCredentials = replacement
	if err := writeStateFile(s.dir, &next); err != nil {
		return err
	}
	s.DirectCredentials = replacement
	return nil
}

// BackendCredential returns the secret stored in a backend credential slot.
func (s *State) BackendCredential(account string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	secret, ok := s.BackendCredentials[account]
	return secret, ok
}

// SetBackendCredential stores secret in the slot and persists it before the
// live state changes, so a failed write never reports a secret that a restart
// would forget.
func (s *State) SetBackendCredential(account, secret string) error {
	return s.persistChange(func(next *State) {
		next.BackendCredentials = maps.Clone(next.BackendCredentials)
		if next.BackendCredentials == nil {
			next.BackendCredentials = map[string]string{}
		}
		next.BackendCredentials[account] = secret
	})
}

// DeleteBackendCredential removes the slot and persists the result. An empty
// slot is not an error and writes nothing.
func (s *State) DeleteBackendCredential(account string) error {
	if _, ok := s.BackendCredential(account); !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		next.BackendCredentials = maps.Clone(next.BackendCredentials)
		delete(next.BackendCredentials, account)
	})
}

// HermesIdentity returns the recorded login identity of a normalized serve URL.
func (s *State) HermesIdentity(normalizedURL string) (HermesIdentity, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	identity, ok := s.HermesIdentities[normalizedURL]
	return identity, ok
}

// SetHermesIdentity records the login identity of a normalized serve URL.
func (s *State) SetHermesIdentity(normalizedURL string, identity HermesIdentity) error {
	return s.persistChange(func(next *State) {
		next.HermesIdentities = maps.Clone(next.HermesIdentities)
		if next.HermesIdentities == nil {
			next.HermesIdentities = map[string]HermesIdentity{}
		}
		next.HermesIdentities[normalizedURL] = identity
	})
}

// DeleteHermesIdentity forgets the login identity of a normalized serve URL.
func (s *State) DeleteHermesIdentity(normalizedURL string) error {
	if _, ok := s.HermesIdentity(normalizedURL); !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		next.HermesIdentities = maps.Clone(next.HermesIdentities)
		delete(next.HermesIdentities, normalizedURL)
	})
}

// PluginSecret 读取指定插件在本机保存的单个密钥值。
func (s *State) PluginSecret(syncID, key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.PluginSecrets == nil {
		return "", false
	}
	v, ok := s.PluginSecrets[syncID][key]
	return v, ok
}

// SetPluginSecret 写入指定插件的单个密钥并先以 0600 落盘 state.json，落盘失败时内存不变。
func (s *State) SetPluginSecret(syncID, key, value string) error {
	if syncID == "" || key == "" {
		return errors.New("state: plugin secret syncID and key are required")
	}
	return s.persistPluginSecrets(func(cur map[string]map[string]string) map[string]map[string]string {
		next := clonePluginSecrets(cur)
		if next == nil {
			next = map[string]map[string]string{}
		}
		if next[syncID] == nil {
			next[syncID] = map[string]string{}
		}
		next[syncID][key] = value
		return next
	})
}

// DeletePluginSecret 删除指定插件的单个密钥；键不存在时为空操作不写盘。
func (s *State) DeletePluginSecret(syncID, key string) error {
	if _, ok := s.PluginSecret(syncID, key); !ok {
		return nil
	}
	return s.persistPluginSecrets(func(cur map[string]map[string]string) map[string]map[string]string {
		next := clonePluginSecrets(cur)
		if bucket := next[syncID]; bucket != nil {
			delete(bucket, key)
			if len(bucket) == 0 {
				delete(next, syncID)
			}
		}
		if len(next) == 0 {
			return nil
		}
		return next
	})
}

// DeleteAllPluginSecrets 删除单个插件在本机的全部密钥（卸载或快照移除该插件时调用）。
func (s *State) DeleteAllPluginSecrets(syncID string) error {
	s.mu.RLock()
	_, ok := s.PluginSecrets[syncID]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return s.persistPluginSecrets(func(cur map[string]map[string]string) map[string]map[string]string {
		next := clonePluginSecrets(cur)
		delete(next, syncID)
		if len(next) == 0 {
			return nil
		}
		return next
	})
}

// ClearPluginSecrets 清空本机全部插件密钥（账号切换或登出清理时调用）。
func (s *State) ClearPluginSecrets() error {
	s.mu.RLock()
	empty := len(s.PluginSecrets) == 0
	s.mu.RUnlock()
	if empty {
		return nil
	}
	return s.persistPluginSecrets(func(map[string]map[string]string) map[string]map[string]string {
		return nil
	})
}

// persistPluginSecrets 在写锁内仅替换 PluginSecrets 字段并先落盘，避免整结构体拷贝触碰 s.mu。
func (s *State) persistPluginSecrets(transform func(cur map[string]map[string]string) map[string]map[string]string) error {
	if s.dir == "" {
		return errors.New("state: dir not bound; load via Load(dir) first")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	nextSecrets := transform(s.PluginSecrets)
	next := *s
	next.PluginSecrets = nextSecrets
	if err := writeStateFile(s.dir, &next); err != nil {
		return err
	}
	s.PluginSecrets = nextSecrets
	return nil
}

// PluginSecretKeys 返回指定插件当前已保存密钥的已排序键名列表（不含值）。
func (s *State) PluginSecretKeys(syncID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.PluginSecrets[syncID]
	if len(bucket) == 0 {
		return nil
	}
	keys := make([]string, 0, len(bucket))
	for k := range bucket {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// PluginSecretSyncIDs 返回当前在本机存有密钥的全部插件同步标识（已排序）。
func (s *State) PluginSecretSyncIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.PluginSecrets) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.PluginSecrets))
	for id := range s.PluginSecrets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func clonePluginSecrets(in map[string]map[string]string) map[string]map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]map[string]string, len(in))
	for syncID, bucket := range in {
		if len(bucket) == 0 {
			continue
		}
		out[syncID] = maps.Clone(bucket)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// persistChange applies change to a copy under the write lock, writes that copy to state.json and
// only then adopts it, so memory always matches disk. change must replace (not
// mutate in place) any map it edits.
func (s *State) persistChange(change func(next *State)) error {
	if s.dir == "" {
		return errors.New("state: dir not bound; load via Load(dir) first")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s
	change(&next)
	if err := writeStateFile(s.dir, &next); err != nil {
		return err
	}
	*s = next
	return nil
}

func cloneLLMProviders(in map[string]LLMProviderMeta) map[string]LLMProviderMeta {
	out := make(map[string]LLMProviderMeta, len(in))
	for key, provider := range in {
		provider.Models = append([]LLMModelMeta(nil), provider.Models...)
		provider.ModelRoutes = cloneStrings(provider.ModelRoutes)
		out[key] = provider
	}
	return out
}

func cloneLocalLLMProviders(in map[string]LocalLLMProvider) map[string]LocalLLMProvider {
	if in == nil {
		return nil
	}
	out := make(map[string]LocalLLMProvider, len(in))
	for key, provider := range in {
		provider.Models = append([]LLMModelMeta(nil), provider.Models...)
		provider.ModelRoutes = cloneStrings(provider.ModelRoutes)
		out[key] = provider
	}
	return out
}

// LookupProvider 按 provider key 查供应商:本机添加的优先(它自带 key),其次是账号快照里
// 的元数据(不带 key)。只读快照上调用。
func (s State) LookupProvider(key string) (ProviderEntry, bool) {
	if local, ok := s.LocalLLMProviders[key]; ok {
		return ProviderEntry{LLMProviderMeta: local.LLMProviderMeta, APIKey: local.APIKey, Local: true}, true
	}
	if meta, ok := s.AccountProviders()[key]; ok {
		return ProviderEntry{LLMProviderMeta: meta}, true
	}
	return ProviderEntry{}, false
}

// AccountProviders 是此刻能用的账号供应商元数据;账号数据暂停时为空(见
// GateAccountProviders)。只读快照上调用,读账号供应商都走它。
func (s State) AccountProviders() map[string]LLMProviderMeta {
	if s.accountProvidersHidden {
		return nil
	}
	return s.LLMProviders
}

// ProviderCatalog 是这台 agentred 知道的全部供应商元数据(本机添加的与账号快照里的,
// 同 key 时本机的优先)。不带任何 key。只读快照上调用。
func (s State) ProviderCatalog() map[string]LLMProviderMeta {
	out := make(map[string]LLMProviderMeta, len(s.LLMProviders)+len(s.LocalLLMProviders))
	for key, meta := range s.AccountProviders() {
		out[key] = meta
	}
	for key, local := range s.LocalLLMProviders {
		out[key] = local.LLMProviderMeta
	}
	return out
}

// UpsertLocalLLMProvider 记下一个本机添加的供应商并落盘;写不下来时内存不变。
func (s *State) UpsertLocalLLMProvider(key string, provider LocalLLMProvider) error {
	return s.persistChange(func(next *State) {
		next.LocalLLMProviders = cloneLocalLLMProviders(next.LocalLLMProviders)
		if next.LocalLLMProviders == nil {
			next.LocalLLMProviders = map[string]LocalLLMProvider{}
		}
		next.LocalLLMProviders[key] = provider
	})
}

// DeleteLocalLLMProvider 删掉一个本机添加的供应商并落盘;不存在时什么都不写。
func (s *State) DeleteLocalLLMProvider(key string) error {
	s.mu.RLock()
	_, ok := s.LocalLLMProviders[key]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		next.LocalLLMProviders = cloneLocalLLMProviders(next.LocalLLMProviders)
		delete(next.LocalLLMProviders, key)
	})
}

func cloneStrings(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// ErrAccountChanged 是要写的账号数据不属于此刻的账号连接。
var ErrAccountChanged = errors.New("state: the account connection changed")

// ReplaceLLMProviders atomically replaces the complete account provider
// metadata in memory and on disk; LocalLLMProviders are never touched. If persistence fails, the live map is left untouched.
// connection is the account connection the metadata was fetched for; the write
// fails with ErrAccountChanged when that is no longer the current one.
func (s *State) ReplaceLLMProviders(connection AccountConnection, providers map[string]LLMProviderMeta) error {
	if s.dir == "" {
		return errors.New("state: dir not bound; load via Load(dir) first")
	}
	replacement := cloneLLMProviders(providers)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accountConnectionLocked() != connection {
		return ErrAccountChanged
	}

	next := *s
	next.LLMProviders = replacement
	if err := writeStateFile(s.dir, &next); err != nil {
		return err
	}
	s.LLMProviders = replacement
	return nil
}

// Save writes state.json atomically via a tmp-file + rename. Permissions: 0o600.
func (s *State) Save() error {
	if s.dir == "" {
		return errors.New("state: dir not bound; load via Load(dir) first")
	}
	// Save holds the write lock through rename so two whole-file writers cannot
	// reorder stale snapshots on disk. Callers must not invoke Save from Mutate.
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeStateFile(s.dir, s)
}

func writeStateFile(dir string, value *State) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, stateFileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
