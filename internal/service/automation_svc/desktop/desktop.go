// Package desktop 把自动化服务的端口接到桌面端的真实实现：本机与账号的设备身份、定义变化的
// 同步通知、按派发规则开新会话并起一轮，以及重启之后继续跟随上次留下的会话。
//
// 端口本身（DeviceIdentity / ChangeNotifier / SessionStarter / SessionWatcher）由
// automation_svc 声明；这里只负责把它们接到 server_state / server_svc / chat_svc / 仓储单例上，
// 单测替换下面那几个函数变量就能在不起库、不起子进程的前提下验证映射。
package desktop

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

// loadSession 读会话行（已删除的会话由调用方按「不存在」处理）。
var loadSession = func(ctx context.Context, sessionID int64) (*chat_entity.Session, error) {
	return chat_repo.Session().Find(ctx, sessionID)
}
