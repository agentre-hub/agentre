package chat_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/svcerr"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

// chatErrors 是本包的错误报告口。CallerSkip=1 抵消下面那层薄 wrapper,
// 让日志的 caller 字段仍然指向真正的业务调用点。
var chatErrors = svcerr.Reporter{LogMessage: "chat_svc: operation failed", CallerSkip: 1}

// operationFailedWithCause 把通用的 OperationFailed 与真实 cause 绑在一起:
// cause 既进日志(供事后排查),也随 Error() 透到前端(供当场排查)。
// fields 用于带上调用点独有的排查字段(sessionId / agentId / …),让调用点无需自己再记一行。
func operationFailedWithCause(ctx context.Context, cause error, fields ...zap.Field) error {
	return chatErrors.OperationFailedWithCause(ctx, cause, fields...)
}

// sessionPinFailed 是「会话没有保存成功，请重新发送」。cause 只进日志：它可能带数据库错误或
// 本机路径，不随错误文本给用户看（与 operationFailedWithCause 的区别）。
func sessionPinFailed(ctx context.Context, cause error, fields ...zap.Field) error {
	logger.Ctx(ctx).WithOptions(zap.AddCallerSkip(1)).
		Error("chat_svc: session pin failed", append(fields, zap.Error(cause))...)
	return i18n.NewError(ctx, code.ChatSessionPinFailed)
}

// sessionPinConflict 是「会话已经钉在别处」：与 sessionPinFailed 同一个可重试的错误，但库里的
// 会话是完好的（例如并发的另一个第一轮先钉住了），记 Warn。
func sessionPinConflict(ctx context.Context, stored chat_repo.SessionPin, fields ...zap.Field) error {
	logger.Ctx(ctx).Warn("chat_svc.pinTurn: session is already pinned elsewhere, turn refused", append(fields,
		zap.Int64("storedEngineProfileId", stored.EngineProfileID),
		zap.String("storedDeviceFingerprint", string(stored.ExecDeviceFingerprint)))...)
	return i18n.NewError(ctx, code.ChatSessionPinFailed)
}
