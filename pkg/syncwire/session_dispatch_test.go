package syncwire_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// dispatchJSON 是一份合法的派发载荷，change 改掉其中几个键（值为 nil 即删掉那个键）。
func dispatchJSON(t *testing.T, change map[string]any) []byte {
	t.Helper()
	obj := map[string]any{
		"dispatcher_conversation_id": "conv-1", "dispatched_conversation_id": "conv-2",
		"method": "agrctl_send", "isolated": false, "status": "running", "started_at": 1000, "finished_at": 0,
	}
	for key, value := range change {
		if value == nil {
			delete(obj, key)
			continue
		}
		obj[key] = value
	}
	body, err := json.Marshal(obj)
	require.NoError(t, err)
	return body
}

// 任务原文、最后回复、目录与本机编号都进不来：派发载荷只收清单里的键。
func TestGuardPayload_GivenADispatchWithAnythingElse_ThenItIsRejected(t *testing.T) {
	guard := func(change map[string]any) error {
		return syncwire.GuardPayload(syncwire.KindSessionDispatch, dispatchJSON(t, change))
	}
	assert.NoError(t, guard(nil))
	for _, key := range []string{"task", "title", "last_reply", "cwd"} {
		assert.ErrorIs(t, guard(map[string]any{key: "修一下登录"}), syncwire.ErrPayloadUnknownField, key)
	}
	assert.ErrorIs(t, guard(map[string]any{"reply_message_id": 7}), syncwire.ErrPayloadLocalID)
	assert.ErrorIs(t, guard(map[string]any{"dispatcher_session_id": 7}), syncwire.ErrPayloadLocalID)
}

// 方式与状态是枚举，不认识的值不收：那是能夹带文字的唯一两个字段。
func TestGuardPayload_GivenADispatchEnum_ThenOnlyKnownValuesPass(t *testing.T) {
	guard := func(key string, value any) error {
		return syncwire.GuardPayload(syncwire.KindSessionDispatch, dispatchJSON(t, map[string]any{key: value}))
	}
	for _, method := range []string{"agrctl_send", "agent_call"} {
		assert.NoError(t, guard("method", method))
	}
	for _, status := range []string{"queued", "running", "completed", "failed", "canceled"} {
		assert.NoError(t, guard("status", status))
	}
	for _, bad := range []any{"", "修一下登录", 1} {
		assert.ErrorIs(t, guard("method", bad), syncwire.ErrPayloadInvalidValue, "%v", bad)
		assert.ErrorIs(t, guard("status", bad), syncwire.ErrPayloadInvalidValue, "%v", bad)
	}
}

// 没保存到账号的一端标识是空串，键必须在；两端都空的记录谁也看不到，不收。
func TestGuardPayload_GivenADispatchWithUnsavedEnds_ThenOneEndMustBeSaved(t *testing.T) {
	guard := func(change map[string]any) error {
		return syncwire.GuardPayload(syncwire.KindSessionDispatch, dispatchJSON(t, change))
	}
	assert.NoError(t, guard(map[string]any{"dispatcher_conversation_id": ""}))
	assert.NoError(t, guard(map[string]any{"dispatched_conversation_id": ""}))
	assert.ErrorIs(t, guard(map[string]any{"dispatcher_conversation_id": "", "dispatched_conversation_id": ""}),
		syncwire.ErrPayloadInvalidValue)
	for _, key := range []string{
		"dispatcher_conversation_id", "dispatched_conversation_id", "method", "isolated", "status", "started_at", "finished_at",
	} {
		assert.ErrorIs(t, guard(map[string]any{key: nil}), syncwire.ErrPayloadMissingField, key)
	}
}
