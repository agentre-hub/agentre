package server_svc

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
)

type logoutHookEntry struct {
	id uint64
	fn func(context.Context)
}

type loginHookEntry struct {
	id uint64
	fn func(context.Context, string)
}

var (
	logoutHooksMu  sync.RWMutex
	logoutHookSeq  uint64
	logoutHookList []logoutHookEntry

	loginHooksMu  sync.RWMutex
	loginHookSeq  uint64
	loginHookList []loginHookEntry
)

// AccountKey 构造稳定的账号身份标识，用于在重新登录时区分同一账号与切换账号。
func AccountKey(serverURL string, userID int64) string {
	if userID <= 0 {
		return ""
	}
	return fmt.Sprintf("%s#%d", strings.TrimRight(strings.TrimSpace(serverURL), "/"), userID)
}

// RegisterLogoutHook 注册用户显式登出时的本机清理回调（例如清理同步插件的本机密钥）。
// 凭据过期或中断登出恢复（clearLogin）不会触发该钩子，以免误删同账号稍后重新登录仍需使用的密钥。
// 返回注销函数，便于单测清理；server_svc 不反向依赖任何业务域服务。
func RegisterLogoutHook(fn func(context.Context)) func() {
	if fn == nil {
		return func() {}
	}
	logoutHooksMu.Lock()
	logoutHookSeq++
	id := logoutHookSeq
	logoutHookList = append(logoutHookList, logoutHookEntry{id: id, fn: fn})
	logoutHooksMu.Unlock()

	return func() {
		logoutHooksMu.Lock()
		defer logoutHooksMu.Unlock()
		for i, entry := range logoutHookList {
			if entry.id == id {
				logoutHookList = append(logoutHookList[:i], logoutHookList[i+1:]...)
				return
			}
		}
	}
}

func runLogoutHooks(ctx context.Context) {
	logoutHooksMu.RLock()
	hooks := make([]func(context.Context), len(logoutHookList))
	for i, entry := range logoutHookList {
		hooks[i] = entry.fn
	}
	logoutHooksMu.RUnlock()
	for _, fn := range hooks {
		fn(ctx)
	}
}

// RegisterLoginHook 注册登录完成（确定账号 ID）后、发出 logged_in 触发同步之前执行的钩子。
// 业务域可据此在切到另一个账号时先清理旧账号残留密钥，再应用新账号同步数据。
func RegisterLoginHook(fn func(context.Context, string)) func() {
	if fn == nil {
		return func() {}
	}
	loginHooksMu.Lock()
	loginHookSeq++
	id := loginHookSeq
	loginHookList = append(loginHookList, loginHookEntry{id: id, fn: fn})
	loginHooksMu.Unlock()

	return func() {
		loginHooksMu.Lock()
		defer loginHooksMu.Unlock()
		for i, entry := range loginHookList {
			if entry.id == id {
				loginHookList = append(loginHookList[:i], loginHookList[i+1:]...)
				return
			}
		}
	}
}

func runLoginHooks(ctx context.Context, accountID string) {
	if accountID == "" {
		return
	}
	loginHooksMu.RLock()
	hooks := make([]func(context.Context, string), len(loginHookList))
	for i, entry := range loginHookList {
		hooks[i] = entry.fn
	}
	loginHooksMu.RUnlock()
	for _, fn := range hooks {
		fn(ctx, accountID)
	}
}

// Logout best-effort revokes server-side, then unconditionally clears local state.
// The local clear runs even if the remote call fails — a user clicking "disconnect"
// should always end up disconnected from their machine's perspective.
func (s *service) Logout(ctx context.Context) error {
	// 桌面代签的 agrctl 子设备先收回（用它自己的 token），再吊销桌面自己。
	s.revokeDelegatedAgrctl(ctx)

	// best-effort revoke (server-side)
	_, _ = s.getClient().do(ctx, http.MethodPost, "/v1/oauth/token/revoke",
		map[string]int64{}, nil)

	// always wipe local state
	_ = keychain.Default().Delete(keychainAccountName)
	runLogoutHooks(ctx)
	if err := server_state_repo.ServerState().ClearLoginFields(ctx); err != nil {
		return err
	}
	s.dropConnection()
	// 常驻中继连接只在登录态成立（规格「常驻与空闲宽限的冲突要裁决」）：不收掉它，
	// 它会带着一个空凭据按退避一直重拨下去。下一次登录时 ensureRelay 重新懒建。
	s.dropRelay()
	s.emit(map[string]any{"kind": "logged_out", "reason": "user"})
	return nil
}
