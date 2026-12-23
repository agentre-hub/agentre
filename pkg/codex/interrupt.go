package codex

import "context"

// Interrupt 通过 turn/interrupt RPC 让 app server 终止当前 turn。
// 服务端会随后发出 status=interrupted 的 turn/completed 帧，drain 端 Stream.Next
// 看到后正常返 false —— **子进程保留**，调用方可以紧接着发下一条 turn。
//
// codex-cli 0.145.0 TurnInterruptParams is exactly threadId + turnId.
// turnID 已结束 / 不匹配时返 ErrNoActiveTurn（沿用 isNoActiveTurnSteerError 的判定）。
func (s *Stream) Interrupt(ctx context.Context) error {
	return s.interrupt(func(app *appClient, params map[string]any) error {
		_, err := app.Call(ctx, appMethodTurnInterrupt, params)
		return err
	})
}

// RequestInterrupt 同 Interrupt，但写出去就返回，不等应答：app-server 要等这一轮真停下才应答。
// 停不下来的一轮由 drain 的中断宽限期收掉。
func (s *Stream) RequestInterrupt() error {
	return s.interrupt(func(app *appClient, params map[string]any) error {
		return app.Send(appMethodTurnInterrupt, params)
	})
}

// interrupt 把这一轮转入中断态并用 send 下发 turn/interrupt；已经在中断的不再发。
func (s *Stream) interrupt(send func(app *appClient, params map[string]any) error) error {
	if s == nil {
		return ErrNoActiveTurn
	}
	s.mu.RLock()
	threadID := s.sessionID
	turnID := s.turnID
	app := s.app
	s.mu.RUnlock()
	if threadID == "" || turnID == "" || app == nil {
		return ErrNoActiveTurn
	}
	changed, transitionErr := s.beginInterrupt()
	if transitionErr != nil {
		return ErrNoActiveTurn
	}
	if !changed {
		return nil
	}
	s.signalInterrupt()
	err := send(app, map[string]any{
		"threadId": threadID,
		"turnId":   turnID,
	})
	if isNoActiveTurnSteerError(err) {
		return ErrNoActiveTurn
	}
	return err
}
