package remote

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

var (
	_ agentruntime.SessionHintsSource    = (*Runtime)(nil)
	_ agentruntime.SessionTitleSyncer    = (*Runtime)(nil)
	_ agentruntime.SessionTitleGenerator = (*Runtime)(nil)
)

// SessionHints 交回这条远程会话的提示流(下一句输入预测、CLI 侧改名)。流跨轮次、跨执行端的
// CLI 进程存活,连接彻底断开或会话接不回去时关闭。
func (r *Runtime) SessionHints(sessionID int64) <-chan agentruntime.SessionHint {
	// 与 AutonomousTurns 同理:先登记对话身份,推上来的通知才翻得回这个 sessionID。
	r.conversationID(sessionID)
	r.hintsMu.Lock()
	defer r.hintsMu.Unlock()
	p := r.hints[sessionID]
	if p == nil {
		p = orderedpipe.New[agentruntime.SessionHint]()
		if r.hints == nil {
			r.hints = map[int64]*orderedpipe.Pipe[agentruntime.SessionHint]{}
		}
		r.hints[sessionID] = p
	}
	return p.Out()
}

// handleSessionHint 没人订阅的会话直接丢掉:提示只在当下有用。
func (r *Runtime) handleSessionHint(ctx context.Context, params any) (any, error) {
	frame, ok := notificationFrameOf[wire.SessionHintFrame](ctx, "remote.handleSessionHint", params)
	if !ok {
		return nil, nil
	}
	hint := agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: frame.PromptSuggestion}
	if frame.Title != "" {
		hint = agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: frame.Title}
	}
	sid := r.localSessionID(frame.ConversationID)
	r.hintsMu.Lock()
	defer r.hintsMu.Unlock()
	if p := r.hints[sid]; p != nil {
		p.Push(hint)
	}
	return nil, nil
}

func (r *Runtime) closeSessionHints(sid int64) {
	r.hintsMu.Lock()
	defer r.hintsMu.Unlock()
	if p := r.hints[sid]; p != nil {
		delete(r.hints, sid)
		p.Close()
	}
}

func (r *Runtime) closeAllSessionHints() {
	r.hintsMu.Lock()
	defer r.hintsMu.Unlock()
	for sid, p := range r.hints {
		delete(r.hints, sid)
		p.Close()
	}
}

// RenameSession 把会话名写回执行端上还活着的 CLI。与 SetCLIModel 一样不看本地有没有轮次:
// CLI 活过轮次,在不在由执行端说。
func (r *Runtime) RenameSession(ctx context.Context, req agentruntime.RenameSessionRequest) error {
	_, err := callSession(ctx, r, req.SessionID, wirecall.RuntimeRenameSession, wire.MethodRenameSession, &agentrewire.RuntimeRenameSessionRequest{
		ConversationId: r.conversationID(req.SessionID), PeerFingerprint: string(r.originFor(req.SessionID)), Title: req.Title,
	})
	return err
}

// GenerateSessionTitle 请执行端上还活着的 CLI 起标题。
func (r *Runtime) GenerateSessionTitle(ctx context.Context, req agentruntime.GenerateTitleRequest) (string, error) {
	resp, err := callSession(ctx, r, req.SessionID, wirecall.RuntimeGenerateSessionTitle, wire.MethodGenerateSessionTitle, &agentrewire.RuntimeGenerateSessionTitleRequest{
		ConversationId: r.conversationID(req.SessionID), PeerFingerprint: string(r.originFor(req.SessionID)),
		Description: req.Description,
	})
	if err != nil {
		return "", err
	}
	return resp.GetTitle(), nil
}
