package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// pullAfterWrite 在每次块落库之后、它的帧取号发布之前跑一次 pull:补齐夹在这两步之间的那一刻。
type pullAfterWrite struct {
	transcript_repo.MessageRepo
	pull func()
}

func (r pullAfterWrite) UpsertBlocks(
	ctx context.Context, m *transcript_entity.Message, rows []*transcript_entity.MessageBlock, truncateFrom int,
) error {
	err := r.MessageRepo.UpsertBlocks(ctx, m, rows, truncateFrom)
	r.pull()
	return err
}

// Given agentred 上正在跑的一轮，
// When 另一个对端的补齐每次都恰好落在「内容写进库」与「它取号发布」之间，直到这一轮收口，
// Then 每个位置只有一个号 —— 两个号就是对端转录里的同一段内容出现两遍；收口之后补齐交得出整段转录。
func TestIntegration_CatchUpDuringATurnNeverNumbersAFrameTwice(t *testing.T) {
	rig := bootRemoteRig(t, nil)
	rt := newPacedRunner()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
	const sid = 812
	ctx := dbpkg.WithContextDB(context.Background(), rig.d.db)
	other := rig.connectSameDevice(t)
	pulls := 0
	pull := func() []*agentrewire.DurableNotification {
		page, err := protorpc.CallMethod(ctx, other.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL),
			&agentrewire.SessionPullRequest{ConversationId: convID(sid), Limit: 100},
			func() *agentrewire.SessionPullResponse { return &agentrewire.SessionPullResponse{} })
		assert.NoError(t, err)
		pulls++
		return page.GetNotifications()
	}

	prev := transcript_repo.Message()
	transcript_repo.RegisterMessage(pullAfterWrite{MessageRepo: prev, pull: func() { pull() }})
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })

	events, _ := rig.startRun(t, sid)
	rt.events <- agentruntime.TextDelta{Text: "先看看"}
	rt.events <- agentruntime.ToolCall{ID: "t1", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}
	rt.events <- agentruntime.ToolResult{ToolCallID: "t1", Content: "a.txt"}
	rt.events <- agentruntime.TextDelta{Text: "看完了"}
	close(rt.events)
	drainRuntimeEvents(t, events, 5*time.Second)
	require.Positive(t, pulls)

	var twice []transcript_repo.FrameSeqRow
	require.NoError(t, dbpkg.Ctx(ctx).Model(&transcript_repo.FrameSeqRow{}).
		Select("message_id, block_idx, ordinal, COUNT(*) AS seq").
		Group("session_id, message_id, block_idx, ordinal").Having("COUNT(*) > 1").Find(&twice).Error)
	assert.Empty(t, twice, "同一个位置编了不止一个号")

	var page strings.Builder
	for _, frame := range pull() {
		page.WriteString(frame.String())
	}
	assert.Contains(t, page.String(), "t1")
	assert.Contains(t, page.String(), "看完了", "收口之后补齐交得出最后一段")
}
