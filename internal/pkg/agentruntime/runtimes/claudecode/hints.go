package claudecode

import (
	"context"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

var (
	_ agentruntime.SessionHintsSource    = (*Runtime)(nil)
	_ agentruntime.SessionTitleSyncer    = (*Runtime)(nil)
	_ agentruntime.SessionTitleGenerator = (*Runtime)(nil)
)

// liveHandle 取该会话当前驻留的子进程;未 spawn / 已 evict 返回 false。
func (r *Runtime) liveHandle(sessionID int64) (ccSessionHandle, bool) {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return nil, false
	}
	a, ok := v.(*claudeActive)
	if !ok || a.handle == nil {
		return nil, false
	}
	return a.handle, true
}

// SessionHints 桥接底层 claudecode.Session.SessionEvents() 到统一的 agentruntime.SessionHint。
// 该会话当前没有活跃子进程时返回一个已关闭 channel。
func (r *Runtime) SessionHints(sessionID int64) <-chan agentruntime.SessionHint {
	handle, ok := r.liveHandle(sessionID)
	if !ok {
		closed := make(chan agentruntime.SessionHint)
		close(closed)
		return closed
	}
	src := handle.SessionEvents()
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
	handle, ok := r.liveHandle(req.SessionID)
	if !ok {
		return nil
	}
	return handle.RenameSession(ctx, req.Title)
}

// GenerateSessionTitle 调用当前活跃的 claude 子进程原生生成会话标题。
func (r *Runtime) GenerateSessionTitle(ctx context.Context, req agentruntime.GenerateTitleRequest) (string, error) {
	handle, ok := r.liveHandle(req.SessionID)
	if !ok {
		return "", fmt.Errorf("agentruntime/runtimes/claudecode: generate_session_title: %w", agentruntime.ErrNoActiveTurn)
	}
	return handle.GenerateSessionTitle(ctx, req.Description, req.Persist)
}
