// Package usagetest 是各 runtime 共用的「用量上报」契约:同一套断言,每个 runtime 只提供
// 自己的原始样本与期望。
//
// 接入一个后端:在它自己的包里实现 agentruntime.UsageReporter;把某条线声明成
// agentruntime.UsageLaneReported 的,再写一条测试调 Run。registry_test.go 会检查每个注册的
// runtime 都有声明、声明已上报的都调了 Run。
package usagetest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// Call 是期望记下的一笔。
type Call struct {
	Model    string
	Subagent bool
	Tokens   usage.Tokens
}

// Case 是一段原始上报与它应当记下的用量。
type Case struct {
	Name string
	// Report 在同一条会话上,把同一段原始上报喂给这个后端的**生产**翻译路径 times 遍,
	// 交回产出的全部事件。
	Report func(t *testing.T, times int) []agentruntime.Event
	// Want 是应当记下的每一笔,顺序不论。
	Want []Call
}

// Run 对一个 runtime 跑契约:每笔只记一次、口径正确、重复上报不重复计,且声明与样本一致。
func Run(t *testing.T, rt agentruntime.Runtime, cases ...Case) {
	t.Helper()
	reporter, ok := rt.(agentruntime.UsageReporter)
	require.Truef(t, ok, "%T 没有实现 agentruntime.UsageReporter", rt)
	declared := reporter.UsageReporting()

	covered := map[bool]bool{}
	for _, tc := range cases {
		for _, call := range tc.Want {
			covered[call.Subagent] = true
		}
		t.Run(tc.Name, func(t *testing.T) {
			assert.ElementsMatch(t, tc.Want, recorded(t, tc.Report(t, 1)))
			assert.ElementsMatch(t, tc.Want, recorded(t, tc.Report(t, 2)), "同一段上报来两遍,多记了")
		})
	}
	assert.Equal(t, declared.Main.State == agentruntime.UsageLaneReported, covered[false], "主线:声明与样本不一致")
	assert.Equal(t, declared.Subagent.State == agentruntime.UsageLaneReported, covered[true], "子代理:声明与样本不一致")
}

// recorded 按记账的规则去重,交回会被记下的每一笔。
func recorded(t *testing.T, events []agentruntime.Event) []Call {
	t.Helper()
	seen := map[string]bool{}
	var out []Call
	for _, ev := range events {
		report, ok := ev.(agentruntime.UsageReported)
		if !ok {
			continue
		}
		for _, e := range report.Entries {
			require.NotEmpty(t, e.DedupeID, "没有去重标识的一笔无法判重")
			require.False(t, e.Tokens.IsZero(), "全零不是一笔用量")
			if seen[e.DedupeID] {
				continue
			}
			seen[e.DedupeID] = true
			out = append(out, Call{Model: e.Model, Subagent: e.Subagent, Tokens: e.Tokens})
		}
	}
	return out
}
