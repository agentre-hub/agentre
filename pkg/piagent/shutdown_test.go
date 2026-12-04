package piagent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// Given agent 收尾已经开始, When 再起 Pi 进程, Then 拒绝,且调用方认得出这是收尾拒绝
// (而不是 Pi 起不来),不会把它当成一次失败的轮次。
func TestStartRPC_GivenAgentShutdownBegun_ThenRefusalStaysIdentifiable(t *testing.T) {
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
	cliprocess.BeginShutdown()

	_, err := New(WithBinary("/bin/sh")).startRPC(context.Background())

	require.ErrorIs(t, err, cliprocess.ErrShuttingDown)
	assert.NotErrorIs(t, err, ErrProcessDead)
}
