package daemon

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// titledRunner 是活过轮次的 CLI:轮次之间报提示、答得出改名与起标题。
type titledRunner struct {
	*fakeBackendRunner
	hints chan agentruntime.SessionHint
}

func (r *titledRunner) SessionHints(int64) <-chan agentruntime.SessionHint { return r.hints }

func (r *titledRunner) RenameSession(_ context.Context, req agentruntime.RenameSessionRequest) error {
	r.hints <- agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: req.Title}
	return nil
}

func (r *titledRunner) GenerateSessionTitle(_ context.Context, req agentruntime.GenerateTitleRequest) (string, error) {
	return "标题:" + req.Description, nil
}

// Given 一轮已经在 agentred 上跑完(它随即放下这条会话),CLI 还活着
// When 桌面端请它起标题、改名,CLI 报出下一句输入预测
// Then 桌面端重新接管会话后拿到标题,提示与改名回报都经真连接送达。
func TestIntegration_SessionTitlesAndHints_AfterTheTurn(t *testing.T) {
	fake := &fakeBackendRunner{}
	fake.setEvents([]agentruntime.Event{agentruntime.Done{}})
	runner := &titledRunner{fakeBackendRunner: fake, hints: make(chan agentruntime.SessionHint, 2)}
	t.Cleanup(func() { close(runner.hints) })
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner))
	dir, err := os.MkdirTemp("", "ard-hint") // 短前缀:unix socket 路径在 macOS 上限 104 字节
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootRigInDir(t, dir)
	rt := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog())
	const sid = 424
	hints := rt.SessionHints(sid)
	events, _ := rig.startRunOn(t, rt, sid)
	drainRuntimeEvents(t, events, 5*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	title, err := rt.GenerateSessionTitle(ctx, agentruntime.GenerateTitleRequest{SessionID: sid, Description: "你好"})
	require.NoError(t, err)
	assert.Equal(t, "标题:你好", title)
	runner.hints <- agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: "跑一下测试"}
	require.NoError(t, rt.RenameSession(ctx, agentruntime.RenameSessionRequest{SessionID: sid, Title: "新名字"}))

	for _, want := range []agentruntime.SessionHint{
		{Kind: agentruntime.SessionHintPromptSuggestion, Text: "跑一下测试"},
		{Kind: agentruntime.SessionHintTitleChanged, Text: "新名字"},
	} {
		select {
		case got := <-hints:
			assert.Equal(t, want, got)
		case <-ctx.Done():
			t.Fatalf("没有收到 %+v", want)
		}
	}
}
