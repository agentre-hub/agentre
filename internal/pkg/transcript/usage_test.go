package transcript_test

import (
	"testing"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
)

// 各条路径收尾时消息上显示的数字。最后一次调用输出 20,之前那次输出 50。
func TestMessageUsage_PerPath(t *testing.T) {
	last := &provider.Usage{PromptTokens: 5, CompletionTokens: 20, ReasoningTokens: 2, CachedTokens: 300, CacheCreationTokens: 7}
	twoCalls := func() *transcript_entity.Message {
		m := &transcript_entity.Message{}
		transcript.ApplyCallUsage(m, &agentruntime.UsageUpdate{
			Usage: &provider.Usage{PromptTokens: 200, CompletionTokens: 50, ReasoningTokens: 1, CachedTokens: 100}, TotalInputTokens: 300,
		})
		// 不带 TotalInputTokens 的一帧不清掉上一帧报过的值。
		transcript.ApplyCallUsage(m, &agentruntime.UsageUpdate{Usage: last})
		return m
	}
	cases := []struct {
		name string
		msg  *transcript_entity.Message
		how  transcript.FinalUsage
		want transcript_entity.Message
	}{
		{"用户轮:输出保留逐次之和", twoCalls(), transcript.FinalUsage{KeepSummedOutput: true},
			transcript_entity.Message{PromptTokens: 5, CompletionTokens: 70, ReasoningTokens: 3, CachedTokens: 300, CacheCreationTokens: 7, TotalInputTokens: 300}},
		{"用户轮:后端没有逐次上报,用收尾那份", &transcript_entity.Message{}, transcript.FinalUsage{KeepSummedOutput: true},
			transcript_entity.Message{PromptTokens: 5, CompletionTokens: 20, ReasoningTokens: 2, CachedTokens: 300, CacheCreationTokens: 7}},
		{"自主续轮与导入:整份照写", twoCalls(), transcript.FinalUsage{},
			transcript_entity.Message{PromptTokens: 5, CompletionTokens: 20, ReasoningTokens: 2, CachedTokens: 300, CacheCreationTokens: 7, TotalInputTokens: 300}},
		{"agentred:另外重算总输入", &transcript_entity.Message{}, transcript.FinalUsage{DeriveTotalInput: true},
			transcript_entity.Message{PromptTokens: 5, CompletionTokens: 20, ReasoningTokens: 2, CachedTokens: 300, CacheCreationTokens: 7, TotalInputTokens: 312}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transcript.ApplyFinalUsage(tc.msg, last, tc.how)
			assert.Equal(t, tc.want, *tc.msg)
			before := *tc.msg
			transcript.ApplyFinalUsage(tc.msg, nil, tc.how)
			assert.Equal(t, before, *tc.msg, "没有收尾用量时不动")
		})
	}
}
