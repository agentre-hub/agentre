package engine_profile_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// IsSelfDevice 的直接守卫：本机指纹为真、别的指纹为假，且不因指纹恰好没配对而漂移。
func TestIsSelfDevice_GivenSelfFingerprint_ThenTrue(t *testing.T) {
	_, _, rd, _, _ := setupSvcTestWithRemoteDevice(t)
	rd.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()

	assert.True(t, remote_device_svc.IsSelfDevice("sha256:self"))
	assert.False(t, remote_device_svc.IsSelfDevice("sha256:other-box"))
	assert.False(t, remote_device_svc.IsSelfDevice(""))
}
