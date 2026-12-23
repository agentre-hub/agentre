// Package backgroundworktest 是 agentruntime.BackgroundWorkSource 的公共契约测试:每个实现
// 用自己的假进程各跑一遍。
package backgroundworktest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

// Fixture 是一个被测 runtime:会话 SessionID 已有一个空闲进程,它的清单由 Book 控制。
type Fixture struct {
	Source    agentruntime.BackgroundWorkSource
	Pool      *agentruntime.CLISessionPool
	SessionID int64
	Book      *bgwork.Book
}

// Run 对一个实现跑完整套约定。
func Run(t *testing.T, newFixture func(t *testing.T) Fixture) {
	t.Helper()

	t.Run("reports the full current list on registration and on every change", func(t *testing.T) {
		f := newFixture(t)
		f.Book.Add(bgwork.Item{ID: "a", Kind: bgwork.Agent})
		var seen []bgwork.Counts
		pids := map[agentruntime.ProcessID]bool{}
		require.True(t, f.Source.ObserveBackgroundWork(f.SessionID, func(w agentruntime.BackgroundWork) {
			seen = append(seen, w.Counts)
			pids[w.ProcessID] = true
		}))
		f.Book.Add(bgwork.Item{ID: "b", Kind: bgwork.Command})
		f.Book.Close()

		assert.Equal(t, []bgwork.Counts{{Agents: 1}, {Agents: 1, Commands: 1}, {}}, seen)
		assert.Len(t, pids, 1, "一个进程的清单始终带同一个进程身份")
		assert.NotContains(t, pids, agentruntime.ProcessID(0))
	})

	t.Run("unknown session has nothing to observe", func(t *testing.T) {
		f := newFixture(t)
		assert.False(t, f.Source.ObserveBackgroundWork(f.SessionID+1, func(agentruntime.BackgroundWork) {
			t.Error("must not be called")
		}))
	})

	t.Run("idle cleanup spares a process that still has work", func(t *testing.T) {
		f := newFixture(t)
		f.Book.Add(bgwork.Item{ID: "a", Kind: bgwork.Agent})
		time.Sleep(5 * time.Millisecond)
		assert.Zero(t, f.Pool.PruneIdleOlderThan(time.Millisecond))

		f.Book.Remove("a")
		time.Sleep(5 * time.Millisecond)
		assert.Equal(t, 1, f.Pool.PruneIdleOlderThan(time.Millisecond))
	})
}
