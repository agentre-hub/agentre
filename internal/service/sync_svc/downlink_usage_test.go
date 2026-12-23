package sync_svc

import (
	"context"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/service/usage_svc"

	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
)

// 用量更新通知只让界面重读账号用量：它不该触发同步下行。
func TestConsumeAccountSignals_GivenUsageUpdated_ThenTellsTheUIWithoutPulling(t *testing.T) {
	h := newHarness(t, true)
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	notified := make(chan struct{}, 1)
	usage_svc.SetAccountUsageChangedEmitter(func() { notified <- struct{}{} })
	t.Cleanup(func() { usage_svc.SetAccountUsageChangedEmitter(nil) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.consume(ctx, signals)
	}()
	t.Cleanup(func() { cancel(); close(signals); <-done })

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelUsageUpdated}, "用量通知没有被消费")
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("用量通知没有转给界面")
	}
	expectNoPull(t, tr.pulls, "用量通知不该触发同步下行")
}
