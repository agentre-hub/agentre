package pluginevents_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
)

func TestTurnTracker_NoteLookupCompleteAndUndo(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	tr := pluginevents.NewTurnTracker(pluginevents.TurnTrackerOptions{
		Clock:      clk,
		MaxEntries: 16,
		TTL:        24 * time.Hour,
	})

	// 登记插件本轮触发来源后可查到；不同插件的 Complete 不能误删。
	undo := tr.Note("conv-1", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"})
	got := tr.Lookup("conv-1")
	require.NotNil(t, got)
	assert.Equal(t, pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"}, *got)

	tr.Complete("conv-1", "plug-other")
	assert.NotNil(t, tr.Lookup("conv-1"), "other plugin handling event must not clear triggering plugin's turn")

	// 发送失败调用 undo 立即清除；后续人工轮次不会误归属给插件。
	undo()
	assert.Nil(t, tr.Lookup("conv-1"))

	// 若新轮次已覆盖同一会话，旧轮次的 undo 不能误删新轮次。
	undoOld := tr.Note("conv-2", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:1"})
	_ = tr.Note("conv-2", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:2"})
	undoOld()
	got = tr.Lookup("conv-2")
	require.NotNil(t, got)
	assert.Equal(t, "tg:2", got.ExternalID)

	// 对应插件完成终态事件处理后清除。
	tr.Complete("conv-2", "plug-tg")
	assert.Nil(t, tr.Lookup("conv-2"))
}

func TestTurnTracker_BoundsSizeAndAge(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	tr := pluginevents.NewTurnTracker(pluginevents.TurnTrackerOptions{
		Clock:      clk,
		MaxEntries: 2,
		TTL:        24 * time.Hour,
	})

	tr.Note("conv-1", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:1"})
	clk.Advance(time.Minute)
	tr.Note("conv-2", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:2"})
	clk.Advance(time.Minute)
	tr.Note("conv-3", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:3"})

	// 超出容量上限时淘汰最旧条目。
	assert.Nil(t, tr.Lookup("conv-1"))
	assert.NotNil(t, tr.Lookup("conv-2"))
	assert.NotNil(t, tr.Lookup("conv-3"))

	// 长轮次在 24 小时以内仍有效，超过 24 小时自动过期。
	clk.Advance(23 * time.Hour)
	assert.NotNil(t, tr.Lookup("conv-3"))

	clk.Advance(2 * time.Hour)
	assert.Nil(t, tr.Lookup("conv-2"))
	assert.Nil(t, tr.Lookup("conv-3"))
}
