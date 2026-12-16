package sync_svc

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
)

// 本文件守的是账号通道上的收件箱提醒：server 告诉「这些执行设备上有自动化触发事件
// 待拉取」时，点名本机的那一帧要立刻叫醒旁听者，点名别的设备 / 空列表的帧什么都不做。
// 漏帧无害（同步节奏上还有兜底拉取），因此它既不能触发同步下行，也不能挡住后面的信号。

const (
	inboxSelfFingerprint  = "sha256:self"
	inboxOtherFingerprint = "sha256:other"
)

// Given 收件箱提醒点名本机 When 信号到达 Then 旁听者被叫醒一次，且不触发同步下行
// （提醒只是「去拉收件箱」，不是同步版本推进）。
func TestConsumeAccountSignals_GivenInboxSignalForThisDevice_ThenNotifiesWithoutPulling(t *testing.T) {
	h := newHarness(t, true)
	h.row.DeviceFingerprint = inboxSelfFingerprint
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	notified := make(chan struct{}, 2)
	h.svc.OnAutomationInbox(func(context.Context) { notified <- struct{}{} })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.consume(ctx, signals)
	}()
	t.Cleanup(func() { cancel(); close(signals); <-done })

	sendFrame(t, signals, localsync.AccountChannelFrame{
		Type:               localsync.AccountChannelAutomationInbox,
		DeviceFingerprints: []string{inboxOtherFingerprint, inboxSelfFingerprint},
	}, "点名本机的收件箱提醒没有叫醒旁听者")
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("点名本机的收件箱提醒没有叫醒旁听者")
	}
	expectNoPull(t, tr.pulls, "收件箱提醒只拉收件箱，不触发同步下行")
}

// Given 收件箱提醒点名别的设备或列表为空 When 信号到达 Then 本机什么都不做，而通道
// 照常可用（随后的 sync_version 仍然拉一次）。
func TestConsumeAccountSignals_GivenInboxSignalForOtherDevicesOrEmpty_ThenIgnored(t *testing.T) {
	h := newHarness(t, true)
	h.row.DeviceFingerprint = inboxSelfFingerprint
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	notified := make(chan struct{}, 2)
	h.svc.OnAutomationInbox(func(context.Context) { notified <- struct{}{} })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.consume(ctx, signals)
	}()
	t.Cleanup(func() { cancel(); close(signals); <-done })

	sendFrame(t, signals, localsync.AccountChannelFrame{
		Type:               localsync.AccountChannelAutomationInbox,
		DeviceFingerprints: []string{inboxOtherFingerprint},
	}, "点名别的设备的收件箱提醒不该叫醒本机")
	sendFrame(t, signals, localsync.AccountChannelFrame{
		Type: localsync.AccountChannelAutomationInbox,
	}, "空列表的收件箱提醒不该叫醒任何设备")
	select {
	case <-notified:
		t.Fatal("不是点名本机的收件箱提醒不该叫醒旁听者")
	case <-time.After(100 * time.Millisecond):
	}

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelSyncVersion, Version: 9},
		"两帧提醒之后通道仍然可用")
	awaitPull(t, tr.pulls, "两帧提醒之后通道仍然可用")
}

// Given 收件箱旁听者 panic When 提醒到达 Then 信号流不被打断：panic 只记日志，
// 紧随其后的同步信号照常生效（一条旁听者的错误不该让实时下行整个消失）。
func TestConsumeAccountSignals_GivenInboxObserverPanics_ThenTheSignalLoopSurvives(t *testing.T) {
	h := newHarness(t, true)
	h.row.DeviceFingerprint = inboxSelfFingerprint
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	notified := make(chan struct{}, 1)
	var calls atomic.Int32
	h.svc.OnAutomationInbox(func(context.Context) {
		calls.Add(1)
		notified <- struct{}{}
		panic("observer exploded")
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.consume(ctx, signals)
	}()
	t.Cleanup(func() { cancel(); close(signals); <-done })

	sendFrame(t, signals, localsync.AccountChannelFrame{
		Type:               localsync.AccountChannelAutomationInbox,
		DeviceFingerprints: []string{inboxSelfFingerprint},
	}, "收件箱提醒没有到达旁听者")
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("收件箱提醒没有到达旁听者")
	}
	assert.Equal(t, int32(1), calls.Load(), "旁听者应当只收到一次提醒（panic 不重启它）")

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelSyncVersion, Version: 1},
		"旁听者的 panic 打断了信号流")
	awaitPull(t, tr.pulls, "旁听者的 panic 打断了信号流")
}
