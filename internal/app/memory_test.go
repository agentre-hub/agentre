package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
)

func memoryCaps() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapMemory: true}}
}

// 记忆页头部：判档看成员生效的引擎配置的运行时能力，不再逐档看执行目标。
func TestMemoryEngineSource_EffectiveEngine(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	profiles := map[int64]*engine_profile_entity.EngineProfile{
		5: {ID: 21, Name: "Claude", Type: string(engine_profile_entity.TypeClaudeCode)},
		6: {ID: 22, Name: "Hermes", Type: string(engine_profile_entity.TypeHermes)},
		7: {ID: 23, Name: "Mystery", Type: "mystery"},
	}
	src := &memoryEngineSource{
		effective: func(_ context.Context, agentID int64) (*engine_profile_entity.EngineProfile, error) {
			if agentID == 9 {
				return nil, boom
			}
			return profiles[agentID], nil
		},
		caps: func(runtimeType string) (capability.Capabilities, bool) {
			switch runtimeType {
			case string(engine_profile_entity.TypeClaudeCode):
				return memoryCaps(), true
			case string(engine_profile_entity.TypeHermes):
				return capability.Capabilities{}, true
			}
			return capability.Capabilities{}, false
		},
	}

	got, err := src.EffectiveEngine(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, &memory_svc.EffectiveEngine{
		ID: 21, Name: "Claude", RuntimeType: "claudecode", Caps: memoryCaps(),
	}, got, "一名成员只有一份生效的引擎配置")

	got, err = src.EffectiveEngine(ctx, 6)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Caps.Has(capability.CapMemory))

	got, err = src.EffectiveEngine(ctx, 7)
	require.NoError(t, err)
	assert.Nil(t, got, "能力未知的运行时不下结论")

	got, err = src.EffectiveEngine(ctx, 8)
	require.NoError(t, err)
	assert.Nil(t, got, "没有生效的引擎配置：什么都不列")

	got, err = src.EffectiveEngine(ctx, 9)
	require.ErrorIs(t, err, boom)
	assert.Nil(t, got)
}

// 注入给 memory_svc 的判档就是 chat_svc.MemoryTier，不另写一套规则。
func TestMemoryTierFunc_DelegatesToChatTier(t *testing.T) {
	assert.Equal(t, memory_svc.TierFull, memoryTier(memoryCaps(), "claudecode"))
	assert.Equal(t, memory_svc.TierSummaries, memoryTier(capability.Capabilities{}, string(engine_profile_entity.TypeBuiltin)))
	assert.Equal(t, memory_svc.TierNone, memoryTier(capability.Capabilities{}, "hermes"))
	assert.EqualValues(t, chat_svc.MemoryLevelFull, memory_svc.TierFull)
	assert.EqualValues(t, chat_svc.MemoryLevelSummaries, memory_svc.TierSummaries)
	assert.EqualValues(t, chat_svc.MemoryLevelNone, memory_svc.TierNone)
}
