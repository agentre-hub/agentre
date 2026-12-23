package plugin_svc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

const secretKeyIndexFileName = ".secret-keys.json"

// PluginSecretSlot 返回桌面端插件密钥的系统钥匙串槽位名：agentre.plugin.<sync_id>.<KEY>。
// OAuth 令牌使用固定键名 _oauth。
func PluginSecretSlot(syncID, key string) string {
	syncID = strings.TrimSpace(syncID)
	key = strings.TrimSpace(key)
	if syncID == "" || key == "" {
		return ""
	}
	return "agentre.plugin." + syncID + "." + key
}

// KeychainSecretStore 实现 pluginhost.SecretStore，全部明文值只存系统钥匙串，
// 磁盘索引仅记录键名集合（权限 0600），绝不持久化或打印任何密钥值。
type KeychainSecretStore struct {
	kc        keychain.Keychain
	indexPath string

	mu   sync.RWMutex
	keys map[string]map[string]struct{} // syncID -> set of key names
}

// NewKeychainSecretStore 构造基于系统钥匙串的插件密钥存储；dataDir 非空时用仅含键名的索引文件跨重启恢复 Keys。
func NewKeychainSecretStore(kc keychain.Keychain, dataDir string) *KeychainSecretStore {
	var indexPath string
	if strings.TrimSpace(dataDir) != "" {
		indexPath = filepath.Join(dataDir, secretKeyIndexFileName)
	}
	s := &KeychainSecretStore{
		kc:        kc,
		indexPath: indexPath,
		keys:      make(map[string]map[string]struct{}),
	}
	s.loadIndex()
	return s
}

func (s *KeychainSecretStore) store() keychain.Keychain {
	if s.kc != nil {
		return s.kc
	}
	return keychain.Default()
}

func (s *KeychainSecretStore) Get(syncID, key string) (string, bool, error) {
	slot := PluginSecretSlot(syncID, key)
	if slot == "" {
		return "", false, nil
	}
	kc := s.store()
	if kc == nil {
		return "", false, nil
	}
	val, err := kc.Get(slot)
	if errors.Is(err, keychain.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *KeychainSecretStore) Set(syncID, key, value string) error {
	slot := PluginSecretSlot(syncID, key)
	if slot == "" {
		return nil
	}
	kc := s.store()
	if kc == nil {
		return errors.New("keychain unavailable")
	}
	if err := kc.Set(slot, value); err != nil {
		return err
	}
	s.mu.Lock()
	set := s.keys[syncID]
	if set == nil {
		set = make(map[string]struct{})
		s.keys[syncID] = set
	}
	set[key] = struct{}{}
	s.saveIndexLocked()
	s.mu.Unlock()
	return nil
}

func (s *KeychainSecretStore) Delete(syncID, key string) error {
	slot := PluginSecretSlot(syncID, key)
	if slot == "" {
		return nil
	}
	kc := s.store()
	if kc != nil {
		if err := kc.Delete(slot); err != nil && !errors.Is(err, keychain.ErrNotFound) {
			return err
		}
	}
	s.mu.Lock()
	if set := s.keys[syncID]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(s.keys, syncID)
		}
		s.saveIndexLocked()
	}
	s.mu.Unlock()
	return nil
}

func (s *KeychainSecretStore) Keys(syncID string) []string {
	s.mu.RLock()
	set := s.keys[syncID]
	if len(set) == 0 {
		s.mu.RUnlock()
		return nil
	}
	candidates := make([]string, 0, len(set))
	for k := range set {
		candidates = append(candidates, k)
	}
	s.mu.RUnlock()

	kc := s.store()
	if kc == nil {
		sort.Strings(candidates)
		return candidates
	}
	// 以钥匙串实际存在为准过滤已失效键名，不暴露值。
	present := make([]string, 0, len(candidates))
	var stale []string
	for _, k := range candidates {
		if _, err := kc.Get(PluginSecretSlot(syncID, k)); err == nil {
			present = append(present, k)
		} else if errors.Is(err, keychain.ErrNotFound) {
			stale = append(stale, k)
		}
	}
	if len(stale) > 0 {
		s.mu.Lock()
		if cur := s.keys[syncID]; cur != nil {
			for _, k := range stale {
				delete(cur, k)
			}
			if len(cur) == 0 {
				delete(s.keys, syncID)
			}
			s.saveIndexLocked()
		}
		s.mu.Unlock()
	}
	sort.Strings(present)
	return present
}

// ProbeDeclaredKeys 检查清单声明的密钥键名与 _oauth 在钥匙串中是否已有值，并同步进索引。
func (s *KeychainSecretStore) ProbeDeclaredKeys(syncID string, declaredKeys []string) {
	kc := s.store()
	if kc == nil || strings.TrimSpace(syncID) == "" {
		return
	}
	all := make([]string, 0, len(declaredKeys)+1)
	all = append(all, declaredKeys...)
	all = append(all, pluginhost.OAuthSecretKey)

	var found []string
	for _, k := range all {
		slot := PluginSecretSlot(syncID, k)
		if slot == "" {
			continue
		}
		if _, err := kc.Get(slot); err == nil {
			found = append(found, k)
		}
	}
	if len(found) == 0 {
		return
	}
	s.mu.Lock()
	set := s.keys[syncID]
	if set == nil {
		set = make(map[string]struct{}, len(found))
		s.keys[syncID] = set
	}
	changed := false
	for _, k := range found {
		if _, ok := set[k]; !ok {
			set[k] = struct{}{}
			changed = true
		}
	}
	if changed {
		s.saveIndexLocked()
	}
	s.mu.Unlock()
}

// TrackedSyncIDs 返回当前索引中记录过密钥的全部插件 syncID 副本，用于同步删除后清理孤儿密钥。
func (s *KeychainSecretStore) TrackedSyncIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.keys))
	for syncID := range s.keys {
		out = append(out, syncID)
	}
	sort.Strings(out)
	return out
}

// DeleteAll 清除指定插件在钥匙串中的所有已知密钥、额外声明键名与 _oauth 令牌。
func (s *KeychainSecretStore) DeleteAll(syncID string, extraKeys ...string) error {
	if strings.TrimSpace(syncID) == "" {
		return nil
	}
	toDelete := make(map[string]struct{}, len(extraKeys)+1)
	toDelete[pluginhost.OAuthSecretKey] = struct{}{}
	for _, k := range extraKeys {
		if strings.TrimSpace(k) != "" {
			toDelete[k] = struct{}{}
		}
	}
	s.mu.RLock()
	for k := range s.keys[syncID] {
		toDelete[k] = struct{}{}
	}
	s.mu.RUnlock()

	kc := s.store()
	var firstErr error
	for k := range toDelete {
		slot := PluginSecretSlot(syncID, k)
		if slot == "" || kc == nil {
			continue
		}
		if err := kc.Delete(slot); err != nil && !errors.Is(err, keychain.ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}

	s.mu.Lock()
	if _, existed := s.keys[syncID]; existed {
		delete(s.keys, syncID)
		s.saveIndexLocked()
	}
	s.mu.Unlock()
	return firstErr
}

// Carry 把 from 名下的密钥与 OAuth 令牌照抄给 to，from 名下的由收敛清掉。to 已经有自己的就一项都不抄：
// 两套凭据各取一半谁都登录不了。中途失败时返回错误，再来一次会接着抄。
func (s *KeychainSecretStore) Carry(from, to string) error {
	s.mu.RLock()
	names := make(map[string]struct{}, len(s.keys[from])+len(s.keys[to]))
	for _, id := range []string{from, to} {
		for k := range s.keys[id] {
			names[k] = struct{}{}
		}
	}
	s.mu.RUnlock()

	missing := map[string]string{}
	for k := range names {
		mine, has, err := s.Get(from, k)
		if err != nil {
			return err
		}
		theirs, taken, err := s.Get(to, k)
		if err != nil {
			return err
		}
		switch {
		case taken && (!has || mine != theirs):
			return nil
		case has && !taken:
			missing[k] = mine
		}
	}
	for k, v := range missing {
		if err := s.Set(to, k, v); err != nil {
			return err
		}
	}
	return nil
}

func (s *KeychainSecretStore) loadIndex() {
	if s.indexPath == "" {
		return
	}
	raw, err := os.ReadFile(s.indexPath)
	if err != nil {
		return
	}
	var parsed map[string][]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	for syncID, list := range parsed {
		if strings.TrimSpace(syncID) == "" || len(list) == 0 {
			continue
		}
		set := make(map[string]struct{}, len(list))
		for _, k := range list {
			if strings.TrimSpace(k) != "" {
				set[k] = struct{}{}
			}
		}
		if len(set) > 0 {
			s.keys[syncID] = set
		}
	}
}

func (s *KeychainSecretStore) saveIndexLocked() {
	if s.indexPath == "" {
		return
	}
	out := make(map[string][]string, len(s.keys))
	for syncID, set := range s.keys {
		if len(set) == 0 {
			continue
		}
		list := make([]string, 0, len(set))
		for k := range set {
			list = append(list, k)
		}
		sort.Strings(list)
		out[syncID] = list
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.indexPath), 0o700); err != nil {
		return
	}
	tmp := s.indexPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, s.indexPath)
}

var _ pluginhost.SecretStore = (*KeychainSecretStore)(nil)
