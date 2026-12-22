package review_svc

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// draftMarkPlan 是用户还没提交的清单标记各自的去向：发布、沿用到当前轮，或因条目已变而丢弃。
type draftMarkPlan struct {
	round           int
	decisions       []sharedreview.DraftMarkDecision
	draftBySync     map[string]*review_entity.Mark
	publishedByItem map[string]*review_entity.Mark // 用户在当前轮已发布的标记
}

// roundChecklistsOf 取出各轮交付时的完成清单。
func roundChecklistsOf(acts []*review_entity.Activity) []sharedreview.RoundChecklist {
	var out []sharedreview.RoundChecklist
	for _, a := range acts {
		if a.IsRound() {
			cl, _ := a.Checklist()
			out = append(out, sharedreview.RoundChecklist{Round: a.Round, Items: cl})
		}
	}
	return out
}

func planDraftMarks(checklists []sharedreview.RoundChecklist, marks []*review_entity.Mark, round int) draftMarkPlan {
	plan := draftMarkPlan{
		round:           round,
		draftBySync:     make(map[string]*review_entity.Mark),
		publishedByItem: make(map[string]*review_entity.Mark),
	}
	var entries []sharedreview.DraftMark
	for _, m := range marks {
		if m.ActorKind != sharedreview.ActorUser {
			continue
		}
		if m.Draft {
			plan.draftBySync[m.SyncID] = m
			entries = append(entries, sharedreview.DraftMark{SyncID: m.SyncID, Round: m.Round, ItemID: m.ItemID, Mark: m.Mark})
		} else if m.Round == round {
			plan.publishedByItem[m.ItemID] = m
		}
	}
	plan.decisions = sharedreview.ResolveDraftMarks(checklists, round, entries)
	return plan
}

// publish 按去向落库，返回改动与删除的标记供提交后通知同步。
func (p draftMarkPlan) publish(ctx context.Context, now int64) (updated, deleted []*review_entity.Mark, err error) {
	remove := func(m *review_entity.Mark) error {
		if err := review_repo.ReviewMark().Delete(ctx, m.ID); err != nil {
			return err
		}
		deleted = append(deleted, m)
		return nil
	}
	for _, d := range p.decisions {
		dm := p.draftBySync[d.SyncID]
		if dm == nil {
			continue
		}
		if d.Action == sharedreview.DraftMarkDiscard {
			if err := remove(dm); err != nil {
				return nil, nil, err
			}
			continue
		}
		pub := p.publishedByItem[dm.ItemID]
		if dm.Mark == sharedreview.MarkNone {
			if err := remove(dm); err != nil {
				return nil, nil, err
			}
			if pub != nil {
				if err := remove(pub); err != nil {
					return nil, nil, err
				}
			}
			continue
		}
		if pub != nil {
			pub.Mark = dm.Mark
			pub.Updatetime = now
			if err := review_repo.ReviewMark().Update(ctx, pub); err != nil {
				return nil, nil, err
			}
			updated = append(updated, pub)
			if err := remove(dm); err != nil {
				return nil, nil, err
			}
			continue
		}
		dm.Round = p.round
		dm.Draft = false
		dm.Updatetime = now
		if err := review_repo.ReviewMark().Update(ctx, dm); err != nil {
			return nil, nil, err
		}
		updated = append(updated, dm)
	}
	return updated, deleted, nil
}

func publishDraftThreads(ctx context.Context, drafts []*review_entity.Thread, now int64) error {
	for _, th := range drafts {
		th.Draft = false
		th.Updatetime = now
		if err := review_repo.ReviewThread().Update(ctx, th); err != nil {
			return err
		}
	}
	return nil
}

// publishedDrafts 是随一条普通评论发出的草稿，nil 表示这条评论没带草稿。
type publishedDrafts struct {
	threads      []*review_entity.Thread
	updatedMarks []*review_entity.Mark
	deletedMarks []*review_entity.Mark
	conclusions  string   // 清单标记，并进正文
	messages     []string // 每条行评论一段
	attachments  []sharedreview.Attachment
}

func (p *publishedDrafts) hasContent() bool {
	return p != nil && (len(p.threads) > 0 || len(p.updatedMarks) > 0)
}

// publishUserDrafts 发布用户在这份审阅上的全部草稿，不产生结论。须在事务内调用。
func publishUserDrafts(ctx context.Context, row *review_entity.Review, now int64) (*publishedDrafts, error) {
	acts, err := review_repo.ReviewActivity().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	threads, err := review_repo.ReviewThread().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	comments, err := review_repo.ReviewComment().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	marks, err := review_repo.ReviewMark().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}

	checklists := roundChecklistsOf(acts)
	itemTitles := make(map[string]string)
	for _, cl := range checklists {
		if cl.Round == row.Round {
			for _, it := range cl.Items {
				itemTitles[it.ID] = it.Title
			}
		}
	}

	out := &publishedDrafts{}
	for _, th := range threads {
		if !th.Draft {
			continue
		}
		out.threads = append(out.threads, th)
		for _, c := range comments {
			if c.IsPlain() || c.ThreadID != th.ID {
				continue
			}
			atts, _ := c.Attachments()
			out.attachments = append(out.attachments, atts...)
			out.messages = append(out.messages, buildCommentMessage(row, th, itemTitles[th.ItemID], c.Body, atts))
		}
	}
	if err := publishDraftThreads(ctx, out.threads, now); err != nil {
		return nil, err
	}

	out.updatedMarks, out.deletedMarks, err = planDraftMarks(checklists, marks, row.Round).publish(ctx, now)
	if err != nil {
		return nil, err
	}
	if len(out.updatedMarks) > 0 {
		lines := []string{"完成清单结论："}
		for _, m := range out.updatedMarks {
			label := "认可"
			if m.Mark == sharedreview.MarkChanges {
				label = "要改"
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s：%s", m.ItemID, itemTitles[m.ItemID], label))
		}
		out.conclusions = strings.Join(lines, "\n")
	}
	return out, nil
}

// bodyWith 把清单标记并进评论正文。
func (p *publishedDrafts) bodyWith(body string) string {
	if p == nil || p.conclusions == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return p.conclusions
	}
	return body + "\n\n" + p.conclusions
}

// appendTo 把各条行评论接在消息后面：一次发出只打扰会话一次。
func (p *publishedDrafts) appendTo(message string) string {
	if p == nil || len(p.messages) == 0 {
		return message
	}
	parts := p.messages
	if message != "" {
		parts = append([]string{message}, parts...)
	}
	return strings.Join(parts, "\n\n")
}

func (p *publishedDrafts) withAttachments(atts []sharedreview.Attachment) []sharedreview.Attachment {
	if p == nil {
		return atts
	}
	return append(slices.Clone(atts), p.attachments...)
}

// notifySync 在事务提交后通知同步：发布了哪些对话串、改动或删掉了哪些清单标记。
func (p *publishedDrafts) notifySync(ctx context.Context) {
	if p == nil {
		return
	}
	notifyDraftsPublished(ctx, p.threads, p.updatedMarks, p.deletedMarks)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewThread)
}

func notifyDraftsPublished(ctx context.Context, threads []*review_entity.Thread, updated, deleted []*review_entity.Mark) {
	for _, th := range threads {
		sync_svc.NotifyUpdate(ctx, syncwire.KindReviewThread, th.ID, th.SyncMeta)
	}
	for _, m := range updated {
		sync_svc.NotifyUpdate(ctx, syncwire.KindReviewMark, m.ID, m.SyncMeta)
	}
	for _, m := range deleted {
		sync_svc.NotifyDelete(ctx, syncwire.KindReviewMark, m.ID, m.SyncMeta)
	}
}
