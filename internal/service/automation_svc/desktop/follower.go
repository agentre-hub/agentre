package desktop

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// sessionPollInterval 是重启之后复查会话行的间隔。状态一律以会话行为准（同 agrctl wait），
// 会话事件只是提前唤醒。
var sessionPollInterval = time.Second

var (
	// observeTurn 订阅本机这一轮的终态。
	observeTurn = func(sessionID int64) (<-chan chat_svc.TurnResult, func()) {
		svc := chat_svc.Chat()
		if svc == nil {
			return nil, func() {}
		}
		return svc.ObserveTurn(sessionID)
	}
	// subscribeSessionEvents 订阅会话级流事件（运行中 / 等你处理的来回）。
	subscribeSessionEvents = func(sessionID int64) (<-chan chat_svc.ChatStreamEvent, func()) {
		svc := chat_svc.Chat()
		if svc == nil {
			ch := make(chan chat_svc.ChatStreamEvent)
			close(ch)
			return ch, func() {}
		}
		return svc.SubscribeSessionEvents(sessionID)
	}
	// latestAssistantError 是会话最后一轮 assistant 消息记着的错误文本。
	latestAssistantError = func(ctx context.Context, sessionID int64) (string, error) {
		msg, err := transcript_repo.Message().LatestAssistant(ctx, sessionID)
		if err != nil || msg == nil {
			return "", err
		}
		return msg.ErrorText, nil
	}
)

// sessionStateOfTurn 把一轮的终态翻成运行记录的状态：错误 = 出错，用户点停止 = 已停止，其余完成。
func sessionStateOfTurn(res chat_svc.TurnResult) automation_svc.SessionState {
	switch {
	case res.Err != nil:
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseFailed, Error: res.Err.Error()}
	case res.Aborted:
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseStopped}
	default:
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseCompleted}
	}
}

// sessionStateOfRow 把会话行折算成相位：运行中 / 等你处理还没收尾；idle 与 error 已经收尾，
// 终态看最后一轮 assistant 消息（错误文本）。行是空（会话已删除）按出错收。
func sessionStateOfRow(ctx context.Context, sessionID int64, sess *chat_entity.Session) (automation_svc.SessionState, bool) {
	if sess == nil {
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseFailed,
			Error: i18n.T(ctx, code.AutomationSessionGone)}, true
	}
	switch sess.AgentStatus {
	case "running":
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseRunning}, false
	case "waiting":
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseWaiting}, false
	case "error":
		text, err := latestAssistantError(ctx, sessionID)
		if err != nil || text == "" {
			text = "the session ended with an error"
		}
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseFailed, Error: text}, true
	default:
		// idle 是「这一轮结束了」：正常收尾与用户点停止在行上无法区分，与 agrctl 的重启恢复同一
		// 口径，按完成收。
		return automation_svc.SessionState{Phase: automation_svc.SessionPhaseCompleted}, true
	}
}

// phaseOfEvent 从会话状态事件里取相位；其余事件与 idle / error 都不在这里定终态（终态由这一轮
// 本身或会话行给出）。
func phaseOfEvent(ev chat_svc.ChatStreamEvent) (automation_svc.SessionPhase, bool) {
	if ev.Kind != chat_svc.StreamSessionStatus || ev.SessionStatus == nil {
		return "", false
	}
	switch ev.SessionStatus.AgentStatus {
	case "running":
		return automation_svc.SessionPhaseRunning, true
	case "waiting":
		return automation_svc.SessionPhaseWaiting, true
	default:
		return "", false
	}
}

// followTurn 跟着一条会话的这一轮：终态来自这一轮本身，运行中 / 等你处理来自会话状态事件。
// 交回的通道在终态之后关闭；调用方停止跟随时取消 ctx 即可（此时不写任何终态）。
func followTurn(ctx context.Context, sessionID int64, turn <-chan chat_svc.TurnResult, cancelTurn func()) <-chan automation_svc.SessionState {
	// 接缝与订阅都在调用时定下来：跟随可能活过调用方那一段，之后不再碰包级接缝（单测里接缝
	// 会还原），订阅也不会被 goroutine 调度拖后。
	load := loadSession
	events, cancelEvents := subscribeSessionEvents(sessionID)
	out := make(chan automation_svc.SessionState, 8)
	go func() {
		defer close(out)
		defer cancelTurn()
		defer cancelEvents()
		last := automation_svc.SessionPhase("")
		// 订阅是在这一轮起来之后才建立的：起了就要求审批 / 提问的会话，那一刻的「等你处理」不会
		// 再发一次事件，记录会一直显示运行中直到它结束。补读一次会话行，只补等待：运行中本来
		// 就是记录的状态，idle / error 的终态归这一轮本身（那一行可能还没跟上起轮）。
		if sess, err := load(ctx, sessionID); err == nil && sess.IsWaitingForUser() {
			last = automation_svc.SessionPhaseWaiting
			emitState(ctx, out, automation_svc.SessionState{Phase: last})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case res, ok := <-turn:
				if !ok {
					return
				}
				emitState(ctx, out, sessionStateOfTurn(res))
				return
			case ev, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				if phase, ok := phaseOfEvent(ev); ok && phase != last {
					last = phase
					emitState(ctx, out, automation_svc.SessionState{Phase: phase})
				}
			}
		}
	}()
	return out
}

// followSessionRow 重启之后跟着一条还在跑的会话：相位以会话行为准，每秒复查一次。
func followSessionRow(ctx context.Context, sessionID int64, initial automation_svc.SessionPhase) <-chan automation_svc.SessionState {
	load := loadSession
	events, cancelEvents := subscribeSessionEvents(sessionID)
	out := make(chan automation_svc.SessionState, 8)
	go func() {
		defer close(out)
		defer cancelEvents()
		if initial != "" {
			emitState(ctx, out, automation_svc.SessionState{Phase: initial})
		}
		tick := time.NewTicker(sessionPollInterval)
		defer tick.Stop()
		last := initial
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				if phase, ok := phaseOfEvent(ev); ok && phase != last {
					last = phase
					emitState(ctx, out, automation_svc.SessionState{Phase: phase})
				}
			case <-tick.C:
				sess, err := load(ctx, sessionID)
				if err != nil {
					continue
				}
				state, done := sessionStateOfRow(ctx, sessionID, sess)
				if done {
					emitState(ctx, out, state)
					return
				}
				if state.Phase != last {
					last = state.Phase
					emitState(ctx, out, state)
				}
			}
		}
	}()
	return out
}

// emitState 把一次相位变化交给调用方，跟随方关停（ctx 结束）时放弃。不丢终态：丢掉一条会让
// 运行记录永远停在「运行中」，直到下次启动才收尾；中间态的去重保证队列不会无止境地涨。
func emitState(ctx context.Context, out chan<- automation_svc.SessionState, state automation_svc.SessionState) {
	select {
	case out <- state:
	case <-ctx.Done():
	}
}
