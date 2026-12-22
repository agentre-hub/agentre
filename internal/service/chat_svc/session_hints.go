package chat_svc

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

const (
	sessionTitleSyncTimeout  = 5 * time.Second
	autoGenerateTitleTimeout = 15 * time.Second
)

// startSessionHintsWatcher 为某个活跃进程惰性启动会话级提示 watcher，消费底层 CLI 异步
// 发出的下一轮输入预测（prompt_suggestion）与外部改名通知（session_title_changed）。
// 按 (sessionID, pid) 去重；底层 channel 在进程退出/驱逐时关闭，watcher 自动退出并清位。
func (s *chatSvc) startSessionHintsWatcher(sessionID int64, pid agentruntime.ProcessID, src agentruntime.SessionHintsSource) {
	if sessionID <= 0 || src == nil {
		return
	}
	key := processWatcherKey{sessionID: sessionID, pid: pid}
	if _, loaded := s.sessionHintsWatchers.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	hints := src.SessionHints(sessionID)
	go func() {
		defer s.sessionHintsWatchers.Delete(key)
		for hint := range hints {
			text := strings.TrimSpace(hint.Text)
			if text == "" {
				continue
			}
			switch hint.Kind {
			case agentruntime.SessionHintPromptSuggestion:
				s.emitter.Emit(context.Background(), AutonomousStreamName(sessionID), ChatStreamEvent{
					Kind:             StreamPromptSuggestion,
					PromptSuggestion: text,
				})
			case agentruntime.SessionHintTitleChanged:
				s.handleExternalTitleChanged(context.Background(), sessionID, text)
			}
		}
	}()
}

func (s *chatSvc) handleExternalTitleChanged(ctx context.Context, sessionID int64, title string) {
	title = clampTitleToMaxRunes(strings.TrimSpace(title))
	if title == "" {
		return
	}
	updated, err := chat_repo.Session().UpdateTitle(ctx, sessionID, title, chat_entity.TitleSourceCustom, false)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.handleExternalTitleChanged: update title failed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		return
	}
	if updated {
		s.emitSessionTitle(ctx, sessionID, title)
	}
}

func (s *chatSvc) emitSessionTitle(ctx context.Context, sessionID int64, title string) {
	s.emitter.Emit(ctx, AutonomousStreamName(sessionID), ChatStreamEvent{
		Kind:         StreamSessionTitle,
		SessionTitle: title,
	})
	s.emitter.Emit(ctx, SessionsChangedEvent, map[string]any{"sessionId": sessionID})
}

func (s *chatSvc) syncSessionTitleToRuntime(ctx context.Context, sess *chat_entity.Session, title string) {
	if sess == nil || title == "" {
		return
	}
	sessionID := sess.ID
	go func() {
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionTitleSyncTimeout)
		defer cancel()
		for _, rt := range agentruntime.RegisteredRuntimes() {
			syncer, ok := rt.(agentruntime.SessionTitleSyncer)
			if !ok {
				continue
			}
			if err := syncer.RenameSession(syncCtx, agentruntime.RenameSessionRequest{
				SessionID: sessionID,
				Title:     title,
			}); err != nil {
				logger.Ctx(syncCtx).Debug("chat_svc.syncSessionTitleToRuntime: sync skipped",
					zap.Int64("sessionId", sessionID), zap.Error(err))
			}
		}
	}()
}

func (s *chatSvc) maybeAutoGenerateTitle(ctx context.Context, sess *chat_entity.Session, runner agentruntime.Runtime, firstUserText string) {
	if sess == nil || runner == nil {
		return
	}
	if _, ok := runner.(agentruntime.SessionTitleGenerator); !ok {
		return
	}
	sessCopy := *sess
	go func() {
		genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), autoGenerateTitleTimeout)
		defer cancel()
		s.runAutoGenerateTitle(genCtx, &sessCopy, runner, firstUserText)
	}()
}

func (s *chatSvc) runAutoGenerateTitle(ctx context.Context, sess *chat_entity.Session, runner agentruntime.Runtime, firstUserText string) {
	gen, ok := runner.(agentruntime.SessionTitleGenerator)
	if !ok || sess == nil {
		return
	}
	// 手里的 sess 是开轮时读的:首轮进行中用户可能已经改过名。生成会让 CLI 改掉它自己的
	// 标题,所以要在去问之前拿库里的现值判断,不能只靠写库时的条件兜住。
	current, err := chat_repo.Session().Find(ctx, sess.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.runAutoGenerateTitle: read session failed",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	if current == nil || current.TitleSource == chat_entity.TitleSourceCustom {
		return
	}
	raw, err := gen.GenerateSessionTitle(ctx, agentruntime.GenerateTitleRequest{
		SessionID:   sess.ID,
		Description: strings.TrimSpace(firstUserText),
		Persist:     true,
	})
	if err != nil {
		logger.Ctx(ctx).Debug("chat_svc.runAutoGenerateTitle: skipped",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	title := clampTitleToMaxRunes(strings.TrimSpace(raw))
	if title == "" {
		return
	}
	updated, err := chat_repo.Session().UpdateTitle(ctx, sess.ID, title, chat_entity.TitleSourceAuto, true)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.runAutoGenerateTitle: persist failed",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	if updated {
		s.emitSessionTitle(ctx, sess.ID, title)
	}
}

// GenerateTitle 由用户显式点击「重新生成标题」触发：调用底层 CLI 原生起标题并覆盖当前标题。
func (s *chatSvc) GenerateTitle(ctx context.Context, req *GenerateTitleRequest) (*GenerateTitleResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	_, be, _, err := s.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		return nil, err
	}
	runner, err := s.selectRunner(ctx, be, sess.ID)
	if err != nil {
		return nil, err
	}
	gen, ok := runner.(agentruntime.SessionTitleGenerator)
	if !ok {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	genCtx, cancel := context.WithTimeout(ctx, autoGenerateTitleTimeout)
	defer cancel()
	raw, err := gen.GenerateSessionTitle(genCtx, agentruntime.GenerateTitleRequest{
		SessionID:   sess.ID,
		Description: strings.TrimSpace(sess.Title),
		Persist:     true,
	})
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	title := clampTitleToMaxRunes(strings.TrimSpace(raw))
	if title == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, err := chat_repo.Session().UpdateTitle(ctx, sess.ID, title, chat_entity.TitleSourceAuto, false); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	s.emitSessionTitle(ctx, sess.ID, title)
	return &GenerateTitleResponse{Title: title}, nil
}

func clampTitleToMaxRunes(title string) string {
	if utf8.RuneCountInString(title) <= renameTitleMaxRunes {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:renameTitleMaxRunes]))
}
