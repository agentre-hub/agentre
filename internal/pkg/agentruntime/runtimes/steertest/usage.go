package steertest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// UsagePeer 是还会报用量的对端。
type UsagePeer interface {
	Peer
	// Spend 让当前轮的模型跑完一次调用,花掉 input 个未命中缓存的输入 token,并照这个引擎真实
	// 的方式报出来:有的当场报,有的随这一轮结束报。返回时这份上报已经发出(或备好)。
	Spend(t *testing.T, input int64)
}

// RunUsage 对一个引擎跑「运行中发消息」与用量记账的合并约定:一轮不论怎么收场、消息怎么送达,
// 每次模型调用恰好记一笔。逐后端的口径归 usagetest,这里只数次数。
//
// unreported 列出这个引擎在哪些收场下报不出用量(键同 endings),值是原因;那几种只要求不多记。
func RunUsage(t *testing.T, newFixture func(t *testing.T) Fixture, unreported map[string]string) {
	t.Helper()
	probe := newFixture(t)
	profile := agentruntime.DeliveryProfileOf(probe.Runtime, probe.Request.SessionID)
	start := func(t *testing.T) (*host, UsagePeer) {
		h := newHost(t, newFixture(t), profile)
		peer, ok := h.peer.(UsagePeer)
		require.Truef(t, ok, "%T reports no usage", h.peer)
		h.startRunning(t, "first")
		return h, peer
	}

	t.Run("a turn that ends normally", func(t *testing.T) {
		h, peer := start(t)
		peer.Spend(t, 1)
		peer.Finish(t)
		h.settle(t)
		h.requireSpent(t, 1)
	})
	for _, mode := range profile.Modes {
		t.Run("a message delivered as "+string(mode), func(t *testing.T) {
			h, peer := start(t)
			peer.Spend(t, 1)
			h.mustSteer(t, "m", mode, "message", 0)
			assert.Contains(t, h.readAs(t, "m", mode).Text, "message")
			peer.Spend(t, 10)
			peer.Finish(t)
			h.settle(t, "m")
			h.requireSpent(t, 11)

			h.startRunning(t, "next")
			peer.Spend(t, 100)
			peer.Finish(t)
			h.settle(t)
			h.requireSpent(t, 111)
		})
	}
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			h, peer := start(t)
			peer.Spend(t, 1)
			end(t, h)
			h.settle(t)
			want := int64(1)
			if reason := unreported[name]; reason != "" {
				t.Logf("not reported: %s", reason)
				want = 0
			}
			h.requireSpent(t, want)

			h.startRunning(t, "next")
			peer.Spend(t, 10)
			peer.Finish(t)
			h.settle(t)
			h.requireSpent(t, want+10)
		})
	}
}

// requireSpent 检查到此刻一共记下多少输入 token。用例给各次调用的数各占一个十进制位,漏记与
// 重复记都看得出来。
func (h *host) requireSpent(t *testing.T, want int64) {
	t.Helper()
	assert.Equal(t, want, h.spent())
}

// spent 照记账的规则去重后相加。
func (h *host) spent() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	var total int64
	for _, e := range h.usage {
		if !seen[e.DedupeID] {
			seen[e.DedupeID] = true
			total += e.Tokens.Input
		}
	}
	return total
}
