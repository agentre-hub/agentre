package review

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergeMessage_UsesReviewTitleAndCommitSubjects(t *testing.T) {
	commits := []CommitInfo{{SHA: "c1", Subject: "feat: first"}, {SHA: "c2", Subject: "  "}, {SHA: "c3", Subject: "fix: second "}}

	title, body := MergeMessage("重构宿主层", MergeSquash, commits)
	assert.Equal(t, "重构宿主层", title)
	assert.Equal(t, "feat: first\nfix: second", body)

	title, body = MergeMessage("重构宿主层", MergeCommit, commits)
	assert.Equal(t, "合并审阅：重构宿主层", title)
	assert.Equal(t, "feat: first\nfix: second", body)

	_, body = MergeMessage("重构宿主层", MergeSquash, nil)
	assert.Empty(t, body)
}

func TestUpstreamReason_KeepsTheFailureCode(t *testing.T) {
	assert.Equal(t, "diverged: upstream moved", UpstreamReason("diverged", "upstream moved"))
	assert.Equal(t, "network", UpstreamReason("network", " "))
	assert.Equal(t, "boom", UpstreamReason("", "boom"))
	assert.Empty(t, UpstreamReason("", ""))
}
