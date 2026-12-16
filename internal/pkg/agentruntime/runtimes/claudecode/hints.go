package claudecode

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

var (
	_ agentruntime.SessionHintsSource    = (*Runtime)(nil)
	_ agentruntime.SessionTitleSyncer    = (*Runtime)(nil)
	_ agentruntime.SessionTitleGenerator = (*Runtime)(nil)
)

type ccSessionEventsProvider interface {
	SessionEvents() <-chan claudecode.Event
}

type ccTitleController interface {
	RenameSession(ctx context.Context, title string) error
	GenerateSessionTitle(ctx context.Context, description string, persist bool) (string, error)
}

// SessionHints 桥接底层 claudecode.Session.SessionEvents() 到统一的 agentruntime.SessionHint。
// 该会话当前没有活跃子进程时返回一个已关闭 channel。
func (r *Runtime) SessionHints(sessionID int64) <-chan agentruntime.SessionHint {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		closed := make(chan agentruntime.SessionHint)
		close(closed)
		return closed
	}
	provider, ok := v.(ccSessionEventsProvider)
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
			case claudecode.EventPromptSuggestion:
				if ev.Text != "" {
					out <- agentruntime.SessionHint{
						Kind: agentruntime.SessionHintPromptSuggestion,
						Text: ev.Text,
					}
				}
			case claudecode.EventSessionTitleChanged:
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

// RenameSession 将改名同步写回当前活跃的 claude 子进程；子进程未驻留时视为安全空操作。
func (r *Runtime) RenameSession(ctx context.Context, req agentruntime.RenameSessionRequest) error {
	v, ok := r.cache.Get(sessionKey(req.SessionID))
	if !ok {
		return nil
	}
	ctrl, ok := v.(ccTitleController)
	if !ok {
		return nil
	}
	return ctrl.RenameSession(ctx, req.Title)
}

// GenerateSessionTitle 调用当前活跃的 claude 子进程原生生成会话标题。
func (r *Runtime) GenerateSessionTitle(ctx context.Context, req agentruntime.GenerateTitleRequest) (string, error) {
	v, ok := r.cache.Get(sessionKey(req.SessionID))
	if !ok {
		return "", errors.New("agentruntime/runtimes/claudecode: no live session for generate_session_title")
	}
	ctrl, ok := v.(ccTitleController)
	if !ok {
		return "", errors.New("agentruntime/runtimes/claudecode: session does not support generate_session_title")
	}
	return ctrl.GenerateSessionTitle(ctx, req.Description, req.Persist)
}
