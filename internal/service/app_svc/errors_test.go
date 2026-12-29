package app_svc_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 连接断了说明不了设备上做没做成：按设备离线报，界面据此等它回来，不当成失败。
func TestReasonCodeOf_GivenTheConnectionDropped_ThenDeviceOffline(t *testing.T) {
	err := fmt.Errorf("install: %w", protorpc.ErrConnClosed)
	assert.Equal(t, app_svc.ReasonDeviceOffline, app_svc.ReasonCodeOf(err))
}
