package ctlaccount

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// Given 执行端拒绝「只点名配置的续聊:这台设备上没有这条会话的引擎配置」,
// When agrctl 把失败说成给人看的那句话,
// Then 它说清该怎么做(回桌面端继续),而不是把裸 RPC 错误原样甩给用户。
func TestReachErr_GivenEngineProfileUnavailable_ThenSaysToContinueFromTheDesktop(t *testing.T) {
	client := &Client{}
	got := client.ReachErr(&rpcerror.Error{Code: rpcerror.CodeRuntimeEngineProfileUnavailable}, "build-box", "conv-1")
	require.Error(t, got)
	assert.Equal(t, "device build-box does not have this session's engine profile; continue it from the desktop app", got.Error())
}
