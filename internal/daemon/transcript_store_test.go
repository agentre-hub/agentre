package daemon

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo/mock_session_repo"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	storeTestConversationID = "conv-1"
	storeTestSessionID      = int64(7)
	storeTestPeer           = devicefp.Initiator("peerA")
)

var errStoreTestBoom = errors.New("boom")

type transcriptStoreFixture struct {
	sqlmock   sqlmock.Sqlmock
	sessions  *mock_session_repo.MockSessionRepo
	messages  *mock_transcript_repo.MockMessageRepo
	frameSeqs *mock_transcript_repo.MockFrameSeqRepo
	usage     *mock_usage_repo.MockUsageRepo
	store     transcriptStore
	reader    durableFrameReader
	purger    transcriptPurger
}

// newTestTranscriptPorts 按 New 的接法造出同一台 daemon 上的写入侧与删除侧。
func newTestTranscriptPorts(gdb *gorm.DB) (transcriptStore, transcriptPurger) {
	backlog := newBacklogMemo()
	return transcriptStore{db: gdb, backlog: backlog, holds: newFrameHolds()}, transcriptPurger{db: gdb, backlog: backlog}
}

// setupTranscriptStoreTest 注入会话、消息与帧台账三个仓储的 mock。事务边界本身落在
// sqlmock 上(StartTurn 的 BEGIN/COMMIT),消息的写入与读回都由 mock 应答。
func setupTranscriptStoreTest(t *testing.T) (context.Context, *transcriptStoreFixture) {
	t.Helper()
	ctrl := gomock.NewController(t)
	ctx, gdb, mock := testutils.Database(t)
	f := &transcriptStoreFixture{
		sqlmock:   mock,
		sessions:  mock_session_repo.NewMockSessionRepo(ctrl),
		messages:  mock_transcript_repo.NewMockMessageRepo(ctrl),
		frameSeqs: mock_transcript_repo.NewMockFrameSeqRepo(ctrl),
		usage:     mock_usage_repo.NewMockUsageRepo(ctrl),
	}
	prevSession, prevMessage, prevFrameSeq := session_repo.Session(), transcript_repo.Message(), transcript_repo.FrameSeq()
	prevUsage := usage_repo.Usage()
	t.Cleanup(func() {
		usage_repo.RegisterUsage(prevUsage)
		session_repo.RegisterSession(prevSession)
		transcript_repo.RegisterMessage(prevMessage)
		transcript_repo.RegisterFrameSeq(prevFrameSeq)
	})
	session_repo.RegisterSession(f.sessions)
	transcript_repo.RegisterMessage(f.messages)
	transcript_repo.RegisterFrameSeq(f.frameSeqs)
	usage_repo.RegisterUsage(f.usage)
	f.usage.EXPECT().ListAfter(gomock.Any(), storeTestConversationID, int64(0)).Return(nil, nil).AnyTimes()
	f.store, f.purger = newTestTranscriptPorts(gdb)
	f.reader = durableFrameReader{db: gdb, holds: f.store.holds}

	f.sessions.EXPECT().LocalID(gomock.Any(), storeTestConversationID).Return(storeTestSessionID, nil).AnyTimes()
	f.messages.EXPECT().NextSeq(gomock.Any(), storeTestSessionID).Return(1, nil).AnyTimes()
	var lastID int64
	f.messages.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, m *transcript_entity.Message) error {
			lastID++
			m.ID = lastID
			return nil
		}).AnyTimes()
	return ctx, f
}

// expectBacklogReads 声明整段读回转录的次数 —— 它就是这组用例要守的东西。
func (f *transcriptStoreFixture) expectBacklogReads(times int) {
	f.messages.EXPECT().List(gomock.Any(), storeTestSessionID).Return([]*transcript_entity.Message{}, nil).Times(times)
}

// startTurn 带着用户那一句开一轮,交回这一轮的 assistant。
func (f *transcriptStoreFixture) startTurn(t *testing.T, ctx context.Context) *transcript_entity.Message {
	t.Helper()
	f.sqlmock.ExpectBegin()
	f.sqlmock.ExpectCommit()
	_, assistant, err := f.store.StartTurn(ctx, storeTestConversationID, "你好", nil, transcript.UserSource{})
	require.NoError(t, err)
	require.NotNil(t, assistant)
	return assistant
}

func (f *transcriptStoreFixture) finishTurn(t *testing.T, ctx context.Context, assistant *transcript_entity.Message) {
	t.Helper()
	f.messages.EXPECT().UpsertBlocks(gomock.Any(), assistant, gomock.Nil(), -1).Return(nil)
	require.NoError(t, f.store.FinishTurn(ctx, assistant, nil, -1))
}

// allocate 给这条消息的一帧取号;allocErr 非空时台账那一侧失败。
func (f *transcriptStoreFixture) allocate(
	t *testing.T, ctx context.Context, msg *transcript_entity.Message, allocErr error,
) {
	t.Helper()
	keys := []transcript.FrameKey{{MessageID: msg.ID, BlockIdx: transcript.MessageDerivedBlockIdx}}
	if allocErr != nil {
		f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, keys).Return(nil, allocErr)
		_, err := f.store.AllocateFrameSeqs(ctx, storeTestSessionID, keys)
		require.Error(t, err)
		return
	}
	f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, keys).Return([]int64{1}, nil)
	_, err := f.store.AllocateFrameSeqs(ctx, storeTestSessionID, keys)
	require.NoError(t, err)
}

// liveTurn 走一遍实时那一轮在转录端口上的完整形状(handlers.turnTranscript):开轮、
// 收口,收口之后那一发取号成功。
func (f *transcriptStoreFixture) liveTurn(t *testing.T, ctx context.Context) {
	t.Helper()
	assistant := f.startTurn(t, ctx)
	f.finishTurn(t, ctx, assistant)
	f.allocate(t, ctx, assistant, nil)
}

// Given 同一进程里这条会话已经完整跑过一轮(开轮时补齐过编号,收口那一发也取到了号);
// When  第二次、第三次开轮;
// Then  不再整段读回转录 —— 历史里已经没有没号的帧。
func TestTranscriptStore_GivenPreviousTurnSettled_WhenStartingLaterTurns_ThenTranscriptIsNotReadBack(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.expectBacklogReads(1)

	f.liveTurn(t, ctx)
	f.liveTurn(t, ctx)
	f.startTurn(t, ctx)

	assert.NoError(t, f.sqlmock.ExpectationsWereMet())
}

// Given 上一轮之后,转录里可能留下了没号的帧;
// When  再开一轮;
// Then  照旧整段读回补齐编号 —— 否则新一轮先占掉小号,历史被编到它后面。
func TestTranscriptStore_GivenPreviousTurnMayLeaveUnnumberedFrames_WhenStartingNextTurn_ThenBacklogIsReadAgain(t *testing.T) {
	cases := []struct {
		name     string
		previous func(t *testing.T, ctx context.Context, f *transcriptStoreFixture)
	}{
		{
			name: "轮内有一批帧取号失败,收口那一发取号成功",
			previous: func(t *testing.T, ctx context.Context, f *transcriptStoreFixture) {
				assistant := f.startTurn(t, ctx)
				f.allocate(t, ctx, assistant, errStoreTestBoom)
				f.finishTurn(t, ctx, assistant)
				f.allocate(t, ctx, assistant, nil)
			},
		},
		{
			name: "收口之后没有人取号(导入回放只落库不发布)",
			previous: func(t *testing.T, ctx context.Context, f *transcriptStoreFixture) {
				assistant := f.startTurn(t, ctx)
				f.finishTurn(t, ctx, assistant)
			},
		},
		{
			name: "轮内取过号但这一轮没有收口",
			previous: func(t *testing.T, ctx context.Context, f *transcriptStoreFixture) {
				assistant := f.startTurn(t, ctx)
				f.allocate(t, ctx, assistant, nil)
			},
		},
		{
			name: "完整跑完一轮之后会话被删",
			previous: func(t *testing.T, ctx context.Context, f *transcriptStoreFixture) {
				f.liveTurn(t, ctx)
				f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
					Return(&session_repo.DaemonSession{ID: storeTestSessionID}, nil)
				f.sqlmock.ExpectExec("DELETE FROM `chat_message_blocks`").
					WithArgs(storeTestSessionID).WillReturnResult(sqlmock.NewResult(0, 2))
				f.frameSeqs.EXPECT().DeleteBySession(gomock.Any(), storeTestSessionID).Return(int64(1), nil)
				f.messages.EXPECT().DeleteFromSeq(gomock.Any(), storeTestSessionID, 0).Return(int64(2), nil)
				_, err := f.purger.DeleteAll(ctx, storeTestPeer, storeTestConversationID)
				require.NoError(t, err)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, f := setupTranscriptStoreTest(t)
			f.expectBacklogReads(2)

			tc.previous(t, ctx, f)
			f.startTurn(t, ctx)

			assert.NoError(t, f.sqlmock.ExpectationsWereMet())
		})
	}
}

// Given 开轮时整段读回转录失败(这一轮报错,没开成);
// When  再开一轮;
// Then  照旧整段读回 —— 没补齐成功的会话不能被记成「已补齐」。
func TestTranscriptStore_GivenBacklogReadFailed_WhenStartingNextTurn_ThenBacklogIsReadAgain(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().List(gomock.Any(), storeTestSessionID).Return(nil, errStoreTestBoom)
	f.expectBacklogReads(1)

	_, _, err := f.store.StartTurn(ctx, storeTestConversationID, "你好", nil, transcript.UserSource{})
	require.ErrorIs(t, err, errStoreTestBoom)
	f.liveTurn(t, ctx)
	f.startTurn(t, ctx)

	assert.NoError(t, f.sqlmock.ExpectationsWereMet())
}

// fakeFrameLedger 是帧台账的内存版:同一位置多次分配时取最大号,号只增不减(同 frameSeqRepo)。
type fakeFrameLedger struct {
	mu   sync.Mutex
	rows []transcript_repo.FrameSeqRow
}

func (l *fakeFrameLedger) load(context.Context, int64) (map[transcript.FrameKey]int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[transcript.FrameKey]int64{}
	for _, row := range l.rows {
		key := transcript.FrameKey{MessageID: row.MessageID, BlockIdx: row.BlockIdx, Ordinal: row.Ordinal}
		out[key] = max(out[key], row.Seq)
	}
	return out, nil
}

func (l *fakeFrameLedger) allocate(_ context.Context, sessionID int64, keys []transcript.FrameKey) ([]int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var latest int64
	for _, row := range l.rows {
		latest = max(latest, row.Seq)
	}
	seqs := make([]int64, 0, len(keys))
	for i, key := range keys {
		seq := latest + int64(i) + 1
		l.rows = append(l.rows, transcript_repo.FrameSeqRow{
			SessionID: sessionID, MessageID: key.MessageID, BlockIdx: key.BlockIdx, Ordinal: key.Ordinal, Seq: seq,
		})
		seqs = append(seqs, seq)
	}
	return seqs, nil
}

// Given 一次拉取已经读完转录(这一刻还看不到实时那一轮刚要落的那条消息),
// When 实时那一轮在拉取给转录编号之前落库并取号(AllocateFrameSeqs),
// Then 拉取交回的页里不会跳过那个号 —— 页内缺的号会被消费方当成「早已被改写的旧号」越过,
// 那一帧随后实时到达时就成了重复帧被丢掉,内容永久缺失。取号要等拉取编完号再进行。
func TestDurableFrameReader_GivenALiveWriterAllocatesDuringAPull_ThenThePageNeverSkipsItsNumber(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	ledger := &fakeFrameLedger{}
	f.frameSeqs.EXPECT().Load(gomock.Any(), storeTestSessionID).DoAndReturn(ledger.load).AnyTimes()
	f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, gomock.Any()).DoAndReturn(ledger.allocate).AnyTimes()
	f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
		Return(&session_repo.DaemonSession{ID: storeTestSessionID, LifecycleState: "idle"}, nil).AnyTimes()

	live := []transcript.FrameKey{{MessageID: 2, BlockIdx: transcript.MessageDerivedBlockIdx}}
	liveDone := make(chan []int64, 1)
	f.messages.EXPECT().List(gomock.Any(), storeTestSessionID).DoAndReturn(
		func(context.Context, int64) ([]*transcript_entity.Message, error) {
			// 读完转录之后、编号之前,实时那一轮给它刚落库的消息 2 取号。
			go func() {
				seqs, err := f.store.AllocateFrameSeqs(ctx, storeTestSessionID, live)
				assert.NoError(t, err)
				liveDone <- seqs
			}()
			select {
			case seqs := <-liveDone:
				liveDone <- seqs
			case <-time.After(200 * time.Millisecond):
			}
			return []*transcript_entity.Message{{ID: 1, SessionID: storeTestSessionID, Role: "assistant", BlocksJSON: "[]"}}, nil
		})

	rows, _, err := durableFrameReader{}.ListSince(ctx, storeTestPeer, storeTestConversationID, 0, 100)
	require.NoError(t, err)
	liveSeqs := <-liveDone

	require.NotEmpty(t, rows)
	for i, row := range rows {
		assert.Equal(t, int64(i+1), row.Seq, "页内的号从游标之后连续排下来")
	}
	require.Len(t, liveSeqs, 1)
	assert.Greater(t, liveSeqs[0], rows[len(rows)-1].Seq, "实时那一帧的号排在这一页之后,随后实时送达")
}

// Given 一轮刚开出来:用户那一句与空回复都落了库、还没取号,而会话行已经读作 idle(收口时它先
// 落回 idle,最后一段随后才落库、发布);
// When  对端来补齐、来探高水位;
// Then  没号的帧既不交出也不编号,留给发布,高水位则已经把它们算上(报低了,对端会以为自己追平了);
//
//	这一轮放开之后,发布没编上的才由补齐编。
func TestDurableFrameReader_GivenATurnStillPublishing_ThenItsUnnumberedFramesAreLeftToIt(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	ledger := &fakeFrameLedger{}
	f.frameSeqs.EXPECT().Load(gomock.Any(), storeTestSessionID).DoAndReturn(ledger.load).AnyTimes()
	f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, gomock.Any()).DoAndReturn(ledger.allocate).AnyTimes()
	f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
		Return(&session_repo.DaemonSession{ID: storeTestSessionID, LifecycleState: "idle"}, nil).AnyTimes()
	var stored []*transcript_entity.Message
	f.messages.EXPECT().List(gomock.Any(), storeTestSessionID).DoAndReturn(
		func(context.Context, int64) ([]*transcript_entity.Message, error) { return stored, nil }).AnyTimes()
	pull := func() []int64 {
		rows, _, err := f.reader.ListSince(ctx, storeTestPeer, storeTestConversationID, 0, 100)
		require.NoError(t, err)
		seqs := make([]int64, 0, len(rows))
		for _, row := range rows {
			seqs = append(seqs, row.Seq)
		}
		return seqs
	}

	f.sqlmock.ExpectBegin()
	f.sqlmock.ExpectCommit()
	user, assistant, err := f.store.StartTurn(ctx, storeTestConversationID, "你好", nil, transcript.UserSource{})
	require.NoError(t, err)
	stored = []*transcript_entity.Message{user, assistant}

	assert.Empty(t, pull())
	latest, err := f.reader.LatestSeq(ctx, storeTestPeer, storeTestConversationID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), latest)

	seqs, err := f.store.AllocateFrameSeqs(ctx, storeTestSessionID, []transcript.FrameKey{{MessageID: user.ID}})
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, seqs)
	assert.Equal(t, []int64{1}, pull(), "发布编过号的照常补得到")

	f.store.ReleaseFrames(storeTestSessionID)
	assert.Equal(t, []int64{1, 2}, pull(), "发布没编上的,放开之后由补齐编")
}

// Given 开轮的建行事务失败;Then 没有哪一轮占着编号,补齐照常给没号的帧编号。
func TestTranscriptStore_GivenOpeningTheTurnFails_ThenNumberingIsNotHeld(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.expectBacklogReads(1)
	f.sqlmock.ExpectBegin().WillReturnError(errStoreTestBoom)

	_, _, err := f.store.StartTurn(ctx, storeTestConversationID, "你好", nil, transcript.UserSource{})

	require.ErrorIs(t, err, errStoreTestBoom)
	assert.False(t, f.store.holds.active(storeTestSessionID))
}

// Given 一条投影出 4 个持久帧的会话;
// When  按不同游标与 limit 翻页补齐;
// Then  每页只交游标之后的前 limit 帧、按 seq 升序,hasMore 只在 limit 之后**还有**帧时
//
//	为真 —— 剩下恰好 limit 帧的那一页是最后一页(差一错位会让客户端多拉一次空页,或
//	漏掉最后一帧)。每一行都带着这一帧自己的通知。
func TestDurableFrameReader_GivenAFourFrameSession_WhenPaging_ThenEachPageIsTheNextLimitFramesAndHasMoreMeansMoreRemain(t *testing.T) {
	cases := []struct {
		name     string
		cursor   int64
		limit    int
		wantSeqs []int64
		wantMore bool
	}{
		{name: "从头翻,后面还有", cursor: 0, limit: 3, wantSeqs: []int64{1, 2, 3}, wantMore: true},
		{name: "剩下恰好 limit 帧", cursor: 1, limit: 3, wantSeqs: []int64{2, 3, 4}, wantMore: false},
		{name: "剩下不足 limit 帧", cursor: 2, limit: 3, wantSeqs: []int64{3, 4}, wantMore: false},
		{name: "游标已追平", cursor: 4, limit: 3, wantSeqs: nil, wantMore: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, f := setupTranscriptStoreTest(t)
			ledger := &fakeFrameLedger{}
			f.frameSeqs.EXPECT().Load(gomock.Any(), storeTestSessionID).DoAndReturn(ledger.load).AnyTimes()
			f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, gomock.Any()).DoAndReturn(ledger.allocate).AnyTimes()
			f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
				Return(&session_repo.DaemonSession{ID: storeTestSessionID, LifecycleState: "idle"}, nil)
			messages := make([]*transcript_entity.Message, 0, 4)
			for id := int64(1); id <= 4; id++ {
				messages = append(messages, &transcript_entity.Message{ID: id, SessionID: storeTestSessionID, Seq: int(id), Role: "assistant", BlocksJSON: "[]"})
			}
			f.messages.EXPECT().List(gomock.Any(), storeTestSessionID).Return(messages, nil)

			rows, hasMore, err := durableFrameReader{}.ListSince(ctx, storeTestPeer, storeTestConversationID, tc.cursor, tc.limit)

			require.NoError(t, err)
			var seqs []int64
			for _, row := range rows {
				seqs = append(seqs, row.Seq)
				require.NotNil(t, row.Notification, "seq %d 这一行必须带上它自己那一帧的通知", row.Seq)
				assert.Equal(t, storeTestConversationID, protowire.NotificationConversationID(row.Notification))
			}
			assert.Equal(t, tc.wantSeqs, seqs)
			assert.Equal(t, tc.wantMore, hasMore)
		})
	}
}

// Given 一条编过号的会话(台账里有行);
// When  补齐问它现存最老的 seq;
// Then  报 1,且不读回、不投影整段转录。
//
// session.pull 每一页都先问它,投影整段转录只为得出「有没有帧」会让一次全量补齐对转录
// 做 O(页数) 遍投影。
//
// 1 是这个答案能取的最大值:号从 1 起、永不回收,台账里只要有一行,1 就不会高于现存
// 任何一帧的号 —— 下界报高了,客户端会把真实存在的行当成已被回收的区间跳过。
func TestDurableFrameReader_GivenANumberedSession_WhenAskedForTheOldestSeq_ThenReportsOneWithoutReadingTheTranscript(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
		Return(&session_repo.DaemonSession{ID: storeTestSessionID, LifecycleState: "running"}, nil)
	f.frameSeqs.EXPECT().HasAny(gomock.Any(), storeTestSessionID).Return(true, nil)

	oldest, err := durableFrameReader{}.OldestSeq(ctx, storeTestPeer, storeTestConversationID)

	require.NoError(t, err)
	assert.Equal(t, int64(1), oldest)
}

// Given 一条还没发过任何号的会话(可能已有消息,只是还没人补齐过它);
// When  问它现存最老的 seq;
// Then  报 0(= 不知道),而不是猜一个号 —— 这一页随后的 ListSince 才给它编号。
func TestDurableFrameReader_GivenASessionWithoutAnyNumberedFrame_WhenAskedForTheOldestSeq_ThenReportsZero(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
		Return(&session_repo.DaemonSession{ID: storeTestSessionID, LifecycleState: "idle"}, nil)
	f.frameSeqs.EXPECT().HasAny(gomock.Any(), storeTestSessionID).Return(false, nil)

	oldest, err := durableFrameReader{}.OldestSeq(ctx, storeTestPeer, storeTestConversationID)

	require.NoError(t, err)
	assert.Equal(t, int64(0), oldest)
}

// Given 这台机器上没有这条会话;When 问它现存最老的 seq;Then 0、不报错,也不去碰台账。
func TestDurableFrameReader_GivenAnUnknownSession_WhenAskedForTheOldestSeq_ThenReportsZeroWithoutError(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).Return(nil, nil)

	oldest, err := durableFrameReader{}.OldestSeq(ctx, storeTestPeer, storeTestConversationID)

	require.NoError(t, err)
	assert.Equal(t, int64(0), oldest)
}

// Given 读台账失败;When 问它现存最老的 seq;Then 把错误交出去(Pull 自己按 0 处理)。
func TestDurableFrameReader_GivenTheLedgerProbeFails_WhenAskedForTheOldestSeq_ThenReturnsTheError(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.sessions.EXPECT().Find(gomock.Any(), storeTestPeer, storeTestConversationID).
		Return(&session_repo.DaemonSession{ID: storeTestSessionID, LifecycleState: "idle"}, nil)
	f.frameSeqs.EXPECT().HasAny(gomock.Any(), storeTestSessionID).Return(false, errStoreTestBoom)

	_, err := durableFrameReader{}.OldestSeq(ctx, storeTestPeer, storeTestConversationID)

	require.ErrorIs(t, err, errStoreTestBoom)
}
