package chat_svc

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

const (
	sessionTitleSyncTimeout  = 5 * time.Second
	autoGenerateTitleTimeout = 15 * time.Second
	// titleDescriptionMaxRunes 是起标题时每条消息最多带多少字:标题只看大意。
	titleDescriptionMaxRunes = 500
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
	// 宿主自己写回 CLI 的标题(改名 / 重新生成)也会这样回推一次。库里已是它就没有外部改名,
	// 再写会把重新生成的标题误记成用户自定义。
	current, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.handleExternalTitleChanged: read session failed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		return
	}
	if current == nil || current.Title == title {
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

// syncSessionTitleToRuntime 把标题写回会话仍活着的 CLI:远程会话交给它所在的执行端,本机会话
// 交给本机的 runtime。写不回去只记日志,标题以库里为准。
func (s *chatSvc) syncSessionTitleToRuntime(ctx context.Context, sess *chat_entity.Session, title string) {
	if sess == nil || title == "" {
		return
	}
	sessCopy := *sess
	go func() {
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionTitleSyncTimeout)
		defer cancel()
		req := agentruntime.RenameSessionRequest{SessionID: sessCopy.ID, Title: title}
		var runners []agentruntime.Runtime
		if sessCopy.ExecDeviceID > 0 {
			runner, release, err := s.remoteSessionRunner(syncCtx, &sessCopy)
			if err != nil {
				logger.Ctx(syncCtx).Debug("chat_svc.syncSessionTitleToRuntime: executor unavailable",
					zap.Int64("sessionId", sessCopy.ID), zap.Error(err))
				return
			}
			defer release()
			runners = append(runners, runner)
		} else {
			runners = slices.Collect(maps.Values(agentruntime.RegisteredRuntimes()))
		}
		for _, rt := range runners {
			syncer, ok := rt.(agentruntime.SessionTitleSyncer)
			if !ok {
				continue
			}
			if err := syncer.RenameSession(syncCtx, req); err != nil {
				logger.Ctx(syncCtx).Debug("chat_svc.syncSessionTitleToRuntime: sync skipped",
					zap.Int64("sessionId", sessCopy.ID), zap.Error(err))
			}
		}
	}()
}

func (s *chatSvc) remoteSessionRunner(ctx context.Context, sess *chat_entity.Session) (agentruntime.Runtime, func(), error) {
	be, err := sessionProviderBackend(ctx, sess)
	if err != nil {
		return nil, nil, err
	}
	return s.probeRunner(ctx, be)
}

// maybeAutoGenerateTitle 在后台给首轮跑完的会话起标题;交回的 channel 在这件事结束时关闭。
func (s *chatSvc) maybeAutoGenerateTitle(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, runner agentruntime.Runtime,
) <-chan struct{} {
	done := make(chan struct{})
	if _, ok := runner.(agentruntime.SessionTitleGenerator); !ok || sess == nil {
		close(done)
		return done
	}
	sessCopy := *sess
	go func() {
		defer close(done)
		genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), autoGenerateTitleTimeout)
		defer cancel()
		if backendTargetsRemote(be) {
			// 远程 runtime 对每种引擎都是同一个类型,能不能起标题要看那台设备报告的能力。
			if caps, _, err := s.BackendCapabilities(genCtx, be); err != nil || !caps.Has(capability.CapGenerateTitle) {
				return
			}
		}
		s.runAutoGenerateTitle(genCtx, &sessCopy, runner)
	}()
	return done
}

func (s *chatSvc) runAutoGenerateTitle(ctx context.Context, sess *chat_entity.Session, runner agentruntime.Runtime) {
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
	description, err := titleDescription(ctx, sess.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.runAutoGenerateTitle: read transcript failed",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	raw, err := gen.GenerateSessionTitle(ctx, agentruntime.GenerateTitleRequest{
		SessionID:   sess.ID,
		Description: description,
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
	if !updated {
		return
	}
	s.emitSessionTitle(ctx, sess.ID, title)
	// 起标题只交回结果,CLI 自己的会话名要另外写回。
	if syncer, ok := runner.(agentruntime.SessionTitleSyncer); ok {
		if err := syncer.RenameSession(ctx, agentruntime.RenameSessionRequest{SessionID: sess.ID, Title: title}); err != nil {
			logger.Ctx(ctx).Debug("chat_svc.runAutoGenerateTitle: write back skipped",
				zap.Int64("sessionId", sess.ID), zap.Error(err))
		}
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
	runner, release, err := s.probeRunner(ctx, be)
	if err != nil {
		return nil, err
	}
	defer release()
	gen, ok := runner.(agentruntime.SessionTitleGenerator)
	if !ok {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	description, err := titleDescription(ctx, sess.ID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	genCtx, cancel := context.WithTimeout(ctx, autoGenerateTitleTimeout)
	defer cancel()
	raw, err := gen.GenerateSessionTitle(genCtx, agentruntime.GenerateTitleRequest{
		SessionID:   sess.ID,
		Description: description,
	})
	if errors.Is(err, agentruntime.ErrNoActiveTurn) {
		return nil, i18n.NewError(ctx, code.ChatGenerateTitleNoSession)
	}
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
	s.syncSessionTitleToRuntime(ctx, sess, title)
	return &GenerateTitleResponse{Title: title}, nil
}

// titleDescription 摘出「首条提问 + 最近一问一答」交给 CLI 起标题。不能只给旧标题:它说的
// 不是对话现在的内容,而且 CLI 对 10 个字符以内的描述直接回空标题(2.1.356 实测)。
func titleDescription(ctx context.Context, sessionID int64) (string, error) {
	repo := transcript_repo.Message()
	msgs, err := repo.ListMeta(ctx, sessionID)
	if err != nil {
		return "", err
	}
	var first, lastUser, lastAssistant *chat_entity.Message
	for _, m := range msgs {
		switch m.Role {
		case "user":
			if first == nil {
				first = m
			}
			lastUser = m
		case "assistant":
			lastAssistant = m
		}
	}
	picked := make([]*chat_entity.Message, 0, 3)
	for _, m := range []*chat_entity.Message{first, lastUser, lastAssistant} {
		if m != nil && !slices.Contains(picked, m) {
			picked = append(picked, m)
		}
	}
	if len(picked) == 0 {
		return "", nil
	}
	if err := repo.FillBlocksByType(ctx, picked, []string{blocks.TextBlock{}.Type()}); err != nil {
		return "", err
	}
	lines := make([]string, 0, len(picked))
	for _, m := range picked {
		text := sessionTitleFromFirstMessage(textOfMessage(m))
		if text == "" {
			continue
		}
		if runes := []rune(text); len(runes) > titleDescriptionMaxRunes {
			text = string(runes[:titleDescriptionMaxRunes])
		}
		speaker := "User"
		if m.Role == "assistant" {
			speaker = "Assistant"
		}
		lines = append(lines, speaker+": "+text)
	}
	return strings.Join(lines, "\n"), nil
}

func clampTitleToMaxRunes(title string) string {
	if utf8.RuneCountInString(title) <= renameTitleMaxRunes {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:renameTitleMaxRunes]))
}
