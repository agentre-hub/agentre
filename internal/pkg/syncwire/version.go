package syncwire

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// VersionMismatchUserError 把同步契约版本不一致翻成带业务码的本地化文案（两端版本 +
// 「两端需要使用同一版本」）；其它错误原样返回：够不着 server 仍然是够不着，不是版本问题。
func VersionMismatchUserError(ctx context.Context, err error) error {
	var mismatch *syncwire.VersionMismatchError
	if !errors.As(err, &mismatch) {
		return err
	}
	if mismatch.ServerVersion == "" {
		return i18n.NewError(ctx, code.ServerSyncVersionMissing, syncwire.ContractVersion)
	}
	return i18n.NewError(ctx, code.ServerSyncVersionMismatch, mismatch.ServerVersion, syncwire.ContractVersion)
}
