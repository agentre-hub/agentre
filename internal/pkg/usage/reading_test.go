package usage

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// book 是一本按去重标识记账的内存账本,照 usage_svc 的次序用 Settle:先记下读数带来的主线
// 调用,再结算。
type book struct {
	store Baselines
	seen  map[string]bool
	rows  []Entry
}

func newBook() *book { return &book{store: NewMemoryBaselines(), seen: map[string]bool{}} }

func (b *book) add(entries ...Entry) {
	for _, e := range entries {
		if !b.seen[e.DedupeID] {
			b.seen[e.DedupeID] = true
			b.rows = append(b.rows, e)
		}
	}
}

func (b *book) main() map[string]Tokens {
	out := map[string]Tokens{}
	for _, e := range b.rows {
		if !e.Subagent {
			out[e.Model] = out[e.Model].Plus(e.Tokens)
		}
	}
	return out
}

// settle 结算一份读数并入账,交回这次新记的(不含随读数带来的主线调用)。
func (b *book) settle(t *testing.T, id string, r Reading) []Entry {
	t.Helper()
	b.add(r.Main...)
	got, err := Settle(context.Background(), b.store, "conv", id, r, b.main())
	require.NoError(t, err)
	b.add(got...)
	return got
}

const opus = "claude-opus-5-6"

func tok(in, out int64) Tokens { return Tokens{Input: in, Output: out} }

func call(id, model string, tk Tokens) Entry { return Entry{DedupeID: id, Model: model, Tokens: tk} }

func total(model string, tk Tokens, before ...Tokens) ModelTotal {
	m := ModelTotal{Model: model, Total: tk}
	if len(before) > 0 {
		m.Before = &before[0]
	}
	return m
}

func sub(id, model string, tk Tokens) Entry {
	return Entry{DedupeID: id, Model: model, Subagent: true, Tokens: tk}
}

// 本机实测(Claude Code 2.1.355):第二轮带一个子代理。累计值从 (2,181,12250,14436) 涨到
// (10,1164,84232,34923),主线两次调用,剩下的正好是子代理那两次请求。
func TestSettle_GivenARealTurnWithASubagent_ThenTheRemainderIsTheSubagents(t *testing.T) {
	b := newBook()
	first := Tokens{Input: 2, Output: 181, CacheRead: 12250, CacheWrite1h: 14436}
	assert.Empty(t, b.settle(t, "r1", Reading{
		FromZero: true, Models: []ModelTotal{total("claude-haiku-5-5", first, Tokens{})},
		Main: []Entry{call("m1", "claude-haiku-5-5", first)},
	}))
	got := b.settle(t, "r2", Reading{
		FromZero: true, Subagents: true,
		Models: []ModelTotal{total("claude-haiku-5-5",
			Tokens{Input: 10, Output: 1164, CacheRead: 84232, CacheWrite5m: 19637, CacheWrite1h: 15286}, first)},
		Main: []Entry{
			call("m2", "claude-haiku-5-5", Tokens{Input: 2, Output: 162, CacheRead: 26686, CacheWrite1h: 279}),
			call("m3", "claude-haiku-5-5", Tokens{Input: 2, Output: 3, CacheRead: 26965, CacheWrite1h: 571}),
		},
	})
	assert.Equal(t, []Entry{sub("r2/claude-haiku-5-5", "claude-haiku-5-5",
		Tokens{Input: 4, Output: 818, CacheRead: 18331, CacheWrite5m: 19637})}, got)
}

func TestSettle_GivenASessionOlderThanTheLedger_ThenTheFirstReadingIsOnlyABaseline(t *testing.T) {
	b := newBook()
	got := b.settle(t, "r1", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(9000, 900), tok(8000, 800))},
		Main: []Entry{call("m1", opus, tok(100, 10))},
	})
	assert.Empty(t, got, "历史总量与这一轮的子代理都不计")
	got = b.settle(t, "r2", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(9500, 950), tok(9000, 900))},
		Main: []Entry{call("m2", opus, tok(100, 10))},
	})
	assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(400, 40))}, got)
}

// 新会话的第一轮没等到收尾帧进程就退出了:起点已经记下,恢复后的第一份读数不被当成「升级前
// 就存在」,两轮的子代理都补上。
func TestSettle_GivenANewSessionWhoseFirstTurnHadNoReading_ThenTheNextOneCatchesUp(t *testing.T) {
	b := newBook()
	assert.Empty(t, b.settle(t, "start", Reading{FromZero: true}))
	b.add(call("m1", opus, tok(100, 10)))
	got := b.settle(t, "r1", Reading{
		Models: []ModelTotal{total(opus, tok(450, 45), tok(300, 30))},
		Main:   []Entry{call("m2", opus, tok(50, 5))},
	})
	assert.Equal(t, []Entry{sub("r1/"+opus, opus, tok(300, 30))}, got)
}

func TestSettle_GivenATurnWithoutAReading_ThenTheNextReadingPicksItUp(t *testing.T) {
	b := newBook()
	b.settle(t, "r1", Reading{FromZero: true, Models: []ModelTotal{total(opus, tok(10, 1), Tokens{})}, Main: []Entry{call("m1", opus, tok(10, 1))}})
	b.add(call("m2", opus, tok(20, 2))) // 这一轮被停掉,没有收尾
	got := b.settle(t, "r2", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(100, 10), tok(10, 1))},
		Main: []Entry{call("m3", opus, tok(30, 3))},
	})
	assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(40, 4))}, got)
}

func TestSettle_GivenTheCounterRestarted_ThenTheReadingIsThisTurnsTotal(t *testing.T) {
	b := newBook()
	b.settle(t, "r1", Reading{FromZero: true, Models: []ModelTotal{total(opus, tok(1000, 100), Tokens{})}, Main: []Entry{call("m1", opus, tok(1000, 100))}})
	got := b.settle(t, "r2", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(70, 7))},
		Main: []Entry{call("m2", opus, tok(30, 3))},
	})
	assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(40, 4))}, got)
}

// 实测:进程被强杀后,恢复出来的累计值退回上次正常退出时的数,不是 0。照「变小就取整个累计值」
// 会把退回点之前的历史全算成这一轮的子代理。
func TestSettle_GivenAKilledProcessRolledTheCounterBack_ThenOnlyWhatCameAfterTheRollbackCounts(t *testing.T) {
	for name, now := range map[string]Tokens{"仍比上次小": tok(1100, 110), "已经超过上次": tok(5000, 500)} {
		t.Run(name, func(t *testing.T) {
			b := newBook()
			b.settle(t, "r1", Reading{FromZero: true, Models: []ModelTotal{total(opus, tok(1200, 120), Tokens{})}, Main: []Entry{call("m1", opus, tok(1200, 120))}})
			b.add(call("killed", opus, tok(60, 6))) // 随进程一起没了,CLI 不再记得它
			back := tok(1000, 100)
			got := b.settle(t, "r2", Reading{
				Subagents: true, Models: []ModelTotal{total(opus, now, back)},
				Main: []Entry{call("m2", opus, tok(30, 3))},
			})
			assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(now.Input-back.Input-30, now.Output-back.Output-3))}, got)
		})
	}
}

func TestSettle_GivenAForkedSession_ThenTheSourcesTotalIsNotCounted(t *testing.T) {
	src := tok(9000, 900)
	r := Reading{Forked: true, Subagents: true, Models: []ModelTotal{total(opus, tok(9100, 910), src)}, Main: []Entry{call("m1", opus, tok(60, 6))}}
	assert.Equal(t, []Entry{sub("r1/"+opus, opus, tok(40, 4))}, newBook().settle(t, "r1", r))

	r.Models[0].Before = nil // CLI 不报这一轮花了多少:分不出哪些是源会话的,只记基线
	b := newBook()
	assert.Empty(t, b.settle(t, "r1", r))
	assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(5, 5))}, b.settle(t, "r2", Reading{
		Forked: true, Subagents: true, Models: []ModelTotal{total(opus, tok(9105, 915), tok(9100, 910))},
	}))
}

func TestSettle_GivenTheSameReadingTwice_ThenNothingIsAdded(t *testing.T) {
	b := newBook()
	r := Reading{FromZero: true, Subagents: true, Models: []ModelTotal{total(opus, tok(100, 10), Tokens{})}, Main: []Entry{call("m1", opus, tok(40, 4))}}
	b.settle(t, "r1", r)
	rows := len(b.rows)
	r.Models[0].Before = &r.Models[0].Total
	b.settle(t, "r1", r)
	assert.Len(t, b.rows, rows)
}

func TestSettle_GivenLessThanTheMainLine_ThenItIsZeroNotNegative(t *testing.T) {
	b := newBook()
	assert.Empty(t, b.settle(t, "r1", Reading{
		FromZero: true, Subagents: true, Models: []ModelTotal{total(opus, tok(100, 10), Tokens{})}, Main: []Entry{call("m1", opus, tok(120, 12))},
	}))
	got := b.settle(t, "r2", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(200, 50), tok(100, 10))}, Main: []Entry{call("m2", opus, tok(130, 12))},
	})
	assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(0, 28))}, got, "负的那一格按 0,其余照算")
}

// 累计值与逐次调用对同一个模型的叫法不同:按同一个模型抵扣,不重复计。
func TestSettle_GivenTheModelIsNamedDifferently_ThenTheMainLineIsNotCountedTwice(t *testing.T) {
	cases := []struct {
		name, counted, called, requested, want string
	}{
		{name: "[1m] 标记", counted: "claude-opus-4-7[1m]", called: "claude-opus-4-7", want: "claude-opus-4-7"},
		{name: "日期后缀", counted: "claude-haiku-4-5", called: "claude-haiku-4-5-20251001", want: "claude-haiku-4-5-20251001"},
		{name: "厂商前缀与大小写", counted: "z-ai/glm-5.4", called: "GLM-5.4", want: "GLM-5.4"},
		{name: "中转报了完全不同的名字", counted: "claude-opus-5-6", called: "relay-large", requested: "claude-opus-5-6[1m]", want: "claude-opus-5-6"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newBook()
			got := b.settle(t, "r1", Reading{
				FromZero: true, Subagents: true, MainModel: tc.requested,
				Models: []ModelTotal{total("other-sub", tok(9000, 900), Tokens{}), total(tc.counted, tok(100, 10), Tokens{})},
				Main:   []Entry{call("m1", tc.called, tok(60, 6))},
			})
			require.Len(t, got, 2)
			assert.Equal(t, tc.want, got[0].Model)
			assert.Equal(t, tok(40, 4), got[0].Tokens)
			assert.Equal(t, tok(9000, 900), got[1].Tokens, "别的模型不受影响")
		})
	}
}

// 对不上名字、也不知道请求的是哪个模型:从涨得最多的那个里扣,总量仍然对。
func TestSettle_GivenAnUnknownMainModel_ThenItIsTakenFromTheLargestGrowth(t *testing.T) {
	got := newBook().settle(t, "r1", Reading{
		FromZero: true, Subagents: true,
		Models: []ModelTotal{total("a", tok(10, 1), Tokens{}), total("b", tok(100, 10), Tokens{})},
		Main:   []Entry{call("m1", "relay-large", tok(90, 9))},
	})
	assert.Equal(t, []Entry{sub("r1/a", "a", tok(10, 1)), sub("r1/b", "b", tok(10, 1))}, got)
}

// 两种写法是同一个模型:合成一笔,不各结一次。
func TestSettle_GivenTwoSpellingsOfOneModel_ThenTheyAreSettledTogether(t *testing.T) {
	got := newBook().settle(t, "r1", Reading{
		FromZero: true, Subagents: true,
		Models: []ModelTotal{total("claude-opus-4-6", tok(30, 3), Tokens{}), total("claude-opus-4-6[1m]", tok(70, 7), Tokens{})},
		Main:   []Entry{call("m1", "claude-opus-4-6", tok(60, 6))},
	})
	assert.Equal(t, []Entry{sub("r1/claude-opus-4-6", "claude-opus-4-6", tok(40, 4))}, got)
}

// 这段时间没有子代理:剩下的是 CLI 自己的调用(生成标题),或主线被打断的那次调用只报了占位
// 输出、累计值里才是真实输出。都不是子代理花的,补记在主线名下。
func TestSettle_GivenNoSubagentRan_ThenTheRemainderBelongsToTheMainLine(t *testing.T) {
	b := newBook()
	got := b.settle(t, "r1", Reading{
		FromZero: true,
		Models:   []ModelTotal{total(opus, tok(2, 3246), Tokens{}), total("claude-haiku-5-5", tok(300, 20), Tokens{})},
		Main:     []Entry{call("interrupted", opus, tok(2, 3))},
	})
	assert.Equal(t, []Entry{
		call("r1/claude-haiku-5-5", "claude-haiku-5-5", tok(300, 20)),
		call("r1/"+opus, opus, tok(0, 3243)),
	}, got)
	got = b.settle(t, "r2", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(12, 3256), tok(2, 3246))}, Main: []Entry{call("m2", opus, tok(4, 4))},
	})
	assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(6, 6))}, got, "上次补记的主线不能再扣一遍")
}

func TestSettle_GivenCacheWritesWithoutTiers_ThenBothMainTiersAreSubtractedTogether(t *testing.T) {
	got := newBook().settle(t, "r1", Reading{
		FromZero: true, Subagents: true,
		Models: []ModelTotal{total(opus, Tokens{CacheWrite5m: 100}, Tokens{})}, // 不报档位:全在 5 分钟格
		Main:   []Entry{call("m1", opus, Tokens{CacheWrite5m: 10, CacheWrite1h: 50})},
	})
	assert.Equal(t, []Entry{sub("r1/"+opus, opus, Tokens{CacheWrite5m: 40})}, got)
}

// 起步就失败的收尾帧给一份空的或全零的累计值:它不是「重新计数」,不能动基线。
func TestSettle_GivenAnEmptyReading_ThenTheBaselineStays(t *testing.T) {
	b := newBook()
	b.settle(t, "r1", Reading{FromZero: true, Models: []ModelTotal{total(opus, tok(1000, 100), Tokens{})}, Main: []Entry{call("m1", opus, tok(1000, 100))}})
	assert.Empty(t, b.settle(t, "r2", Reading{}))
	assert.Empty(t, b.settle(t, "r3", Reading{Models: []ModelTotal{total(opus, Tokens{})}}))
	assert.Equal(t, []Entry{sub("r4/"+opus, opus, tok(5, 5))}, b.settle(t, "r4", Reading{
		Subagents: true, Models: []ModelTotal{total(opus, tok(1005, 105))},
	}))
}

func TestSettle_GivenTheBaselineCannotBeStored_ThenNothingIsYielded(t *testing.T) {
	store := &flakyBaselines{MemoryBaselines: NewMemoryBaselines(), saveErr: errors.New("disk full")}
	r := Reading{FromZero: true, Subagents: true, Models: []ModelTotal{total(opus, tok(10, 1), Tokens{})}}
	got, err := Settle(context.Background(), store, "conv", "r1", r, nil)
	require.ErrorContains(t, err, "disk full")
	assert.Empty(t, got)

	store.saveErr, store.loadErr = nil, errors.New("locked")
	got, err = Settle(context.Background(), store, "conv", "r1", r, nil)
	require.ErrorContains(t, err, "locked")
	assert.Empty(t, got)
}

// CLI 因安全拦截在一轮中途换了模型,而中转让两边的调用都报成同一个自己的名字:先从换过去的那个里
// 扣,扣剩的再从原来那个里扣。漏掉原来那个,被拦下的那次调用就会再算一遍。
func TestSettle_GivenTheModelWasSwitchedMidTurnBehindARenamingRelay_ThenNothingIsCountedTwice(t *testing.T) {
	got := newBook().settle(t, "r1", Reading{
		FromZero: true, MainModel: "claude-opus-4-8", SwitchedFrom: []string{opus},
		Models: []ModelTotal{total(opus, tok(100, 1), Tokens{}), total("claude-opus-4-8", tok(120, 12), Tokens{})},
		Main:   []Entry{call("m1", "relay-large", tok(100, 1)), call("m2", "relay-large", tok(120, 12))},
	})
	assert.Empty(t, got)
}

func direct(id, model string, tk Tokens) Entry { return Entry{DedupeID: id, Model: model, Tokens: tk} }

// 真机(Claude Code 2.1.356):一轮收尾之后 CLI 自己又发了「输入建议」,然后进程退出。恢复后的
// 第一份读数带回来的起点比上次多出这一次调用 —— 其间没有子代理,它是主线的。
func TestSettle_GivenTheCliSpentAfterItsLastReading_ThenThatPartIsTheMainLines(t *testing.T) {
	first := Reading{FromZero: true, Models: []ModelTotal{total(opus, tok(100, 10), Tokens{})}, Main: []Entry{call("m1", opus, tok(100, 10))}}
	t.Run("这一轮没有子代理", func(t *testing.T) {
		b := newBook()
		assert.Empty(t, b.settle(t, "r1", first))
		got := b.settle(t, "r2", Reading{
			Models: []ModelTotal{total(opus, tok(150, 25), tok(130, 20))}, Main: []Entry{call("m2", opus, tok(20, 5))},
		})
		assert.Equal(t, []Entry{direct("r2/"+opus+"/before", opus, tok(30, 10))}, got)
	})
	t.Run("这一轮有子代理:两部分各归各的", func(t *testing.T) {
		b := newBook()
		b.settle(t, "r1", first)
		got := b.settle(t, "r2", Reading{
			Subagents: true, Models: []ModelTotal{total(opus, tok(200, 60), tok(130, 20))}, Main: []Entry{call("m2", opus, tok(20, 5))},
		})
		assert.Equal(t, []Entry{direct("r2/"+opus+"/before", opus, tok(30, 10)), sub("r2/"+opus, opus, tok(50, 35))}, got)
		// 之后的读数不再受它影响。
		got = b.settle(t, "r3", Reading{Models: []ModelTotal{total(opus, tok(210, 61), tok(200, 60))}, Main: []Entry{call("m3", opus, tok(10, 1))}})
		assert.Empty(t, got)
	})
	t.Run("上次收尾时后台还有子代理在跑:分不开,算子代理", func(t *testing.T) {
		b := newBook()
		running := first
		running.Subagents, running.Running = true, true
		b.settle(t, "r1", running)
		got := b.settle(t, "r2", Reading{
			Models: []ModelTotal{total(opus, tok(150, 25), tok(130, 20))}, Main: []Entry{call("m2", opus, tok(20, 5))},
		})
		assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(30, 10))}, got)
	})
}

// 由代理记过的一段只推进基线。会话改回 CLI 自己的登录之后,从新进程的起点接着算:代理记过的
// 既不再计一遍,也不会把之后的扣掉。
func TestSettle_GivenThePreviousPartWasCoveredElsewhere_ThenItIsNeitherCountedAgainNorSubtracted(t *testing.T) {
	covered := Reading{Covered: true, FromZero: true, Models: []ModelTotal{total(opus, tok(500, 50), Tokens{})}}
	next := func(before ...Tokens) Reading {
		return Reading{Subagents: true, Models: []ModelTotal{total(opus, tok(700, 80), before...)}, Main: []Entry{call("m9", opus, tok(20, 5))}}
	}
	t.Run("报了起点", func(t *testing.T) {
		b := newBook()
		b.add(call("gw-1", opus, tok(400, 40)))
		assert.Empty(t, b.settle(t, "r1", covered))
		b.add(call("gw-2", opus, tok(60, 6))) // 收尾之后代理又记了一次
		assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(120, 19))}, b.settle(t, "r2", next(tok(560, 56))))
		assert.Equal(t, []Entry{sub("r3/"+opus, opus, tok(30, 3))}, b.settle(t, "r3", Reading{
			Subagents: true, Models: []ModelTotal{total(opus, tok(730, 83), tok(700, 80))},
		}), "基线已经接上,照常结算")
	})
	t.Run("没报起点:分不清哪些记过,只记基线", func(t *testing.T) {
		b := newBook()
		b.settle(t, "r1", covered)
		assert.Empty(t, b.settle(t, "r2", next()))
	})
	t.Run("新会话还没有一份读数就换了来源", func(t *testing.T) {
		b := newBook()
		assert.Empty(t, b.settle(t, "start", Reading{Covered: true, FromZero: true}))
		b.add(call("gw-1", opus, tok(300, 30)))
		assert.Equal(t, []Entry{sub("r2/"+opus, opus, tok(120, 19))}, b.settle(t, "r2", next(tok(560, 56))))
	})
}

// 旧进程写下的累计值可能被紧接着起来的新进程当成自己的报一遍:计数停在账本已经到的地方,就是
// 没有新花的,不管它说自己从哪里起。
func TestSettle_GivenATotalTheLedgerAlreadyReached_ThenNothingIsAdded(t *testing.T) {
	b := newBook()
	b.settle(t, "r1", Reading{Process: "a", Seq: 1, FromZero: true, Models: []ModelTotal{total(opus, tok(500, 50), Tokens{})}})
	assert.Empty(t, b.settle(t, "r2", Reading{Process: "b", Seq: 1, Models: []ModelTotal{total(opus, tok(500, 50), tok(300, 30))}}))
}
