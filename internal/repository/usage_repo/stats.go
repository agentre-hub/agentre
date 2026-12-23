package usage_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
)

//go:generate mockgen -source stats.go -destination mock_usage_repo/mock_stats.go

// StatsRepo 是账本的汇总读取口,只有桌面端注册它:agentred 不提供用量界面。
type StatsRepo interface {
	// ListForStats 按入账次序交回主键大于 afterID 的至多 limit 笔,只填汇总用得到的列(主键、
	// 归属、模型、主线或子代理、五格、时刻)。账本只增不改,所以记住最后一个主键就能续读。
	ListForStats(ctx context.Context, afterID int64, limit int) ([]usage_entity.Record, error)
	// ReassignProject 把本机项目 fromProjectID 名下的用量改记到 toProjectID,上报账号用的
	// 同步标识一起换成 toSyncID。账号那边从最后上报的那天起跟着变,更早的日子不重取。
	ReassignProject(ctx context.Context, fromProjectID, toProjectID int64, toSyncID string) error
}

var defaultStats StatsRepo

func Stats() StatsRepo             { return defaultStats }
func RegisterStats(impl StatsRepo) { defaultStats = impl }
func NewStats() StatsRepo          { return &statsRepo{} }

type statsRepo struct{}

// ListForStats 逐列 Scan 而不走 gorm 的反射填充:第一次要读完整本账(几十万笔),实测快一倍。
func (r *statsRepo) ListForStats(ctx context.Context, afterID int64, limit int) ([]usage_entity.Record, error) {
	rows, err := db.Ctx(ctx).Model(&usage_entity.Record{}).
		Select("id, agent_sync_id, project_id, provider_key, model, subagent, "+
			"input_tokens, output_tokens, cache_read_tokens, cache_write_5m_tokens, cache_write_1h_tokens, createtime").
		Where("id > ?", afterID).Order("id ASC").Limit(limit).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []usage_entity.Record
	for rows.Next() {
		var row usage_entity.Record
		if err := rows.Scan(&row.ID, &row.AgentSyncID, &row.ProjectID, &row.ProviderKey, &row.Model, &row.Subagent,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens, &row.CacheWrite5mTokens, &row.CacheWrite1hTokens,
			&row.Createtime); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *statsRepo) ReassignProject(ctx context.Context, fromProjectID, toProjectID int64, toSyncID string) error {
	return db.Ctx(ctx).Model(&usage_entity.Record{}).
		Where("project_id = ?", fromProjectID).
		Updates(map[string]any{"project_id": toProjectID, "project_sync_id": toSyncID}).Error
}
