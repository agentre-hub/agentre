package usage_repo

import (
	"context"
	"slices"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source report.go -destination mock_usage_repo/mock_report.go

// ReportRepo 是账本向账号上报的读取口,桌面端与 agentred 都注册它。
type ReportRepo interface {
	// LastRecordID 是账本里最大的主键,空账本为 0。账本只增不改,主键不复用,所以它就是一份
	// 快照:主键不大于它的那些行此后不变。
	LastRecordID(ctx context.Context) (int64, error)
	// EarliestOwnUsage 是主键在 (afterID, throughID] 里、记在本机名下且时刻不早于 sinceMs 的
	// 最早时刻,没有时为 0。
	EarliestOwnUsage(ctx context.Context, afterID, throughID, sinceMs int64) (int64, error)
	// ListOwnUsage 交回主键不大于 throughID、记在本机名下(device_fingerprint 为空)、时刻不早于
	// sinceMs 的用量,已按一刻钟与维度预合并:At 是组内最早时刻,与组内其余各笔落在任何时区的
	// 同一天。
	ListOwnUsage(ctx context.Context, sinceMs, throughID int64) ([]usagekit.Record, error)
	// FirstReporters 交回每条会话第一笔记在谁名下(空 = 本机);没有记录的会话不在结果里。
	FirstReporters(ctx context.Context, conversationIDs []string) (map[string]devicefp.Carrier, error)
}

var defaultReport ReportRepo

func Report() ReportRepo             { return defaultReport }
func RegisterReport(impl ReportRepo) { defaultReport = impl }
func NewReport() ReportRepo          { return &reportRepo{} }

type reportRepo struct{}

// quarterHourMs 是预合并的时间粒度:现行时区偏移都是一刻钟的整数倍,组内不会跨日。
const quarterHourMs = "900000"

const reportDimensions = "agent_sync_id, backend_type, provider_key, model, project_sync_id, subagent"

// reporterBatch 是一条 IN 列表里最多的会话数,留在 SQLite 的绑定参数上限之内。
const reporterBatch = 500

func (r *reportRepo) LastRecordID(ctx context.Context) (int64, error) {
	var id int64
	err := db.Ctx(ctx).Model(&usage_entity.Record{}).Select("COALESCE(MAX(id), 0)").Scan(&id).Error
	return id, err
}

func (r *reportRepo) EarliestOwnUsage(ctx context.Context, afterID, throughID, sinceMs int64) (int64, error) {
	var at int64
	// createtime 前的一元 + 让 SQLite 走主键区间(只看新记的那几笔),而不是从下界起扫时间索引。
	err := db.Ctx(ctx).Model(&usage_entity.Record{}).Select("COALESCE(MIN(+createtime), 0)").
		Where("id > ? AND id <= ? AND device_fingerprint = ? AND +createtime >= ?", afterID, throughID, "", sinceMs).
		Scan(&at).Error
	return at, err
}

func (r *reportRepo) ListOwnUsage(ctx context.Context, sinceMs, throughID int64) ([]usagekit.Record, error) {
	var rows []*usage_entity.Record
	err := db.Ctx(ctx).Model(&usage_entity.Record{}).
		Select("MIN(createtime) AS createtime, "+reportDimensions+", "+sumColumns).
		Where("device_fingerprint = ? AND createtime >= ? AND +id <= ?", "", sinceMs, throughID).
		Group("createtime / " + quarterHourMs + ", " + reportDimensions).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]usagekit.Record, 0, len(rows))
	for _, row := range rows {
		out = append(out, usagekit.Record{
			At: row.Createtime, AgentSyncID: row.AgentSyncID, BackendType: row.BackendType,
			ProviderKey: row.ProviderKey, ModelKey: row.Model, ProjectSyncID: row.ProjectSyncID, Subagent: row.Subagent,
			Tokens: usagekit.Tokens{
				Input: row.InputTokens, Output: row.OutputTokens, CacheRead: row.CacheReadTokens,
				CacheWrite5m: row.CacheWrite5mTokens, CacheWrite1h: row.CacheWrite1hTokens,
			},
		})
	}
	return out, nil
}

func (r *reportRepo) FirstReporters(ctx context.Context, conversationIDs []string) (map[string]devicefp.Carrier, error) {
	out := make(map[string]devicefp.Carrier, len(conversationIDs))
	for batch := range slices.Chunk(conversationIDs, reporterBatch) {
		var rows []*usage_entity.Record
		// SQLite 里与 MIN() 同列出的裸列取自最小值所在的那一行,即这条会话的第一笔。
		err := db.Ctx(ctx).Model(&usage_entity.Record{}).
			Select("conversation_id, device_fingerprint, MIN(createtime)").
			Where("conversation_id IN ?", batch).Group("conversation_id").Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.ConversationID] = row.DeviceFingerprint
		}
	}
	return out, nil
}
