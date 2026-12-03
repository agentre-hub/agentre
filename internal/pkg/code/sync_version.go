package code

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// RemoteSyncVersionError 把远端 agentred 报的「与账号 server 的同步版本不一致」
// （rpcerror.CodeSyncVersionMismatch）翻成带两端版本的业务错误，一轮对话与测试连接共用。
// 不是这个错误时返回 nil，由调用方按原来的方式处理。
func RemoteSyncVersionError(ctx context.Context, err error) error {
	server, agentred, ok := rpcerror.SyncVersions(err)
	switch {
	case !ok:
		return nil
	case server == "":
		return i18n.NewError(ctx, ChatRemoteSyncVersionMissing, agentred)
	default:
		return i18n.NewError(ctx, ChatRemoteSyncVersionMismatch, server, agentred)
	}
}
