package usage_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

func from(source usage.Source, e usage.Entry) usage.Entry { e.Source = source; return e }

// 同一批调用代理和 CLI 都会看到。绑定了供应商的会话只认代理读到的;没绑定的请求不经过代理,
// 只认 CLI 报的。
func TestRecord_GivenTheConversationGoesThroughTheProxy_ThenOnlyWhatTheProxyReadIsBooked(t *testing.T) {
	bound := by
	bound.ProviderKey = "relay"
	login := by
	login.ProviderKey = ""

	t.Run("绑定供应商:CLI 报的调用与累计读数都不入账", func(t *testing.T) {
		s, ledger := newStorage(t)
		require.NoError(t, ledger.Record(context.Background(), bound, []usage.Entry{
			mainCall("cli-1", 100), reading(1, 0, 400, mainCall("cli-1", 100)),
			from(usage.SourceProxy, mainCall("gw-1", 100)), from(usage.SourceProxy, mainCall("gw-2", 7)),
		}))
		mainLine, subagents := s.spent()
		assert.Equal(t, [2]int64{107, 0}, [2]int64{mainLine, subagents})
	})
	t.Run("绑定供应商:确知没经过代理的那几次照记", func(t *testing.T) {
		s, ledger := newStorage(t)
		require.NoError(t, ledger.Record(context.Background(), bound, []usage.Entry{from(usage.SourceDirect, mainCall("cli-1", 100))}))
		assert.True(t, s.has("cli-1"))
	})
	t.Run("改回 CLI 登录:代理记过的不再计一遍,之后的照结算", func(t *testing.T) {
		s, ledger := newStorage(t)
		ctx := context.Background()
		require.NoError(t, ledger.Record(ctx, bound, []usage.Entry{from(usage.SourceProxy, mainCall("gw-1", 400)), reading(1, 0, 400)}))
		require.NoError(t, ledger.Record(ctx, bound, []usage.Entry{from(usage.SourceProxy, mainCall("gw-2", 50))}))
		next := reading(1, 450, 600, mainCall("cli-9", 30))
		next.DedupeID, next.Reading.Process, next.Reading.FromZero = "r9", "q", false
		require.NoError(t, ledger.Record(ctx, login, []usage.Entry{next}))
		mainLine, subagents := s.spent()
		assert.Equal(t, [2]int64{480, 120}, [2]int64{mainLine, subagents})
	})
	t.Run("子代理没经过代理的那几次不算在会话绑定的供应商名下", func(t *testing.T) {
		s, ledger := newStorage(t)
		require.NoError(t, ledger.Record(context.Background(), bound, []usage.Entry{
			from(usage.SourceDirect, mainCall("own", 5)), from(usage.SourceProxy, mainCall("gw", 7)),
		}))
		billedTo := map[string]string{}
		for _, r := range s.rows {
			billedTo[r.DedupeID] = r.ProviderKey
		}
		assert.Equal(t, map[string]string{"own": "", "gw": "relay"}, billedTo)
	})
	t.Run("不经代理的后端:绑没绑供应商都认它自己报的", func(t *testing.T) {
		s, ledger := newStorage(t)
		builtin := bound
		builtin.BackendType = "builtin"
		require.NoError(t, ledger.Record(context.Background(), builtin, []usage.Entry{mainCall("b-1", 100)}))
		assert.True(t, s.has("b-1"))
	})
}

// 旧进程退出时补的那份读数,可能比接替它的进程的第一份还晚到。那一段新进程的起点里已经有了。
func TestSettle_GivenAReplacedProcessReportsLate_ThenItAddsNothing(t *testing.T) {
	s, ledger := newStorage(t)
	ctx := context.Background()
	at := func(process string, seq int, before, total int64, calls ...usage.Entry) usage.Entry {
		e := reading(seq, before, total, calls...)
		e.DedupeID = process + e.DedupeID
		e.Reading.Process, e.Reading.FromZero, e.Reading.Subagents = process, process == "old", false
		return e
	}
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{at("old", 1, 0, 100, mainCall("m1", 100))}))
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{at("new", 1, 130, 150, mainCall("m2", 20))}))
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{at("old", 2, 100, 130)}))
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{at("new", 2, 150, 160, mainCall("m3", 10))}))
	mainLine, subagents := s.spent()
	assert.Equal(t, [2]int64{160, 0}, [2]int64{mainLine, subagents})
}

// 退出时补的读数与上一轮的收尾读数各走一路。先到的那份带着上一轮的主线调用,后到的只剩去重。
func TestSettle_GivenTheExitReadingOvertakesTheTurnsOwn_ThenTheMainLineIsNotCountedTwice(t *testing.T) {
	s, ledger := newStorage(t)
	ctx := context.Background()
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{reading(2, 100, 130, mainCall("m1", 100))}))
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{reading(1, 0, 100, mainCall("m1", 100))}))
	mainLine, subagents := s.spent()
	assert.Equal(t, int64(130), mainLine+subagents)
}
