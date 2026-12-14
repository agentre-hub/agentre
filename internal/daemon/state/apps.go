package state

import (
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
)

const maxExtSessionOwners = 2048

// AppsList 返回本机已保存的全部程序应用记录（按 ID 排序、深拷贝）。
func (s *State) AppsList() []apphost.Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.Apps) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.Apps))
	for id := range s.Apps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]apphost.Record, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneAppRecord(s.Apps[id]))
	}
	return out
}

// SaveApp 保存单条程序应用记录（含 LastPort 与 AgentAccess）并先落盘 state.json。
func (s *State) SaveApp(rec apphost.Record) error {
	if rec.ID == "" {
		return errors.New("state: app record id is required")
	}
	return s.persistChange(func(next *State) {
		apps := cloneAppRecords(next.Apps)
		if apps == nil {
			apps = make(map[string]apphost.Record)
		}
		apps[rec.ID] = cloneAppRecord(rec)
		next.Apps = apps
	})
}

// DeleteApp 删除单条程序应用记录并先落盘 state.json；不存在时为空操作。
func (s *State) DeleteApp(appID string) error {
	s.mu.RLock()
	_, ok := s.Apps[appID]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		apps := cloneAppRecords(next.Apps)
		delete(apps, appID)
		if len(apps) == 0 {
			apps = nil
		}
		next.Apps = apps
	})
}

// AppSecret 读取指定应用在本机保存的单个密钥值。
func (s *State) AppSecret(appID, key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.AppSecrets == nil {
		return "", false
	}
	v, ok := s.AppSecrets[appID][key]
	return v, ok
}

// SetAppSecret 写入指定应用的单个密钥并先以 0600 落盘 state.json。
func (s *State) SetAppSecret(appID, key, value string) error {
	if appID == "" || key == "" {
		return errors.New("state: app secret id and key are required")
	}
	return s.persistChange(func(next *State) {
		secrets := cloneNestedSecrets(next.AppSecrets)
		if secrets == nil {
			secrets = make(map[string]map[string]string)
		}
		if secrets[appID] == nil {
			secrets[appID] = make(map[string]string)
		}
		secrets[appID][key] = value
		next.AppSecrets = secrets
	})
}

// DeleteAppSecret 删除指定应用的单个密钥；不存在时为空操作不写盘。
func (s *State) DeleteAppSecret(appID, key string) error {
	if _, ok := s.AppSecret(appID, key); !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		secrets := cloneNestedSecrets(next.AppSecrets)
		if bucket, ok := secrets[appID]; ok {
			delete(bucket, key)
			if len(bucket) == 0 {
				delete(secrets, appID)
			}
		}
		if len(secrets) == 0 {
			secrets = nil
		}
		next.AppSecrets = secrets
	})
}

// DeleteAllAppSecrets 删除单个应用的全部密钥（卸载应用时调用）。
func (s *State) DeleteAllAppSecrets(appID string) error {
	s.mu.RLock()
	_, ok := s.AppSecrets[appID]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		secrets := cloneNestedSecrets(next.AppSecrets)
		delete(secrets, appID)
		if len(secrets) == 0 {
			secrets = nil
		}
		next.AppSecrets = secrets
	})
}

// AppSecretKeys 返回指定应用已保存密钥的排序键名列表（不含值）。
func (s *State) AppSecretKeys(appID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.AppSecrets[appID]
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

// ExtSessionOwner 查询指定会话是否由本机应用或插件专用身份发起。
func (s *State) ExtSessionOwner(conversationID string) (ExtSessionOwner, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ExtSessions == nil {
		return ExtSessionOwner{}, false
	}
	owner, ok := s.ExtSessions[conversationID]
	return owner, ok
}

// ExtSessionOwners 批量查询一组会话是否由本机应用或插件专用身份发起。
func (s *State) ExtSessionOwners(conversationIDs []string) map[string]ExtSessionOwner {
	if len(conversationIDs) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.ExtSessions) == 0 {
		return nil
	}
	var out map[string]ExtSessionOwner
	for _, cid := range conversationIDs {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		if owner, ok := s.ExtSessions[cid]; ok {
			if out == nil {
				out = make(map[string]ExtSessionOwner)
			}
			out[cid] = owner
		}
	}
	return out
}

// RecordExtSession 登记一条由专用身份发起的会话归属；超出容量上限时按 CreatedAt 淘汰最旧条目。
func (s *State) RecordExtSession(conversationID string, owner ExtSessionOwner) error {
	if conversationID == "" || owner.SubjectKind == "" || owner.SubjectID == "" {
		return errors.New("state: conversation_id and subject are required")
	}
	return s.persistChange(func(next *State) {
		sessions := maps.Clone(next.ExtSessions)
		if sessions == nil {
			sessions = make(map[string]ExtSessionOwner)
		}
		sessions[conversationID] = owner
		for len(sessions) > maxExtSessionOwners {
			var oldestID string
			var oldestAt int64
			first := true
			for cid, rec := range sessions {
				if cid == conversationID {
					continue
				}
				if first || rec.CreatedAt < oldestAt || (rec.CreatedAt == oldestAt && cid < oldestID) {
					oldestID = cid
					oldestAt = rec.CreatedAt
					first = false
				}
			}
			if oldestID == "" {
				break
			}
			delete(sessions, oldestID)
		}
		next.ExtSessions = sessions
	})
}

// DeleteExtSession 移除单条会话归属记录；不存在时为空操作。
func (s *State) DeleteExtSession(conversationID string) error {
	s.mu.RLock()
	_, ok := s.ExtSessions[conversationID]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return s.persistChange(func(next *State) {
		sessions := maps.Clone(next.ExtSessions)
		delete(sessions, conversationID)
		if len(sessions) == 0 {
			sessions = nil
		}
		next.ExtSessions = sessions
	})
}

// ExtSessionsBySubject 返回归属指定主体的全部会话 ID（已排序）。
func (s *State) ExtSessionsBySubject(subjectKind, subjectID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []string
	for cid, owner := range s.ExtSessions {
		if owner.SubjectKind == subjectKind && owner.SubjectID == subjectID {
			ids = append(ids, cid)
		}
	}
	sort.Strings(ids)
	return ids
}

func cloneAppRecord(r apphost.Record) apphost.Record {
	out := r
	if r.Config != nil {
		out.Config = maps.Clone(r.Config)
	}
	if r.AgentAccess.AgentSyncIDs != nil {
		out.AgentAccess.AgentSyncIDs = slices.Clone(r.AgentAccess.AgentSyncIDs)
	}
	return out
}

func cloneAppRecords(in map[string]apphost.Record) map[string]apphost.Record {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]apphost.Record, len(in))
	for id, rec := range in {
		out[id] = cloneAppRecord(rec)
	}
	return out
}

func clearAppAgentGrantsMap(in map[string]apphost.Record) map[string]apphost.Record {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]apphost.Record, len(in))
	for id, rec := range in {
		cp := cloneAppRecord(rec)
		cp.AgentAccess = apphost.AgentAccess{}
		out[id] = cp
	}
	return out
}

func cloneNestedSecrets(in map[string]map[string]string) map[string]map[string]string {
	return clonePluginSecrets(in)
}
