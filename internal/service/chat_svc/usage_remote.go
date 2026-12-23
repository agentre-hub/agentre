package chat_svc

import (
	"context"
	"strconv"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/projectsync"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
)

// onRemoteUsage 实现 remote.UsageSink:把执行会话的 agentred 已经记下的一笔照抄进本机账本。
// 时刻、归属与由谁上报都用它带来的,这里只把项目换成本机主键。重放与重复推送由去重标识挡住。
// 失败只留日志。
func (s *chatSvc) onRemoteUsage(ctx context.Context, sessionID int64, conversationID string, ev agentruntime.UsageRecorded) {
	ctx = context.WithoutCancel(ctx)
	booked := usage_svc.BookedElsewhere(conversationID, localProjectOf(ctx, sessionID, ev.ProjectSyncID), ev)
	if err := usage_svc.Ledger().RecordBooked(ctx, []usage_svc.Booked{booked}); err != nil {
		logger.Ctx(ctx).Error("chat_svc.onRemoteUsage: record usage failed",
			zap.Int64("sessionId", sessionID), zap.String("dedupeId", ev.Entry.DedupeID), zap.Error(err))
	}
}

// localProjectOf 找出记账那一刻的项目在本机的主键。会话此刻所在的项目对得上就是它(包括还没有
// 同步标识的项目,两边都是空);对不上时按同步标识找。那个项目在本机已经没有、而会话在另一个项目
// 里,只会是它被合并过去了 —— 建档之后只有合并会改会话的项目 —— 就算进会话此刻所在的那个。
// 认不出为 0,不猜。
func localProjectOf(ctx context.Context, sessionID int64, projectSyncID string) int64 {
	sess, err := chat_repo.Session().FindAnyStatus(ctx, sessionID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.localProjectOf: load session failed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
	}
	var mergedInto int64
	if sess != nil {
		// 失败已由 projectsync 记日志。
		if current, err := projectsync.OfSession(ctx, sess); err == nil {
			if current == projectSyncID {
				return sess.ProjectID
			}
			mergedInto = sess.ProjectID
		}
	}
	if projectSyncID == "" {
		return 0
	}
	projects, err := projectsync.ByProjectID(ctx)
	if err != nil {
		return 0
	}
	for id, syncID := range projects {
		if syncID == projectSyncID {
			return id
		}
	}
	return mergedInto
}

// desktopAccount 交回本机此刻登录的服务器与账号,没登录时两格都空(见 remote.WithAccount)。
func desktopAccount(ctx context.Context) (serverURL, accountID string) {
	srv := server_svc.Server()
	if srv == nil {
		return "", ""
	}
	st, err := srv.GetState(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.desktopAccount: read login state failed; treated as signed out", zap.Error(err))
		return "", ""
	}
	if st == nil || !st.IsLoggedIn() {
		return "", ""
	}
	return st.ServerURL, strconv.FormatInt(st.ServerUserID, 10)
}
