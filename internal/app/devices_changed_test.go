package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
)

type observedSync struct {
	sync_svc.SyncSvc
	connected func(context.Context)
	presence  func()
}

func (o *observedSync) OnAccountChannelConnected(fn func(context.Context)) { o.connected = fn }
func (o *observedSync) OnDevicePresence(fn func())                         { o.presence = fn }

// 账号通道每次（重）连上、以及账号里有设备上线，都让设备页重读一次清单。
func TestWatchDevicesChanged_WhenTheChannelConnectsOrADeviceComesOnline_ThenTheListIsReadAgain(t *testing.T) {
	sync := &observedSync{}
	(&App{}).watchDevicesChanged(sync)
	notified := 0
	remote_device_svc.SetDevicesChangedEmitter(func() { notified++ })
	t.Cleanup(func() { remote_device_svc.SetDevicesChangedEmitter(nil) })
	require.NotNil(t, sync.connected)
	require.NotNil(t, sync.presence)

	sync.connected(context.Background())
	assert.Equal(t, 1, notified)
	sync.presence()
	assert.Equal(t, 2, notified)
}
