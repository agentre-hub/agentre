package fake

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func TestRun_CardDirectiveStreamsInteractiveCard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 21,
		UserText:  "e2e-card:Quota Planner",
	})
	require.NoError(t, err)

	var text string
	var sawDone bool
	for ev := range events {
		switch e := ev.(type) {
		case agentruntime.TextDelta:
			text += e.Text
		case agentruntime.Done:
			sawDone = true
		}
	}

	assert.True(t, sawDone)
	assert.Contains(t, text, `<card title="Quota Planner">`)
	assert.Contains(t, text, `<calc name="total" value="{qty * 25}" />`)
	assert.Contains(t, text, `<slider name="qty" label="Units" min="1" max="10" step="1" default="2" unit="units" />`)
	assert.Contains(t, text, `<stat label="Total Cost" value="{total}" unit="credits" />`)
	assert.Contains(t, text, `<button primary submit action="confirm_plan">Confirm Plan</button>`)
	assert.Contains(t, text, `</card>`)
	// 卡片必须直接出现在回复正文里，绝不包在代码围栏内（否则前端按纯代码块渲染）。
	assert.NotContains(t, text, "```")
}

func TestRun_CardDirectiveEscapesTitleAttributeAndIgnoresBlank(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 22,
		UserText:  `e2e-card:Plan "A" & <B>`,
	})
	require.NoError(t, err)

	var text string
	for ev := range events {
		if d, ok := ev.(agentruntime.TextDelta); ok {
			text += d.Text
		}
	}
	assert.Contains(t, text, `<card title="Plan &quot;A&quot; &amp; &lt;B&gt;">`)

	blankEvents, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 23,
		UserText:  "e2e-card:   ",
	})
	require.NoError(t, err)
	var blankText string
	for ev := range blankEvents {
		if d, ok := ev.(agentruntime.TextDelta); ok {
			blankText += d.Text
		}
	}
	assert.NotContains(t, blankText, "<card")
}
