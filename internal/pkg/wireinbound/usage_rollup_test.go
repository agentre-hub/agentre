package wireinbound_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// Given 一天的合计, When 编上线, Then 只有约定的那些字段,且整份一次答完。
func TestUsageRollupResponseOf_CarriesEveryFieldOfABucket(t *testing.T) {
	response := wireinbound.UsageRollupResponseOf(activityrollup.UsageAnswer{RecordCursor: 9, FromDay: "2026-09-08", Buckets: []usagekit.Bucket{{
		Day: "2026-09-08", AgentSyncID: "a", BackendType: "codex", ProviderKey: "p", ModelKey: "m", ProjectSyncID: "j", Subagent: true,
		Tokens: usagekit.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5},
	}}})

	assert.Equal(t, []any{int64(9), "2026-09-08", false}, []any{response.GetRecordCursor(), response.GetFromDay(), response.GetUnchanged()})
	require.Len(t, response.GetBuckets(), 1)
	b := response.GetBuckets()[0]
	assert.Equal(t, []any{"2026-09-08", "a", "codex", "p", "m", "j", true},
		[]any{b.GetDay(), b.GetAgentSyncId(), b.GetBackendType(), b.GetProviderKey(), b.GetModelKey(), b.GetProjectSyncId(), b.GetSubagent()})
	assert.Equal(t, []int64{1, 2, 3, 4, 5},
		[]int64{b.GetInputTokens(), b.GetOutputTokens(), b.GetCacheReadTokens(), b.GetCacheWrite_5MTokens(), b.GetCacheWrite_1HTokens()})
	assert.Empty(t, response.GetNextPageFromDay())
}

// Given 多得一帧装不下的历史, When 逐页取, Then 每页只含整天、装得进一帧、指明从哪天续取,
// 取完与原样一条不少。
func TestUsageRollupResponseOf_PagesByWholeDaysWithoutDroppingAny(t *testing.T) {
	var buckets []usagekit.Bucket
	for day := 0; day < 400; day++ {
		for combo := range 150 {
			buckets = append(buckets, usagekit.Bucket{
				Day: fmt.Sprintf("%04d-%03d", 2025, day), AgentSyncID: fmt.Sprintf("018f4c1a-0000-7000-8000-%012d", combo),
				ProjectSyncID: "018f4c1a-0000-7000-8000-000000000000", ProviderKey: "018f4c1a-0000-7000-8000-000000000000",
				BackendType: "claudecode", ModelKey: "claude-opus-5-6-20260101",
				Tokens: usagekit.Tokens{Input: 1 << 30, Output: 1 << 30, CacheRead: 1 << 40, CacheWrite5m: 1 << 30, CacheWrite1h: 1 << 30},
			})
		}
	}

	rest, received, pages := buckets, 0, 0
	for {
		response := wireinbound.UsageRollupResponseOf(activityrollup.UsageAnswer{Buckets: rest})
		pages++
		require.Less(t, int64(proto.Size(response)), wirelimits.MaxPayloadBytes)
		received += len(response.GetBuckets())
		require.Zero(t, len(response.GetBuckets())%150, "a page holds whole days only")
		next := response.GetNextPageFromDay()
		if next == "" {
			break
		}
		require.Less(t, response.GetBuckets()[len(response.GetBuckets())-1].GetDay(), next)
		for len(rest) > 0 && rest[0].Day < next {
			rest = rest[1:]
		}
		require.Less(t, pages, 20)
	}
	assert.Equal(t, len(buckets), received)
	assert.Greater(t, pages, 1)
}

// 单独一天就超过一页时整天交出,不把一天拆开。
func TestUsageRollupResponseOf_AnOversizedDayIsNotSplit(t *testing.T) {
	buckets := make([]usagekit.Bucket, 25000, 25001)
	for i := range buckets {
		buckets[i] = usagekit.Bucket{Day: "2026-09-08"}
	}
	buckets = append(buckets, usagekit.Bucket{Day: "2026-09-09"})

	response := wireinbound.UsageRollupResponseOf(activityrollup.UsageAnswer{Buckets: buckets})

	assert.Len(t, response.GetBuckets(), 25000)
	assert.Equal(t, "2026-09-09", response.GetNextPageFromDay())
}
