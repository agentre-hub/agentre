package chat_svc

import (
	"context"
	"strings"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/pkg/codex"
)

// TurnEndedEvent 是会话一轮结束时广播给进程内观察者（如 review_svc 的「仅在对话里回复」
// 追踪与「整理成审阅」待处理态清理）的事件快照。
type TurnEndedEvent struct {
	SessionID      int64
	ConversationID string
	AgentID        int64
	MessageID      int64
	StopErr        error
}

// TurnEndedObserver 是轮次结束时的进程内回调；调用方在独立 goroutine 中异步执行，
// 绝不阻塞或影响会话收尾。
type TurnEndedObserver func(ctx context.Context, ev TurnEndedEvent)

type turnObserverEntry struct {
	id uint64
	fn TurnEndedObserver
}

var (
	turnObserverMu      sync.RWMutex
	turnObserverNextID  uint64
	turnObserverEntries []turnObserverEntry
)

// AddTurnEndedObserver 注册一个会话轮次结束观察者，返回取消注册的函数。
func AddTurnEndedObserver(fn TurnEndedObserver) func() {
	if fn == nil {
		return func() {}
	}
	turnObserverMu.Lock()
	turnObserverNextID++
	id := turnObserverNextID
	turnObserverEntries = append(turnObserverEntries, turnObserverEntry{id: id, fn: fn})
	turnObserverMu.Unlock()

	return func() {
		turnObserverMu.Lock()
		defer turnObserverMu.Unlock()
		for i, entry := range turnObserverEntries {
			if entry.id == id {
				turnObserverEntries = append(turnObserverEntries[:i], turnObserverEntries[i+1:]...)
				return
			}
		}
	}
}

func snapshotTurnObservers() []TurnEndedObserver {
	turnObserverMu.RLock()
	defer turnObserverMu.RUnlock()
	if len(turnObserverEntries) == 0 {
		return nil
	}
	out := make([]TurnEndedObserver, len(turnObserverEntries))
	for i, e := range turnObserverEntries {
		out[i] = e.fn
	}
	return out
}

// dispatchTurnEnded 在一轮真正收场时调用（还要接着跑排队插话的中间态不算）：
// 若无人订阅则零开销直接返回；有订阅时异步补齐会话元数据并通知各观察者，永不阻塞收尾。
func (s *chatSvc) dispatchTurnEnded(sessionID int64, msg *chat_entity.Message, stopErr error) {
	observers := snapshotTurnObservers()
	if len(observers) == 0 {
		return
	}
	var msgID int64
	if msg != nil {
		msgID = msg.ID
	}
	go func() {
		ctx := context.Background()
		var convID string
		var agentID int64
		if repo := chat_repo.Session(); repo != nil && sessionID > 0 {
			if sess, err := repo.Find(ctx, sessionID); err == nil && sess != nil {
				convID = sess.ConversationID
				agentID = sess.AgentID
			}
		}
		ev := TurnEndedEvent{
			SessionID:      sessionID,
			ConversationID: convID,
			AgentID:        agentID,
			MessageID:      msgID,
			StopErr:        stopErr,
		}
		invokeTurnObservers(ctx, observers, ev)
	}()
}

// dispatchAutonomousTurnEnded 通知一轮自主续轮结束。用户自己的一轮还在跑时不通知：观察者要
// 等的是回答用户消息的那一轮，它结束时会另行通知。
func (s *chatSvc) dispatchAutonomousTurnEnded(sessionID int64, msg *chat_entity.Message, stopErr error) {
	if _, active := s.activeCancels.Load(sessionID); active {
		return
	}
	s.dispatchTurnEnded(sessionID, msg, stopErr)
}

func invokeTurnObservers(ctx context.Context, observers []TurnEndedObserver, ev TurnEndedEvent) {
	for _, fn := range observers {
		func(obs TurnEndedObserver) {
			defer func() {
				if r := recover(); r != nil {
					logger.Ctx(ctx).Warn("chat_svc.turnObserver: observer panicked",
						zap.Int64("sessionId", ev.SessionID),
						zap.Any("panic", r))
				}
			}()
			obs(ctx, ev)
		}(fn)
	}
}

// CanBackendRunAgrctl 判断给定后端配置在会话内能否运行 agrctl（供「整理成审阅」与
// 看板任务开工说明共用同一份判据）：内置后端及非 CLI 后端拿不到 agrctl；Codex 处于
// read-only 沙箱时不放开沙箱网络，无法访问本机控制端点。
func CanBackendRunAgrctl(be *engine_profile_entity.Backend) (bool, string) {
	if be == nil {
		return false, "no backend configured"
	}
	switch engine_profile_entity.BackendType(be.Type) {
	case engine_profile_entity.TypeBuiltin:
		return false, "builtin backend cannot run agrctl"
	case engine_profile_entity.TypeCodex:
		if codex.SandboxMode(strings.TrimSpace(be.Sandbox)) == codex.SandboxReadOnly {
			return false, "codex read-only sandbox cannot run agrctl"
		}
		return true, ""
	case engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypePiAgent:
		return true, ""
	default:
		return false, "this backend cannot run agrctl"
	}
}

// appendIssueKickoff 把看板任务开工说明拼到系统提示词末尾。
func appendIssueKickoff(systemPrompt, kickoff string) string {
	kickoff = strings.TrimSpace(kickoff)
	if kickoff == "" {
		return systemPrompt
	}
	if strings.TrimSpace(systemPrompt) == "" {
		return kickoff
	}
	return systemPrompt + "\n\n" + kickoff
}
