package usage

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var mainSeries = Series{Session: "c-1", Name: "claude-opus-5"}

func advance(t *testing.T, store Baselines, key Series, total Tokens, first First) Tokens {
	t.Helper()
	got, err := Advance(context.Background(), store, key, total, first)
	require.NoError(t, err)
	return got
}

func TestAdvance_GivenGrowingTotals_ThenEachReadingYieldsOnlyTheGrowth(t *testing.T) {
	store := NewMemoryBaselines()
	assert.Equal(t, Tokens{Input: 10, Output: 2}, advance(t, store, mainSeries, Tokens{Input: 10, Output: 2}, FirstFromZero))
	assert.Equal(t, Tokens{Input: 5, CacheRead: 100}, advance(t, store, mainSeries, Tokens{Input: 15, Output: 2, CacheRead: 100}, FirstFromZero))
	assert.True(t, advance(t, store, mainSeries, Tokens{Input: 15, Output: 2, CacheRead: 100}, FirstFromZero).IsZero(),
		"同一份累计值重复上报不产生用量")
}

func TestAdvance_GivenAnUnknownHistory_ThenTheFirstReadingIsOnlyRemembered(t *testing.T) {
	store := NewMemoryBaselines()
	assert.True(t, advance(t, store, mainSeries, Tokens{Input: 9000}, FirstIsBaseline).IsZero(), "不把历史总量算到今天")
	assert.Equal(t, Tokens{Input: 7}, advance(t, store, mainSeries, Tokens{Input: 9007}, FirstIsBaseline))
}

func TestAdvance_GivenTheCounterRestarted_ThenTheNewTotalIsTheGrowth(t *testing.T) {
	store := NewMemoryBaselines()
	advance(t, store, mainSeries, Tokens{Input: 100, Output: 50}, FirstFromZero)
	assert.Equal(t, Tokens{Input: 3, Output: 60}, advance(t, store, mainSeries, Tokens{Input: 3, Output: 60}, FirstFromZero),
		"合计变小即重新计数,包括其中比上次大的那几格")
	assert.Equal(t, Tokens{Output: 1}, advance(t, store, mainSeries, Tokens{Input: 3, Output: 61}, FirstFromZero))
}

func TestAdvance_GivenOneBucketShrinksWhileTheTotalGrows_ThenThatBucketIsZero(t *testing.T) {
	store := NewMemoryBaselines()
	advance(t, store, mainSeries, Tokens{Input: 100, Output: 50}, FirstFromZero)
	assert.Equal(t, Tokens{Output: 30}, advance(t, store, mainSeries, Tokens{Input: 90, Output: 80}, FirstFromZero))
}

// 显示口径:变小的那格按 0,之后从新的读数接着算。
func TestGrow_GivenReadingsThatShrink_ThenOnlyGrowthOverTheLastReadingIsShown(t *testing.T) {
	store := NewMemoryBaselines()
	for _, step := range []struct{ now, want Tokens }{
		{Tokens{Input: 100, Output: 50}, Tokens{Input: 100, Output: 50}},
		{Tokens{Input: 3, Output: 60}, Tokens{Output: 10}},
		{Tokens{}, Tokens{}},
		{Tokens{Input: 5, Output: 1}, Tokens{Input: 5, Output: 1}},
	} {
		got, err := Grow(context.Background(), store, mainSeries, step.now)
		require.NoError(t, err)
		assert.Equal(t, step.want, got)
	}
}

func TestAdvance_GivenDifferentSessionsOrNames_ThenTheyDoNotShareABaseline(t *testing.T) {
	store := NewMemoryBaselines()
	advance(t, store, mainSeries, Tokens{Input: 100}, FirstFromZero)
	assert.Equal(t, Tokens{Input: 100}, advance(t, store, Series{Session: "c-2", Name: mainSeries.Name}, Tokens{Input: 100}, FirstFromZero))
	assert.Equal(t, Tokens{Input: 100}, advance(t, store, Series{Session: mainSeries.Session, Name: "other"}, Tokens{Input: 100}, FirstFromZero))
}

// flakyBaselines 让 Load / Save 按需失败。
type flakyBaselines struct {
	*MemoryBaselines
	loadErr, saveErr error
}

func (f *flakyBaselines) Load(ctx context.Context, key Series) (Tokens, bool, error) {
	if f.loadErr != nil {
		return Tokens{}, false, f.loadErr
	}
	return f.MemoryBaselines.Load(ctx, key)
}

func (f *flakyBaselines) Save(ctx context.Context, key Series, total Tokens) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	return f.MemoryBaselines.Save(ctx, key, total)
}

func TestAdvance_GivenTheBaselineCannotBeStored_ThenNothingIsYieldedAndTheNextReadingCatchesUp(t *testing.T) {
	store := &flakyBaselines{MemoryBaselines: NewMemoryBaselines()}
	advance(t, store, mainSeries, Tokens{Input: 10}, FirstFromZero)

	for _, arm := range []func(error){func(e error) { store.saveErr = e }, func(e error) { store.loadErr = e }} {
		arm(errors.New("disk full"))
		got, err := Advance(context.Background(), store, mainSeries, Tokens{Input: 15}, FirstFromZero)
		require.Error(t, err)
		assert.True(t, got.IsZero(), "交出去又没记下基线,下一次就会重复计")
		arm(nil)
	}
	assert.Equal(t, Tokens{Input: 8}, advance(t, store, mainSeries, Tokens{Input: 18}, FirstFromZero))
}
