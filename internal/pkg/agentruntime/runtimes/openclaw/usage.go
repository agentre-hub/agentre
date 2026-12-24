package openclaw

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// UsageReporting 实现 agentruntime.UsageReporter。
func (*Runtime) UsageReporting() agentruntime.UsageReporting {
	return agentruntime.UsageReporting{
		Main:     agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
	}
}

// 账本首选按会话历史里的消息记(history_usage.go);这里是历史给不出时的退路:网关的会话
// 记录每个 run 结束后写一次,是那一个 run 的数(不是累计值),子会话各有各的记录。所以不取
// 差额,只认「这份数字是不是新写的」和给它一个稳定标识。

// runTokens 是记录里那个 run 的用量;inputTokens 本就不含缓存。
func (r *sessionRecord) runTokens() usage.Tokens {
	return usage.Normalize(usage.Report{
		Input: int64(r.InputTokens), Output: int64(r.OutputTokens),
		CacheRead: int64(r.CacheRead), CacheWrite: int64(r.CacheWrite),
	})
}

// rowBaseline 是一轮开始前会话记录的位置。
type rowBaseline struct {
	// known 表示读到过会话记录;读不到就认不出哪些数字是这一轮写的,账本一笔不记。
	known bool
	// endedAt 是开轮前会话记录的 endedAt:收轮补 usage 时要等它变大,否则读到的还是上一轮的数字。
	endedAt int64
	// booked 是记录里已经算过账(或开轮前就在)的那组数字。
	booked usage.Tokens
}

// baselineOf 记下开轮前的会话记录;nil = 没读到。
func baselineOf(record *sessionRecord) rowBaseline {
	if record == nil {
		return rowBaseline{}
	}
	return rowBaseline{known: true, endedAt: record.EndedAt, booked: record.runTokens()}
}

// bookYieldedRun 在换到后续 run 时记下让出的那个 run:记录只留最后一个 run 的数,等到
// 收轮就被盖掉了。
func (a *activeTurn) bookYieldedRun(runID string) {
	if !a.sessionDescribe {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), sessionUsageTimeout)
	defer cancel()
	if record := describeSession(ctx, a.client, a.sessionKey); record != nil {
		a.bookRunAs(runID, record)
	}
}

// bookRun 记下当前 run。
func (a *activeTurn) bookRun(record *sessionRecord) {
	runID, _ := a.currentRun()
	a.bookRunAs(runID, record)
}

// bookRunAs 备下一个 run 的用量,收轮时历史给不出才记。停掉或出错的 run 可能什么都没写,
// 记录里还是上一个 run 的数字,所以与已经算过的一样就不记。
func (a *activeTurn) bookRunAs(runID string, record *sessionRecord) {
	tokens := record.runTokens()
	if !a.row.known || tokens.IsZero() || tokens == a.row.booked {
		return
	}
	a.row.booked = tokens
	a.rowRuns = append(a.rowRuns, usage.Entry{
		DedupeID: "openclaw:run:" + runID,
		Model:    qualifiedModel(record.ModelProvider, record.Model),
		Tokens:   tokens,
	})
}

// settleUsage 在收轮时补齐消息上的数字并记账,两步共用一份时间预算;交回读到的会话记录。
func (a *activeTurn) settleUsage() *sessionRecord {
	// 收轮时 turnCtx 可能已被用户的「停止」取消,但中止轮同样有 token 花销,
	// 用 WithoutCancel 让补数照常发生。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx),
		sessionUsageTimeout+time.Duration(sessionUsagePollAttempts)*sessionUsagePollInterval)
	defer cancel()
	record := a.publishSessionUsage(ctx)
	a.bookMain(ctx)
	if record != nil {
		a.bookChildren(ctx, record.ChildSessions)
	}
	if a.link != nil {
		a.link.row = a.row
		if record != nil {
			a.link.row.endedAt = max(record.EndedAt, a.row.endedAt)
		}
	}
	return record
}

// bookMain 记主线:开轮之后历史里新出现的助手消息各一笔;历史给不出时记会话行备下的。留给同一条
// 连接上下一轮的位置随之前移;记了会话行就不留,免得同一个 run 又按消息记一遍。
func (a *activeTurn) bookMain(ctx context.Context) {
	var next *historyMark
	if a.link != nil {
		defer func() { a.link.mark = next }()
	}
	if a.historyMark != nil {
		if messages, ok := readHistory(ctx, a.client, a.sessionKey, *a.historyMark, historyNoText); ok {
			messages = slices.DeleteFunc(messages, func(m historyMessage) bool { return a.belongsElsewhere(m.Meta.RunID) })
			entries := historyEntries(a.sessionKey, messages, *a.historyMark, false)
			if len(entries) > 0 || len(a.rowRuns) == 0 {
				next = a.historyMark.after(messages)
				a.report(ctx, entries)
				return
			}
		}
	}
	if len(a.rowRuns) == 0 {
		next = a.historyMark
	}
	a.report(ctx, a.rowRuns)
}

// belongsElsewhere 报告一个 run 是不是网关为后台命令另开的,它的账归它自己那一轮。
func (a *activeTurn) belongsElsewhere(runID string) bool {
	return a.link != nil && a.link.owed > 0 && runID != "" && !a.link.known[runID] && !a.runs()[runID]
}

// bookChildren 把子会话(连同它们的子会话)记为子代理。
func (a *activeTurn) bookChildren(ctx context.Context, keys []string) {
	visited := map[string]bool{a.sessionKey: true}
	for queue := keys; len(queue) > 0; queue = queue[1:] {
		key := queue[0]
		if visited[key] {
			continue
		}
		visited[key] = true
		record := describeSession(ctx, a.client, key)
		if record == nil {
			continue
		}
		queue = append(queue, record.ChildSessions...)
		// 子会话列表里也可能有从父会话分叉出来、由别处在用的会话,那不是子代理。
		if record.SpawnedBy != "" || strings.Contains(key, ":subagent:") {
			a.bookChild(ctx, key, record)
		}
	}
}

// bookChild 记一个子会话。历史带用量时按消息记,还在跑的也记已经写下的。否则按会话行记:
// 只记开轮前那次 run 结束之后才跑完的,更早的不是本轮以来花的,还在跑的留到以后;标识带
// 结束时间,同一个子会话连着几轮被列出也只记一次。
func (a *activeTurn) bookChild(ctx context.Context, key string, record *sessionRecord) {
	if spend := a.spend; spend != nil {
		mark := historyMark{since: max(spend.floor, spend.rowThrough[key])}
		if messages, ok := readHistory(ctx, a.client, key, mark, historyNoText); ok {
			if slices.ContainsFunc(messages, func(m historyMessage) bool { return !m.tokens().IsZero() }) {
				spend.fromHistory[key] = true
				a.report(ctx, historyEntries(key, messages, mark, true))
				return
			}
		}
		if spend.fromHistory[key] {
			return
		}
	}
	tokens := record.runTokens()
	if !a.row.known || tokens.IsZero() || record.EndedAt <= a.row.endedAt {
		return
	}
	if a.spend != nil {
		a.spend.rowThrough[key] = record.EndedAt + 1
	}
	a.report(ctx, []usage.Entry{{
		DedupeID: fmt.Sprintf("openclaw:child:%s:%d", key, record.EndedAt),
		Model:    qualifiedModel(record.ModelProvider, record.Model),
		Subagent: true,
		Tokens:   tokens,
	}})
}

// report 交出几笔账,合成一个事件。缓冲满着就等消费方腾位置,和其它事件一样;用户停止之后 a.ctx
// 已经取消,但花掉的照记,再等到收轮的时间预算 ctx 用完为止。
func (a *activeTurn) report(ctx context.Context, entries []usage.Entry) {
	if len(entries) == 0 {
		return
	}
	event := agentruntime.UsageReported{Entries: entries}
	if a.emit(event) {
		return
	}
	select {
	case a.out <- event:
		return
	case <-ctx.Done():
	}
	// 预算早就用完时,有空位也还放得进去。
	select {
	case a.out <- event:
	default:
		logger.Ctx(ctx).Warn("openclaw.activeTurn.report: event consumer stalled; usage not reported",
			zap.String("sessionKey", a.sessionKey), zap.Int("entries", len(entries)))
	}
}
