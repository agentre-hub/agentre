package syncwire_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre/internal/pkg/syncwire"
)

func TestDecodeAccountChannelFrameProtobufCompatibility(t *testing.T) {
	// Given protobuf(AccountSyncVersion{version: 42}) and a future field 99.
	payload := []byte{0x0a, 0x04, 0x0a, 0x02, 0x08, 0x2a, 0x98, 0x06, 0x07}

	// When the public account-channel boundary decodes the frame.
	frame, known, err := syncwire.DecodeAccountChannelFrame(payload)

	// Then the known signal survives the field added by a future sender.
	require.NoError(t, err)
	require.True(t, known)
	require.Equal(t, syncwire.AccountChannelFrame{
		Type:    syncwire.AccountChannelSyncVersion,
		Version: 42,
	}, frame)
}

// 设备上线通知不带数据，只需要「去重读一次设备清单」。它必须被认识：丢弃它，
// 桌面端就只能等 20 秒轮询，agentred 也会把它当成未知帧。
func TestDecodeAccountChannelFrameDevicePresence(t *testing.T) {
	// Given a device-presence notification and no sync version.
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountDevicePresence{
				AccountDevicePresence: &agentrewire.AccountDevicePresence{},
			},
		}},
	})
	require.NoError(t, err)

	// When the account-channel boundary decodes the frame.
	frame, known, err := syncwire.DecodeAccountChannelFrame(payload)

	// Then it is the device-presence signal, with no version.
	require.NoError(t, err)
	require.True(t, known)
	require.Equal(t, syncwire.AccountChannelDevicePresence, frame.Type)
	require.Zero(t, frame.Version)
}

// 通道上还有别的通知（镜像变化、租约撤销由各自的解码器管）。不认识的一律忽略，
// 但**不能**报错——那会把这条通道判死。
func TestDecodeAccountChannelFrameGivenAnotherKnownNotification_ThenItIsIgnored(t *testing.T) {
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountMirrorChanged{
				AccountMirrorChanged: &agentrewire.AccountMirrorChanged{},
			},
		}},
	})
	require.NoError(t, err)

	frame, known, err := syncwire.DecodeAccountChannelFrame(payload)

	require.NoError(t, err)
	require.False(t, known)
	require.Empty(t, frame.Type)
}

// 自动化收件箱提醒携带目标执行设备的指纹列表；每台桌面端按自己的指纹过滤，
// 空列表不指向任何设备，但本身仍是合法信号，不能当未知帧或报错处理。
func TestDecodeAccountChannelFrameAutomationInbox(t *testing.T) {
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountAutomationInbox{
				AccountAutomationInbox: &agentrewire.AccountAutomationInbox{
					DeviceFingerprints: []string{"fp-desktop-a", "fp-desktop-b"},
				},
			},
		}},
	})
	require.NoError(t, err)

	frame, known, err := syncwire.DecodeAccountChannelFrame(payload)

	require.NoError(t, err)
	require.True(t, known)
	require.Equal(t, syncwire.AccountChannelFrame{
		Type:               syncwire.AccountChannelAutomationInbox,
		DeviceFingerprints: []string{"fp-desktop-a", "fp-desktop-b"},
	}, frame)
}

func TestDecodeAccountChannelFrameAutomationInboxEmptyList(t *testing.T) {
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountAutomationInbox{
				AccountAutomationInbox: &agentrewire.AccountAutomationInbox{},
			},
		}},
	})
	require.NoError(t, err)

	frame, known, err := syncwire.DecodeAccountChannelFrame(payload)

	require.NoError(t, err)
	require.True(t, known)
	require.Equal(t, syncwire.AccountChannelAutomationInbox, frame.Type)
	require.Zero(t, frame.Version)
	require.Empty(t, frame.DeviceFingerprints)
}

// 账号用量有更新只要求打开着的页面重读，不带数据。
func TestDecodeAccountChannelFrameUsageUpdated(t *testing.T) {
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountUsageUpdated{
				AccountUsageUpdated: &agentrewire.AccountUsageUpdated{},
			},
		}},
	})
	require.NoError(t, err)

	frame, known, err := syncwire.DecodeAccountChannelFrame(payload)

	require.NoError(t, err)
	require.True(t, known)
	require.Equal(t, syncwire.AccountChannelFrame{Type: syncwire.AccountChannelUsageUpdated}, frame)
}
