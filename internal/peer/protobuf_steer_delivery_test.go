package peer

import (
	"context"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// Given 对端给这台桌面端正在跑的会话发一条带图的「中断」消息，When 入队成功，Then 方式与图片
// 原样到达会话层，来源是连接上认证过的身份，应答是完整回执。
func TestOutboundSteer_CarriesModeImagesAndReturnsTheReceipt(t *testing.T) {
	var got remotewire.SteerParams
	var source chat_svc.PeerSessionSource
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		SteerSession: func(_ context.Context, p remotewire.SteerParams, src chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			got, source = p, src
			return &chat_svc.EnqueueResponse{
				SessionID: 7, Queued: true, QueuedID: "desktop-42", Mode: agentruntime.DeliverAfterTurn,
				State: agentruntime.SteerSent, Cancellable: true, CanSendNow: true,
			}, nil
		},
	})
	image, err := blocks.Encode(blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2, 3}}})
	require.NoError(t, err)

	receipt, err := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer").Steer(ctx, remotewire.SteerParams{
		ConversationID: convID(7), Text: "看这张", Mode: agentruntime.DeliverNow, UserBlocks: []blocks.StoredBlock{image},
	})

	require.NoError(t, err)
	assert.Equal(t, remotewire.SteerResult{
		QueuedID: "desktop-42", Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerSent,
		Cancellable: true, CanSendNow: true,
	}, receipt, "实际用的方式与要求的不同时，按实际的回")
	assert.Equal(t, agentruntime.DeliverNow, got.Mode)
	assert.Equal(t, "看这张", got.Text)
	require.Len(t, got.UserBlocks, 1)
	assert.JSONEq(t, string(image.Data), string(got.UserBlocks[0].Data))
	assert.Equal(t, devicefp.Initiator("sha256:caller"), source.Device)
}

// Given 一条排着的消息，When 对端改它的送达方式，Then 走同一条方法，会话层收到的是改动而不是新消息。
func TestOutboundSteer_ChangesTheModeOfAQueuedMessage(t *testing.T) {
	var got remotewire.SteerParams
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		SteerSession: func(_ context.Context, p remotewire.SteerParams, _ chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			got = p
			return &chat_svc.EnqueueResponse{Queued: true, QueuedID: p.QueuedID, Mode: p.Mode, State: agentruntime.SteerAfterTurn, Cancellable: true}, nil
		},
	})

	receipt, err := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer").Steer(ctx, remotewire.SteerParams{
		ConversationID: convID(7), QueuedID: "desktop-42", Mode: agentruntime.DeliverAfterTurn, ChangeMode: true,
	})

	require.NoError(t, err)
	assert.True(t, got.ChangeMode)
	assert.Equal(t, "desktop-42", got.QueuedID)
	assert.Equal(t, remotewire.SteerResult{
		QueuedID: "desktop-42", Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
	}, receipt)
}

// 对端据此分辨「轮次已经结束，改走新的一轮」「已被 AI 读走」与「引擎不支持」；折成内部错误就只剩一句话。
func TestSteerErrors_KeepTheirIdentityAcrossThePeerConnection(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		want error
	}{
		{"轮次已结束", code.ChatSteerNoActive, agentruntime.ErrNoActiveTurn},
		{"已被读走", code.ChatCancelNotFound, agentruntime.ErrSteerNotFound},
		{"不支持这种方式", code.ChatSteerUnsupported, agentruntime.ErrUnsupported},
		{"不支持撤回", code.ChatCancelUnsupported, agentruntime.ErrUnsupported},
		{"引擎不收图片", code.EngineProfileTypeUnsupported, agentruntime.ErrUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := i18n.NewError(context.Background(), tc.code)
			client, ctx := peerControlClient(t, ProtobufInboundDeps{
				SteerSession: func(context.Context, remotewire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
					return nil, host
				},
				CancelSteerSession: func(context.Context, remotewire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) {
					return nil, host
				},
			})

			_, err := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer").Steer(ctx, remotewire.SteerParams{ConversationID: convID(7), Text: "x"})
			require.ErrorIs(t, err, tc.want)
			assert.Contains(t, err.Error(), host.Error(), "宿主那一句说明要留着给人看")

			_, err = wirecall.RuntimeCancelSteer(ctx, &outboundProtoClient{conn: client}, &agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(7)})
			require.ErrorIs(t, remotewire.FromRPCError(err), tc.want)
		})
	}
}

// Given 会话跑在这台桌面端上，When 控制台带着会话问能力，Then 答的是这条会话的送达能力；
// 不带会话时答这个后端通常的情况。
func TestProductionCapabilities_AnswerTheDeliveryProfileOfOneSession(t *testing.T) {
	usual := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert}, Receipts: true}
	session := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn}}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &deliveryRuntime{usual: usual}))
	previous := chat_svc.Chat()
	chat_svc.RegisterChat(&deliveryChat{peerChat: chat_svc.NewChat(chat_svc.NoopEmitter{}).(peerChat), profile: session})
	t.Cleanup(func() { chat_svc.RegisterChat(previous) })
	deps := productionProtobufInboundDeps(newDevicePortForward())

	general, err := deps.Capabilities(context.Background(), remotewire.CapabilitiesParams{BackendType: string(engine_profile_entity.TypeClaudeCode)})
	require.NoError(t, err)
	assert.Equal(t, usual, general.Delivery)

	scoped, err := deps.Capabilities(context.Background(), remotewire.CapabilitiesParams{
		BackendType: string(engine_profile_entity.TypeClaudeCode), ConversationID: convID(7),
	})
	require.NoError(t, err)
	assert.Equal(t, session, scoped.Delivery)
}

type deliveryRuntime struct {
	agentruntime.Runtime
	usual agentruntime.DeliveryProfile
}

func (r *deliveryRuntime) Capabilities() capability.Capabilities { return capability.Capabilities{} }
func (r *deliveryRuntime) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return r.usual
}

type peerChat interface {
	chat_svc.ChatSvc
	inboundSessionAdapter
}

type deliveryChat struct {
	peerChat
	profile agentruntime.DeliveryProfile
}

func (c *deliveryChat) PeerSessionDelivery(context.Context, string, engine_profile_entity.BackendType) (agentruntime.DeliveryProfile, error) {
	return c.profile, nil
}
