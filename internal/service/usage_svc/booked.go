package usage_svc

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Booked 是账上的一笔,连同它入账时定下的归属与时刻。执行会话的 agentred 用它把自己记下的
// 用量原样交给发起会话的桌面端:两台机器上的同一笔去重标识、五格与时刻都相同。
type Booked struct {
	// ID 是它在本机账本里的主键,只增不减;照抄进另一台机器的账本时不用。
	ID int64
	By Attribution
	// Entry 已经结算过,Reading 恒为 nil。
	Entry        usage.Entry
	RecordedAtMs int64
}

// ReporterOnExecutor 决定执行端替 originator 执行的一笔由谁向账号上报。谁执行谁上报,
// 所以通常是执行端自己(空);执行端不在发起方的账号里(executorReports 为假)时由发起方代报。
// 只在入账那一刻问一次。
func ReporterOnExecutor(originator devicefp.Initiator, executorReports bool) devicefp.Carrier {
	if executorReports {
		return ""
	}
	return devicefp.Carrier(originator)
}

// Recorded 是这一笔发给发起会话的桌面端的样子。self 是执行端自己的指纹:账本里空表示「本机
// 上报」,到了对端那里本机就是它自己,所以换成写明执行端;由对端代报的反过来写空。
func (b Booked) Recorded(self devicefp.Carrier) agentruntime.UsageRecorded {
	reporter := devicefp.Carrier("")
	if b.By.ReportedBy == "" {
		reporter = self
	}
	return agentruntime.UsageRecorded{
		Entry: b.Entry, RecordedAtMs: b.RecordedAtMs,
		AgentSyncID: b.By.AgentSyncID, ProjectSyncID: b.By.ProjectSyncID,
		BackendType: b.By.BackendType, ProviderKey: b.By.ProviderKey, ReportedBy: reporter,
	}
}

// BookedElsewhere 是 Recorded 的反面:执行端转来的一笔在本机账本里的样子。projectID 是它的
// 项目在本机的主键,认不出时为 0。
func BookedElsewhere(conversationID string, projectID int64, ev agentruntime.UsageRecorded) Booked {
	return Booked{
		By: Attribution{
			ConversationID: conversationID, AgentSyncID: ev.AgentSyncID, ProjectSyncID: ev.ProjectSyncID, ProjectID: projectID,
			BackendType: ev.BackendType, ProviderKey: ev.ProviderKey, ReportedBy: ev.ReportedBy,
		},
		Entry: ev.Entry, RecordedAtMs: ev.RecordedAtMs,
	}
}

func (l *usageLedger) RecordBooked(ctx context.Context, booked []Booked) error {
	var refused error
	rows := make([]*usage_entity.Record, 0, len(booked))
	for _, b := range booked {
		switch {
		case b.Entry.Reading != nil:
			refused = errors.Join(refused, errors.New("usage ledger: a booked row carries an unsettled reading"))
			continue
		case b.RecordedAtMs <= 0:
			refused = errors.Join(refused, errors.New("usage ledger: a booked row carries no time"))
			continue
		}
		rows = append(rows, recordOf(b.By, b.Entry, b.RecordedAtMs))
	}
	return errors.Join(refused, appendRows(ctx, rows))
}

func (l *usageLedger) LastBookedID(ctx context.Context, conversationID string) (int64, error) {
	id, err := usage_repo.Usage().LastID(ctx, conversationID)
	if err != nil {
		return 0, fmt.Errorf("find last usage record: %w", err)
	}
	return id, nil
}

func (l *usageLedger) BookedAfter(ctx context.Context, conversationID string, afterID int64) ([]Booked, error) {
	rows, err := usage_repo.Usage().ListAfter(ctx, conversationID, afterID)
	if err != nil {
		return nil, fmt.Errorf("list usage records: %w", err)
	}
	out := make([]Booked, 0, len(rows))
	for _, r := range rows {
		out = append(out, Booked{
			ID: r.ID,
			By: Attribution{
				ConversationID: r.ConversationID, AgentSyncID: r.AgentSyncID, ProjectSyncID: r.ProjectSyncID, ProjectID: r.ProjectID,
				BackendType: r.BackendType, ProviderKey: r.ProviderKey, ReportedBy: r.DeviceFingerprint,
			},
			Entry:        usage.Entry{DedupeID: r.DedupeID, Model: r.Model, Subagent: r.Subagent, Tokens: tokensOf(r)},
			RecordedAtMs: r.Createtime,
		})
	}
	return out, nil
}

func tokensOf(r *usage_entity.Record) usage.Tokens {
	return usage.Tokens{
		Input: r.InputTokens, Output: r.OutputTokens, CacheRead: r.CacheReadTokens,
		CacheWrite5m: r.CacheWrite5mTokens, CacheWrite1h: r.CacheWrite1hTokens,
	}
}
