package review

import (
	"cmp"
	"slices"
)

// LastChangesSentAt 返回本轮最近一次把意见发给修改者的时间，没发过为 0，供
// SelectMessageThreads 判断哪些对话串已经发过。
//
// 用户的「需修改」每次都发；agent 的只有让状态变成需修改的那次才发（见 Submit）。只记录
// 没发出的不能算：那位 agent 开的对话串修改者还没见过，算进来就再也发不出去了。
func LastChangesSentAt(acts []Activity, round int) int64 {
	ordered := slices.Clone(acts)
	slices.SortStableFunc(ordered, func(a, b Activity) int { return cmp.Compare(a.At, b.At) })

	var last int64
	asked, userDecided := false, false
	for _, a := range ordered {
		if a.Round != round {
			continue
		}
		switch a.Kind {
		case ActivityReopened:
			asked, userDecided = false, false
		case ActivitySubmitted:
			byUser := a.ActorKind == ActorUser
			if a.Verdict == VerdictChanges && (byUser || (!asked && !userDecided)) {
				asked, last = true, a.At
			}
			userDecided = userDecided || byUser
		}
	}
	return last
}
