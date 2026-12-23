// Package usage_entity 是用量账本的实体。
package usage_entity

import (
	"errors"

	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Record 是账本里的一笔:一次模型调用(或一次结算)花掉的 token,连同**记账那一刻**的归属。
//
// 它独立于消息与会话:重新生成、编辑重发、删除会话都不动它。归属一律当场定下、存成自己的
// 列,不靠回查会话 —— 会话可能已经删了,Agent 与项目也可能改了。
type Record struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// ConversationID 是会话的全局身份(桌面端与 agentred 同值),和 DedupeID 一起唯一确定一笔。
	ConversationID string `gorm:"column:conversation_id;type:text;not null;default:''"`
	DedupeID       string `gorm:"column:dedupe_id;type:text;not null;default:''"`
	// AgentSyncID / ProjectSyncID 是账号级同步标识,向账号上报用它们;项目为空 = 未归属项目。
	AgentSyncID   string `gorm:"column:agent_sync_id;type:text;not null;default:''"`
	ProjectSyncID string `gorm:"column:project_sync_id;type:text;not null;default:''"`
	// ProjectID 是本机项目主键,只供本机页面;合并项目时与 ProjectSyncID 一起改到保留的项目。
	// agentred 上恒为 0。
	ProjectID   int64  `gorm:"column:project_id;type:bigint;not null;default:0"`
	BackendType string `gorm:"column:backend_type;type:text;not null;default:''"`
	// ProviderKey 为空 = 没绑定 Agentre 供应商;Model 为空 = 后端没报。都不猜。
	ProviderKey string `gorm:"column:provider_key;type:text;not null;default:''"`
	Model       string `gorm:"column:model;type:text;not null;default:''"`
	// Subagent 为真表示花在子代理里,否则是主线。
	Subagent           bool  `gorm:"column:subagent;type:boolean;not null;default:0"`
	InputTokens        int64 `gorm:"column:input_tokens;type:bigint;not null;default:0"`
	OutputTokens       int64 `gorm:"column:output_tokens;type:bigint;not null;default:0"`
	CacheReadTokens    int64 `gorm:"column:cache_read_tokens;type:bigint;not null;default:0"`
	CacheWrite5mTokens int64 `gorm:"column:cache_write_5m_tokens;type:bigint;not null;default:0"`
	CacheWrite1hTokens int64 `gorm:"column:cache_write_1h_tokens;type:bigint;not null;default:0"`
	// DeviceFingerprint 是向账号上报这一笔的那台机器;空 = 本机。记账时定下,之后设备加入
	// 或退出账号都不改。
	DeviceFingerprint devicefp.Carrier `gorm:"column:device_fingerprint;type:text;not null;default:''"`
	// Createtime 是这次调用结束、记下它的时刻(毫秒);它决定这一笔算在哪一天。
	Createtime int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
}

// TableName 固定表名。
func (*Record) TableName() string { return "usage_records" }

// SetTokens 写入五格。
func (r *Record) SetTokens(t usage.Tokens) {
	r.InputTokens, r.OutputTokens, r.CacheReadTokens = t.Input, t.Output, t.CacheRead
	r.CacheWrite5mTokens, r.CacheWrite1hTokens = t.CacheWrite5m, t.CacheWrite1h
}

// Check 报这一笔能不能入账:没有会话或去重标识就判不了重,宁可报错也不重复计。
func (r *Record) Check() error {
	if r.ConversationID == "" {
		return errors.New("usage record: conversation id is required")
	}
	if r.DedupeID == "" {
		return errors.New("usage record: dedupe id is required")
	}
	return nil
}
