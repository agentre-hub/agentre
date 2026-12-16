package desktop

import (
	"context"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// SessionWatcher 是 automation_svc.SessionWatcher 的桌面端实现：重启之后接着跟一条上次留下的
// 运行中 / 等你处理的记录。
//
// 本机跑的会话在上个进程死掉时那一轮已经结束（启动清理把 running / waiting 收成 error），
// 于是这里按会话行收尾；派到 agentred 上的会话不受那条清理影响，照常继续跟到收口。
type SessionWatcher struct{}

// Resume 见 automation_svc.SessionWatcher。会话已不存在时交回 automation_svc.ErrSessionGone。
func (SessionWatcher) Resume(ctx context.Context, sessionID int64) (<-chan automation_svc.SessionState, error) {
	sess, err := loadSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.Status != consts.ACTIVE {
		return nil, automation_svc.ErrSessionGone
	}
	state, done := sessionStateOfRow(ctx, sessionID, sess)
	if done {
		out := make(chan automation_svc.SessionState, 1)
		out <- state
		close(out)
		return out, nil
	}
	return followSessionRow(ctx, sessionID, state.Phase), nil
}
