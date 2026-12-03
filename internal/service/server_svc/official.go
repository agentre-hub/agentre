package server_svc

import (
	"context"
	"net/url"
	"os"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"golang.org/x/net/idna"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/ctlclient"
)

// refuseOfficialInTestEnv 在 AGENTRE_ENV=test（验证台、测试实例）时拒绝官方 server：登录框
// 默认就是它，点错一步就会把测试实例登进正式账号。要在发出任何请求、动任何状态之前调用；
// 其它环境恒为 nil。
func refuseOfficialInTestEnv(ctx context.Context, serverURL string) error {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTRE_ENV")), "test") {
		return nil
	}
	if host := dialedHost(serverURL); host == "" || host != dialedHost(ctlclient.DefaultServerURL) {
		return nil
	}
	logger.Ctx(ctx).Warn("server_svc.refuseOfficialInTestEnv: refused, a test instance can't sign in to the official server")
	return i18n.NewError(ctx, code.ServerOfficialInTestEnv)
}

// dialedHost 是 net/http 最后会去连的主机名。只比字符串挡不住：大小写、末尾的点、端口与
// 账号不影响连到哪台；非 ASCII 的写法（全角字母、中文句号、看不见的软连字符）net/http 会先
// 按 idna.Lookup 换成 ASCII 再连（换不了就连不出去）。没写协议的也按 https 认。读不出主机名
// 时返回空串。
func dialedHost(address string) string {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "https://" + strings.TrimPrefix(address, "//")
	}
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	host, err := idna.Lookup.ToASCII(u.Hostname()) // 同时转成小写
	if err != nil {
		return ""
	}
	return strings.TrimRight(host, ".")
}
