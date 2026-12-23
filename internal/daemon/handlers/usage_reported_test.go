package handlers_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 用量上报不是界面事件:agentred 不把它当预览帧推给对端,用户轮与自主续轮都一样 ——
// 发出去的帧与没有它时逐帧相同,也不为每次模型调用记一条「转换失败」。
func TestRuntime_UsageReportsAreNotForwardedAsPreviewFrames(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	old := logger.Default()
	logger.SetLogger(zap.New(core))
	t.Cleanup(func() { logger.SetLogger(old) })

	report := agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: "m1", Tokens: usage.Tokens{Output: 1}}}}
	stream := func(text string) <-chan agentruntime.Event {
		ch := make(chan agentruntime.Event, 4)
		ch <- report
		ch <- agentruntime.TextDelta{Text: text}
		ch <- report
		close(ch)
		return ch
	}
	rt := &fullRT{
		runFn: func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
			return stream("user"), &agentruntime.RunResult{}, nil
		},
		autoFn: func(int64) <-chan agentruntime.AutonomousTurn {
			turns := make(chan agentruntime.AutonomousTurn, 1)
			turns <- agentruntime.AutonomousTurn{Events: stream("auto"), Result: &agentruntime.RunResult{}, Trigger: "background_task"}
			close(turns)
			return turns
		},
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 1, Type: string(engine_profile_entity.TypeClaudeCode), Name: "x"}}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: convID(77), AgentId: 7, Cwd: "/tmp", UserText: "hello",
	})
	require.NoError(t, err)

	// 用户轮:文本 + 终态;自主续轮:开轮 + 文本 + 终态。
	var texts []string
	for _, f := range notif.waitFrames(t, 5) {
		if ev, ok := f.params.(*wire.EventFrame); ok {
			delta, isText := ev.Event.(agentruntime.TextDelta)
			require.Truef(t, isText, "多推了一帧 %T", ev.Event)
			texts = append(texts, delta.Text)
		}
	}
	assert.ElementsMatch(t, []string{"user", "auto"}, texts)
	assert.Zero(t, logs.FilterMessage("handlers.sessionEmitter.emit: protobuf conversion failed").Len())
}
