package plugin_svc

import "context"

// WaitInitialApply 等到 Start 触发的首次收敛结束。
func (s *Service) WaitInitialApply(ctx context.Context) {
	select {
	case <-s.initialApplyDone:
	case <-ctx.Done():
	}
}
