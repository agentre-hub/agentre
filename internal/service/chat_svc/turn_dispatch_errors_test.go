package chat_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// 供应商不可用的三种原因各有一句话,带供应商名(规格「派发 › 供应商可用」)。
func TestReasonText_ProviderReasons(t *testing.T) {
	cases := []struct {
		code   dispatch.ReasonCode
		zh, en string
	}{
		{"provider_not_found", "找不到供应商 Ollama", "Provider Ollama not found"},
		{"provider_disabled", "Ollama 已停用", "Ollama is disabled"},
		{"provider_unreachable", "Ollama 连不到这台设备", "Ollama can't be reached from this device"},
	}
	for _, tc := range cases {
		t.Run(string(tc.code), func(t *testing.T) {
			reason := &dispatch_svc.ReasonView{Code: string(tc.code), Provider: "Ollama"}
			assert.Equal(t, tc.zh, reasonText(context.Background(), reason))
			assert.Equal(t, tc.en, reasonText(i18n.WithLanguage(context.Background(), "en"), reason))
		})
	}
}

// 共享派发函数的每个原因码都有自己的文案,不落到「这里跑不了」。
func TestReasonText_CoversEveryDispatchReason(t *testing.T) {
	ctx := context.Background()
	unknown := i18n.T(ctx, code.DispatchReasonUnknown)
	for _, c := range dispatch.ReasonCodes() {
		assert.NotEqual(t, unknown, reasonText(ctx, &dispatch_svc.ReasonView{Code: string(c)}), c)
	}
}
