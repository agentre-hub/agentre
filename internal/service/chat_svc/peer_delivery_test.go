package chat_svc_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// peerInbox 是 chat_svc 给入站对端的那一面。
type peerInbox interface {
	EnqueuePeerSession(ctx context.Context, params wire.SteerParams, source chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error)
}

func storedPNG(t *testing.T, data []byte) blocks.StoredBlock {
	t.Helper()
	stored, err := blocks.Encode(blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: data}})
	require.NoError(t, err)
	return stored
}

// Given 另一台设备往这条正在跑的会话发来带图片、点名方式的消息，再有第三台设备改它的方式，
// When 消息排队、改方式、随后作为下一轮发出，
// Then 回执与本机发的同一套，图片送到引擎，转录里的来源仍是发消息的那台。
func TestEnqueuePeerSession_FollowsTheSameDeliveryRules(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	const conversation = "018f4c1a-0000-7000-8000-000000000100"
	rig.session.EXPECT().FindByConversationID(gomock.Any(), conversation).
		Return(&chat_entity.Session{ID: 100, ConversationID: conversation, AgentID: 7, Status: 1}, nil).AnyTimes()
	inbox := rig.svc.(peerInbox)
	phone := chat_svc.PeerSessionSource{Device: "sha256:phone", Name: "iPhone"}
	web := chat_svc.PeerSessionSource{Device: "sha256:web", Name: "Chrome"}

	got, err := inbox.EnqueuePeerSession(rig.ctx, wire.SteerParams{
		ConversationID: conversation, QueuedID: "peer-local", Text: "看这张", Mode: insertMode,
		UserBlocks: []blocks.StoredBlock{{Type: "text", Data: []byte(`{"text":"看这张"}`)}, storedPNG(t, pngPixel)},
	}, phone)
	require.NoError(t, err)
	assert.Equal(t, afterMode, got.Mode, "当前轮收不了图片：改成完成后发送，照实告诉对端")
	assert.Equal(t, agentruntime.SteerAfterTurn, got.State)
	assert.True(t, got.Cancellable && got.CanSendNow)

	changed, err := inbox.EnqueuePeerSession(rig.ctx, wire.SteerParams{
		ConversationID: conversation, QueuedID: got.QueuedID, Mode: nowMode, ChangeMode: true,
	}, web)
	require.NoError(t, err)
	assert.Equal(t, []any{got.QueuedID, nowMode, agentruntime.SteerWaitingStep}, []any{changed.QueuedID, changed.Mode, changed.State})

	later, err := inbox.EnqueuePeerSession(rig.ctx, wire.SteerParams{ConversationID: conversation, Text: "不急", Mode: afterMode}, web)
	require.NoError(t, err)
	assert.Equal(t, afterMode, later.Mode, "点名的方式照办，不落回默认的插入")
	_, err = rig.svc.CancelQueued(rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100, QueuedID: later.QueuedID})
	require.NoError(t, err)

	_, err = inbox.EnqueuePeerSession(rig.ctx, wire.SteerParams{ConversationID: conversation, QueuedID: "gone", Mode: nowMode, ChangeMode: true}, web)
	assert.Equal(t, code.ChatCancelNotFound, httpErrCode(t, err))
	_, err = inbox.EnqueuePeerSession(rig.ctx, wire.SteerParams{
		ConversationID: conversation, Text: "太大", UserBlocks: []blocks.StoredBlock{storedPNG(t, bytes.Repeat([]byte{1}, int(wirelimits.MaxAttachmentBytes)+1))},
	}, web)
	require.Error(t, err, "超出附件预算整条拒绝，不截断")

	runner.finish <- turnEnd{}
	runner.waitTurn(t)
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	reqs := runner.requests()
	require.Len(t, reqs, 2, "被拒的没有排进去")
	assert.Equal(t, "看这张", reqs[1].UserText)
	assert.Equal(t, [][]byte{pngPixel}, inlineImages(reqs[1].UserBlocks))
	rig.mu.Lock()
	defer rig.mu.Unlock()
	row := rig.created[2]
	assert.Equal(t, "user", row.Role)
	assert.Contains(t, row.BlocksJSON, `"sourceDevice":"sha256:phone"`)
	assert.NotContains(t, row.BlocksJSON, "sha256:web")
}
