package review_entity

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// decodeJSONList 统一解码行上存成 JSON 数组的列：空串表示没有记录，坏 JSON 在边界报错，
// 不静默吞成空切片，以免损坏数据在界面和上行推送时被误当成「本来就是空的」。
func decodeJSONList[T any](raw string) ([]T, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []T
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("review_entity: decode json: %w", err)
	}
	return out, nil
}

// encodeJSONList 统一编码 JSON 数组列：空切片写空串，不写 JSON null 或 []，与同步载荷
// 省略空字段的口径一致。
func encodeJSONList[T any](items []T) (string, error) {
	if len(items) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("review_entity: encode json: %w", err)
	}
	return string(raw), nil
}

// DecodeAttachments 解出附件引用 JSON 列，供实体与仓储共用同一套边界校验。
func DecodeAttachments(raw string) ([]sharedreview.Attachment, error) {
	items, err := decodeJSONList[syncwire.ReviewAttachmentPayload](raw)
	if err != nil {
		return nil, err
	}
	return AttachmentsFromPayload(items), nil
}

// ReviewersToPayload 把审阅者列表转为同步/存储载荷形态。
func ReviewersToPayload(in []sharedreview.Reviewer) []syncwire.ReviewReviewerPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewReviewerPayload, len(in))
	for i, r := range in {
		out[i] = syncwire.ReviewReviewerPayload{
			Kind:              r.Kind,
			AgentSyncID:       r.AgentSyncID,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      r.VerdictRound,
		}
	}
	return out
}

// ReviewersFromPayload 把同步/存储载荷还原为领域审阅者列表。
func ReviewersFromPayload(in []syncwire.ReviewReviewerPayload) []sharedreview.Reviewer {
	if len(in) == 0 {
		return nil
	}
	out := make([]sharedreview.Reviewer, len(in))
	for i, r := range in {
		out[i] = sharedreview.Reviewer{
			Kind:              r.Kind,
			AgentSyncID:       r.AgentSyncID,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      r.VerdictRound,
		}
	}
	return out
}

// AttachmentsToPayload 把附件引用转为同步/存储载荷形态。
func AttachmentsToPayload(in []sharedreview.Attachment) []syncwire.ReviewAttachmentPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewAttachmentPayload, len(in))
	for i, a := range in {
		out[i] = syncwire.ReviewAttachmentPayload{
			SHA256: a.SHA256,
			Name:   a.Name,
			MIME:   a.MIME,
			Size:   a.Size,
			Width:  a.Width,
			Height: a.Height,
		}
	}
	return out
}

// AttachmentsFromPayload 把同步/存储载荷还原为领域附件引用列表。
func AttachmentsFromPayload(in []syncwire.ReviewAttachmentPayload) []sharedreview.Attachment {
	if len(in) == 0 {
		return nil
	}
	out := make([]sharedreview.Attachment, len(in))
	for i, a := range in {
		out[i] = sharedreview.Attachment{
			SHA256: a.SHA256,
			Name:   a.Name,
			MIME:   a.MIME,
			Size:   a.Size,
			Width:  a.Width,
			Height: a.Height,
		}
	}
	return out
}

// ChecklistToPayload 把完成清单转为同步/存储载荷形态。
func ChecklistToPayload(in []sharedreview.ChecklistItem) []syncwire.ReviewChecklistItemPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewChecklistItemPayload, len(in))
	for i, it := range in {
		var ev []syncwire.ReviewChecklistEvidencePayload
		if len(it.Evidence) > 0 {
			ev = make([]syncwire.ReviewChecklistEvidencePayload, len(it.Evidence))
			for j, e := range it.Evidence {
				ev[j] = syncwire.ReviewChecklistEvidencePayload{
					Kind:  e.Kind,
					Ref:   e.Ref,
					Label: e.Label,
				}
			}
		}
		out[i] = syncwire.ReviewChecklistItemPayload{
			ID:       it.ID,
			Title:    it.Title,
			Note:     it.Note,
			State:    it.State,
			Reason:   it.Reason,
			Evidence: ev,
		}
	}
	return out
}

// ChecklistFromPayload 把同步/存储载荷还原为领域完成清单列表。
func ChecklistFromPayload(in []syncwire.ReviewChecklistItemPayload) []sharedreview.ChecklistItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]sharedreview.ChecklistItem, len(in))
	for i, it := range in {
		var ev []sharedreview.Evidence
		if len(it.Evidence) > 0 {
			ev = make([]sharedreview.Evidence, len(it.Evidence))
			for j, e := range it.Evidence {
				ev[j] = sharedreview.Evidence{
					Kind:  e.Kind,
					Ref:   e.Ref,
					Label: e.Label,
				}
			}
		}
		out[i] = sharedreview.ChecklistItem{
			ID:       it.ID,
			Title:    it.Title,
			Note:     it.Note,
			State:    it.State,
			Reason:   it.Reason,
			Evidence: ev,
		}
	}
	return out
}

// CommitsToPayload 把提交列表转为同步/存储载荷形态。
func CommitsToPayload(in []sharedreview.CommitInfo) []syncwire.ReviewCommitPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewCommitPayload, len(in))
	for i, c := range in {
		out[i] = syncwire.ReviewCommitPayload{
			SHA:     c.SHA,
			Subject: c.Subject,
		}
	}
	return out
}

// CommitsFromPayload 把同步/存储载荷还原为领域提交列表。
func CommitsFromPayload(in []syncwire.ReviewCommitPayload) []sharedreview.CommitInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]sharedreview.CommitInfo, len(in))
	for i, c := range in {
		out[i] = sharedreview.CommitInfo{
			SHA:     c.SHA,
			Subject: c.Subject,
		}
	}
	return out
}
