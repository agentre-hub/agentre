package code

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
)

// spec 2026-11-30「设备不可用的报错」：这句话不再只说「不存在或已下线」——设备被移除
// 也是同一档，用户要知道这两种都可能。错误码本身不变（编号与含义都不动）。
func TestEngineProfileInvalidDeviceCopy(t *testing.T) {
	for lang, want := range map[string]string{
		"zh-cn": "指定的设备不存在、已移除或已离线",
		"en":    "The specified device does not exist, has been removed, or is offline",
	} {
		if got := i18n.T(i18n.WithLanguage(context.Background(), lang), EngineProfileInvalidDevice); got != want {
			t.Fatalf("%s message = %q, want %q", lang, got, want)
		}
	}
}
