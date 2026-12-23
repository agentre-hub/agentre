package syncwire_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
)

// Given 共用样例, When 解进类型再编回去, Then 逐字节相同:键名、次序、哪些键可以缺席都是契约,
// 金额串不走样。
func TestUsageAnswers_GoldensRoundTripByteForByte(t *testing.T) {
	roundTrip[syncwire.UsageOverviewAnswer](t, syncwiretest.UsageOverview)
	roundTrip[syncwire.UsageBillAnswer](t, syncwiretest.UsageBill)
	roundTrip[syncwire.UsageOverviewAnswer](t, syncwiretest.UsageNotEnabled)
	roundTrip[syncwire.UsageBillAnswer](t, syncwiretest.UsageNotEnabled)
	roundTrip[syncwiretest.UsageCaseInput](t, syncwiretest.UsageCase)
}

func roundTrip[T any](t *testing.T, golden string) {
	t.Helper()
	golden = strings.TrimSpace(golden)
	var got T
	dec := json.NewDecoder(strings.NewReader(golden))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&got))
	again, err := json.MarshalIndent(got, "", "  ")
	require.NoError(t, err)
	assert.Equal(t, golden, string(again))
}

// Given 一份答复, When 核对它是否说得通, Then 只有「有数据」与「明说没开启」两种;什么都没说的
// 不能当成没开启,也不能当成全零。
func TestUsageAnswers_OnlyExplicitAnswersPass(t *testing.T) {
	ready, off := syncwire.UsageReady, syncwire.UsageNotEnabled
	overview, bill := &syncwire.UsageOverview{}, &syncwire.UsageBill{}
	for name, tc := range map[string]struct {
		err error
		ok  bool
	}{
		"ready overview":             {syncwire.UsageOverviewAnswer{Status: ready, Overview: overview}.Check(), true},
		"overview not enabled":       {syncwire.UsageOverviewAnswer{Status: off}.Check(), true},
		"ready without an overview":  {syncwire.UsageOverviewAnswer{Status: ready}.Check(), false},
		"not enabled with an answer": {syncwire.UsageOverviewAnswer{Status: off, Overview: overview}.Check(), false},
		"overview without a status":  {syncwire.UsageOverviewAnswer{}.Check(), false},
		"overview, unknown status":   {syncwire.UsageOverviewAnswer{Status: "soon"}.Check(), false},
		"ready bill":                 {syncwire.UsageBillAnswer{Status: ready, Bill: bill}.Check(), true},
		"bill not enabled":           {syncwire.UsageBillAnswer{Status: off}.Check(), true},
		"ready without a bill":       {syncwire.UsageBillAnswer{Status: ready}.Check(), false},
		"bill without a status":      {syncwire.UsageBillAnswer{}.Check(), false},
	} {
		assert.Equal(t, tc.ok, tc.err == nil, name)
	}
}
