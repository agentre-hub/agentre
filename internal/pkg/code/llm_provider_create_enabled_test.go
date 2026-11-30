package code

import (
	"context"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
)

// 新建供应商不能启用的提示：中英文都给出下一步命令。
func TestLLMProviderCreateEnabledHasBothLanguages(t *testing.T) {
	for lang, want := range map[string]string{
		"zh-cn": "agrctl update provider <名称> --enable",
		"en":    "agrctl update provider <name> --enable",
	} {
		if msg := i18n.T(i18n.WithLanguage(context.Background(), lang), LLMProviderCreateEnabled); !strings.Contains(msg, want) {
			t.Fatalf("%s message = %q, want %q", lang, msg, want)
		}
	}
}
