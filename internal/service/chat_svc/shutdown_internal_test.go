package chat_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// recordingPreparedRun 是一轮 Pi 已经备好、prompt 还扣着的运行。
type recordingPreparedRun struct{ starts int }

func (r *recordingPreparedRun) Start(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.starts++
	ch := make(chan agentruntime.Event)
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

func (*recordingPreparedRun) Close(context.Context) error { return nil }

// Given 一轮 Pi 已经备好进程、prompt 还扣着, When 退出应用的收尾在发出 prompt 之前开始,
// Then prompt 不再发出(这一轮不开),交回 ErrShuttingDown。
func TestPreparedTurnRun_GivenShutdownBeforeTheDeferredPromptStarts_ThenItIsRefused(t *testing.T) {
	deferred := &recordingPreparedRun{}
	prepared := &preparedTurnRun{deferred: deferred}
	t.Cleanup(cliprocess.ResetShutdownForTest)
	BeginShutdown()

	err := prepared.start(context.Background())

	require.ErrorIs(t, err, agentruntime.ErrShuttingDown)
	assert.Zero(t, deferred.starts, "the withheld prompt is not sent")
}

// Given 收尾没开始, When 发出扣着的 prompt, Then 照常开这一轮。
func TestPreparedTurnRun_GivenNoShutdown_ThenTheDeferredPromptStarts(t *testing.T) {
	deferred := &recordingPreparedRun{}
	prepared := &preparedTurnRun{deferred: deferred}

	require.NoError(t, prepared.start(context.Background()))
	assert.Equal(t, 1, deferred.starts)
}
