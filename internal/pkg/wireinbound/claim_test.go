package wireinbound

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// Given 一个没接领取端口的执行端,When 收到带领取字段的请求,Then 明说办不到、绝不当成撤回;
// 普通撤回照常。
func TestSplitClaims_AHostWithoutClaimsRefusesThemAndStillWithdraws(t *testing.T) {
	var withdrawn []string
	port := splitClaims(func(_ context.Context, r *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
		withdrawn = append(withdrawn, r.GetQueuedId())
		return &agentrewire.RuntimeCancelSteerResponse{}, nil
	}, nil)

	for name, request := range map[string]*agentrewire.RuntimeCancelSteerRequest{
		"claim":   {ClaimId: "c1", Scope: "queued"},
		"scope":   {Scope: "undelivered"},
		"ids":     {QueuedIds: []string{"q1"}},
		"discard": {Discard: true},
	} {
		_, err := port(context.Background(), request)
		var refused *rpcerror.Error
		require.ErrorAs(t, err, &refused, name)
		assert.Equal(t, int32(rpcerror.CodeRuntimeUnsupported), refused.Code, name)
	}
	assert.Empty(t, withdrawn)

	_, err := port(context.Background(), &agentrewire.RuntimeCancelSteerRequest{QueuedId: "q1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"q1"}, withdrawn)
}
