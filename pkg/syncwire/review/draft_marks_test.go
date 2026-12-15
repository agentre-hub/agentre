package review_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func TestResolveDraftMarks(t *testing.T) {
	rounds := []review.RoundChecklist{
		{
			Round: 1,
			Items: []review.ChecklistItem{
				{ID: "1-1", Title: "Unchanged", Note: "n1", State: review.ItemDone, Evidence: []review.Evidence{{Kind: review.EvidenceFile, Ref: "a.go"}}},
				{ID: "1-2", Title: "Modified", Note: "v1", State: review.ItemDone},
				{ID: "1-3", Title: "Removed", State: review.ItemDone},
				{ID: "1-4", Title: "Superseded", State: review.ItemDone},
				{ID: "1-5", Title: "UnchangedChanges", State: review.ItemDone},
			},
		},
		{
			Round: 2,
			Items: []review.ChecklistItem{
				{ID: "1-1", Title: "Unchanged", Note: "n1", State: review.ItemDone, Evidence: []review.Evidence{{Kind: review.EvidenceFile, Ref: "a.go"}}},
				{ID: "1-2", Title: "Modified", Note: "v2", State: review.ItemDone},
				{ID: "1-4", Title: "Superseded", State: review.ItemDone},
				{ID: "2-1", Title: "Current", State: review.ItemDone},
				{ID: "1-5", Title: "UnchangedChanges", State: review.ItemDone},
			},
		},
	}

	decisions := review.ResolveDraftMarks(rounds, 2, []review.DraftMark{
		{SyncID: "m-cur", Round: 2, ItemID: "2-1", Mark: review.MarkApproved},
		{SyncID: "m-carry", Round: 1, ItemID: "1-1", Mark: review.MarkApproved},
		{SyncID: "m-changes-old", Round: 1, ItemID: "1-5", Mark: review.MarkChanges},
		{SyncID: "m-mod", Round: 1, ItemID: "1-2", Mark: review.MarkChanges},
		{SyncID: "m-rem", Round: 1, ItemID: "1-3", Mark: review.MarkApproved},
		{SyncID: "m-old-sup", Round: 1, ItemID: "1-4", Mark: review.MarkChanges},
		{SyncID: "m-new-sup", Round: 2, ItemID: "1-4", Mark: review.MarkApproved},
		{SyncID: "m-missing", Round: 2, ItemID: "no-such", Mark: review.MarkApproved},
		{SyncID: "m-future", Round: 3, ItemID: "2-1", Mark: review.MarkApproved},
	})

	got := map[string]review.DraftMarkAction{}
	for _, d := range decisions {
		got[d.SyncID] = d.Action
	}
	assert.Equal(t, review.DraftMarkPublish, got["m-cur"])
	assert.Equal(t, review.DraftMarkCarry, got["m-carry"])
	// 规格「「要改」的条目在下一轮清掉标记」：上一轮没提交的「要改」草稿不带到新一轮
	assert.Equal(t, review.DraftMarkDiscard, got["m-changes-old"])
	assert.Equal(t, review.DraftMarkDiscard, got["m-mod"])
	assert.Equal(t, review.DraftMarkDiscard, got["m-rem"])
	assert.Equal(t, review.DraftMarkDiscard, got["m-old-sup"])
	assert.Equal(t, review.DraftMarkPublish, got["m-new-sup"])
	assert.Equal(t, review.DraftMarkDiscard, got["m-missing"])
	assert.Equal(t, review.DraftMarkDiscard, got["m-future"])
}
