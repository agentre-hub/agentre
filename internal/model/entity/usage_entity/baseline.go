package usage_entity

import "github.com/agentre-hub/agentre/internal/pkg/usage"

// Baseline 是一条累计计数上次读到的值,对应 usage.Series:Name 是会话里的哪一路,取值由
// usage.Settle 决定。它让差额跨进程重启仍然算得对。
type Baseline struct {
	ID                 int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ConversationID     string `gorm:"column:conversation_id;type:text;not null;default:''"`
	Name               string `gorm:"column:name;type:text;not null;default:''"`
	InputTokens        int64  `gorm:"column:input_tokens;type:bigint;not null;default:0"`
	OutputTokens       int64  `gorm:"column:output_tokens;type:bigint;not null;default:0"`
	CacheReadTokens    int64  `gorm:"column:cache_read_tokens;type:bigint;not null;default:0"`
	CacheWrite5mTokens int64  `gorm:"column:cache_write_5m_tokens;type:bigint;not null;default:0"`
	CacheWrite1hTokens int64  `gorm:"column:cache_write_1h_tokens;type:bigint;not null;default:0"`
	Updatetime         int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
}

// TableName 固定表名。
func (*Baseline) TableName() string { return "usage_baselines" }

// SetTokens 写入五格。
func (b *Baseline) SetTokens(t usage.Tokens) {
	b.InputTokens, b.OutputTokens, b.CacheReadTokens = t.Input, t.Output, t.CacheRead
	b.CacheWrite5mTokens, b.CacheWrite1hTokens = t.CacheWrite5m, t.CacheWrite1h
}

// Tokens 读出五格。
func (b *Baseline) Tokens() usage.Tokens {
	return usage.Tokens{
		Input: b.InputTokens, Output: b.OutputTokens, CacheRead: b.CacheReadTokens,
		CacheWrite5m: b.CacheWrite5mTokens, CacheWrite1h: b.CacheWrite1hTokens,
	}
}
