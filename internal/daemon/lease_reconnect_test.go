package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 断线时手上有租约，When 中继重连，Then 读第一帧之前 server 租约就已经丢掉（断线期间的
// 吊销通知收不到），下一次要用时重新申请；桌面端附带的租约照用。
func TestDaemon_WhenTheRelayReconnects_ThenServerLeasesAreDroppedBeforeAnythingIsServed(t *testing.T) {
	r := newVersionRig(t)
	get := func(key string) string {
		lease, err := r.daemon.leases.Get(context.Background(), key, syncwire.LeasePurposeTurn)
		assert.NoError(t, err)
		return lease.APIKey
	}
	// 监听器按登记顺序、在读循环开始之前同步跑：一个排在 daemon 的前面，一个排在后面。后面
	// 那个拿到的就是第一个请求会拿到的；两个拿到同一份，就是 daemon 没有当场丢掉。
	before, served := make(chan string, 4), make(chan string, 4)
	r.daemon.hub.AddLifecycleListener(func() { before <- get(accountKey) }, nil)
	drop := r.startRelay()
	r.daemon.hub.AddLifecycleListener(func() { served <- get(accountKey) }, nil)
	<-before
	<-served // 登记时对着现有连接先叫一次
	r.daemon.leases.Attach("run-1", []leases.Lease{{
		ProviderKey: "pk-attached", APIKey: "desk-key", ExpiresAt: time.Now().Add(time.Hour), AttachedBy: "desk-a",
	}})

	defer r.settleReport(r.reports())
	drop()

	held := <-before
	require.NotEmpty(t, held)
	assert.NotEqual(t, held, <-served)
	assert.Equal(t, "desk-key", get("pk-attached"))
}
