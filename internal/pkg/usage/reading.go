package usage

import (
	"context"
	"maps"
	"slices"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// Reading 是一份累计读数:后端在一轮收尾时报出「这条会话到目前为止,每个模型一共花了多少」,
// 主线、子代理与它自己的零碎调用混在一起。Settle 把它换成用量条目。
type Reading struct {
	// Process 标识报出这份读数的进程,Seq 是它在这个进程里的次序(从 1 起,只增不减)。
	// 同一进程里晚到的旧读数由记账一侧据此丢弃。
	Process string
	Seq     int
	// Models 是每个模型的累计值;空的读数只用来带 FromZero。
	Models []ModelTotal
	// FromZero 表示这个进程是全新起的会话,计数从 0 开始。
	FromZero bool
	// Forked 表示会话是从别的会话派生出来的,累计值里带着源会话的那部分。
	Forked bool
	// Main 是上一份读数之后结束的主线调用,与逐次上报的是同一批(去重标识相同)。
	Main []Entry
	// MainModel 是主线请求的模型名。调用自己报的名字与累计值完全对不上时(中转改了名字)
	// 用它认出是哪一个。
	MainModel string
	// SwitchedFrom 是这段时间里主线换掉的模型(CLI 因安全拦截自动换到了 MainModel)。调用报的名字
	// 对不上时,扣完 MainModel 还剩的从它们里扣。
	SwitchedFrom []string
	// Subagents 表示上一份读数之后有子代理在跑。
	Subagents bool
	// Running 表示报出这份读数时后台还有子代理在跑。
	Running bool
	// Covered 表示这段用量已经由别处(本机代理)逐次记过:只推进基线,不产生用量。
	Covered bool
}

// ModelTotal 是一个模型的累计值。
type ModelTotal struct {
	Model string
	Total Tokens
	// Before 是这段时间开始时的累计值:本进程上一份读数,或恢复会话时带回来的数。后端没报
	// 时为 nil。它与基线不一致就说明计数被动过。
	Before *Tokens
}

// Settle 用一份累计读数推进会话 session 的基线,交回主线逐次调用之外还花掉的部分:
//
//	本次累计 − 上次累计 − 这段时间已记下的主线
//
// booked 是会话已入账的主线用量合计(按模型原名),必须已经含 r.Main。id 标识这份读数,交回的
// 条目以它去重。边界规则:
//
//   - 会话在开始记账之前就存在(没有基线、不是新起的):只记基线,不产生用量;
//   - 由别处记过的一段(r.Covered)只推进基线;之后第一份要结算的读数从后端报的起点算起,没报就
//     只记基线;
//   - 派生的会话:从派生那一刻的累计值起算,后端没报就只记基线;
//   - 计数退回去了:从退回到的那个数起算。后端不报那个数时,累计值比上次小视为从 0 重新计数;
//   - 没有收尾的轮次:基线不动,差额落在下一份读数里;
//   - 任何一格不为负;空的、全零的累计值不当作读数。
//
// 剩余部分记在子代理名下。例外是那段时间根本没有子代理:那就是主线被打断的调用没报全的输出,或
// 后端自己的调用(输入建议、生成标题等),记在主线名下。后端报的起点比上次的读数多出一截、而上次
// 收尾得干净(后台没有子代理、也没有没收尾的轮次)时,那一截同样是它自己的调用,单独记给主线。
//
// store 的写入、交回条目的入账与 booked 的读取必须在同一个事务里,由调用方保证;出错时不交回
// 任何条目。同一个 session 的调用由使用方串行。
func Settle(ctx context.Context, store Baselines, session, id string, r Reading, booked map[string]Tokens) ([]Entry, error) {
	totals := mergeTotals(r.Models)
	if len(totals) == 0 && !r.FromZero {
		return nil, nil
	}
	_, seen, err := store.Load(ctx, Series{Session: session})
	if err != nil {
		return nil, err
	}
	main := mergeByModel(booked)
	if r.Covered {
		return nil, saveBaselines(ctx, store, session, totals, main, r)
	}
	s := settlement{totals: totals, growth: map[string]Tokens{}, gaps: map[string]Tokens{}, subagents: r.Subagents}
	if s.afterCovered, err = loadMark(ctx, store, session, coveredMark); err != nil {
		return nil, err
	}
	if s.cleanStop, err = stoppedCleanly(ctx, store, session, main, r); err != nil {
		return nil, err
	}
	for _, model := range slices.Sorted(maps.Keys(totals)) {
		base, known, err := store.Load(ctx, countedSeries(session, model))
		if err != nil {
			return nil, err
		}
		s.advance(model, base, known || seen, r)
	}

	if err := s.subtractMain(ctx, store, session, main, r); err != nil {
		return nil, err
	}
	names := spellings(r, booked)
	var out []Entry
	for _, model := range slices.Sorted(maps.Keys(s.gaps)) {
		main[model] = main[model].Plus(s.gaps[model])
		out = append(out, Entry{DedupeID: id + "/" + model + "/before", Model: names[model], Tokens: s.gaps[model]})
	}
	for _, model := range slices.Sorted(maps.Keys(s.growth)) {
		left := s.growth[model]
		if left.IsZero() {
			continue
		}
		e := Entry{DedupeID: id + "/" + model, Model: names[model], Subagent: s.subagents, Tokens: left}
		if !e.Subagent {
			main[model] = main[model].Plus(left)
		}
		out = append(out, e)
	}

	if err := saveBaselines(ctx, store, session, totals, main, r); err != nil {
		return nil, err
	}
	return out, nil
}

func saveBaselines(
	ctx context.Context, store Baselines, session string, totals map[string]ModelTotal, main map[string]Tokens, r Reading,
) error {
	next := map[Series]Tokens{{Session: session}: {}}
	for model, t := range totals {
		next[countedSeries(session, model)] = t.Total
	}
	for model, spent := range main {
		next[spentSeries(session, model)] = spent
	}
	// 空的读数没有说到哪里,不能让之前由别处记过的那一段变回待结算。
	if r.Covered || len(totals) > 0 {
		next[Series{Session: session, Name: coveredMark}] = markOf(r.Covered)
		next[Series{Session: session, Name: runningMark}] = markOf(r.Running)
	}
	for key, value := range next {
		if err := store.Save(ctx, key, value); err != nil {
			return err
		}
	}
	return nil
}

// 会话在 Baselines 里的两个标记:上一份读数之前的部分是不是由别处记过、报它时后台还有没有
// 子代理在跑。模型的几路名字都带斜杠,不会撞上。
const (
	coveredMark = "covered"
	runningMark = "running"
)

func markOf(on bool) Tokens {
	if on {
		return Tokens{Input: 1}
	}
	return Tokens{}
}

func loadMark(ctx context.Context, store Baselines, session, name string) (bool, error) {
	mark, _, err := store.Load(ctx, Series{Session: session, Name: name})
	return !mark.IsZero(), err
}

// stoppedCleanly 报从上一份读数到这个进程起来之前,是不是确定没有跑过子代理:那时后台已经没有,
// 记下的主线调用也都是这份读数带来的(没有哪一轮没收尾)。只有进程的第一份读数说得上:之后的
// 多出一截,是前面那份还没到。
func stoppedCleanly(ctx context.Context, store Baselines, session string, main map[string]Tokens, r Reading) (bool, error) {
	if r.Seq > 1 {
		return false, nil
	}
	running, err := loadMark(ctx, store, session, runningMark)
	if err != nil || running {
		return false, err
	}
	mine := map[string]Tokens{}
	for _, e := range r.Main {
		name := usagekit.Normalize(e.Model)
		mine[name] = mine[name].Plus(e.Tokens)
	}
	for model, sum := range main {
		prev, _, err := store.Load(ctx, spentSeries(session, model))
		if err != nil {
			return false, err
		}
		if !sum.minus(prev).minus(mine[model]).clamp().IsZero() {
			return false, nil
		}
	}
	return true, nil
}

// 一条会话在 Baselines 里的几路:空名字标记「已经开始记账」;每个模型一路累计值、一路主线已
// 入账合计。模型名都是整理后的 —— 同一个模型换个写法仍是同一路。
func countedSeries(session, model string) Series {
	return Series{Session: session, Name: "total/" + model}
}
func spentSeries(session, model string) Series {
	return Series{Session: session, Name: "main/" + model}
}

type settlement struct {
	totals map[string]ModelTotal
	// growth 是每个模型这段时间涨了多少,键不存在表示只记基线。
	growth map[string]Tokens
	// gaps 是上一份读数之后、这个进程起来之前后端自己花掉的,记给主线。
	gaps map[string]Tokens
	// afterCovered 表示上一份读数之前的部分由别处记过,cleanStop 见 stoppedCleanly。
	afterCovered, cleanStop bool
	// restarted 表示计数退回去过,growth 只含本进程这段时间花的。
	restarted bool
	subagents bool
}

func (s *settlement) advance(model string, base Tokens, counting bool, r Reading) {
	t := s.totals[model]
	switch {
	case counting && t.Total == base:
		// 没有新花的。读数的起点说法不一也不管:报它的可能是接着旧进程起来、误读了旧进程的数的。
		s.growth[model] = Tokens{}
		return
	case s.afterCovered:
		if t.Before == nil {
			return
		}
		// 收尾之后代理还会记到几次,它们都在起点以内;只扣本进程这段时间的主线。
		s.growth[model], s.restarted = t.Total.minus(*t.Before).clamp(), true
		return
	case counting || r.FromZero:
	case r.Forked && t.Before != nil:
		base = *t.Before
	default:
		return
	}
	switch {
	case t.Before != nil && t.Before.Total() < base.Total():
		base, s.restarted = *t.Before, true
	case t.Total.Total() < base.Total():
		base, s.restarted = Tokens{}, true
	case t.Before != nil && t.Before.Total() > base.Total() && s.cleanStop:
		s.gaps[model] = t.Before.minus(base).clamp()
		base = *t.Before
	case t.Before != nil && t.Before.Total() > base.Total():
		// 含更早一段没结算过的用量,那时有没有子代理已经无从知道。
		s.subagents = true
	}
	s.growth[model] = t.Total.minus(base).clamp()
}

// subtractMain 从涨幅里扣掉这段时间已经记下的主线。
func (s *settlement) subtractMain(ctx context.Context, store Baselines, session string, booked map[string]Tokens, r Reading) error {
	spent := map[string]Tokens{}
	if s.restarted {
		// 退回之前记下的主线已经不在累计值里了,只扣本进程这段时间的。
		for _, e := range r.Main {
			name := usagekit.Normalize(e.Model)
			spent[name] = spent[name].Plus(e.Tokens)
		}
	} else {
		for model, sum := range booked {
			prev, _, err := store.Load(ctx, spentSeries(session, model))
			if err != nil {
				return err
			}
			spent[model] = sum.minus(prev).clamp()
		}
	}
	requested := []string{usagekit.Normalize(r.MainModel)}
	for _, name := range r.SwitchedFrom {
		requested = append(requested, usagekit.Normalize(name))
	}
	var renamed []string
	for _, model := range slices.Sorted(maps.Keys(spent)) {
		if _, ok := s.growth[model]; ok {
			s.take(model, spent[model])
		} else if !spent[model].IsZero() {
			renamed = append(renamed, model)
		}
	}
	// 名字对得上的先扣完,剩下的才知道还有多少没有主线认领。
	for _, model := range renamed {
		left := spent[model]
		for _, name := range s.countedAs(requested, spent) {
			left = s.take(name, left)
		}
	}
	return nil
}

// take 从模型 name 的涨幅里扣掉 sum,交回没扣完的部分。
func (s *settlement) take(name string, sum Tokens) Tokens {
	have := s.growth[name]
	s.growth[name] = have.minus(sum).clamp()
	return sum.minus(have).clamp()
}

// countedAs 找出一个对不上名字的主线模型在累计值里叫什么:请求时用过的名字 → 涨得最多的那个
// (优先没有主线认领的)。CLI 一定把主线算进去了,放着不扣就是重复计。
func (s *settlement) countedAs(requested []string, spent map[string]Tokens) []string {
	named := slices.DeleteFunc(slices.Clone(requested), func(name string) bool {
		_, ok := s.growth[name]
		return !ok
	})
	if len(named) > 0 {
		return named
	}
	best, bestClaimed := "", false
	for _, name := range slices.Sorted(maps.Keys(s.growth)) {
		claimed := !spent[name].IsZero()
		if best == "" || (bestClaimed && !claimed) ||
			(bestClaimed == claimed && s.growth[name].Total() > s.growth[best].Total()) {
			best, bestClaimed = name, claimed
		}
	}
	if best == "" {
		return nil
	}
	return []string{best}
}

func mergeTotals(models []ModelTotal) map[string]ModelTotal {
	out := map[string]ModelTotal{}
	for _, m := range models {
		if m.Total.IsZero() {
			continue
		}
		name := usagekit.Normalize(m.Model)
		have, dup := out[name]
		if !dup {
			out[name] = m
			continue
		}
		have.Total = have.Total.Plus(m.Total)
		if have.Before != nil && m.Before != nil {
			before := have.Before.Plus(*m.Before)
			have.Before = &before
		} else {
			have.Before = nil
		}
		out[name] = have
	}
	return out
}

func mergeByModel(byModel map[string]Tokens) map[string]Tokens {
	out := map[string]Tokens{}
	for model, t := range byModel {
		name := usagekit.Normalize(model)
		out[name] = out[name].Plus(t)
	}
	return out
}

// spellings 决定每个模型写进账本的名字:主线用过的写法优先,同一个模型才不会以两个名字出现。
func spellings(r Reading, booked map[string]Tokens) map[string]string {
	names := map[string]string{}
	use := func(model string) {
		if key := usagekit.Normalize(model); names[key] == "" {
			names[key] = model
		}
	}
	for _, e := range r.Main {
		use(e.Model)
	}
	for _, model := range slices.Sorted(maps.Keys(booked)) {
		use(model)
	}
	for _, m := range r.Models {
		use(m.Model)
	}
	return names
}
