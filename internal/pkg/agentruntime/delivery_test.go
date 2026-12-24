package agentruntime_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func TestDeliveryProfile_Resolve(t *testing.T) {
	const insert, after, now = agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow
	img := []blocks.ContentBlock{&blocks.ImageBlock{Source: blocks.BlobSource{Inline: []byte{1}}}}
	all := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{insert, after, now}}
	allImages := all
	allImages.ImagesMidTurn = true
	queueOnly := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{after, now}}
	insertOnly := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{insert}}

	for name, tc := range map[string]struct {
		profile agentruntime.DeliveryProfile
		mode    agentruntime.DeliveryMode
		blocks  []blocks.ContentBlock
		want    agentruntime.DeliveryMode
		err     error
	}{
		"default inserts":                          {profile: all, want: insert},
		"default waits when it cannot insert":      {profile: queueOnly, want: after},
		"explicit mode is kept":                    {profile: all, mode: after, want: after},
		"undeclared mode is refused":               {profile: queueOnly, mode: insert, err: agentruntime.ErrUnsupported},
		"unknown mode is refused":                  {profile: all, mode: "soon", err: agentruntime.ErrUnsupported},
		"image waits when the turn cannot take it": {profile: all, mode: insert, blocks: img, want: after},
		"image is inserted when the turn takes it": {profile: allImages, mode: insert, blocks: img, want: insert},
		"image keeps now":                          {profile: all, mode: now, blocks: img, want: now},
		"image is never dropped to text":           {profile: insertOnly, blocks: img, err: agentruntime.ErrUnsupported},
		"no profile means no delivery":             {err: agentruntime.ErrUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.profile.Resolve(agentruntime.SteerRequest{Mode: tc.mode, Blocks: tc.blocks})
			assert.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// preemptRig 是一轮在跑的 runtime：mu 同时护着「有没有在飞的一轮」与队列。
type preemptRig struct {
	mu   sync.Mutex
	held *agentruntime.NextTurnSteers
	turn *agentruntime.TurnPreempt
}

func newPreemptRig() *preemptRig {
	return &preemptRig{
		held: agentruntime.NewNextTurnSteers(engine_profile_entity.TypeACP),
		turn: agentruntime.NewTurnPreempt(),
	}
}

func (r *preemptRig) now(id string, stop func() error) error {
	return agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		if r.turn == nil {
			return nil, nil, agentruntime.ErrNoActiveTurn
		}
		r.held.HoldNow(1, agentruntime.SteerRequest{QueuedID: id, Text: id})
		return r.turn, func() { r.held.Withdraw(1, id) }, nil
	}, stop)
}

// end 按 runtime 的收尾次序走：先摘掉在飞的一轮，再定这一轮怎么收场。
func (r *preemptRig) end(stopErr error, userStopped bool) *agentruntime.RunResult {
	r.mu.Lock()
	turn := r.turn
	r.turn = nil
	r.mu.Unlock()
	result := &agentruntime.RunResult{StopErr: stopErr}
	turn.Settle(result, userStopped)
	return result
}

func (r *preemptRig) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return texts(r.held.Take(1))
}

func TestStopAndResend_EndsThePreemptedTurnWithoutAnError(t *testing.T) {
	r := newPreemptRig()
	require.NoError(t, r.now("n", func() error { return nil }))
	result := r.end(errors.New("canceled"), false)
	assert.True(t, result.Preempted)
	assert.NoError(t, result.StopErr, "宿主只在没有错误时才续下一轮")
	assert.Equal(t, []string{"n"}, r.take())
	assert.Empty(t, r.take())
}

func TestStopAndResend_UserStopWins(t *testing.T) {
	r := newPreemptRig()
	require.NoError(t, r.now("n", func() error { return nil }))
	result := r.end(agentruntime.ErrAborted, true)
	assert.False(t, result.Preempted)
	assert.ErrorIs(t, result.StopErr, agentruntime.ErrAborted)
}

func TestStopAndResend_OnlyOneStopPerTurn(t *testing.T) {
	r := newPreemptRig()
	stops := 0
	stop := func() error { stops++; return nil }
	require.NoError(t, r.now("n1", stop))
	require.NoError(t, r.now("n2", stop))
	assert.Equal(t, 1, stops)
	assert.True(t, r.end(nil, false).Preempted)
	assert.Equal(t, []string{"n1", "n2"}, r.take())
}

func TestStopAndResend_FailedStopTakesTheMessageBack(t *testing.T) {
	r := newPreemptRig()
	boom := errors.New("write failed")
	require.ErrorIs(t, r.now("n", func() error { return boom }), boom)
	result := r.end(nil, false)
	assert.False(t, result.Preempted)
	assert.Empty(t, r.take(), "告诉用户没发出去的，不能又自己跑起来")
}

// 引擎说已经没有轮可停：这一轮自己先结束了，消息已经收下，照样作为下一轮发出。
func TestStopAndResend_TurnAlreadyEndingStillResends(t *testing.T) {
	r := newPreemptRig()
	require.NoError(t, r.now("n", func() error { return agentruntime.ErrNoActiveTurn }))
	result := r.end(errors.New("upstream exploded"), false)
	assert.True(t, result.Preempted)
	assert.NoError(t, result.StopErr)
	assert.Equal(t, []string{"n"}, r.take())
}

// 停止还在下发时这一轮自己结束了：收尾要等那次下发落地，否则它会打在接着开的下一轮上。
func TestStopAndResend_TurnEndWaitsForTheStopInFlight(t *testing.T) {
	r := newPreemptRig()
	entered, release := make(chan struct{}), make(chan struct{})
	sent := make(chan error, 1)
	go func() { sent <- r.now("n", func() error { close(entered); <-release; return nil }) }()
	<-entered

	ended := make(chan *agentruntime.RunResult, 1)
	go func() { ended <- r.end(nil, false) }()
	select {
	case <-ended:
		t.Fatal("停止还没落地，这一轮就收尾了")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	assert.True(t, (<-ended).Preempted)
	require.NoError(t, <-sent)
	assert.Equal(t, []string{"n"}, r.take())
}

func TestStopAndResend_NoTurnToStop(t *testing.T) {
	r := newPreemptRig()
	r.turn = nil
	stop := func() error { t.Error("没有轮可停"); return nil }
	assert.ErrorIs(t, r.now("n", stop), agentruntime.ErrNoActiveTurn)
	// 两轮之间的交接空档：消息留在队里就行。
	assert.NoError(t, agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		return nil, nil, nil
	}, stop))
}
