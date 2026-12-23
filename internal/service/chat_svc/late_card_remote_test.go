package chat_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// 子代理比派出它的那一轮活得久:它的卡片在 agentred 上改写,变化的那一块作为持久帧发来,正好落进
// 桌面端此刻在跑的那一轮。那一轮若是引擎为排队消息开的,卡片帧可能排在提问那一行的前面。

// withEarlierCard 让 9001 那条消息里有一张还在跑的子代理卡 T,交回它此刻的样子。
func withEarlierCard(t *testing.T, rig *remoteRowsRig) *blocks.SubagentStateBlock {
	t.Helper()
	seqs := mock_transcript_repo.NewMockFrameSeqRepo(gomock.NewController(t))
	seqs.EXPECT().Load(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	previous := transcript_repo.FrameSeq()
	transcript_repo.RegisterFrameSeq(seqs)
	t.Cleanup(func() { transcript_repo.RegisterFrameSeq(previous) })
	card := &blocks.SubagentStateBlock{
		ParentToolCallID: "T", TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent, Status: "running",
	}
	repo := transcript_repo.Message().(*mock_transcript_repo.MockMessageRepo)
	repo.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(100), "T").DoAndReturn(
		func(context.Context, int64, string) (*chat_entity.Message, error) {
			data, err := json.Marshal(card)
			if err != nil {
				return nil, err
			}
			stored, err := json.Marshal([]map[string]any{{"type": card.Type(), "data": json.RawMessage(data)}})
			return &chat_entity.Message{ID: 9001, SessionID: 100, Role: "assistant", BlocksJSON: string(stored)}, err
		}).AnyTimes()
	patch := func(mutate func(*blocks.SubagentStateBlock) bool) (bool, error) { mutate(card); return true, nil }
	repo.EXPECT().PatchSubagentState(gomock.Any(), int64(100), "T", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _ string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error) {
			return patch(mutate)
		}).AnyTimes()
	repo.EXPECT().PatchSubagentStateFor(gomock.Any(), int64(100), "T", gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _, _ string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error) {
			return patch(mutate)
		}).AnyTimes()
	repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	return card
}

func lateCard() agentruntime.Event {
	return agentruntime.SubagentDone{ToolCallID: "T", Info: codexInfo("completed", "all good")}
}

func TestLateCard_InsideATurnOpenedForQueuedMessages(t *testing.T) {
	steer := []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "看图", SourcePeer: phone}}
	row := agentruntime.UserMessageEvent{Text: "看图", SourceDevice: phone}
	answer := agentruntime.TextDelta{Text: "answer"}
	drivers := map[string]func(rig *remoteRowsRig, at agentruntime.AutonomousTurn){
		"独立一轮": func(rig *remoteRowsRig, at agentruntime.AutonomousTurn) {
			q := &queuedTurn{
				svc: rig.svc, sessionID: 100, be: rig.be, runner: &remoteEngineStub{}, releaseProcess: func() {},
				previews: make(chan agentruntime.Event), at: at,
			}
			next := &leftoverTurn{svc: rig.svc, sess: rig.sess, be: rig.be, runner: q.runner, engine: q}
			require.True(t, next.begin(rig.ctx))
			next.run(rig.ctx, rig.ctx)
		},
		"用户的下一轮已在排队": func(rig *remoteRowsRig, at agentruntime.AutonomousTurn) {
			rig.svc.driveAutonomousTurn(rig.ctx, 100, rig.be, at)
		},
		"断线重连后补齐": func(rig *remoteRowsRig, at agentruntime.AutonomousTurn) {
			at.Trigger, at.Queued = remote.TriggerCatchUp, nil
			rig.svc.driveAutonomousTurn(rig.ctx, 100, rig.be, at)
		},
	}
	for name, frames := range map[string][]agentruntime.Event{
		"卡片在提问之前":    {lateCard(), row, durableImage(1), answer, agentruntime.Done{}},
		"卡片在提问与图片之间": {row, lateCard(), durableImage(1), answer, agentruntime.Done{}},
		"卡片在提问与图片之后": {row, durableImage(1), lateCard(), answer, agentruntime.Done{}},
		"卡片在回答之后":    {row, durableImage(1), answer, lateCard(), agentruntime.Done{}},
	} {
		for driver, drive := range drivers {
			t.Run(name+"/"+driver, func(t *testing.T) {
				rig := newRemoteRowsRig(t)
				rig.sess.TitleSource = chat_entity.TitleSourceCustom
				db.SetDefault(db.Ctx(rig.ctx))
				card := withEarlierCard(t, rig)
				drive(rig, agentruntime.AutonomousTurn{
					Trigger: "steer", Result: &agentruntime.RunResult{}, Queued: steer, Events: closedEvents(frames...),
				})
				assert.Equal(t, []remoteRow{
					{role: "user", text: "看图", images: []string{pngURL1}, source: phone},
					{role: "assistant", text: "answer"},
				}, rig.projected(t))
				assert.Equal(t, "completed", card.Status)
				assert.Equal(t, "all good", card.Summary)
			})
		}
	}
}

// Given 一轮里刚写下一条插话,When 更早那张卡的改写跟着到、这一轮就此结束,
// Then 改写不算这一轮的内容:插话记在回答之后,不为它另开一条空回复。
func TestLateCard_DoesNotSplitTheReplyForADeliveredMessage(t *testing.T) {
	rig := newRemoteRowsRig(t)
	card := withEarlierCard(t, rig)
	tr := rig.newTurn()
	tr.assistantMsg.ID = 9002
	for _, ev := range []agentruntime.Event{
		agentruntime.TextDelta{Text: "before"},
		agentruntime.UserMessageEvent{Text: "看图", SourceDevice: phone}, lateCard(), durableImage(1),
	} {
		tr.applyDurable(rig.ctx, ev)
	}

	assert.Empty(t, rig.rows, "后面还没有内容,不断开")
	assert.Equal(t, "completed", card.Status)
	require.Len(t, tr.pendingSteers, 1)
	assert.Len(t, tr.pendingSteers[0].Images(), 1, "图片仍归这条插话")
}
