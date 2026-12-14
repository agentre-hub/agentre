package app_svc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
)

const secretKeyIndexFileName = ".secret-keys.json"

// AppSecretSlot 返回桌面端应用密钥的系统钥匙串槽位名：agentre.app.<id>.<KEY>。
func AppSecretSlot(appID, key string) string {
	appID = strings.TrimSpace(appID)
	key = strings.TrimSpace(key)
	if appID == "" || key == "" {
		return ""
	}
	return "agentre.app." + appID + "." + key
}

// KeychainSecretStore 实现 apphost.SecretStore：全部密钥明文仅存系统钥匙串，
// 磁盘索引仅记录键名集合（权限 0600），绝不持久化或打印任何密钥值。
type KeychainSecretStore struct {
	kc        keychain.Keychain
	indexPath string

	mu   sync.RWMutex
	keys map[string]map[string]struct{} // appID -> key names
}

var _ apphost.SecretStore = (*KeychainSecretStore)(nil)

// NewKeychainSecretStore 构造基于系统钥匙串的应用密钥存储。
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

func (s *KeychainSecretStore) Get(appID, key string) (string, bool, error) {
	slot := AppSecretSlot(appID, key)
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

func (s *KeychainSecretStore) Set(appID, key, value string) error {
	slot := AppSecretSlot(appID, key)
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
	set := s.keys[appID]
	if set == nil {
		set = make(map[string]struct{})
		s.keys[appID] = set
	}
	set[key] = struct{}{}
	s.saveIndexLocked()
	s.mu.Unlock()
	return nil
}

func (s *KeychainSecretStore) Delete(appID, key string) error {
	slot := AppSecretSlot(appID, key)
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
	if set := s.keys[appID]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(s.keys, appID)
		}
		s.saveIndexLocked()
	}
	s.mu.Unlock()
	return nil
}

func (s *KeychainSecretStore) Keys(appID string) ([]string, error) {
	s.mu.RLock()
	set := s.keys[appID]
	if len(set) == 0 {
		s.mu.RUnlock()
		return nil, nil
	}
	candidates := make([]string, 0, len(set))
	for k := range set {
		candidates = append(candidates, k)
	}
	s.mu.RUnlock()

	kc := s.store()
	if kc == nil {
		sort.Strings(candidates)
		return candidates, nil
	}
	present := make([]string, 0, len(candidates))
	var stale []string
	for _, k := range candidates {
		if _, err := kc.Get(AppSecretSlot(appID, k)); err == nil {
			present = append(present, k)
		} else if errors.Is(err, keychain.ErrNotFound) {
			stale = append(stale, k)
		}
	}
	if len(stale) > 0 {
		s.mu.Lock()
		if cur := s.keys[appID]; cur != nil {
			for _, k := range stale {
				delete(cur, k)
			}
			if len(cur) == 0 {
				delete(s.keys, appID)
			}
			s.saveIndexLocked()
		}
		s.mu.Unlock()
	}
	sort.Strings(present)
	return present, nil
}

// DeleteAll 清除指定应用在钥匙串中的全部已知密钥及额外声明键名。
func (s *KeychainSecretStore) DeleteAll(appID string, extraKeys ...string) error {
	if strings.TrimSpace(appID) == "" {
		return nil
	}
	toDelete := make(map[string]struct{}, len(extraKeys))
	for _, k := range extraKeys {
		if strings.TrimSpace(k) != "" {
			toDelete[k] = struct{}{}
		}
	}
	s.mu.RLock()
	for k := range s.keys[appID] {
		toDelete[k] = struct{}{}
	}
	s.mu.RUnlock()

	kc := s.store()
	var firstErr error
	for k := range toDelete {
		slot := AppSecretSlot(appID, k)
		if slot == "" || kc == nil {
			continue
		}
		if err := kc.Delete(slot); err != nil && !errors.Is(err, keychain.ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}
	s.mu.Lock()
	if _, ok := s.keys[appID]; ok {
		delete(s.keys, appID)
		s.saveIndexLocked()
	}
	s.mu.Unlock()
	return firstErr
}

func (s *KeychainSecretStore) loadIndex() {
	if s.indexPath == "" {
		return
	}
	raw, err := os.ReadFile(s.indexPath)
	if err != nil {
		return
	}
	var disk map[string][]string
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	for appID, names := range disk {
		if appID == "" || len(names) == 0 {
			continue
		}
		set := make(map[string]struct{}, len(names))
		for _, k := range names {
			if k != "" {
				set[k] = struct{}{}
			}
		}
		if len(set) > 0 {
			s.keys[appID] = set
		}
	}
}

func (s *KeychainSecretStore) saveIndexLocked() {
	if s.indexPath == "" {
		return
	}
	disk := make(map[string][]string, len(s.keys))
	for appID, set := range s.keys {
		if len(set) == 0 {
			continue
		}
		names := make([]string, 0, len(set))
		for k := range set {
			names = append(names, k)
		}
		sort.Strings(names)
		disk[appID] = names
	}
	raw, err := json.Marshal(disk)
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
