package codex

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/codex"
)

var (
	_ agentruntime.SessionHintsSource = (*Runtime)(nil)
	_ agentruntime.SessionTitleSyncer = (*Runtime)(nil)
)

const codexPredictionRequestTimeout = 10 * time.Second

type cxSessionEventsProvider interface {
	SessionEvents() <-chan codex.Event
}

type cxThreadNameSetter interface {
	SetThreadName(ctx context.Context, name string) error
}

type cxPredictionRequester interface {
	LastTurnID() string
	RequestThreadPrediction(ctx context.Context, sourceTurnID string) error
}

// SessionHints 桥接底层 codex.Session.SessionEvents() 到统一的 agentruntime.SessionHint。
func (r *Runtime) SessionHints(sessionID int64) <-chan agentruntime.SessionHint {
	v, ok := r.pool.Get(sessionKey(sessionID))
	if !ok {
		closed := make(chan agentruntime.SessionHint)
		close(closed)
		return closed
	}
	provider, ok := v.(cxSessionEventsProvider)
	if !ok {
		closed := make(chan agentruntime.SessionHint)
		close(closed)
		return closed
	}
	src := provider.SessionEvents()
	if src == nil {
		closed := make(chan agentruntime.SessionHint)
		close(closed)
		return closed
	}
	out := make(chan agentruntime.SessionHint, 8)
	go func() {
		defer close(out)
		for ev := range src {
			switch ev.Kind {
			case codex.EventPromptSuggestion:
				if ev.Text != "" {
					out <- agentruntime.SessionHint{
						Kind: agentruntime.SessionHintPromptSuggestion,
						Text: ev.Text,
					}
				}
			case codex.EventSessionTitleChanged:
				if ev.Text != "" {
					out <- agentruntime.SessionHint{
						Kind: agentruntime.SessionHintTitleChanged,
						Text: ev.Text,
					}
				}
			}
		}
	}()
	return out
}

// RenameSession 将改名同步写回当前活跃的 codex app-server 会话；未驻留时视为安全空操作。
func (r *Runtime) RenameSession(ctx context.Context, req agentruntime.RenameSessionRequest) error {
	v, ok := r.pool.Get(sessionKey(req.SessionID))
	if !ok {
		return nil
	}
	setter, ok := v.(cxThreadNameSetter)
	if !ok {
		return nil
	}
	return setter.SetThreadName(ctx, req.Title)
}

// requestCodexPredictionAsync 在一轮正常结束后异步触发 thread/prediction/request。
// 属于实验性协议且非关键路径：旧版本 CLI 不支持或失败时仅打 debug 日志，不影响主流程。
func requestCodexPredictionAsync(sess cxSessionHandle) {
	req, ok := sess.(cxPredictionRequester)
	if !ok {
		return
	}
	turnID := req.LastTurnID()
	if turnID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), codexPredictionRequestTimeout)
		defer cancel()
		if err := req.RequestThreadPrediction(ctx, turnID); err != nil {
			logger.Default().Debug("codex.Runtime: thread/prediction/request skipped",
				zap.String("turnId", turnID), zap.Error(err))
		}
	}()
}
