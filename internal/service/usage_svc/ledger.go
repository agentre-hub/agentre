// Package usage_svc 是用量的记账入口。桌面端与 agentred 调同一个,只换各自注册的仓储。
package usage_svc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Attribution 是一笔用量在记账那一刻的归属,由宿主给出。各列含义见 usage_entity.Record。
type Attribution struct {
	ConversationID string
	AgentSyncID    string
	ProjectSyncID  string
	// ProjectID 是本机项目主键,agentred 留 0。
	ProjectID   int64
	BackendType string
	ProviderKey string
	// ReportedBy 是向账号上报这一笔的机器,空 = 本机。
	ReportedBy devicefp.Carrier
}

// MeteredByProxy 报这份归属下的模型调用是不是由本机代理逐次记账:绑定了供应商、请求又经代理转发。
// 两边都会看到同一批调用,所以它同时决定代理记不记(gateway_svc)和后端自己报的认不认。
func (a Attribution) MeteredByProxy() bool {
	return a.ProviderKey != "" && engine_profile_entity.BackendType(a.BackendType).UsesModelProxy()
}

// UsageLedger 是唯一的记账入口:判重、补时间、写归属、结算累计读数、落库。
type UsageLedger interface {
	// Record 记下 entries,累计读数就地结算。同一会话里 DedupeID 相同的只记第一次;全零的不记。
	// 有几笔不合格时其余的照记,并把不合格的原因作为错误交回。调用方只记日志,不得因此影响这一轮。
	// by.MeteredByProxy 时后端自己报的(SourceBackend)不入账,累计读数只推进基线。
	Record(ctx context.Context, by Attribution, entries []usage.Entry) error
	// Settle 结算一份累计读数(reading.Reading 非空),交回由它得出并已记下的用量。读数带来的
	// 主线调用先入账,再按 usage.Settle 取差额;基线与账本同成同败,失败时这一段留给下一份
	// 读数补上。
	Settle(ctx context.Context, by Attribution, reading usage.Entry) ([]usage.Entry, error)
	// SessionTotals 交回一条会话的累计用量,含子代理。
	SessionTotals(ctx context.Context, conversationID string) (usage.Tokens, error)
	// RecordBooked 照抄别的机器已经入过账的几笔:时刻与归属用它们原来的,不补时间、不结算。
	// 本机已有的(会话 + DedupeID)跳过。不合格的几笔作为错误交回,其余照记。
	RecordBooked(ctx context.Context, booked []Booked) error
	// LastBookedID 交回一条会话最近入账的那一笔的主键,没有时为 0。
	LastBookedID(ctx context.Context, conversationID string) (int64, error)
	// BookedAfter 按入账次序交回一条会话里主键大于 afterID 的各笔。
	BookedAfter(ctx context.Context, conversationID string, afterID int64) ([]Booked, error)
}

var defaultLedger UsageLedger = &usageLedger{now: time.Now}

// Ledger 交回记账入口。
func Ledger() UsageLedger { return defaultLedger }

type usageLedger struct {
	now func() time.Time

	// settleMu 串行化结算。settled 是每条会话最近结算过的读数:几路事件流各自消费,同一进程里
	// 晚到的旧读数、已被接替的进程晚到的读数都不能再推进基线。只需活得和进程一样长 —— 读数出自本进程起的子进程。
	settleMu sync.Mutex
	settled  map[string]readingOrder
}

type readingOrder struct {
	process string
	seq     int
	// replaced 是之前结算过、已被 process 接替的进程。
	replaced map[string]bool
}

func (o readingOrder) stale(r usage.Reading) bool {
	return o.replaced[r.Process] || (o.process == r.Process && r.Seq < o.seq)
}

func (o readingOrder) advance(r usage.Reading) readingOrder {
	if o.process != "" && o.process != r.Process {
		if o.replaced == nil {
			o.replaced = map[string]bool{}
		}
		o.replaced[o.process] = true
	}
	o.process, o.seq = r.Process, r.Seq
	return o
}

func (l *usageLedger) Record(ctx context.Context, by Attribution, entries []usage.Entry) error {
	var failed error
	spent := make([]usage.Entry, 0, len(entries))
	for _, e := range entries {
		if e.Reading == nil {
			if e.Source != usage.SourceBackend || !by.MeteredByProxy() {
				spent = append(spent, e)
			}
			continue
		}
		if _, err := l.Settle(ctx, by, e); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return errors.Join(failed, l.append(ctx, by, spent))
}

func (l *usageLedger) Settle(ctx context.Context, by Attribution, reading usage.Entry) ([]usage.Entry, error) {
	if reading.Reading == nil {
		return nil, errors.New("usage ledger: entry carries no reading")
	}
	r := *reading.Reading
	if by.MeteredByProxy() {
		r.Covered, r.Main = true, nil
	}
	if err := (&usage_entity.Record{ConversationID: by.ConversationID, DedupeID: reading.DedupeID}).Check(); err != nil {
		return nil, err
	}
	l.settleMu.Lock()
	defer l.settleMu.Unlock()

	last := l.settled[by.ConversationID]
	stale := last.stale(r)
	var out []usage.Entry
	err := usage_repo.Usage().Atomically(ctx, func(ctx context.Context) error {
		if err := l.append(ctx, by, r.Main); err != nil || stale {
			return err
		}
		booked, err := usage_repo.Usage().MainTotals(ctx, by.ConversationID, by.BackendType)
		if err != nil {
			return fmt.Errorf("sum main line usage: %w", err)
		}
		out, err = usage.Settle(ctx, usage_repo.Baseline(), by.ConversationID, reading.DedupeID, r, booked)
		if err != nil {
			return fmt.Errorf("advance usage baselines: %w", err)
		}
		return l.append(ctx, by, out)
	})
	if err != nil {
		return nil, err
	}
	if !stale {
		if l.settled == nil {
			l.settled = map[string]readingOrder{}
		}
		l.settled[by.ConversationID] = last.advance(r)
	}
	return out, nil
}

func (l *usageLedger) SessionTotals(ctx context.Context, conversationID string) (usage.Tokens, error) {
	total, err := usage_repo.Usage().SessionTotals(ctx, conversationID)
	if err != nil {
		return usage.Tokens{}, fmt.Errorf("sum session usage: %w", err)
	}
	return total, nil
}

// append 补上时间与归属,把 entries 写进账本。
func (l *usageLedger) append(ctx context.Context, by Attribution, entries []usage.Entry) error {
	now := l.now().UnixMilli()
	rows := make([]*usage_entity.Record, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, recordOf(by, e, now))
	}
	return appendRows(ctx, rows)
}

func recordOf(by Attribution, e usage.Entry, recordedAtMs int64) *usage_entity.Record {
	row := &usage_entity.Record{
		ConversationID: by.ConversationID, DedupeID: e.DedupeID,
		AgentSyncID: by.AgentSyncID, ProjectSyncID: by.ProjectSyncID, ProjectID: by.ProjectID,
		BackendType: by.BackendType, ProviderKey: by.ProviderKey, Model: e.Model, Subagent: e.Subagent,
		DeviceFingerprint: by.ReportedBy, Createtime: recordedAtMs,
	}
	if e.Source == usage.SourceDirect {
		row.ProviderKey = "" // 用的是 CLI 自己配置的供应商,不是会话绑定的那家
	}
	row.SetTokens(e.Tokens)
	return row
}

// appendRows 落库:全零的不记,判不了重的拒掉并作为错误交回,其余照记。
func appendRows(ctx context.Context, rows []*usage_entity.Record) error {
	var refused error
	accepted := make([]*usage_entity.Record, 0, len(rows))
	for _, row := range rows {
		if tokensOf(row).IsZero() {
			continue
		}
		if err := row.Check(); err != nil {
			refused = errors.Join(refused, err)
			continue
		}
		accepted = append(accepted, row)
	}
	if len(accepted) == 0 {
		return refused
	}
	if err := usage_repo.Usage().Append(ctx, accepted); err != nil {
		return errors.Join(refused, fmt.Errorf("append usage records: %w", err))
	}
	return refused
}
