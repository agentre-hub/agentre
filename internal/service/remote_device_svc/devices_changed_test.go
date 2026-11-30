package remote_device_svc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
)

// 设备行的版本与系统来自心跳写下的缓存：值真的变了才通知界面重读，同样的心跳不重复通知。
func TestRecordDeviceBuildAndOS_NotifyOnlyWhenTheValueChanges(t *testing.T) {
	notified := 0
	remote_device_svc.SetDevicesChangedEmitter(func() { notified++ })
	t.Cleanup(func() { remote_device_svc.SetDevicesChangedEmitter(nil) })
	svc := remote_device_svc.New(nil, nil, nil, nil)

	svc.RecordDeviceOS(7, "linux/amd64")
	assert.Equal(t, 1, notified, "the first reported system")
	svc.RecordDeviceBuild(7, "0.5.2", "a1b2c3d")
	assert.Equal(t, 2, notified, "the first reported version")

	svc.RecordDeviceBuild(7, "0.5.2", "a1b2c3d")
	svc.RecordDeviceOS(7, "linux/amd64")
	assert.Equal(t, 2, notified, "the same heartbeat again")

	svc.RecordDeviceBuild(7, "0.5.2", "")
	assert.Equal(t, 3, notified, "only the commit changed")
	svc.RecordDeviceBuild(8, "0.5.2", "a1b2c3d")
	assert.Equal(t, 4, notified, "another device")

	remote_device_svc.SetDevicesChangedEmitter(nil)
	svc.RecordDeviceBuild(7, "0.6.0", "")
	assert.Equal(t, 4, notified, "no listener after shutdown")
}

// 通知不能在持着缓存锁时发：听众可能马上来读。
func TestRecordDeviceBuildAndOS_GivenTheListenerReadsTheCache_ThenItSeesTheNewValue(t *testing.T) {
	svc := remote_device_svc.New(nil, nil, nil, nil)
	var versions []string
	remote_device_svc.SetDevicesChangedEmitter(func() {
		version, _ := svc.DeviceBuild(7)
		versions = append(versions, version)
	})
	t.Cleanup(func() { remote_device_svc.SetDevicesChangedEmitter(nil) })
	svc.RecordDeviceBuild(7, "0.5.2", "")
	svc.RecordDeviceBuild(7, "0.6.0", "")
	assert.Equal(t, []string{"0.5.2", "0.6.0"}, versions)
}
