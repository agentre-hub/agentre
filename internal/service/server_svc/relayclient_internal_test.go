package server_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
)

// 账号信号只意味着「去看看」，两种信号各自可以合并。上线通知一多，不能把一条
// sync_version 挤出订阅者的小缓冲——那一次下行就得等 30 秒轮询。
func TestResidentRelayBroadcast_GivenAPresenceBurst_ThenTheSyncVersionIsNotPushedOut(t *testing.T) {
	r := &residentRelay{subs: map[*accountSubscription]struct{}{}}
	sub, unsubscribe := r.subscribe()
	defer unsubscribe()

	for range accountChannelBuffer * 2 {
		r.broadcast(localsync.AccountChannelFrame{Type: localsync.AccountChannelDevicePresence})
	}
	r.broadcast(localsync.AccountChannelFrame{Type: localsync.AccountChannelSyncVersion, Version: 9})

	got, closed := r.takePending(sub)
	require.False(t, closed)
	require.Contains(t, got, localsync.AccountChannelFrame{
		Type: localsync.AccountChannelSyncVersion, Version: 9,
	}, "上线通知的突发不能挤掉 sync_version")
	presence := 0
	for _, frame := range got {
		if frame.Type == localsync.AccountChannelDevicePresence {
			presence++
		}
	}
	assert.Equal(t, 1, presence, "同类上线通知要合并成一条")

	// 反过来也一样：一串 sync_version 不能把上线通知挤掉，且只留最新版本。
	for version := 1; version <= accountChannelBuffer*2; version++ {
		r.broadcast(localsync.AccountChannelFrame{
			Type: localsync.AccountChannelSyncVersion, Version: int64(version),
		})
	}
	r.broadcast(localsync.AccountChannelFrame{Type: localsync.AccountChannelDevicePresence})
	got, _ = r.takePending(sub)
	assert.Contains(t, got, localsync.AccountChannelFrame{
		Type: localsync.AccountChannelDevicePresence,
	}, "sync_version 的突发不能挤掉上线通知")
	versions := 0
	for _, frame := range got {
		if frame.Type == localsync.AccountChannelSyncVersion {
			versions++
			assert.Equal(t, int64(accountChannelBuffer*2), frame.Version, "只留最新的版本")
		}
	}
	assert.Equal(t, 1, versions)
}

// 断线收尾会关掉全部订阅者。广播不能因此往已关闭的 channel 上发送：那是一个 panic，
// 而断线与最后一条信号本来就可能同时发生。
func TestResidentRelayBroadcast_GivenTheSubscribersWereClosed_ThenItDoesNotPanic(t *testing.T) {
	r := &residentRelay{subs: map[*accountSubscription]struct{}{}}
	sub, unsubscribe := r.subscribe()
	r.closeAllSubs()

	assert.NotPanics(t, func() {
		r.broadcast(localsync.AccountChannelFrame{Type: localsync.AccountChannelDevicePresence})
	})
	_, closed := r.takePending(sub)
	assert.True(t, closed, "订阅者要知道这一路已经没了，转发协程才能退出")
	unsubscribe()
}
