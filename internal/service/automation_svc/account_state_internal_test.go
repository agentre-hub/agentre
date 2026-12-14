package automation_svc

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 拉取刚判定「没有更多工作」的同一刻，另一个请求到达 When 收尾 Then 两者在同一个
// 临界区里处理：要么这次立刻再跑一遍，要么清空闲之后由那个请求自己跑；不会两个都消失。
func TestFinishInboxPass_GivenRequestArrivedAtTheEnd_ThenItIsNotLost(t *testing.T) {
	s := &automationSvc{}
	s.inboxBusy = true
	s.inboxAgain = true

	assert.True(t, s.finishInboxPass(nil, context.Background()), "有排队的请求就要再跑一遍")
	assert.True(t, s.inboxBusy, "再跑期间仍算占用")
	assert.False(t, s.inboxAgain)

	assert.False(t, s.finishInboxPass(nil, context.Background()))
	assert.False(t, s.inboxBusy, "没有更多工作时才清空闲")

	// 出错的收尾不能吞掉排队的请求，也不能为了它立刻紧循环；下一次调用接手。
	s.inboxBusy = true
	s.inboxAgain = true
	assert.False(t, s.finishInboxPass(errors.New("db busy"), context.Background()))
	assert.False(t, s.inboxBusy)
	assert.True(t, s.inboxAgain, "排队的请求留着，由下一次同步节奏 / 推送接手")
}

// Given 上报刚判定结束时又来了请求 When 收尾 Then 同样在同一个临界区里决定再跑一遍。
func TestFinishReportPass_GivenRequestArrivedAtTheEnd_ThenItIsNotLost(t *testing.T) {
	s := &automationSvc{}
	s.reportBusy = true
	s.reportAgain = true

	assert.True(t, s.finishReportPass(nil, context.Background()))
	assert.True(t, s.reportBusy)
	assert.False(t, s.reportAgain)
	assert.False(t, s.finishReportPass(nil, context.Background()))
	assert.False(t, s.reportBusy)
}

// countingInbox 只记认领次数，用来证明调度器自己的 tick 不再拉收件箱。
type countingInbox struct {
	mu     sync.Mutex
	claims int
}

func (c *countingInbox) Claim(context.Context, int) (*syncwire.AutomationInboxClaim, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claims++
	return &syncwire.AutomationInboxClaim{}, nil
}
func (c *countingInbox) Ack(context.Context, []string) error { return nil }

// Given 调度器在跑 When 调度器自己的 tick 到了 Then 只推进定时；收件箱与上报只由同步节奏、
// 连接 / 登录、推送与改动后的防抖驱动，不在 15 秒 tick 上重复拉。
func TestSchedulerTick_GivenAccountPorts_ThenDoesNotPullTheInbox(t *testing.T) {
	inbox := &countingInbox{}
	s := &automationSvc{inbox: inbox, identity: nil}
	s.sched.runCtx = context.Background()

	s.schedulerTick(context.Background())

	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	assert.Zero(t, inbox.claims)
}
