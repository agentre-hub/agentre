package peerstream

import (
	"context"
	"os"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// sessionDirs 答「这条会话在这台电脑上的会话目录」，规则与本机自己的窗口同一份
// （dispatch_svc.SessionCwd）。只活一次列举：同一个项目 / Agent 只解析一次、同一个目录只看一次
// 磁盘，而下一次列举拿到的是那时的值。
type sessionDirs struct {
	self     func() devicefp.Carrier
	resolved map[dirSource]string
	onDisk   map[string]bool
}

// dirSource 是会话行上决定本机目录的全部东西：两条会话这三样相同，目录就相同。
type dirSource struct {
	own                string
	projectID, agentID int64
}

func newSessionDirs(self func() devicefp.Carrier) *sessionDirs {
	return &sessionDirs{self: self, resolved: map[dirSource]string{}, onDisk: map[string]bool{}}
}

// of 交回会话目录。会话在别的设备上（那条路径属于那台机器）、还没定在哪台设备、目录解析不出来
// 或此刻不存在时为空。
func (d *sessionDirs) of(ctx context.Context, session *chat_entity.Session) string {
	if device, decided := dispatch_svc.ReadRecordedPlace(session, d.self).Device(); !decided || device != "" {
		return ""
	}
	source := dirSource{own: session.Cwd, projectID: session.ProjectID, agentID: session.AgentID}
	dir, ok := d.resolved[source]
	if !ok {
		dir = resolveSessionDir(ctx, session)
		d.resolved[source] = dir
	}
	if dir == "" {
		return ""
	}
	exists, ok := d.onDisk[dir]
	if !ok {
		info, err := os.Stat(dir)
		exists = err == nil && info.IsDir()
		d.onDisk[dir] = exists
	}
	if !exists {
		return ""
	}
	return dir
}

func resolveSessionDir(ctx context.Context, session *chat_entity.Session) string {
	dispatcher := dispatch_svc.Dispatch()
	if dispatcher == nil {
		return ""
	}
	dir, err := dispatcher.SessionCwd(ctx, session, "")
	if err != nil {
		logger.Ctx(ctx).Debug("chat_svc.ListPeerSessions: session directory unavailable",
			zap.Int64("sessionId", session.ID), zap.Error(err))
		return ""
	}
	return dir
}
