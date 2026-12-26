package chat_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// 排队中与未发送的消息以执行端为准（规格 2026-12-24-shared-message-queue）：每次变化都发一份完整快照。

// queueEvent 是界面收到的 chat:message-queue。
type queueEvent struct {
	SessionID   int64        `json:"sessionId"`
	HostRunID   string       `json:"hostRunId"`
	Revision    uint64       `json:"revision"`
	Queued      []queueEntry `json:"queued"`
	Undelivered []queueEntry `json:"undelivered"`
}

type queueEntry struct {
	ID             string                      `json:"id"`
	Text           string                      `json:"text"`
	Source         queueSource                 `json:"source"`
	ImageCount     int                         `json:"imageCount"`
	Mode           agentruntime.DeliveryMode   `json:"mode"`
	State          agentruntime.SteerState     `json:"state"`
	Cancellable    bool                        `json:"cancellable"`
	CanSendNow     bool                        `json:"canSendNow"`
	CanSwitchMode  bool                        `json:"canSwitchMode"`
	SurfaceReplies []agentruntime.SurfaceReply `json:"surfaceReplies"`
}

type queueSource struct {
	Device string                   `json:"device"`
	Name   string                   `json:"name"`
	Origin *agentruntime.TurnOrigin `json:"origin"`
}

func entryIDs(entries []queueEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids
}

// queueEvents 按先后交回界面收到的每一份快照。
func (rig *leftoverRig) queueEvents(t *testing.T) []queueEvent {
	t.Helper()
	rig.eventsMu.Lock()
	defer rig.eventsMu.Unlock()
	var out []queueEvent
	for _, ev := range rig.events {
		if ev.Name != "chat:message-queue" {
			continue
		}
		raw, err := json.Marshal(ev.Payload)
		require.NoError(t, err)
		var got queueEvent
		require.NoError(t, json.Unmarshal(raw, &got))
		out = append(out, got)
	}
	return out
}

// queue 是界面此刻看到的那一份。
func (rig *leftoverRig) queue(t *testing.T) queueEvent {
	t.Helper()
	events := rig.queueEvents(t)
	if len(events) == 0 {
		return queueEvent{}
	}
	return events[len(events)-1]
}

// Given agrctl 给运行中的会话插了一句话，When 随后 agrctl stop 停下它，
// Then 这句话没有消失：它在「未发送」里，标明来自 agrctl，报告的条数准确。
func TestMessageQueue_AgrctlStopKeepsWhatItsSteerLeftBehind(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	ctl := rig.svc.(chat_svc.CtlConversationGateway)
	id, err := ctl.SteerCtlConversation(rig.ctx, 100, "先别改数据库")
	require.NoError(t, err)

	undelivered, err := ctl.DiscardCtlSteers(rig.ctx, 100)
	require.NoError(t, err)
	_, err = rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	assert.Equal(t, 1, undelivered(rig.ctx))
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	left := rig.queue(t)
	assert.Empty(t, left.Queued)
	require.Equal(t, []string{id}, entryIDs(left.Undelivered))
	assert.Equal(t, "先别改数据库", left.Undelivered[0].Text)
	require.NotNil(t, left.Undelivered[0].Source.Origin)
	assert.Equal(t, "agrctl", left.Undelivered[0].Source.Origin.Kind)
	assert.Len(t, runner.requests(), 1, "没送到的不会自己开启新的一轮")
}

const queueConversation = "018f4c1a-0000-7000-8000-000000000100"

func (rig *leftoverRig) steerFromPeer(t *testing.T, source chat_svc.PeerSessionSource, params wire.SteerParams) string {
	t.Helper()
	rig.session.EXPECT().FindByConversationID(gomock.Any(), queueConversation).
		Return(&chat_entity.Session{ID: 100, ConversationID: queueConversation, AgentID: 7, Status: 1}, nil).AnyTimes()
	params.ConversationID = queueConversation
	got, err := rig.svc.(peerInbox).EnqueuePeerSession(rig.ctx, params, source)
	require.NoError(t, err)
	return got.QueuedID
}

// Given 会话正在跑，When 各处各发来一条，Then 每一条都按收下的先后出现在同一份快照里，来源正确。
// 对话里的来源与以前一样：对端设备、应用与插件照标，agrctl 不标。
func TestMessageQueue_ShowsEverySourceAndDeliversItsDetails(t *testing.T) {
	reply := agentruntime.SurfaceReply{Surface: "tag:choice", Digest: "d"}
	plugin := &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}
	enqueue := func(req chat_svc.EnqueueRequest) func(*testing.T, *leftoverRig) string {
		return func(t *testing.T, rig *leftoverRig) string {
			req.SessionID = 100
			got, err := rig.svc.Enqueue(rig.ctx, &req)
			require.NoError(t, err)
			return got.QueuedID
		}
	}
	ctl := func(text string, origin ...chat_svc.CtlSteerOrigin) func(*testing.T, *leftoverRig) string {
		return func(t *testing.T, rig *leftoverRig) string {
			id, err := rig.svc.(chat_svc.CtlConversationGateway).SteerCtlConversation(rig.ctx, 100, text, origin...)
			require.NoError(t, err)
			return id
		}
	}
	cases := []struct {
		name    string
		send    func(*testing.T, *leftoverRig) string
		want    queueEntry
		device  string // 对话里标的设备
		display *agentruntime.TurnOrigin
	}{
		{name: "输入框", send: enqueue(chat_svc.EnqueueRequest{Text: "一", Images: []chat_svc.SendImage{pngImage()}}),
			want: queueEntry{Text: "一", ImageCount: 1}},
		{name: "对话卡片", send: enqueue(chat_svc.EnqueueRequest{Text: "二", SurfaceReplies: []agentruntime.SurfaceReply{reply}}),
			want: queueEntry{Text: "二", SurfaceReplies: []agentruntime.SurfaceReply{reply}}},
		{name: "另一台设备", send: func(t *testing.T, rig *leftoverRig) string {
			return rig.steerFromPeer(t, chat_svc.PeerSessionSource{Device: "sha256:phone", Name: "iPhone"}, wire.SteerParams{Text: "三"})
		}, want: queueEntry{Text: "三", Source: queueSource{Device: "sha256:phone", Name: "iPhone"}}, device: "sha256:phone"},
		{name: "agrctl", send: ctl("四"),
			want: queueEntry{Text: "四", Source: queueSource{Origin: &agentruntime.TurnOrigin{Kind: "agrctl"}}}},
		{name: "插件", send: ctl("五", chat_svc.CtlSteerOrigin{Display: plugin}),
			want: queueEntry{Text: "五", Source: queueSource{Origin: plugin}}, display: plugin},
	}
	complete := func(id string, want queueEntry) queueEntry {
		want.ID, want.Mode, want.State, want.Cancellable, want.CanSendNow = id, afterMode, agentruntime.SteerAfterTurn, true, true
		return want
	}

	t.Run("同一份快照", func(t *testing.T) {
		runner := newQueueRunner()
		runner.profile.Modes = []agentruntime.DeliveryMode{afterMode, nowMode}
		rig, resp := startQueueTurn(t, runner)
		want := make([]queueEntry, 0, len(cases))
		for _, tc := range cases {
			want = append(want, complete(tc.send(t, rig), tc.want))
			assert.Equal(t, want, rig.queue(t).Queued, tc.name)
		}
		got := rig.queue(t)
		assert.Equal(t, int64(100), got.SessionID)
		assert.NotEmpty(t, got.HostRunID)
		assert.Empty(t, got.Undelivered)

		runner.finish <- turnEnd{}
		runner.waitTurn(t)
		runner.finish <- turnEnd{}
		chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
		assert.Empty(t, rig.queue(t).Queued)
		events := rig.queueEvents(t)
		for i, ev := range events {
			assert.Empty(t, ev.Undelivered, "正常送达的从不算未发送")
			if i > 0 {
				assert.Greater(t, ev.Revision, events[i-1].Revision)
			}
		}
	})
	for _, tc := range cases {
		t.Run(tc.name+"：写进对话", func(t *testing.T) {
			runner := newQueueRunner()
			rig, resp := startQueueTurn(t, runner)
			tc.send(t, rig)
			runner.finish <- turnEnd{}
			runner.waitTurn(t)
			runner.finish <- turnEnd{}
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			row := rig.reloaded(t, 2)
			assert.Equal(t, tc.want.Text, row.Blocks[0].Text)
			assert.Equal(t, tc.device, string(row.SourceDevice))
			assert.Equal(t, tc.display, row.Blocks[0].Origin)
			assert.Len(t, imageURLs(row), tc.want.ImageCount)
			assert.Equal(t, tc.want.SurfaceReplies, row.SurfaceReplies)
			assert.Empty(t, rig.queue(t).Queued)
		})
	}
}

// Given 引擎说 AI 读到了一条、它还没写进对话，Then 它仍在队列里、只是什么都做不了；写进去才移除，
// 没有一刻两处都看不见它。
func TestMessageQueue_AReadMessageStaysUntilItIsInTheConversation(t *testing.T) {
	engine, rig, resp, ids := queuedRig(t, "A")
	engine.finish <- answered
	requireAwaiting(t, rig)
	require.Equal(t, ids, entryIDs(rig.queue(t).Queued), "等引擎开下一轮时仍排着")
	got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "太晚了"})
	require.Error(t, err)
	require.Nil(t, got)
	for _, ev := range rig.queueEvents(t) {
		require.LessOrEqual(t, len(ev.Queued)+len(ev.Undelivered), 1, "没收下的从没出现过")
	}

	turn := engine.open(1, agentruntime.RunResult{})
	turn.events <- agentruntime.TextDelta{Text: "about A"}
	turn.end()
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	rig.eventsMu.Lock()
	defer rig.eventsMu.Unlock()
	read, gone := -1, -1
	for i, ev := range rig.events {
		p, ok := ev.Payload.(chat_svc.ChatMessageQueue)
		switch {
		case !ok:
		case len(p.Queued) == 0:
			gone = i
		case p.Queued[0].State == agentruntime.SteerSent && !p.Queued[0].Cancellable:
			read = i
		}
	}
	assert.Positive(t, read, "读走之后还排着，但撤不回了")
	assert.Greater(t, gone, read)
}

// Given AI 在一轮的不同时刻读到一条，Then 它一写进对话就离开队列，不必等这一轮结束。
func TestMessageQueue_LeavesTheQueueWhereverItLands(t *testing.T) {
	type rigged struct {
		rig  *leftoverRig
		turn *openedTurn
		read agentruntime.SteerConsumed
	}
	for name, tc := range map[string]struct {
		play func(r rigged)
		rows []string
		// atEnd：到这一轮收口才写进对话。
		atEnd bool
	}{
		"回答到一半": {play: func(r rigged) {
			r.turn.events <- agentruntime.TextDelta{Text: "x"}
			r.turn.events <- r.read
			r.turn.events <- agentruntime.TextDelta{Text: "y"}
		}, rows: []string{"user", "assistant", "user", "assistant", "user", "assistant"}},
		"开口之前，接在开头那一行": {play: func(r rigged) {
			r.turn.events <- r.read
			r.turn.events <- agentruntime.TextDelta{Text: "y"}
		}, rows: []string{"user", "assistant", "user", "assistant"}},
		"收口才报告": {play: func(r rigged) {
			r.turn.events <- agentruntime.TextDelta{Text: "x"}
			r.turn.events <- r.read
		}, rows: []string{"user", "assistant", "user", "assistant", "user"}, atEnd: true},
	} {
		t.Run(name, func(t *testing.T) {
			engine, rig, resp, ids := queuedRig(t, "A", "B")
			engine.finish <- answered
			requireAwaiting(t, rig)
			turn := engine.open(1, agentruntime.RunResult{})
			tc.play(rigged{rig, turn, consumedOf(agentruntime.ConsumedSteer{QueuedID: ids[1], Text: "B"})})
			if !tc.atEnd {
				require.Eventually(t, func() bool { return len(rig.queue(t).Queued) == 0 }, 5*time.Second, time.Millisecond)
			}
			turn.end()
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			assert.Equal(t, tc.rows, rig.roles())
			assert.Empty(t, rig.queue(t).Queued)
			assert.Empty(t, rig.queue(t).Undelivered)
		})
	}

	t.Run("用户的一轮还没开口", func(t *testing.T) {
		runner := newQueueRunner()
		rig, resp := startQueueTurn(t, runner)
		got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "B"})
		require.NoError(t, err)
		_, _ = runner.CancelSteer(rig.ctx, 100, "") // 引擎读走了
		runner.finish <- turnEnd{events: []agentruntime.Event{
			consumedOf(agentruntime.ConsumedSteer{QueuedID: got.QueuedID, Text: "B"}), agentruntime.TextDelta{Text: "y"},
		}}
		chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
		assert.Equal(t, "B", rig.reloaded(t, 2).Blocks[0].Text)
		assert.Empty(t, rig.queue(t).Queued)
	})

	t.Run("引擎自己开的一轮没有接在用户的一轮后面", func(t *testing.T) {
		runner := newQueueRunner()
		rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
		got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "B"})
		require.NoError(t, err)
		_, _ = runner.CancelSteer(rig.ctx, 100, "")
		events := make(chan agentruntime.Event)
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, agentruntime.AutonomousTurn{
				Events: events, Result: &agentruntime.RunResult{}, Trigger: "queued_message",
				Queued: []agentruntime.ConsumedSteer{{QueuedID: got.QueuedID, Text: "B"}},
			})
		}()
		events <- agentruntime.TextDelta{Text: "y"}
		assert.Empty(t, rig.queue(t).Queued, "写进对话就移除，不等这一轮结束")
		close(events)
		<-ended
		assert.Equal(t, "B", rig.reloaded(t, 0).Blocks[0].Text)
	})
}

// Given 还排着消息，When 一轮没有正常结束，Then 它们全部进入未发送，正文与来源都在；
// 用户接着发新消息不影响它们。
func TestMessageQueue_WhatWasNotDeliveredIsKept(t *testing.T) {
	stop := func(t *testing.T, rig *leftoverRig) {
		_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
		require.NoError(t, err)
	}
	for name, end := range map[string]func(*testing.T, *leftoverRig, *queueRunner){
		"出错": func(_ *testing.T, _ *leftoverRig, r *queueRunner) { r.finish <- turnEnd{stopErr: errors.New("boom")} },
		"引擎报被停下": func(_ *testing.T, _ *leftoverRig, r *queueRunner) {
			r.finish <- turnEnd{stopErr: agentruntime.ErrAborted}
		},
		"用户停止": func(t *testing.T, rig *leftoverRig, _ *queueRunner) { stop(t, rig) },
		"接着的一轮落不了库": func(_ *testing.T, rig *leftoverRig, r *queueRunner) {
			rig.failCreate(errors.New("disk full"))
			r.finish <- answered
		},
		"读走了却写不进对话": func(t *testing.T, rig *leftoverRig, r *queueRunner) {
			rig.failCreate(errors.New("disk full"))
			var read []agentruntime.ConsumedSteer
			for _, q := range rig.queue(t).Queued {
				read = append(read, agentruntime.ConsumedSteer{QueuedID: q.ID, Text: q.Text})
			}
			r.finish <- turnEnd{events: []agentruntime.Event{
				agentruntime.TextDelta{Text: "x"}, consumedOf(read...), agentruntime.TextDelta{Text: "y"},
			}}
		},
		"收口才报告读走，写不进对话": func(t *testing.T, rig *leftoverRig, r *queueRunner) {
			rig.failCreate(errors.New("disk full"))
			_, _ = r.CancelSteer(rig.ctx, 100, "")
			var read []agentruntime.ConsumedSteer
			for _, q := range rig.queue(t).Queued {
				read = append(read, agentruntime.ConsumedSteer{QueuedID: q.ID, Text: q.Text})
			}
			r.finish <- turnEnd{events: []agentruntime.Event{agentruntime.TextDelta{Text: "x"}, consumedOf(read...)}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			runner := newQueueRunner()
			rig, resp := startQueueTurn(t, runner)
			first, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "一", Images: []chat_svc.SendImage{pngImage()}})
			require.NoError(t, err)
			second, err := rig.svc.(chat_svc.CtlConversationGateway).SteerCtlConversation(rig.ctx, 100, "二")
			require.NoError(t, err)
			end(t, rig, runner)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			got := rig.queue(t)
			assert.Empty(t, got.Queued)
			require.Equal(t, []string{first.QueuedID, second}, entryIDs(got.Undelivered))
			assert.Equal(t, 1, got.Undelivered[0].ImageCount)
			assert.Equal(t, "agrctl", got.Undelivered[1].Source.Origin.Kind)
			assert.False(t, got.Undelivered[0].Cancellable, "引擎里已经没有它了")
			assert.Empty(t, runner.DrainPending(rig.ctx, 100), "引擎里也不留")

			rig.failCreate(nil)
			next, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "再来"})
			require.NoError(t, err)
			runner.waitTurn(t)
			runner.finish <- turnEnd{}
			chat_svc.WaitForStreamForTest(rig.svc, next.AssistantMessageID)
			assert.Equal(t, []string{first.QueuedID, second}, entryIDs(rig.queue(t).Undelivered))
		})
	}
}

// 等引擎开下一轮时进程没了：收下的几条不会再有人回答。
func TestMessageQueue_EngineGoneWhileWaitingIsUndelivered(t *testing.T) {
	engine, rig, resp, ids := queuedRig(t, "A", "B")
	engine.finish <- answered
	requireAwaiting(t, rig)
	engine.exit()
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, ids, entryIDs(rig.queue(t).Undelivered))
	assert.Empty(t, rig.queue(t).Queued)
}

// Given 引擎自己开了一轮回答第一条、第二条还排着 When 那一轮落不了库、因此被中断
// Then 第二条交还给用户,引擎里不留。
func TestMessageQueue_AnEngineTurnThatCannotBeSavedLeavesItsQueueToTheUser(t *testing.T) {
	runner := newQueueRunner()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	answered, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "一"})
	require.NoError(t, err)
	waiting, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "二"})
	require.NoError(t, err)
	_, err = runner.CancelSteer(rig.ctx, 100, answered.QueuedID) // 引擎读走了它
	require.NoError(t, err)
	rig.failCreate(errors.New("disk full"))
	events := make(chan agentruntime.Event)
	close(events)
	chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, agentruntime.AutonomousTurn{
		Events: events, Queued: []agentruntime.ConsumedSteer{{QueuedID: answered.QueuedID, Text: "一"}},
	})

	assert.Equal(t, []string{waiting.QueuedID}, entryIDs(rig.queue(t).Undelivered))
	assert.Empty(t, rig.queue(t).Queued)
	assert.Empty(t, runner.DrainPending(rig.ctx, 100))
}

// 停在运行中、却没有轮次来收尾的会话：点停止时排着的同样交还给用户。
func TestMessageQueue_StoppingASessionWithoutATurn(t *testing.T) {
	runner := newQueueRunner()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	rig.agentStatus = "running"
	queued, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "排着的"})
	require.NoError(t, err)
	_, err = rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	assert.Equal(t, []string{queued.QueuedID}, entryIDs(rig.queue(t).Undelivered))
	assert.Empty(t, runner.DrainPending(rig.ctx, 100))
}

// 用户自己撤回、删除、清空的不算没送到。
func TestMessageQueue_WithdrawnByTheUserIsNotUndelivered(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	ids := make([]string, 0, 3)
	for _, text := range []string{"一", "二", "三"} {
		got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text})
		require.NoError(t, err)
		ids = append(ids, got.QueuedID)
	}
	_, err := rig.svc.CancelQueued(rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100, QueuedID: ids[1]})
	require.NoError(t, err)
	assert.Equal(t, []string{ids[0], ids[2]}, entryIDs(rig.queue(t).Queued))
	_, err = rig.svc.CancelQueued(rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100, QueuedID: ids[1]})
	assert.Equal(t, code.ChatCancelNotFound, httpErrCode(t, err))
	_, err = rig.svc.CancelQueued(rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100})
	require.NoError(t, err)
	_, err = rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Empty(t, rig.queue(t).Queued)
	for _, ev := range rig.queueEvents(t) {
		assert.Empty(t, ev.Undelivered)
	}
}

// 别处改送达方式：界面看到新的方式与此刻能做的操作，来源仍是发消息的那一处。
func TestMessageQueue_ChangingTheModeKeepsTheSource(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	id := rig.steerFromPeer(t, chat_svc.PeerSessionSource{Device: "sha256:phone", Name: "iPhone"}, wire.SteerParams{Text: "x", Mode: afterMode})
	before := rig.queue(t).Queued
	require.Len(t, before, 1)
	assert.True(t, before[0].CanSwitchMode && before[0].CanSendNow)

	rig.steerFromPeer(t, chat_svc.PeerSessionSource{Device: "sha256:web"}, wire.SteerParams{QueuedID: id, Mode: nowMode, ChangeMode: true})
	assert.Equal(t, []queueEntry{{
		ID: id, Text: "x", Source: queueSource{Device: "sha256:phone", Name: "iPhone"},
		Mode: nowMode, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSwitchMode: true,
	}}, rig.queue(t).Queued)

	runner.finish <- turnEnd{stopErr: errors.New("boom")}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
}

// Given 手机一看到自己的消息变成「未发送」就把它收回输入框,When agrctl stop 或对端停止这一轮,Then 报告的
// 条数照样把它算在内。
func TestMessageQueue_StopCountsWhatWasClaimedAtOnce(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *peerQueue) int{
		"agrctl": func(t *testing.T, f *peerQueue) int { return f.desktopQueue.StopCounted(t) },
		"对端":     func(t *testing.T, f *peerQueue) int { return f.StopCounted(t) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPeerQueue(t)
			phone := f.steer(t, wire.SteerParams{Text: "手机发的"})
			_, err := f.rig.svc.Enqueue(f.rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "桌面发的"})
			require.NoError(t, err)
			var claimed atomic.Int64
			f.rig.eventsMu.Lock()
			f.rig.onEvent = func(ev recorded) {
				queue, ok := ev.Payload.(chat_svc.ChatMessageQueue)
				if !ok || !slices.Contains(queueIDs(queue.Undelivered), phone) {
					return
				}
				got, err := f.Claim(queuetest.ClaimRequest{ClaimID: "phone", Scope: turnhandover.ScopeUndelivered, IDs: []string{phone}})
				if err == nil {
					claimed.Store(int64(len(got)))
				}
			}
			f.rig.eventsMu.Unlock()
			assert.Equal(t, 2, stop(t, f))
			assert.Equal(t, int64(1), claimed.Load())
			assert.Len(t, f.desktopQueue.Load(t).Undelivered, 1)
		})
	}
}

// brokenCancel 撤回到一半与引擎说不上话。
type brokenCancel struct{ *queueRunner }

func (r brokenCancel) CancelSteer(ctx context.Context, sid int64, id string) ([]string, error) {
	removed, _ := r.queueRunner.CancelSteer(ctx, sid, id)
	return removed[:min(len(removed), 1)], errors.New("write: broken pipe")
}

// 撤到一半出错：已经撤下来的照样算数、照样留给用户，其余的随停止收尾转过去。
func TestMessageQueue_AgrctlStopCountsWhatItWithdrewBeforeFailing(t *testing.T) {
	runner := newQueueRunner()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, brokenCancel{runner})
	_, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.waitTurn(t)
	ctl := rig.svc.(chat_svc.CtlConversationGateway)
	ids := make([]string, 0, 2)
	for _, text := range []string{"一", "二"} {
		id, err := ctl.SteerCtlConversation(rig.ctx, 100, text)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	undelivered, err := ctl.DiscardCtlSteers(rig.ctx, 100)
	require.Error(t, err)
	assert.Equal(t, ids[:1], entryIDs(rig.queue(t).Undelivered))
	assert.Equal(t, ids[1:], entryIDs(rig.queue(t).Queued))
	_, err = rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	assert.Equal(t, 2, undelivered(rig.ctx))
	assert.Equal(t, ids, entryIDs(rig.queue(t).Undelivered))
	require.Eventually(t, func() bool { return rig.sessionStatus() == "idle" }, 5*time.Second, time.Millisecond)
}

// insertedRunner 收下的都已经交给引擎,撤不回来(Codex 插进当前轮的就是这样)。
type insertedRunner struct{ *queueRunner }

func (insertedRunner) CancelSteer(context.Context, int64, string) ([]string, error) {
	return nil, agentruntime.ErrSteerNotFound
}

// Given 插话已经交给引擎、撤不回来,AI 还没读到,When agrctl stop 停下这一轮,Then 它进入未发送,报告的
// 条数把它算在内。
func TestMessageQueue_AgrctlStopCountsWhatTheEngineWouldNotGiveBack(t *testing.T) {
	runner := newQueueRunner()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, insertedRunner{runner})
	_, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.waitTurn(t)
	ctl := rig.svc.(chat_svc.CtlConversationGateway)
	id, err := ctl.SteerCtlConversation(rig.ctx, 100, "先别改数据库")
	require.NoError(t, err)

	undelivered, err := ctl.DiscardCtlSteers(rig.ctx, 100)
	require.NoError(t, err)
	_, err = rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	assert.Equal(t, 1, undelivered(rig.ctx))
	assert.Equal(t, []string{id}, entryIDs(rig.queue(t).Undelivered))
}

// 已经送出、撤不回来的(带注记)写不进对话时也不列为未发送:用户再发一次,AI 就会收到两遍。
func TestMessageQueue_ASentMessageThatCannotBeWrittenIsNotUndelivered(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	ids := make([]string, 0, 2)
	for _, text := range []string{"读走了", "已送出"} {
		got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text})
		require.NoError(t, err)
		ids = append(ids, got.QueuedID)
	}
	rig.failCreate(errors.New("disk full"))
	_, err := runner.CancelSteer(rig.ctx, 100, "")
	require.NoError(t, err)
	runner.finish <- turnEnd{events: []agentruntime.Event{agentruntime.TextDelta{Text: "x"}, consumedOf(
		agentruntime.ConsumedSteer{QueuedID: ids[0], Text: "读走了"},
		agentruntime.ConsumedSteer{QueuedID: ids[1], Text: "已送出", Note: agentruntime.SteerNoteSentBeforeStop},
	)}}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Empty(t, rig.queue(t).Queued)
	assert.Equal(t, ids[:1], entryIDs(rig.queue(t).Undelivered))
}
