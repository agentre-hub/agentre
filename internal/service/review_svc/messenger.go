package review_svc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// LiveChangedEvent 是审阅关联会话实时态变化（等待批准 / 提问、应答恢复运行、轮次结束）时
// 推给桌面的专用事件；前端仅刷新 liveSessions，不触发审阅详情与 diff 的重拉。
// 不走 config:changed：那条只在写入落库后发，侧栏与组织页收到任何载荷都会整体重拉。
const LiveChangedEvent = "review:live"

const defaultToolResultNotifyInterval = 2 * time.Second

var (
	liveEmitMu sync.Mutex
	liveEmit   func()

	toolResultThrottleMu     sync.Mutex
	toolResultNotifyInterval = defaultToolResultNotifyInterval
	toolResultNotifyNow      = time.Now
)

func currentToolResultThrottle() (time.Time, time.Duration) {
	toolResultThrottleMu.Lock()
	nowFn := toolResultNotifyNow
	interval := toolResultNotifyInterval
	toolResultThrottleMu.Unlock()
	if nowFn == nil {
		nowFn = time.Now
	}
	return nowFn(), interval
}

// SetLiveEmitter 由 App.Startup 在 wails ctx 就绪后绑定；装配之前静默。
func SetLiveEmitter(emit func()) {
	liveEmitMu.Lock()
	defer liveEmitMu.Unlock()
	liveEmit = emit
}

func notifyLive() {
	liveEmitMu.Lock()
	emit := liveEmit
	liveEmitMu.Unlock()
	if emit != nil {
		emit()
	}
}

// sessionDeviceFingerprint 解析会话所在的执行设备指纹：远端会话取 ExecDeviceFingerprint，
// 本机桌面会话（ExecDeviceFingerprint 为空）优先经 dispatch_svc.SessionPlace 解析，
// 否则回退本机设备指纹，使同步到服务端的审阅记录能够供网页端按机器寻址未保存的桌面会话。
func sessionDeviceFingerprint(ctx context.Context, sess *chat_entity.Session) devicefp.Carrier {
	if sess != nil && sess.ExecDeviceFingerprint != "" {
		return sess.ExecDeviceFingerprint
	}
	if sess != nil {
		if d := dispatch_svc.Dispatch(); d != nil {
			if place, err := d.SessionPlace(ctx, sess); err == nil && place != nil && place.Device != "" {
				return place.Device
			}
		}
	}
	if rd := remote_device_svc.Default(); rd != nil {
		if fp, err := rd.DeviceFingerprint(); err == nil && fp != "" {
			return fp
		}
	}
	return ""
}

const maxDeliverAttempts = 3

type sessionWatchEntry struct {
	cancel func()
}

// chatMessenger 是 Messenger 的生产实现，直接建立在 chat_svc 与派发路由之上：
//   - 发消息先调 Send；若会话忙（ChatSendInFlight）则 Enqueue；若 Enqueue 返回无进行中的轮
//     （ChatSteerNoActive），在有界次数内重试 Send，避免忙等。
//   - 新开会话走 chat_svc.Send(SessionID=0, AgentID, ProjectID)，与产品派发 agent 到项目同一条路。
//   - 对已投递的会话挂接进程内事件订阅，把 waiting / 恢复 running / 结束等状态切换实时推给审阅界面。
type chatMessenger struct {
	chat chat_svc.ChatSvc

	watchMu  sync.Mutex
	watching map[int64]*sessionWatchEntry
}

// NewChatMessenger 构造基于 chat_svc 的消息投递器。
func NewChatMessenger(chat chat_svc.ChatSvc) Messenger {
	return &chatMessenger{
		chat:     chat,
		watching: make(map[int64]*sessionWatchEntry),
	}
}

func (m *chatMessenger) chatSvc() chat_svc.ChatSvc {
	if m.chat != nil {
		return m.chat
	}
	return chat_svc.Chat()
}

// watchSession 订阅指定会话的进程内流事件；同一会话去重，只在首次登记时启动监听。
// 返回值表示本次调用是否新建了订阅（投递失败时仅撤销自己新建的条目）。
func (m *chatMessenger) watchSession(svc chat_svc.ChatSvc, sessionID int64) bool {
	if svc == nil || sessionID <= 0 {
		return false
	}
	m.watchMu.Lock()
	if m.watching == nil {
		m.watching = make(map[int64]*sessionWatchEntry)
	}
	if _, exists := m.watching[sessionID]; exists {
		m.watchMu.Unlock()
		return false
	}
	ch, cancel := svc.SubscribeSessionEvents(sessionID)
	if ch == nil {
		m.watchMu.Unlock()
		if cancel != nil {
			cancel()
		}
		return false
	}
	entry := &sessionWatchEntry{cancel: cancel}
	m.watching[sessionID] = entry
	m.watchMu.Unlock()

	go m.runSessionWatch(sessionID, entry, ch)
	return true
}

func (m *chatMessenger) unwatchSession(sessionID int64) {
	if sessionID <= 0 {
		return
	}
	m.watchMu.Lock()
	entry, ok := m.watching[sessionID]
	if ok {
		delete(m.watching, sessionID)
	}
	m.watchMu.Unlock()
	if ok && entry != nil && entry.cancel != nil {
		entry.cancel()
	}
}

func (m *chatMessenger) runSessionWatch(sessionID int64, entry *sessionWatchEntry, ch <-chan chat_svc.ChatStreamEvent) {
	defer func() {
		m.watchMu.Lock()
		if m.watching[sessionID] == entry {
			delete(m.watching, sessionID)
		}
		m.watchMu.Unlock()
		if entry != nil && entry.cancel != nil {
			entry.cancel()
		}
	}()

	// 节流窗口内被压下的工具结果在窗口到期时补发一次：之后若是一条长时间运行的工具，
	// 不会再有任何事件，活动行不能停在旧的一步。任何一次通知都会顺带清掉待补发。
	var lastToolNotify time.Time
	var trailing *time.Timer
	var trailingC <-chan time.Time
	stopTrailing := func() {
		if trailing != nil {
			trailing.Stop()
			trailing, trailingC = nil, nil
		}
	}
	defer stopTrailing()
	emit := func() {
		stopTrailing()
		notifyLive()
	}
	for {
		select {
		case <-trailingC:
			trailing, trailingC = nil, nil
			lastToolNotify, _ = currentToolResultThrottle()
			notifyLive()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			switch ev.Kind {
			case chat_svc.StreamSessionStatus:
				if ev.SessionStatus != nil && (ev.SessionStatus.AgentStatus != "" || ev.SessionStatus.NeedsAttention) {
					emit()
				}
			case chat_svc.StreamToolPermissionRequest,
				chat_svc.StreamAskUserQuestion,
				chat_svc.StreamExecApproval:
				emit()
			case chat_svc.StreamToolResult:
				// 高频工具调用按会话节流，避免每完成一步就驱动前端重查转录。
				now, interval := currentToolResultThrottle()
				if lastToolNotify.IsZero() || interval <= 0 || now.Sub(lastToolNotify) >= interval {
					lastToolNotify = now
					emit()
				} else if trailing == nil {
					trailing = time.NewTimer(interval - now.Sub(lastToolNotify))
					trailingC = trailing.C
				}
			case chat_svc.StreamDone,
				chat_svc.StreamError,
				chat_svc.StreamAborted,
				chat_svc.StreamClosed:
				emit()
				return
			}
		}
	}
}

func (m *chatMessenger) Deliver(ctx context.Context, target DeliveryTarget, text string, images []chat_svc.SendImage) DeliveryResult {
	svc := m.chatSvc()
	if svc == nil {
		return DeliveryResult{Role: target.Role, State: DeliveryStateFailed, Err: "chat service unavailable"}
	}

	if conv := strings.TrimSpace(target.Conversation); conv != "" {
		sess, err := chat_repo.Session().FindByConversationID(ctx, conv)
		if err != nil {
			return DeliveryResult{Role: target.Role, State: DeliveryStateFailed, Conversation: conv, Err: err.Error()}
		}
		if sess == nil {
			return DeliveryResult{Role: target.Role, State: DeliveryStateFailed, Conversation: conv, Err: "session not found"}
		}
		startedWatch := m.watchSession(svc, sess.ID)
		for attempt := 0; attempt < maxDeliverAttempts; attempt++ {
			resp, err := svc.Send(ctx, &chat_svc.SendRequest{
				SessionID:             sess.ID,
				AgentID:               sess.AgentID,
				Text:                  text,
				Images:                images,
				EmitTurnStartedBypass: true,
			})
			if err == nil {
				return DeliveryResult{
					Role:              target.Role,
					State:             DeliveryStateSent,
					Conversation:      sess.ConversationID,
					SessionID:         resp.SessionID,
					AgentID:           sess.AgentID,
					AgentSyncID:       target.AgentSyncID,
					DeviceFingerprint: sessionDeviceFingerprint(ctx, sess),
					Title:             sess.Title,
					Text:              text,
				}
			}
			if !hasErrCode(err, code.ChatSendInFlight) {
				if startedWatch {
					m.unwatchSession(sess.ID)
				}
				return DeliveryResult{
					Role:         target.Role,
					State:        DeliveryStateFailed,
					Conversation: sess.ConversationID,
					SessionID:    sess.ID,
					AgentID:      sess.AgentID,
					AgentSyncID:  target.AgentSyncID,
					Err:          err.Error(),
				}
			}
			// 会话正忙 → 排队投递（排队不带图片，图片已在文本里列明取回命令）。
			enq, enqErr := svc.Enqueue(ctx, &chat_svc.EnqueueRequest{
				SessionID: sess.ID,
				Text:      text,
			})
			if enqErr == nil {
				return DeliveryResult{
					Role:              target.Role,
					State:             DeliveryStateQueued,
					Conversation:      sess.ConversationID,
					SessionID:         sess.ID,
					AgentID:           sess.AgentID,
					AgentSyncID:       target.AgentSyncID,
					DeviceFingerprint: sessionDeviceFingerprint(ctx, sess),
					Title:             sess.Title,
					QueueID:           enq.QueuedID,
					Text:              text,
				}
			}
			// 刚在 Send 与 Enqueue 之间结束了上一轮 → 回到 Send 再试一次（受 maxDeliverAttempts 上界保护）。
			if hasErrCode(enqErr, code.ChatSteerNoActive) {
				continue
			}
			if startedWatch {
				m.unwatchSession(sess.ID)
			}
			return DeliveryResult{
				Role:         target.Role,
				State:        DeliveryStateFailed,
				Conversation: sess.ConversationID,
				SessionID:    sess.ID,
				AgentID:      sess.AgentID,
				AgentSyncID:  target.AgentSyncID,
				Err:          enqErr.Error(),
			}
		}
		if startedWatch {
			m.unwatchSession(sess.ID)
		}
		return DeliveryResult{
			Role:         target.Role,
			State:        DeliveryStateFailed,
			Conversation: sess.ConversationID,
			SessionID:    sess.ID,
			AgentID:      sess.AgentID,
			AgentSyncID:  target.AgentSyncID,
			Err:          "delivery retry limit exceeded",
		}
	}

	// 新开会话：沿用产品将 agent 派发到项目的同一条 Send(SessionID=0) 路径。
	resp, err := svc.Send(ctx, &chat_svc.SendRequest{
		SessionID:             0,
		AgentID:               target.AgentID,
		ProjectID:             target.ProjectID,
		Text:                  text,
		Images:                images,
		EmitTurnStartedBypass: true,
	})
	if err != nil {
		return DeliveryResult{
			Role:        target.Role,
			State:       DeliveryStateFailed,
			AgentID:     target.AgentID,
			AgentSyncID: target.AgentSyncID,
			Err:         err.Error(),
		}
	}
	m.watchSession(svc, resp.SessionID)
	res := DeliveryResult{
		Role:        target.Role,
		State:       DeliveryStateSent,
		SessionID:   resp.SessionID,
		AgentID:     target.AgentID,
		AgentSyncID: target.AgentSyncID,
		Title:       target.Title,
		Text:        text,
	}
	if sess, serr := chat_repo.Session().Find(ctx, resp.SessionID); serr == nil && sess != nil {
		res.Conversation = sess.ConversationID
		res.DeviceFingerprint = sessionDeviceFingerprint(ctx, sess)
		if sess.Title != "" {
			res.Title = sess.Title
		}
	}
	return res
}

func (m *chatMessenger) CancelQueued(ctx context.Context, conversation, queueID string) error {
	svc := m.chatSvc()
	if svc == nil {
		return i18n.NewError(ctx, code.OperationFailed)
	}
	sess, err := chat_repo.Session().FindByConversationID(ctx, strings.TrimSpace(conversation))
	if err != nil {
		return err
	}
	if sess == nil {
		return i18n.NewError(ctx, code.ReviewCommentAlreadyTaken)
	}
	resp, err := svc.CancelQueued(ctx, &chat_svc.CancelQueuedRequest{
		SessionID: sess.ID,
		QueuedID:  queueID,
	})
	if err != nil {
		if hasErrCode(err, code.ChatSteerNoActive) || hasErrCode(err, code.ChatCancelNotFound) || hasErrCode(err, code.ChatCancelUnsupported) {
			return i18n.NewError(ctx, code.ReviewCommentAlreadyTaken)
		}
		return err
	}
	if resp == nil || len(resp.Removed) == 0 {
		return i18n.NewError(ctx, code.ReviewCommentAlreadyTaken)
	}
	return nil
}

func (m *chatMessenger) Stop(ctx context.Context, conversation string) error {
	svc := m.chatSvc()
	if svc == nil {
		return i18n.NewError(ctx, code.OperationFailed)
	}
	sess, err := chat_repo.Session().FindByConversationID(ctx, strings.TrimSpace(conversation))
	if err != nil {
		return err
	}
	if sess == nil {
		return i18n.NewError(ctx, code.ReviewConversationNotFound)
	}
	_, err = svc.Stop(ctx, &chat_svc.StopRequest{SessionID: sess.ID})
	if hasErrCode(err, code.ChatStopNoActive) {
		return nil
	}
	return err
}

func (m *chatMessenger) SessionExists(ctx context.Context, conversation string) (bool, error) {
	conv := strings.TrimSpace(conversation)
	if conv == "" {
		return false, nil
	}
	sess, err := chat_repo.Session().FindByConversationID(ctx, conv)
	if err != nil {
		return false, err
	}
	return sess != nil, nil
}

func (m *chatMessenger) CanRunAgrctl(ctx context.Context, sessionID int64) (bool, string, error) {
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return false, "", err
	}
	if sess == nil {
		return false, "session not found", i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	be, err := resolveSessionBackend(ctx, sess.EngineProfileID, sess.AgentID)
	if err != nil {
		return false, "", err
	}
	ok, reason := chat_svc.CanBackendRunAgrctl(be)
	return ok, reason, nil
}

func (m *chatMessenger) SessionAcceptsImages(ctx context.Context, conversation string) (bool, error) {
	sess, err := chat_repo.Session().FindByConversationID(ctx, strings.TrimSpace(conversation))
	if err != nil || sess == nil {
		return false, err
	}
	// 仅在会话空闲时把图片作为聊天附件直发；忙时走排队（纯文本）。
	if sess.AgentStatus == "running" || sess.AgentStatus == "waiting" {
		return false, nil
	}
	be, err := resolveSessionBackend(ctx, sess.EngineProfileID, sess.AgentID)
	if err != nil || be == nil {
		return false, err
	}
	switch engine_profile_entity.BackendType(be.Type) {
	case engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent, engine_profile_entity.TypeBuiltin:
		return true, nil
	default:
		return false, nil
	}
}

func resolveSessionBackend(ctx context.Context, engineProfileID, agentID int64) (*engine_profile_entity.Backend, error) {
	if engineProfileID > 0 {
		if repo := engine_profile_repo.EngineProfile(); repo != nil {
			p, err := repo.Find(ctx, engineProfileID)
			if err != nil {
				return nil, err
			}
			if p != nil {
				return engine_profile_entity.NewBackend(p, ""), nil
			}
		}
	}
	if d := dispatch_svc.Dispatch(); d != nil && agentID > 0 {
		if plan, err := d.Plan(ctx, &dispatch_svc.PlanRequest{AgentID: agentID}); err == nil && plan != nil && plan.Engine.ID > 0 {
			if repo := engine_profile_repo.EngineProfile(); repo != nil {
				if p, perr := repo.Find(ctx, plan.Engine.ID); perr == nil && p != nil {
					return engine_profile_entity.NewBackend(p, ""), nil
				}
			}
		}
	}
	if agentID > 0 {
		if agRepo := agent_repo.Agent(); agRepo != nil {
			if ag, err := agRepo.Find(ctx, agentID); err == nil && ag != nil && ag.EngineProfileID > 0 {
				if repo := engine_profile_repo.EngineProfile(); repo != nil {
					if p, perr := repo.Find(ctx, ag.EngineProfileID); perr == nil && p != nil {
						return engine_profile_entity.NewBackend(p, ""), nil
					}
				}
			}
		}
	}
	return nil, nil
}

func hasErrCode(err error, want int) bool {
	var he *httputils.Error
	return errors.As(err, &he) && he.Code == want
}
