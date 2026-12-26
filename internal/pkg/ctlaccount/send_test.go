package ctlaccount

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// Given 运行中的会话，When 插话，Then 插话带着提交方：agrctl 自己标 "agrctl"，应用 / 插件代发的标它们，
// 审阅投递与开新轮一样不标。
func TestSteer_GivenARunningSessionThenItStatesWhoSubmittedIt(t *testing.T) {
	plugin := &agentrewire.TurnOrigin{Kind: "plugin", Name: "telegram", Person: "Ann"}
	busy := func(t *testing.T) *reviewTestHarness {
		h := newReviewTestHarness(t)
		h.sessions["conv-busy"] = &agentrewire.SessionSummary{
			ConversationId: "conv-busy", PeerFingerprint: "sha256:cli", AgentSyncId: "AG-12",
			BackendType: "codex", LifecycleState: lifecycleRunning,
		}
		return h
	}
	send := func(t *testing.T, origin *agentrewire.TurnOrigin) *agentrewire.RuntimeSteerRequest {
		h := busy(t)
		_, err := h.client.Send(context.Background(), SendInput{Session: "conv-busy", Text: "note", Steer: true, Origin: origin})
		require.NoError(t, err)
		require.Len(t, h.steerCalls, 1)
		assert.Empty(t, h.ranRequests)
		assert.Equal(t, "cli-test", h.steerCalls[0].GetSourceDeviceName())
		assert.NotEmpty(t, h.steerCalls[0].GetSourceDevice())
		return h.steerCalls[0]
	}

	t.Run("plain agrctl", func(t *testing.T) {
		got := send(t, nil)
		assert.Equal(t, turnhandover.OriginAgrctl, got.GetOrigin().GetKind())
		assert.Empty(t, got.GetOrigin().GetName())
	})
	t.Run("a plugin", func(t *testing.T) {
		got := send(t, plugin)
		assert.Equal(t, "plugin", got.GetOrigin().GetKind())
		assert.Equal(t, "telegram", got.GetOrigin().GetName())
		assert.Equal(t, "Ann", got.GetOrigin().GetPerson())
	})
	t.Run("a review delivery", func(t *testing.T) {
		h := busy(t)
		res, err := h.client.DeliverReview(context.Background(), ReviewDelivery{
			Conversation: "conv-busy", DeviceFingerprint: "sha256:box", Text: "review note",
		})
		require.NoError(t, err)
		require.True(t, res.Queued)
		require.Len(t, h.steerCalls, 1)
		assert.Nil(t, h.steerCalls[0].GetOrigin())
		assert.Equal(t, "cli-test", h.steerCalls[0].GetSourceDeviceName())
	})
}
