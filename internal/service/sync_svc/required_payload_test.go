package sync_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// TestPull_GivenAnItemMissingARequiredField_ThenTheLocalRowIsUnchanged 拉取与上行
// 用同一条必填规则:缺字段的这条不落库,走现有的失败处理(暂缓重试),本机已有内容
// 不被零值覆盖,游标照常越过它。
func TestPull_GivenAnItemMissingARequiredField_ThenTheLocalRowIsUnchanged(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "本机"
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 1}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "p-1", Version: 5,
			Payload: []byte(`{"name":"远端"}`),
		}},
		NextCursor: 5,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Equal(t, "本机", h.adapter.rows["p-1"], "缺字段的载荷不能用零值覆盖本机")
	assert.Empty(t, h.adapter.applied, "这条一次都没有进入 apply")
	require.Len(t, h.inbound.rows, 1, "留进暂缓队列,下一轮照常重试")
	assert.Equal(t, "project", h.inbound.rows[0].EntityType)
	assert.Equal(t, "p-1", h.inbound.rows[0].EntitySyncID)
	assert.Empty(t, h.lost.rows)
	st, err := h.svc.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(5), st.Cursor, "一条坏行不挡住游标")
}

// TestPull_GivenAMixedSet_ThenTheValidItemsStillLand 同一页里缺字段的那条被暂缓，
// 其余条目照常落地。
func TestPull_GivenAMixedSet_ThenTheValidItemsStillLand(t *testing.T) {
	h := newHarness(t, true)
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{
			{Kind: "project", SyncID: "p-bad", Version: 1, Payload: []byte(`{"name":"坏的"}`)},
			{Kind: "project", SyncID: "p-good", Version: 2,
				Payload: []byte(`{"name":"好的","default_device_fingerprint":""}`)},
		},
		NextCursor: 2,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Equal(t, "好的", h.adapter.rows["p-good"])
	assert.NotContains(t, h.adapter.rows, "p-bad")
	assert.Equal(t, []string{"p-good@好的"}, h.adapter.applied)
	require.Len(t, h.inbound.rows, 1)
	assert.Equal(t, "p-bad", h.inbound.rows[0].EntitySyncID)
}

// TestPull_GivenATombstone_ThenTheMissingPayloadRuleDoesNotApply 墓碑不带正文,
// 必填字段的规则对它不适用;删除照常到达。
func TestPull_GivenATombstone_ThenTheMissingPayloadRuleDoesNotApply(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "本机"
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 4}
	h.transport.pages = []*syncwire.PullPage{{
		Items:      []syncwire.PullItem{{Kind: "project", SyncID: "p-1", Version: 9, DeletedAt: 1700}},
		NextCursor: 9,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.NotContains(t, h.adapter.rows, "p-1")
	assert.Equal(t, []string{"p-1"}, h.adapter.removed)
	assert.Empty(t, h.inbound.rows, "墓碑不进暂缓队列")
}

// TestRestoreLostChange_GivenAMissingRequiredField_ThenNothingIsApplied 恢复也是一条
// 落地路径：缺字段的留存不写本机，记录原样保留。
func TestRestoreLostChange_GivenAMissingRequiredField_ThenNothingIsApplied(t *testing.T) {
	h := newHarness(t, true)
	h.lost.rows = []*syncqueue_entity.LostChange{{
		ID: 1, SyncAccountID: 7, EntityType: syncwire.KindProject, EntitySyncID: "p-1",
		Reason: syncqueue_entity.ReasonOverwritten, PayloadJSON: `{"name":"留存"}`,
	}}

	_, err := h.svc.RestoreLostChange(context.Background(), 1)

	require.ErrorIs(t, err, syncwire.ErrPayloadMissingField)
	assert.Empty(t, h.adapter.applied)
	assert.Len(t, h.lost.rows, 1, "恢复失败不能丢掉这条记录")
}
