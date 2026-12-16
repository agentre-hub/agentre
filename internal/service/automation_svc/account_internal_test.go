package automation_svc

import (
	"strings"
	"testing"

	"encoding/json"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 超过一次请求上限的条数 When 分批 Then 每批不超过共享的条数上限、请求正文不超过
// 共享的正文上限:server 照同一组数字拒绝。
func TestReportBatches_GivenManyRuns_ThenRespectTheSharedLimits(t *testing.T) {
	runs := make([]syncwire.AutomationRunReport, 0, syncwire.AutomationReportMaxRuns+5)
	for i := 0; i < syncwire.AutomationReportMaxRuns+5; i++ {
		runs = append(runs, syncwire.AutomationRunReport{
			RunUID: strings.Repeat("u", 8), Prompt: strings.Repeat("p", 1000),
		})
	}

	batches := reportBatches(runs)
	require.Len(t, batches, 2)
	assert.Len(t, batches[0], syncwire.AutomationReportMaxRuns)
	assert.Len(t, batches[1], 5)
	for _, batch := range batches {
		size := len(`{"runs":[]}`)
		for _, run := range batch {
			raw, err := json.Marshal(run)
			require.NoError(t, err)
			size += len(raw) + 1
		}
		assert.LessOrEqual(t, size, syncwire.AutomationReportRequestLimit)
	}
}

// Given 单条记录本身就超过请求上限 When 分批 Then 它独占一批,交给 server 明确拒绝,
// 客户端不在本地无限堆积。
func TestReportBatches_GivenOneOversizedRun_ThenItGetsItsOwnBatch(t *testing.T) {
	batches := reportBatches([]syncwire.AutomationRunReport{
		{RunUID: "big", Prompt: strings.Repeat("x", syncwire.AutomationReportRequestLimit)},
		{RunUID: "small"},
	})
	require.Len(t, batches, 2)
	assert.Equal(t, "big", batches[0][0].RunUID)
}
