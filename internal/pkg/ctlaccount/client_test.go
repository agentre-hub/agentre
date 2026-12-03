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

// Given 执行端报与账号 server 的同步版本不一致，When agrctl 把失败说成给人看的那句话，Then 指明
// 是哪台设备、两端各是什么版本、两端要用同一版本，不判断该升级哪一端。
func TestReachErr_GivenSyncVersionMismatch_ThenNamesTheDeviceAndBothVersions(t *testing.T) {
	client := &Client{}
	assert.EqualError(t, client.ReachErr(rpcerror.SyncVersionMismatch("0.2.0", "0.1.0"), "build-box", "conv-1"),
		`agentred on device build-box and the account server use different sync versions (the server uses "0.2.0", agentred uses "0.1.0"); both sides must use the same version`)
	assert.EqualError(t, client.ReachErr(rpcerror.SyncVersionMismatch("", "0.1.0"), "build-box", "conv-1"),
		`the account server did not report a sync version (agentred on device build-box uses "0.1.0"); both sides must use the same version`)
	assert.EqualError(t, client.ReachErr(&rpcerror.Error{Code: rpcerror.CodeSyncVersionMismatch, Message: "as sent"}, "build-box", ""), "as sent")
}
