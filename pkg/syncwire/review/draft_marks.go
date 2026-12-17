package review

// DraftMarkAction 是一条草稿清单标记在提交意见时的去向。
type DraftMarkAction int

const (
	DraftMarkPublish DraftMarkAction = iota // 就是这一轮写的，直接发布
	DraftMarkCarry                          // 上一轮写的「认可」、条目没变：改记到当前轮再发布
	DraftMarkDiscard                        // 条目已变、已拿掉或被更新的草稿覆盖：删除
)

// DraftMark 是当前用户在某一轮写下、还没随提交发布的清单标记。
type DraftMark struct {
	SyncID string
	Round  int
	ItemID string
	Mark   string
}

// DraftMarkDecision 给出一条草稿标记的去向。
type DraftMarkDecision struct {
	SyncID string
	Action DraftMarkAction
}

// ResolveDraftMarks 决定当前用户每条草稿清单标记在提交时的去向：
//   - 当前轮草稿且条目存在于当前轮 → DraftMarkPublish；
//   - 更早轮次的「认可」草稿且未被更新轮次的草稿覆盖，同时该条目在当前轮仍存在且内容未变 → DraftMarkCarry；
//   - 其余情况（「要改」在下一轮清掉、条目已修改/已删除、被更新轮次草稿覆盖、或轮次无效） → DraftMarkDiscard。
func ResolveDraftMarks(rounds []RoundChecklist, curRound int, drafts []DraftMark) []DraftMarkDecision {
	if len(drafts) == 0 {
		return nil
	}
	byRound := make(map[int]map[string]ChecklistItem, len(rounds))
	for _, rc := range rounds {
		m := make(map[string]ChecklistItem, len(rc.Items))
		for _, it := range rc.Items {
			m[it.ID] = it
		}
		byRound[rc.Round] = m
	}
	curItems := byRound[curRound]

	// 每个条目仅保留轮次最新的有效草稿（<= curRound），更早轮次的草稿一律被覆盖。
	newestRoundByItem := make(map[string]int, len(drafts))
	for _, d := range drafts {
		if d.Round <= curRound && d.Round > newestRoundByItem[d.ItemID] {
			newestRoundByItem[d.ItemID] = d.Round
		}
	}

	out := make([]DraftMarkDecision, len(drafts))
	for i, d := range drafts {
		action := DraftMarkDiscard
		curItem, existsInCur := curItems[d.ItemID]
		switch {
		case d.Round == curRound && existsInCur:
			action = DraftMarkPublish
		case d.Round > 0 && d.Round < curRound && existsInCur && d.Round == newestRoundByItem[d.ItemID] && d.Mark == MarkApproved:
			if oldItem, ok := byRound[d.Round][d.ItemID]; ok && checklistItemContentEqual(oldItem, curItem) {
				action = DraftMarkCarry
			}
		}
		out[i] = DraftMarkDecision{SyncID: d.SyncID, Action: action}
	}
	return out
}
