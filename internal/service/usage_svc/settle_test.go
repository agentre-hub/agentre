package usage_svc

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
)

// storage 是两张表在内存里的样子,由 mock 读写;Atomically 失败时整个退回事务前。
type storage struct {
	rows      []usage_entity.Record
	baselines map[usage.Series]usage.Tokens
	// failAppendAt 让第几次入账失败(从 1 数),0 = 都成功;failSave 让基线写不进去。
	failAppendAt, appends int
	failSave              bool
}

func newStorage(t *testing.T) (*storage, UsageLedger) {
	t.Helper()
	s := &storage{baselines: map[usage.Series]usage.Tokens{}}
	ctrl := gomock.NewController(t)
	repo, baseline := mock_usage_repo.NewMockUsageRepo(ctrl), mock_usage_repo.NewMockBaselineRepo(ctrl)
	oldRepo, oldBaseline := usage_repo.Usage(), usage_repo.Baseline()
	usage_repo.RegisterUsage(repo)
	usage_repo.RegisterBaseline(baseline)
	t.Cleanup(func() { usage_repo.RegisterUsage(oldRepo); usage_repo.RegisterBaseline(oldBaseline) })

	repo.EXPECT().Append(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rows []*usage_entity.Record) error {
		if s.appends++; s.appends == s.failAppendAt {
			return errors.New("disk full")
		}
		for _, r := range rows {
			if !s.has(r.DedupeID) {
				s.rows = append(s.rows, *r)
			}
		}
		return nil
	}).AnyTimes()
	repo.EXPECT().MainTotals(gomock.Any(), "conv-1", "claudecode").DoAndReturn(func(context.Context, string, string) (map[string]usage.Tokens, error) {
		out := map[string]usage.Tokens{}
		for _, r := range s.rows {
			if !r.Subagent {
				out[r.Model] = out[r.Model].Plus(usage.Tokens{Input: r.InputTokens, Output: r.OutputTokens})
			}
		}
		return out, nil
	}).AnyTimes()
	repo.EXPECT().Atomically(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		rows, baselines := s.rows, maps.Clone(s.baselines)
		if err := fn(ctx); err != nil {
			s.rows, s.baselines = rows, baselines
			return err
		}
		return nil
	}).AnyTimes()
	baseline.EXPECT().Load(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key usage.Series) (usage.Tokens, bool, error) {
		v, ok := s.baselines[key]
		return v, ok, nil
	}).AnyTimes()
	baseline.EXPECT().Save(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key usage.Series, v usage.Tokens) error {
		if s.failSave {
			return errors.New("baseline locked")
		}
		s.baselines[key] = v
		return nil
	}).AnyTimes()
	return s, &usageLedger{now: func() time.Time { return time.UnixMilli(1_766_000_000_123) }}
}

func (s *storage) has(id string) bool {
	for _, r := range s.rows {
		if r.DedupeID == id {
			return true
		}
	}
	return false
}

// spent 合计账上的输入,按主线 / 子代理分开。
func (s *storage) spent() (mainLine, subagents int64) {
	for _, r := range s.rows {
		if r.Subagent {
			subagents += r.InputTokens
		} else {
			mainLine += r.InputTokens
		}
	}
	return mainLine, subagents
}

const opus = "claude-opus-5-6"

func mainCall(id string, input int64) usage.Entry {
	return usage.Entry{DedupeID: id, Model: opus, Tokens: usage.Tokens{Input: input}}
}

// reading 是进程 p 的第 seq 份读数:累计 total,这段时间开始时是 before。
func reading(seq int, before, total int64, calls ...usage.Entry) usage.Entry {
	return usage.Entry{DedupeID: "r" + string(rune('0'+seq)), Reading: &usage.Reading{
		Process: "p", Seq: seq, FromZero: true, Subagents: true, Main: calls,
		Models: []usage.ModelTotal{{Model: opus, Total: usage.Tokens{Input: total}, Before: &usage.Tokens{Input: before}}},
	}}
}

func TestRecord_GivenAReading_ThenTheSubagentsShareIsBookedWithAttribution(t *testing.T) {
	s, ledger := newStorage(t)
	call := mainCall("m1", 30)
	require.NoError(t, ledger.Record(context.Background(), by, []usage.Entry{call}))
	require.NoError(t, ledger.Record(context.Background(), by, []usage.Entry{reading(1, 0, 100, call)}))
	require.Len(t, s.rows, 2)
	assert.Equal(t, usage_entity.Record{
		ConversationID: "conv-1", DedupeID: "r1/" + opus, AgentSyncID: "agent-s", ProjectSyncID: "project-s", ProjectID: 4,
		BackendType: "claudecode", DeviceFingerprint: "sha256:box", Createtime: 1_766_000_000_123,
		Model: opus, Subagent: true, InputTokens: 70,
	}, s.rows[1])
}

func TestSettle_ReturnsWhatItBooked(t *testing.T) {
	_, ledger := newStorage(t)
	got, err := ledger.Settle(context.Background(), by, reading(1, 0, 100, mainCall("m1", 30)))
	require.NoError(t, err)
	assert.Equal(t, []usage.Entry{{DedupeID: "r1/" + opus, Model: opus, Subagent: true, Tokens: usage.Tokens{Input: 70}}}, got)
}

// 主线那一笔当时没写进去:读数带着它,补记后再结算,不会算成子代理的。
func TestSettle_GivenAMainCallThatWasNeverBooked_ThenItIsBookedFirst(t *testing.T) {
	s, ledger := newStorage(t)
	_, err := ledger.Settle(context.Background(), by, reading(1, 0, 100, mainCall("m1", 30)))
	require.NoError(t, err)
	mainLine, subagents := s.spent()
	assert.Equal(t, []int64{30, 70}, []int64{mainLine, subagents})
}

// Given 结算的任何一步写不进去(或进程死在中间), Then 基线与账本都停在原处,下一份读数把这一段
// 补上:不重复,也不丢。
func TestSettle_GivenAnyWriteFails_ThenTheNextReadingBooksExactlyWhatWasMissed(t *testing.T) {
	for name, breakIt := range map[string]func(*storage){
		"主线入账失败":  func(s *storage) { s.failAppendAt = s.appends + 1 },
		"子代理入账失败": func(s *storage) { s.failAppendAt = s.appends + 2 },
		"基线写不进去":  func(s *storage) { s.failSave = true },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, ledger := newStorage(t)
			_, err := ledger.Settle(ctx, by, reading(1, 0, 100, mainCall("m1", 30)))
			require.NoError(t, err)

			require.NoError(t, ledger.Record(ctx, by, []usage.Entry{mainCall("m2", 10)}))
			breakIt(s)
			_, err = ledger.Settle(ctx, by, reading(2, 100, 200, mainCall("m2", 10)))
			require.Error(t, err)
			mainLine, subagents := s.spent()
			assert.Equal(t, []int64{40, 70}, []int64{mainLine, subagents})

			s.failSave = false
			_, err = ledger.Settle(ctx, by, reading(3, 200, 260, mainCall("m3", 20)))
			require.NoError(t, err)
			mainLine, subagents = s.spent()
			assert.Equal(t, []int64{60, 200}, []int64{mainLine, subagents}, "合计等于累计值 260")
		})
	}
}

// 用户轮与自主续轮各由自己的 goroutine 消费:晚到的旧读数不能被当成「计数退回去了」。
func TestSettle_GivenReadingsArriveOutOfOrder_ThenTheOlderOneAddsNothing(t *testing.T) {
	ctx := context.Background()
	s, ledger := newStorage(t)
	_, err := ledger.Settle(ctx, by, reading(2, 100, 200, mainCall("m2", 10)))
	require.NoError(t, err)
	got, err := ledger.Settle(ctx, by, reading(1, 0, 100, mainCall("m1", 30)))
	require.NoError(t, err)
	assert.Empty(t, got)
	mainLine, _ := s.spent()
	assert.Equal(t, int64(40), mainLine, "它带来的主线调用照记")

	next := reading(1, 200, 240) // 换了一个进程,次序从头数
	next.DedupeID, next.Reading.Process = "other", "p2"
	got, err = ledger.Settle(ctx, by, next)
	require.NoError(t, err)
	assert.Len(t, got, 1)
	mainLine, subagents := s.spent()
	assert.Equal(t, int64(240), mainLine+subagents, "合计仍等于累计值")
}

func TestSettle_GivenNoConversationOrIdentity_ThenItIsRefused(t *testing.T) {
	_, ledger := newStorage(t)
	_, err := ledger.Settle(context.Background(), Attribution{}, reading(1, 0, 100))
	require.ErrorContains(t, err, "conversation id")
	anonymous := reading(1, 0, 100)
	anonymous.DedupeID = ""
	_, err = ledger.Settle(context.Background(), by, anonymous)
	require.ErrorContains(t, err, "dedupe id")
}

func TestSessionTotals_ReadsTheLedger(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	repo.EXPECT().SessionTotals(ctx, "conv-1").Return(usage.Tokens{Input: 7}, nil)
	got, err := ledger.SessionTotals(ctx, "conv-1")
	require.NoError(t, err)
	assert.Equal(t, usage.Tokens{Input: 7}, got)

	repo.EXPECT().SessionTotals(ctx, "conv-1").Return(usage.Tokens{}, errors.New("locked"))
	_, err = ledger.SessionTotals(ctx, "conv-1")
	require.ErrorContains(t, err, "locked")
}
