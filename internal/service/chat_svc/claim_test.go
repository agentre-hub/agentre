package chat_svc_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// stopTurn 停下在跑的这一轮，让测试不留后台工作。
func (rig *leftoverRig) stopTurn(t *testing.T, resp *chat_svc.SendResponse) {
	t.Helper()
	_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
}

// 调用方给的消息编号与领取（规格 2026-12-24-shared-message-queue 决策 2、5）。

func (rig *leftoverRig) enqueue(t *testing.T, id, text string, images ...chat_svc.SendImage) {
	t.Helper()
	got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, QueuedID: id, Text: text, Images: images})
	require.NoError(t, err)
	require.Equal(t, id, got.QueuedID)
}

func (rig *leftoverRig) claim(t *testing.T, claimID string, scope chat_svc.ClaimScope, ids ...string) []chat_svc.ClaimedMessage {
	t.Helper()
	got, err := rig.svc.ClaimQueuedMessages(rig.ctx, &chat_svc.ClaimQueuedMessagesRequest{
		SessionID: 100, ClaimID: claimID, Scope: scope, IDs: ids,
	})
	require.NoError(t, err)
	return got.Messages
}

func claimedTexts(msgs []chat_svc.ClaimedMessage) []string {
	texts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		texts = append(texts, m.Text)
	}
	return texts
}

func (rig *leftoverRig) requireIDUsed(t *testing.T, id string) {
	t.Helper()
	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, QueuedID: id, Text: "again"})
	require.Error(t, err)
	assert.Equal(t, code.ChatQueuedIDExists, httpErrCode(t, err))
}

// Given 发送方给了编号，Then 照用；排着、领走之后、未发送时再用同一个编号都被拒，引擎收不到第二条；
// 只有空格或过长的编号不合法。
func TestEnqueue_KeepsTheCallersIDAndRefusesAUsedOne(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)

	rig.enqueue(t, "mine-1", "一")
	assert.Equal(t, []string{"mine-1"}, entryIDs(rig.queue(t).Queued))
	rig.requireIDUsed(t, "mine-1")

	for _, bad := range []string{"  ", strings.Repeat("x", 129)} {
		_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, QueuedID: bad, Text: "x"})
		require.Error(t, err)
		assert.Equal(t, code.InvalidParameter, httpErrCode(t, err))
	}

	require.Len(t, rig.claim(t, "c1", chat_svc.ClaimQueued, "mine-1"), 1)
	rig.requireIDUsed(t, "mine-1")

	rig.enqueue(t, "mine-2", "二")
	_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	rig.requireIDUsed(t, "mine-2")
}

// Given 对端插话带着它自己的编号，Then 照用。
func TestEnqueuePeerSession_KeepsThePeersID(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)

	id := rig.steerFromPeer(t, chat_svc.PeerSessionSource{Device: "sha256:phone"}, wire.SteerParams{QueuedID: "phone-1", Text: "三"})

	assert.Equal(t, "phone-1", id)
	assert.Equal(t, []string{"phone-1"}, entryIDs(rig.queue(t).Queued))
	rig.stopTurn(t, resp)
}

// Given 排着三条，When 撤回其中一条，Then 拿到全文与原图、它不再送达；另一处同时撤同一条什么也拿不到；
// 同一领取号重试拿到同一份；清空按收下的先后交回其余的。
func TestClaimQueued_WithdrawsOnceAndNeverDelivers(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	rig.enqueue(t, "a", "甲", pngImage())
	rig.enqueue(t, "b", "乙")
	rig.enqueue(t, "c", "丙")

	first := rig.claim(t, "claim-1", chat_svc.ClaimQueued, "a")
	assert.Equal(t, []chat_svc.ClaimedMessage{{ID: "a", Text: "甲", Images: []chat_svc.SendImage{pngImage()}}}, first)
	assert.Equal(t, []string{"b", "c"}, entryIDs(rig.queue(t).Queued))
	assert.Empty(t, rig.claim(t, "claim-2", chat_svc.ClaimQueued, "a"), "后到的什么也不放")
	assert.Equal(t, first, rig.claim(t, "claim-1", chat_svc.ClaimQueued, "a"))

	assert.Equal(t, []string{"乙", "丙"}, claimedTexts(rig.claim(t, "claim-3", chat_svc.ClaimQueued)))
	assert.Empty(t, rig.queue(t).Queued)
	assert.Empty(t, rig.claim(t, "claim-4", chat_svc.ClaimQueued))

	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Len(t, runner.requests(), 1, "领走的不会再送达")
}

func TestClaimQueued_ConcurrentClaimsGiveEachMessageToOne(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	rig.enqueue(t, "a", "甲")
	rig.enqueue(t, "b", "乙")

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		got []string
	)
	for _, claim := range []string{"x", "y", "z"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := rig.svc.ClaimQueuedMessages(rig.ctx, &chat_svc.ClaimQueuedMessagesRequest{
				SessionID: 100, ClaimID: claim, Scope: chat_svc.ClaimQueued, IDs: []string{"a", "b"},
			})
			assert.NoError(t, err)
			if res != nil {
				mu.Lock()
				got = append(got, claimedTexts(res.Messages)...)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	assert.ElementsMatch(t, []string{"甲", "乙"}, got)
	rig.stopTurn(t, resp)
}

// Given 引擎已经读走了一条，When 撤回它，Then 报「已被取走」；和另一条一起撤时交回撤得掉的那条。
func TestClaimQueued_WhatTheEngineAlreadyReadStays(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	rig.enqueue(t, "read", "读走的")
	runner.DrainPending(rig.ctx, 100)
	rig.enqueue(t, "waiting", "还在的")

	_, err := rig.svc.ClaimQueuedMessages(rig.ctx, &chat_svc.ClaimQueuedMessagesRequest{
		SessionID: 100, ClaimID: "c1", Scope: chat_svc.ClaimQueued, IDs: []string{"read"},
	})
	require.Error(t, err)
	assert.Equal(t, code.ChatCancelNotFound, httpErrCode(t, err))

	assert.Equal(t, []string{"还在的"}, claimedTexts(rig.claim(t, "c2", chat_svc.ClaimQueued, "read", "waiting")))
	assert.Equal(t, []string{"read"}, entryIDs(rig.queue(t).Queued))
	rig.stopTurn(t, resp)
}

// Given 停止后两条未发送，When 丢弃一条、恢复其余，Then 丢弃不交回内容，恢复交回全文与原图，
// 之后另一处什么也拿不到，引擎从没收到它们。
func TestClaimUndelivered_DiscardsAndRestores(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	rig.enqueue(t, "a", "甲")
	rig.enqueue(t, "b", "乙", pngImage())
	_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	require.Equal(t, []string{"a", "b"}, entryIDs(rig.queue(t).Undelivered))

	assert.Empty(t, rig.claim(t, "q", chat_svc.ClaimQueued), "未发送的不能当排着的撤")
	res, err := rig.svc.ClaimQueuedMessages(rig.ctx, &chat_svc.ClaimQueuedMessagesRequest{
		SessionID: 100, ClaimID: "d", Scope: chat_svc.ClaimUndelivered, IDs: []string{"a"}, Discard: true,
	})
	require.NoError(t, err)
	assert.Empty(t, res.Messages)
	assert.Equal(t, []string{"b"}, entryIDs(rig.queue(t).Undelivered))

	want := []chat_svc.ClaimedMessage{{ID: "b", Text: "乙", Images: []chat_svc.SendImage{pngImage()}}}
	assert.Equal(t, want, rig.claim(t, "r", chat_svc.ClaimUndelivered))
	assert.Empty(t, rig.claim(t, "s", chat_svc.ClaimUndelivered))
	assert.Equal(t, want, rig.claim(t, "r", chat_svc.ClaimUndelivered))
	assert.Empty(t, rig.queue(t).Undelivered)
}

func TestClaimQueuedMessages_InvalidParameters(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	for name, req := range map[string]*chat_svc.ClaimQueuedMessagesRequest{
		"没有会话":  {ClaimID: "c", Scope: chat_svc.ClaimQueued},
		"没有领取号": {SessionID: 100, Scope: chat_svc.ClaimQueued},
		"没有范围":  {SessionID: 100, ClaimID: "c"},
	} {
		_, err := rig.svc.ClaimQueuedMessages(rig.ctx, req)
		require.Error(t, err, name)
		assert.Equal(t, code.InvalidParameter, httpErrCode(t, err), name)
	}
	rig.stopTurn(t, resp)
}
