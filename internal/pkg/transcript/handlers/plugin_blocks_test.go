package handlers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

func TestPluginPageHandler(t *testing.T) {
	acc := turn.New()
	em := &fakeEmit{}
	h := PluginPageHandler{}

	err := h.Apply(context.Background(), agentruntime.PluginPage{
		PluginSyncID: "plg-db",
		PluginName:   "数据库",
		PluginIcon:   "db.svg",
		Tool:         "query",
		CallID:       "call-1",
		HTML:         "<div>ok</div>",
		ResultJSON:   json.RawMessage(`{"rows":1}`),
		Domains:      []string{"api.example.com"},
	}, acc, em, &turn.TurnContext{Stream: "s"})
	require.NoError(t, err)

	final := acc.Finalize()
	require.Len(t, final, 1)
	page, ok := final[0].(*blocks.PluginPageBlock)
	require.True(t, ok)
	assert.Equal(t, "plg-db", page.PluginSyncID)
	assert.Equal(t, "db.svg", page.PluginIcon)
	assert.Equal(t, "<div>ok</div>", page.HTML)
	require.Len(t, em.events, 1)

	// 超出 1 MiB 的页面不落 plugin_page 块也不发流事件。
	overAcc := turn.New()
	overEm := &fakeEmit{}
	err = h.Apply(context.Background(), agentruntime.PluginPage{
		PluginSyncID: "plg-db",
		PluginName:   "数据库",
		Tool:         "query",
		HTML:         strings.Repeat("x", blocks.MaxPluginPageHTMLBytes+1),
	}, overAcc, overEm, &turn.TurnContext{Stream: "s"})
	require.NoError(t, err)
	assert.Empty(t, overAcc.Finalize())
	assert.Empty(t, overEm.events)
}

func TestPluginNoticeHandler(t *testing.T) {
	acc := turn.New()
	em := &fakeEmit{}
	h := PluginNoticeHandler{}

	err := h.Apply(context.Background(), agentruntime.PluginNotice{
		PluginSyncID: "plg-gh",
		PluginName:   "GitHub",
		State:        "needs_config",
		Reason:       "缺少令牌",
	}, acc, em, &turn.TurnContext{Stream: "s"})
	require.NoError(t, err)

	final := acc.Finalize()
	require.Len(t, final, 1)
	notice, ok := final[0].(*blocks.PluginNoticeBlock)
	require.True(t, ok)
	assert.Equal(t, "GitHub", notice.PluginName)
	assert.Equal(t, "缺少令牌", notice.Reason)
	require.Len(t, em.events, 1)
}
