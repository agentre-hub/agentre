// Package usage_repo 是用量账本(usage_records)的持久化访问。
package usage_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

//go:generate mockgen -source usage.go -destination mock_usage_repo/mock_usage.go

// UsageRepo 是账本。没有更新与删除:记下的用量不随消息或会话变动。
type UsageRepo interface {
	// Append 记下几笔;(conversation_id, dedupe_id) 已在账上的那几笔原样跳过,不算错。
	Append(ctx context.Context, rows []*usage_entity.Record) error
	// MainTotals 交回一条会话里某类后端已记下的主线用量,按模型原名合计。
	MainTotals(ctx context.Context, conversationID, backendType string) (map[string]usage.Tokens, error)
	// SessionTotals 交回一条会话的全部用量,含子代理;没有记录时全是零。
	SessionTotals(ctx context.Context, conversationID string) (usage.Tokens, error)
	// LastID 交回一条会话最近入账的那一笔的主键,没有记录时为 0。
	LastID(ctx context.Context, conversationID string) (int64, error)
	// ListAfter 按入账次序交回一条会话里主键大于 afterID 的各笔。
	ListAfter(ctx context.Context, conversationID string, afterID int64) ([]*usage_entity.Record, error)
	// Atomically 让 fn 里经 ctx 做的读写同成同败。
	Atomically(ctx context.Context, fn func(ctx context.Context) error) error
}

var defaultUsage UsageRepo

func Usage() UsageRepo             { return defaultUsage }
func RegisterUsage(impl UsageRepo) { defaultUsage = impl }
func NewUsage() UsageRepo          { return &usageRepo{} }

type usageRepo struct{}

func (r *usageRepo) Append(ctx context.Context, rows []*usage_entity.Record) error {
	if len(rows) == 0 {
		return nil
	}
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "conversation_id"}, {Name: "dedupe_id"}},
		DoNothing: true,
	}).Create(&rows).Error
}

// sumColumns 把五格各自合计;没有行时是 0 而不是 NULL。
const sumColumns = "COALESCE(SUM(input_tokens), 0) AS input_tokens, COALESCE(SUM(output_tokens), 0) AS output_tokens, " +
	"COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens, COALESCE(SUM(cache_write_5m_tokens), 0) AS cache_write_5m_tokens, " +
	"COALESCE(SUM(cache_write_1h_tokens), 0) AS cache_write_1h_tokens"

type sumRow struct {
	Model              string
	InputTokens        int64
	OutputTokens       int64
	CacheReadTokens    int64
	CacheWrite5mTokens int64 `gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens int64 `gorm:"column:cache_write_1h_tokens"`
}

func (s sumRow) tokens() usage.Tokens {
	return usage.Tokens{
		Input: s.InputTokens, Output: s.OutputTokens, CacheRead: s.CacheReadTokens,
		CacheWrite5m: s.CacheWrite5mTokens, CacheWrite1h: s.CacheWrite1hTokens,
	}
}

func (r *usageRepo) MainTotals(ctx context.Context, conversationID, backendType string) (map[string]usage.Tokens, error) {
	var rows []sumRow
	err := db.Ctx(ctx).Model(&usage_entity.Record{}).Select("model, "+sumColumns).
		Where("conversation_id = ? AND backend_type = ? AND subagent = ?", conversationID, backendType, false).
		Group("model").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]usage.Tokens, len(rows))
	for _, row := range rows {
		out[row.Model] = row.tokens()
	}
	return out, nil
}

func (r *usageRepo) SessionTotals(ctx context.Context, conversationID string) (usage.Tokens, error) {
	var row sumRow
	err := db.Ctx(ctx).Model(&usage_entity.Record{}).Select(sumColumns).
		Where("conversation_id = ?", conversationID).Scan(&row).Error
	return row.tokens(), err
}

func (r *usageRepo) LastID(ctx context.Context, conversationID string) (int64, error) {
	var id int64
	err := db.Ctx(ctx).Model(&usage_entity.Record{}).Select("COALESCE(MAX(id), 0)").
		Where("conversation_id = ?", conversationID).Scan(&id).Error
	return id, err
}

func (r *usageRepo) ListAfter(ctx context.Context, conversationID string, afterID int64) ([]*usage_entity.Record, error) {
	var rows []*usage_entity.Record
	err := db.Ctx(ctx).Where("conversation_id = ? AND id > ?", conversationID, afterID).Order("id ASC").Find(&rows).Error
	return rows, err
}

func (r *usageRepo) Atomically(ctx context.Context, fn func(ctx context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(db.WithContextDB(ctx, tx))
	})
}
