package handlers

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// followSessionHints 把进程 pid 在轮次之间报出的提示(下一句输入预测、改名)推给对端,直到它
// 退出。每一轮起跑后都调,按进程去重;订阅要同步做,理由同 startAutonomousFanout。
func (h *RuntimeHandlers) followSessionHints(em *sessionEmitter, rt agentruntime.Runtime, pid agentruntime.ProcessID) {
	key := processKey{rid: em.rid, pid: pid}
	src, ok := rt.(agentruntime.SessionHintsSource)
	if !ok || !h.procs.subscribeHints(key) {
		return
	}
	hints := src.SessionHints(em.rid)
	h.background.Go(func() {
		defer h.procs.unsubscribeHints(key)
		for hint := range hints {
			frame := &wire.SessionHintFrame{ConversationID: em.conversationID}
			switch hint.Kind {
			case agentruntime.SessionHintPromptSuggestion:
				frame.PromptSuggestion = hint.Text
			case agentruntime.SessionHintTitleChanged:
				frame.Title = hint.Text
			default:
				continue
			}
			em.emit(wire.NotifySessionHint, frame)
		}
	})
}

// RenameSession 把会话名写回这条会话还活着的 CLI。
func (h *RuntimeHandlers) RenameSession(ctx context.Context, req *agentrewire.RuntimeRenameSessionRequest) (*agentrewire.Empty, error) {
	syncer, rid, err := resolveSessionCapability[agentruntime.SessionTitleSyncer](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	if err := syncer.RenameSession(ctx, agentruntime.RenameSessionRequest{SessionID: rid, Title: req.GetTitle()}); err != nil {
		return nil, err
	}
	return &agentrewire.Empty{}, nil
}

// GenerateSessionTitle 请这条会话还活着的 CLI 起标题。
func (h *RuntimeHandlers) GenerateSessionTitle(ctx context.Context, req *agentrewire.RuntimeGenerateSessionTitleRequest) (*agentrewire.RuntimeGenerateSessionTitleResponse, error) {
	gen, rid, err := resolveSessionCapability[agentruntime.SessionTitleGenerator](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	title, err := gen.GenerateSessionTitle(ctx, agentruntime.GenerateTitleRequest{
		SessionID: rid, Description: req.GetDescription(),
	})
	if err != nil {
		return nil, err
	}
	return &agentrewire.RuntimeGenerateSessionTitleResponse{Title: title}, nil
}
