package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
)

type caughtUpAccountSync struct {
	sync_svc.SyncSvc
	listeners []func(context.Context, int64)
}

func (o *caughtUpAccountSync) OnAccountCaughtUp(fn func(context.Context, int64)) {
	o.listeners = append(o.listeners, fn)
}

type joiningPluginSvc struct {
	plugin_svc.PluginSvc
	accounts []int64
}

func (s *joiningPluginSvc) OnAccountCaughtUp(_ context.Context, accountID int64) {
	s.accounts = append(s.accounts, accountID)
}

// Given 同步引擎先于插件服务装配，When 账号的数据全部取回，Then 当时在场的插件服务收到账号；
// 插件服务还不在时什么都不做。
func TestInitPluginAccount_TellsTheCurrentPluginServiceTheAccountIsRead(t *testing.T) {
	prev := plugin_svc.Plugin()
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })
	plugin_svc.RegisterPlugin(nil)
	syncSvc := &caughtUpAccountSync{}

	initPluginAccount(syncSvc)

	require.Len(t, syncSvc.listeners, 1)
	syncSvc.listeners[0](context.Background(), 7)

	plugins := &joiningPluginSvc{}
	plugin_svc.RegisterPlugin(plugins)
	syncSvc.listeners[0](context.Background(), 7)
	assert.Equal(t, []int64{7}, plugins.accounts)
}
