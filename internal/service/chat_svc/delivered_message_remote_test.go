package chat_svc

import (
	"context"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 在另一台机器上执行的会话里，送达的插话由宿主落库、再以持久帧回来。这组用例钉住桌面端
// 从那几帧里认回的是同一条消息：图片、来源、注记都在，不多一行也不少一行。

// remoteRowsRig 驱动远端会话的一轮，记下每一行此刻的样子。
type remoteRowsRig struct {
	svc     *chatSvc
	ctx     context.Context
	emitter *captureEmitter
	be      *engine_profile_entity.Backend
	sess    *chat_entity.Session
	// rows 按建行顺序，正文取最近一次写入。
	rows []*chat_entity.Message
	// updated 按 id 记整行写下的最后一次。
	updated map[int64]*chat_entity.Message
}

func newRemoteRowsRig(t *testing.T) *remoteRowsRig {
	t.Helper()
	ctrl := gomock.NewController(t)
	ctx, _, dbMock := testutils.Database(t)
	dbMock.MatchExpectationsInOrder(false)
	for range 12 {
		dbMock.ExpectBegin()
		dbMock.ExpectCommit()
	}
	msgRepo, sessRepo := mock_transcript_repo.NewMockMessageRepo(ctrl), mock_chat_repo.NewMockSessionRepo(ctrl)
	prevMsg, prevSess := transcript_repo.Message(), chat_repo.Session()
	transcript_repo.RegisterMessage(msgRepo)
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() {
		transcript_repo.RegisterMessage(prevMsg)
		chat_repo.RegisterSession(prevSess)
	})

	rig := &remoteRowsRig{
		ctx: ctx, emitter: &captureEmitter{}, updated: map[int64]*chat_entity.Message{},
		be:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: string(engine_profile_entity.TypeClaudeCode)}},
		sess: &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ExecDeviceID: 3, ExecDeviceFingerprint: "sha256:remote"},
	}
	rig.svc = NewChat(rig.emitter).(*chatSvc)
	sessRepo.EXPECT().Find(gomock.Any(), int64(100)).Return(rig.sess, nil).AnyTimes()
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	msgRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, m *chat_entity.Message) error {
		stored := *m
		rig.updated[m.ID] = &stored
		return nil
	}).AnyTimes()
	msgRepo.EXPECT().LatestAssistant(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	msgRepo.EXPECT().NextSeq(gomock.Any(), int64(100)).DoAndReturn(func(context.Context, int64) (int, error) {
		return len(rig.rows) + 1, nil
	}).AnyTimes()
	msgRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, m *chat_entity.Message) error {
		m.ID = int64(9100 + len(rig.rows))
		stored := *m
		rig.rows = append(rig.rows, &stored)
		return nil
	}).AnyTimes()
	find := func(id int64) *chat_entity.Message {
		for _, row := range rig.rows {
			if row.ID == id {
				return row
			}
		}
		return nil
	}
	msgRepo.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (*chat_entity.Message, error) {
		row := find(id)
		if row == nil {
			return nil, nil
		}
		stored := *row
		return &stored, nil
	}).AnyTimes()
	msgRepo.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, m *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
			if row := find(m.ID); row != nil {
				*row = *m
			}
			return nil
		}).AnyTimes()
	return rig
}

func (rig *remoteRowsRig) newTurn() *turnRun {
	assistant := &chat_entity.Message{ID: 9001, SessionID: 100, Role: "assistant", BlocksJSON: "[]"}
	return &turnRun{
		svc: rig.svc, sess: rig.sess, be: rig.be, assistantMsg: assistant, acc: turn.New(), segmentStart: time.Now(),
		turnCtx: rig.svc.newTurnContext(assistant, rig.sess, "chat:100:9001", rig.be.Type, 0), stream: "chat:100:9001",
	}
}

type remoteRow struct {
	role   string
	text   string
	images []string
	source devicefp.Initiator
	note   agentruntime.SteerNote
}

// projected 按重新打开会话的读法交回每一行。
func (rig *remoteRowsRig) projected(t *testing.T) []remoteRow {
	t.Helper()
	out := make([]remoteRow, 0, len(rig.rows))
	for _, row := range rig.rows {
		msg, err := toChatMessage(row)
		require.NoError(t, err)
		got := remoteRow{role: msg.Role, source: msg.SourceDevice, note: msg.Note}
		for _, b := range msg.Blocks {
			got.text += b.Text
			if b.Image != nil {
				got.images = append(got.images, b.Image.DataURL)
			}
		}
		out = append(out, got)
	}
	return out
}

func durableImage(b byte) agentruntime.ImageBlockEvent {
	return agentruntime.ImageBlockEvent{MediaType: "image/png", Inline: []byte{b}}
}

func startingImage(b byte, source devicefp.Initiator, note agentruntime.SteerNote) agentruntime.ImageBlockEvent {
	ev := durableImage(b)
	ev.StartsMessage, ev.SourceDevice, ev.Note = true, source, note
	return ev
}

const (
	pngURL1 = "data:image/png;base64,AQ=="
	pngURL2 = "data:image/png;base64,Ag=="
	pngURL3 = "data:image/png;base64,Aw=="
	phone   = devicefp.Initiator("sha256:phone")
)

// Given 宿主把几条插话写进了转录：图文的、只有图片的，When 它们的持久帧依次到来，
// Then 每条各成一行，图片归自己那条，没有哪张图落到别的消息上。
func TestTurnRun_DurableDeliveredMessages_EachClaimedOnceWithItsImages(t *testing.T) {
	rig := newRemoteRowsRig(t)
	tr := rig.newTurn()
	for _, ev := range []agentruntime.Event{
		agentruntime.TextDelta{Text: "before"},
		agentruntime.UserMessageEvent{Text: "看图", SourceDevice: phone}, durableImage(1),
		startingImage(2, phone, ""), durableImage(3),
		agentruntime.TextDelta{Text: "after"},
	} {
		tr.applyDurable(rig.ctx, ev)
	}

	assert.Equal(t, []remoteRow{
		{role: "user", text: "看图", images: []string{pngURL1}, source: phone},
		{role: "user", images: []string{pngURL2, pngURL3}, source: phone},
		{role: "assistant"},
	}, rig.projected(t))
	tr.finalize(rig.ctx)
	assert.Equal(t, "after", rig.projected(t)[2].text)
}

// Given 这一轮自己那条只有图片的提问也到了持久帧这条流上，When 它与它的附件到来，
// Then 一行都不多：提问在派发时已经落过。
func TestTurnRun_DurableOwnImageOnlyPrompt_IsNotClaimed(t *testing.T) {
	rig := newRemoteRowsRig(t)
	tr := rig.newTurn()
	for _, ev := range []agentruntime.Event{startingImage(1, "", ""), durableImage(2), agentruntime.TextDelta{Text: "answer"}} {
		tr.applyDurable(rig.ctx, ev)
	}
	tr.finalize(rig.ctx)
	assert.Empty(t, rig.rows)
}

// Given 插话的文字先到、图片还在路上，When 这一行已经写进对话之后图片才到，
// Then 图片补进同一行，界面也收到补全后的那一行。
func TestTurnRun_DurableImageArrivingAfterItsMessageWasWritten_JoinsTheSameRow(t *testing.T) {
	rig := newRemoteRowsRig(t)
	tr := rig.newTurn()
	tr.applyDurable(rig.ctx, agentruntime.UserMessageEvent{Text: "看图", SourceDevice: phone})
	tr.applyLive(rig.ctx, agentruntime.TextDelta{Text: "preview"}, true)
	require.Len(t, rig.rows, 1, "模型开口时这一行要已经在了")

	tr.applyDurable(rig.ctx, durableImage(1))
	tr.applyDurable(rig.ctx, durableImage(2))

	assert.Equal(t, []remoteRow{
		{role: "user", text: "看图", images: []string{pngURL1, pngURL2}, source: phone},
	}, rig.projected(t))
	last := rig.emitter.events[len(rig.emitter.events)-1]
	require.Equal(t, StreamSteerConsumed, last.Kind)
	require.Len(t, last.UserMessages, 1)
	assert.Len(t, last.UserMessages[0].Blocks, 3)
}

// Given 宿主到这一轮结束才写下插话，When 它的持久帧是这一轮的最后几帧，
// Then 桌面端同样只多这一行，带着注记，后面没有空回复。
func TestTurnRun_DurableMessageReportedAtTurnEnd_OpensNoEmptyReply(t *testing.T) {
	for _, note := range []agentruntime.SteerNote{"", agentruntime.SteerNoteUnconfirmed, agentruntime.SteerNoteSentBeforeStop} {
		rig := newRemoteRowsRig(t)
		tr := rig.newTurn()
		tr.events, tr.previews = closedEvents(
			agentruntime.TextDelta{Text: "answer"}, agentruntime.Done{}, startingImage(1, phone, note), durableImage(2),
		), make(chan agentruntime.Event)
		tr.consumeEvents(rig.ctx)
		tr.finalize(rig.ctx)

		assert.Equal(t, []remoteRow{{role: "user", images: []string{pngURL1, pngURL2}, source: phone, note: note}}, rig.projected(t))
		assert.Equal(t, int64(9001), tr.assistantMsg.ID)
	}
}

func closedEvents(events ...agentruntime.Event) <-chan agentruntime.Event {
	ch := make(chan agentruntime.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch
}

// Given agentred 把没赶上的插话续成下一轮（或补齐重放那一轮），When 它的持久帧以图片开头或带着图片，
// Then 桌面端落下的提问就是那条消息；轮里、轮末再送达的各成一行。
func TestAutonomousTurn_RemoteUserRowsKeepTheirImages(t *testing.T) {
	for _, trigger := range []string{"steer", "catchup"} {
		t.Run(trigger, func(t *testing.T) {
			rig := newRemoteRowsRig(t)
			rig.svc.driveAutonomousTurn(rig.ctx, 100, rig.be, agentruntime.AutonomousTurn{
				Trigger: trigger, Result: &agentruntime.RunResult{},
				Events: closedEvents(
					startingImage(1, phone, ""), durableImage(2), agentruntime.TextDelta{Text: "answer"}, agentruntime.Done{},
					agentruntime.UserMessageEvent{Text: "插一句", SourceDevice: phone}, durableImage(3), agentruntime.TextDelta{Text: "more"}, agentruntime.Done{},
					startingImage(1, phone, agentruntime.SteerNoteSentBeforeStop),
				),
			})
			assert.Equal(t, []remoteRow{
				{role: "user", images: []string{pngURL1, pngURL2}, source: phone},
				{role: "assistant", text: "answer"},
				{role: "user", text: "插一句", images: []string{pngURL3}, source: phone},
				{role: "assistant", text: "more"},
				{role: "user", images: []string{pngURL1}, source: phone, note: agentruntime.SteerNoteSentBeforeStop},
			}, rig.projected(t))
		})
	}
}

// Given 另一台设备看着这条会话，When 一条带图片的插话在轮末送达，
// Then 它收到的持久帧带着图片、来源与注记，图片只过一次线：「已取走」那一帧只说有几张。
func TestDeliveredMessage_AttachedPeerGetsEachImageOnce(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx, _, dbMock := testutils.Database(t)
	dbMock.ExpectBegin()
	dbMock.ExpectCommit()
	sess := chat_entity.Session{ID: 41, ConversationID: convID(41), AgentID: 7, AgentStatus: "running", Status: 1}
	expectRunningPeerSession(t, deps, sess)
	deps.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	deps.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	deps.message.EXPECT().NextSeq(gomock.Any(), int64(41)).Return(3, nil)
	deps.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, m *chat_entity.Message) error {
		assert.Equal(t, "user", m.Role)
		m.ID = 72
		return nil
	})
	sub := newRecordingPeerSubscriber()
	_, err := deps.svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, sub)
	require.NoError(t, err)

	assistant := &chat_entity.Message{ID: 71, SessionID: 41, Role: "assistant", Seq: 2, BlocksJSON: "[]"}
	be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 11, Type: string(engine_profile_entity.TypeClaudeCode)}}
	tr := &turnRun{
		svc: deps.svc, sess: &sess, be: be, assistantMsg: assistant, acc: turn.New(), segmentStart: time.Now(),
		turnCtx: deps.svc.newTurnContext(assistant, &sess, "chat:41:71", be.Type, 0), stream: "chat:41:71",
	}
	tr.dispEmit = &dispatcherEmitter{svc: deps.svc}
	image := cagoblocks.ImageBlock{MediaType: "image/png", Source: cagoblocks.BlobSource{Inline: []byte{1}}}
	tr.applyLive(ctx, agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{
		QueuedID: "q", Blocks: []cagoblocks.ContentBlock{image}, SourcePeer: phone, SourceName: "iPhone", Note: agentruntime.SteerNoteUnconfirmed,
	}}}, false)
	tr.finalize(ctx)

	var taken []agentruntime.ConsumedSteer
	var images []agentruntime.ImageBlockEvent
	require.Eventually(t, func() bool {
		taken, images = nil, nil
		for _, n := range notificationsOf(sub, wire.NotifyEvent) {
			switch ev := n.params.(wire.EventFrame).Event.(type) {
			case agentruntime.SteerConsumed:
				taken = append(taken, ev.Steers...)
			case agentruntime.ImageBlockEvent:
				images = append(images, ev)
			}
		}
		return len(taken) == 1 && len(images) == 1
	}, time.Second, time.Millisecond)
	want := startingImage(1, phone, agentruntime.SteerNoteUnconfirmed)
	want.SourceDeviceName = "iPhone"
	assert.Equal(t, []agentruntime.ImageBlockEvent{want}, images)
	require.Len(t, taken[0].Images(), 1)
	assert.Equal(t, "image/png", taken[0].Images()[0].MediaType)
	assert.Empty(t, taken[0].Images()[0].Source.Inline)
	assert.Equal(t, []byte{1}, image.Source.Inline)
}

// Given 排着的几条都只有图片，其中一条来自手机，When 合成下一轮的提问，
// Then 几张图按先后都在这一行里，来源与注记也在。
func TestMergedSteers_ImageOnlyMessagesKeepImagesSourceAndNote(t *testing.T) {
	image := func(b byte) cagoblocks.ImageBlock {
		return cagoblocks.ImageBlock{MediaType: "image/png", Source: cagoblocks.BlobSource{Inline: []byte{b}}}
	}
	msg, err := mergedSteerUserMessage(&chat_entity.Session{ID: 100}, &engine_profile_entity.Backend{}, []agentruntime.ConsumedSteer{
		{QueuedID: "q1", Blocks: []cagoblocks.ContentBlock{image(1)}},
		{QueuedID: "q2", Blocks: []cagoblocks.ContentBlock{image(2)}, SourcePeer: "sha256:phone", SourceName: "iPhone", Note: agentruntime.SteerNoteUnconfirmed},
	})
	require.NoError(t, err)
	got, err := toChatMessage(msg)
	require.NoError(t, err)
	require.Len(t, got.Blocks, 2)
	assert.Equal(t, "data:image/png;base64,AQ==", got.Blocks[0].Image.DataURL)
	assert.Equal(t, "data:image/png;base64,Ag==", got.Blocks[1].Image.DataURL)
	assert.Equal(t, devicefp.Initiator("sha256:phone"), got.SourceDevice)
	assert.Equal(t, agentruntime.SteerNoteUnconfirmed, got.Note)
}
