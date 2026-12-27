package syncwire_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 自然键在两端各算一次、落在账号库里比较，所以取值本身就是契约：这里逐字钉住。
// 向量 = sha256(conversation_id + 0x00 + issue_sync_id) 的十六进制。
func TestSessionIssueLinkKey_GivenAPair_ThenTheKeyIsVerbatim(t *testing.T) {
	assert.Equal(t, "14c7a2aab689022f5c9dbc87adf70078e812c263cb77c8b759dc8ec457a20d15",
		syncwire.SessionIssueLinkKey("0194f3a2-7b1c-7d2e-8f30-1a2b3c4d5e6f", "01ARZ3NDEKTSV4RRFFQ69G5FAV"))
}

// 不同的一对不能撞键；缺任何一半都没有键，由调用方据此判载荷不合法。
func TestSessionIssueLinkKey_GivenDifferentOrIncompletePairs_ThenKeysDifferOrAreEmpty(t *testing.T) {
	keys := map[string]string{}
	for _, c := range [][2]string{{"c", "i"}, {"c", "j"}, {"d", "i"}, {"ci", "x"}, {"c", "ix"}} {
		key := syncwire.SessionIssueLinkKey(c[0], c[1])
		assert.LessOrEqual(t, len(key), 128, "放得进 scope_sync_id")
		assert.Empty(t, keys[key], "%v 与 %v 撞键", c, keys[key])
		keys[key] = c[0] + "|" + c[1]
	}
	assert.Empty(t, syncwire.SessionIssueLinkKey("", "i"))
	assert.Empty(t, syncwire.SessionIssueLinkKey("c", ""))
}

// 载荷只有两个字符串标识；本地编号进不来，缺哪一半都不收。
func TestGuardPayload_GivenASessionIssueLink_ThenOnlyTheTwoIdentifiersPass(t *testing.T) {
	guard := func(payload string) error {
		return syncwire.GuardPayload(syncwire.KindSessionIssueLink, []byte(payload))
	}
	assert.NoError(t, guard(`{"conversation_id":"c","issue_sync_id":"i"}`))
	assert.ErrorIs(t, guard(`{"conversation_id":"c","issue_sync_id":"i","session_id":7}`), syncwire.ErrPayloadLocalID)
	assert.ErrorIs(t, guard(`{"conversation_id":"c","issue_sync_id":"i","title":"对话标题"}`), syncwire.ErrPayloadUnknownField)
	assert.ErrorIs(t, guard(`{"conversation_id":"c","issue_sync_id":"i","cwd":"/home/me"}`), syncwire.ErrPayloadUnknownField)
	assert.ErrorIs(t, guard(`{"issue_sync_id":"i"}`), syncwire.ErrPayloadMissingField)
	assert.ErrorIs(t, guard(`{"conversation_id":"c"}`), syncwire.ErrPayloadMissingField)
}
