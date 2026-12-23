package fake

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func TestRun_RawDirectiveStreamsSuppliedTextVerbatim(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	supplied := `<widget title="Quota Planner">value</widget>`
	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 21,
		UserText:  RawDirectivePrefix + supplied,
	})
	require.NoError(t, err)

	var text string
	var deltas int
	var sawDone bool
	for ev := range events {
		switch e := ev.(type) {
		case agentruntime.TextDelta:
			text += e.Text
			deltas++
		case agentruntime.Done:
			sawDone = true
		}
	}

	assert.True(t, sawDone)
	assert.Equal(t, supplied, text)
	assert.Greater(t, deltas, 1)
}

func TestRun_RawDirectiveDoesNotEscapeSuppliedTextAndIgnoresBlank(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	supplied := `Plan "A" & <widget>`
	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 22,
		UserText:  RawDirectivePrefix + supplied,
	})
	require.NoError(t, err)

	var text string
	for ev := range events {
		if d, ok := ev.(agentruntime.TextDelta); ok {
			text += d.Text
		}
	}
	assert.Equal(t, supplied, text)

	blankEvents, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 23,
		UserText:  RawDirectivePrefix + "   ",
	})
	require.NoError(t, err)
	var blankText string
	for ev := range blankEvents {
		if d, ok := ev.(agentruntime.TextDelta); ok {
			blankText += d.Text
		}
	}
	assert.Equal(t, ReplyPrefix+RawDirectivePrefix+"   ", blankText)
}
