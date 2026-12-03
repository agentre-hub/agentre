package engine_profile_entity

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/code"
)

func requireEntityCode(t *testing.T, err error, want int) {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, want, httpErr.Code)
}

// Given 引擎配置的类型专属设置 When 收进 config_json 再摊回 Then 一格不丢。
func TestEngineProfile_ConfigRoundTrip(t *testing.T) {
	original := &EngineProfile{
		Type:                  string(TypeClaudeCode),
		ModelRoutes:           `{"OPUS":{"providerKey":"p-1","modelKey":"m-1"}}`,
		DefaultPermissionMode: "plan",
		DefaultModel:          "opus",
	}
	require.NoError(t, original.MarshalConfig())

	restored := &EngineProfile{ConfigJSON: original.ConfigJSON}
	require.NoError(t, restored.UnmarshalConfig())
	assert.JSONEq(t, original.ModelRoutes, restored.ModelRoutes)
	assert.Equal(t, "plan", restored.DefaultPermissionMode)
	assert.Equal(t, "opus", restored.DefaultModel)
}

func TestEngineProfile_Check(t *testing.T) {
	ctx := context.Background()

	t.Run("Given a valid native claudecode profile Then it passes", func(t *testing.T) {
		p := &EngineProfile{Type: string(TypeClaudeCode), Name: "Claude Code", EnvJSON: "{}", ModelRoutes: "{}"}
		assert.NoError(t, p.Check(ctx))
	})
	t.Run("Given an unknown runtime type Then it is rejected as an invalid type", func(t *testing.T) {
		p := &EngineProfile{Type: "nope", Name: "x"}
		requireEntityCode(t, p.Check(ctx), code.EngineProfileInvalidType)
	})
	t.Run("Given a blank name Then it is rejected", func(t *testing.T) {
		p := &EngineProfile{Type: string(TypeClaudeCode), Name: "  "}
		requireEntityCode(t, p.Check(ctx), code.InvalidParameter)
	})
	t.Run("Given a reasoning effort outside the six levels Then it is rejected", func(t *testing.T) {
		p := &EngineProfile{Type: string(TypeClaudeCode), Name: "x", ReasoningEffort: "extreme"}
		requireEntityCode(t, p.Check(ctx), code.EngineProfileInvalidReasoningEffort)
	})
	t.Run("Given a nil profile Then it reports not found", func(t *testing.T) {
		var p *EngineProfile
		requireEntityCode(t, p.Check(ctx), code.EngineProfileNotFound)
	})
}

// Given 新建时没填名称 Then 默认名是运行时名；未知类型退回类型串本身。
func TestDefaultEngineProfileName(t *testing.T) {
	assert.Equal(t, "Claude Code", DefaultEngineProfileName(string(TypeClaudeCode)))
	assert.Equal(t, "Codex", DefaultEngineProfileName(string(TypeCodex)))
	assert.Equal(t, "Pi Agent", DefaultEngineProfileName(string(TypePiAgent)))
	assert.Equal(t, "mystery", DefaultEngineProfileName("mystery"))
}
