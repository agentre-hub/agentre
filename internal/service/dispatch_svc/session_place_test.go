package dispatch_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 各处读到的位置是否一致由 chat_svc 的 session_place_consistency_test.go 逐个状态守住；这里只锁
// 会话行上记着的那一半与本机指纹怎么读。

// 会话行上记着的位置。「还没定」与「在本机」设备都是空，只有 decided 能分开它们。
func TestReadRecordedPlace(t *testing.T) {
	for name, c := range map[string]struct {
		sess            *chat_entity.Session
		device          devicefp.Carrier
		decided, pinned bool
		readsSelf       int
	}{
		"nil":                                    {sess: nil},
		"nothing recorded":                       {sess: &chat_entity.Session{ID: 1, ProjectID: 5}},
		"only a pairing row id":                  {sess: &chat_entity.Session{ExecDeviceID: 7}},
		"pinned without a device":                {sess: &chat_entity.Session{EngineProfileID: 31}, decided: true, pinned: true},
		"pinned elsewhere":                       {sess: &chat_entity.Session{EngineProfileID: 31, ExecDeviceFingerprint: boxFP}, device: boxFP, decided: true, pinned: true, readsSelf: 1},
		"pinned with this computer's own device": {sess: &chat_entity.Session{EngineProfileID: 31, ExecDeviceFingerprint: selfFP}, decided: true, pinned: true, readsSelf: 1},
		"device without a profile":               {sess: &chat_entity.Session{ExecDeviceFingerprint: boxFP, Cwd: "/box"}, device: boxFP, decided: true, readsSelf: 1},
		"its own cwd, no device":                 {sess: &chat_entity.Session{Cwd: "/here"}, decided: true},
		"a provider session, no device":          {sess: &chat_entity.Session{ProviderSessionID: "cli-1"}, decided: true},
	} {
		t.Run(name, func(t *testing.T) {
			reads := 0
			got := dispatch_svc.ReadRecordedPlace(c.sess, func() devicefp.Carrier { reads++; return selfFP })
			device, decided := got.Device()
			assert.Equal(t, c.device, device)
			assert.Equal(t, c.decided, decided)
			assert.Equal(t, c.pinned, got.Pinned())
			assert.Equal(t, c.readsSelf, reads, "没记设备时不读钥匙串")
		})
	}
}

// Given 一批会话共用一个 SelfOnce，Then 钥匙串只读一次；读不出来、没装配时为空，记着的设备（哪怕
// 是本机自己的）一律不当成本机。
func TestSelfOnce(t *testing.T) {
	prev := remote_device_svc.Default()
	t.Cleanup(func() { remote_device_svc.SetDefault(prev) })
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(gomock.NewController(t))
	remote_device_svc.SetDefault(rds)
	pinnedHere := &chat_entity.Session{EngineProfileID: 31, ExecDeviceFingerprint: selfFP}

	rds.EXPECT().DeviceFingerprint().Return(selfFP, nil).Times(1)
	self := dispatch_svc.SelfOnce()
	for range 3 {
		device, _ := dispatch_svc.ReadRecordedPlace(pinnedHere, self).Device()
		assert.Empty(t, device)
	}

	rds.EXPECT().DeviceFingerprint().Return(selfFP, errors.New("keychain locked")).Times(1)
	device, decided := dispatch_svc.ReadRecordedPlace(pinnedHere, dispatch_svc.SelfOnce()).Device()
	assert.Equal(t, selfFP, device)
	assert.True(t, decided)

	remote_device_svc.SetDefault(nil)
	assert.Empty(t, dispatch_svc.SelfOnce()())
}

// Given 没有会话，Then 位置与目录都报会话不存在，不回落本机。
func TestSessionPlace_GivenNoSession_ThenSessionNotFound(t *testing.T) {
	svc := newWorld().svc(t)
	place, err := svc.SessionPlace(context.Background(), nil)
	requireCode(t, err, code.ChatSessionNotFound)
	assert.Nil(t, place)
	_, err = svc.SessionCwd(context.Background(), nil, "")
	requireCode(t, err, code.ChatSessionNotFound)
}

// Given 还没定设备的会话，Then 交回的位置带着那份派发方案（会话头用它数设备，不再派发一次）；
// 会话行上记着的没有方案。
func TestSessionPlace_CarriesThePlanOnlyWhenItDispatched(t *testing.T) {
	svc := newWorld().svc(t)
	place, err := svc.SessionPlace(context.Background(), &chat_entity.Session{ID: 1, AgentID: 1})
	require.NoError(t, err)
	assert.False(t, place.Pinned)
	assert.Empty(t, place.Device)
	require.NotNil(t, place.Plan)
	assert.Len(t, place.Plan.Devices, 2)

	place, err = svc.SessionPlace(context.Background(), &chat_entity.Session{ID: 1, AgentID: 1, EngineProfileID: 11, ExecDeviceFingerprint: boxFP})
	require.NoError(t, err)
	assert.Equal(t, &dispatch_svc.SessionPlace{Pinned: true, Device: boxFP}, place)
}
