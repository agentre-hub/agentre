package piagent

import "context"

// Interrupt 停下这一轮，每轮只发一次。先清队列：只发 abort 的话，Pi 会把还排着的消息写进对话，
// 下一轮模型照样去做。
func (s *Stream) Interrupt(ctx context.Context) error {
	if s == nil || s.proc == nil {
		return errStreamClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Stop may reach the runtime interruptor just before or just after the turn
	// context is canceled. Claim the one abort without holding this mutex across a
	// potentially blocked pipe write; process Close or ctx cancellation then
	// remains able to interrupt the writer.
	s.abortMu.Lock()
	if s.abortSent {
		s.abortMu.Unlock()
		return nil
	}
	s.abortSent = true
	s.abortMu.Unlock()
	s.steers.refuse(stopReplyWait)
	return s.proc.writeFrames(ctx, map[string]any{"type": "clear_queue"}, map[string]any{"type": "abort"})
}
