package chat_import_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcriptimport"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
)

// 导入的历史不是新花掉的 token:即使某个后端的翻译把用量上报带进了回放,也不入账;
// 消息上显示的数字照旧来自这一轮的收尾用量。
func TestReplayTurn_NeverBooksUsage(t *testing.T) {
	old := usage_repo.Usage()
	usage_repo.RegisterUsage(mock_usage_repo.NewMockUsageRepo(gomock.NewController(t))) // 没有任何期望:碰一下就失败
	t.Cleanup(func() { usage_repo.RegisterUsage(old) })

	svc := &chatImportSvc{dispatcher: newImportDispatcher()}
	pair, err := svc.replayTurn(context.Background(), &chat_entity.Session{ID: 1, ConversationID: "c"}, "claudecode", transcriptimport.Turn{
		UserText: "q",
		Events: []agentruntime.Event{
			agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 9, CompletionTokens: 400}},
			agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: "m1", Tokens: usage.Tokens{Output: 400}}}},
			agentruntime.TextDelta{Text: "a"},
		},
		Usage: &provider.Usage{PromptTokens: 5, CompletionTokens: 20},
	}, 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 5, pair.assistant.PromptTokens)
	assert.Equal(t, 20, pair.assistant.CompletionTokens)
}
