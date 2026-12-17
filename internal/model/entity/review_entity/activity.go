package review_entity

import (
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// RoundContent 是某一轮交付动态（created / pushed）解码后的完整交付物视图。
type RoundContent struct {
	Round       int
	Note        string
	Attachments []sharedreview.Attachment
	Checklist   []sharedreview.ChecklistItem
	HeadSHA     string
	BaseSHA     string
	Commits     []sharedreview.CommitInfo
}

// Activity 是审阅「概览」里的一条动态（发起 / 每轮推送 / 每次提交意见 / 请审阅 /
// 状态变化 / 合并结果）。**仅追加**：本地没有改一条动态的入口，只有同步落地
// （UpsertFromSync）会覆盖同一同步标识的已有行。
//
// 读取 ActorAgentID / FixAgentID / ToAgentID 时必须经 review_repo.Review().ResolveAgentIDs
// 与 ResolveAgentID：Agent 在动态之后才同步到达时，本地 ID 列保持 0。
type Activity struct {
	ID       int64 `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID int64 `gorm:"column:review_id;type:bigint;not null;default:0"`
	// Kind 是 created / pushed / submitted / requested / merged / upstream / closed / reopened。
	Kind             string `gorm:"column:kind;type:text;not null;default:''"`
	ActorKind        string `gorm:"column:actor_kind;type:text;not null;default:''"`
	ActorAgentID     int64  `gorm:"column:actor_agent_id;type:bigint;not null;default:0"`
	ActorAgentSyncID string `gorm:"column:actor_agent_sync_id;type:text;not null;default:''"`
	At               int64  `gorm:"column:at;type:bigint;not null;default:0"`
	Round            int    `gorm:"column:round;type:int;not null;default:0"`
	// Note 是该轮交付说明（Markdown）；仅 created / pushed 使用。
	Note string `gorm:"column:note;type:text;not null;default:''"`
	// AttachmentsJSON 是该轮完整附件清单（created / pushed）或整体意见附件（submitted）。
	AttachmentsJSON string `gorm:"column:attachments_json;type:text;not null;default:''"`
	// ChecklistJSON 是该轮完整完成清单（created / pushed）。
	ChecklistJSON string `gorm:"column:checklist_json;type:text;not null;default:''"`
	HeadSHA       string `gorm:"column:head_sha;type:text;not null;default:''"`
	BaseSHA       string `gorm:"column:base_sha;type:text;not null;default:''"`
	// CommitsJSON 是这一轮包含的提交列表（[{sha,subject}]）。
	CommitsJSON string `gorm:"column:commits_json;type:text;not null;default:''"`
	// Verdict 是这次提交的结论（changes / approve）；CommentCount 是本轮新评论数。
	Verdict      string `gorm:"column:verdict;type:text;not null;default:''"`
	CommentCount int    `gorm:"column:comment_count;type:int;not null;default:0"`
	// ThreadSyncIDsJSON 是随这次提交一起发布的对话串的同步标识（JSON 字符串数组）。
	ThreadSyncIDsJSON string `gorm:"column:thread_sync_ids_json;type:text;not null;default:''"`
	Summary           string `gorm:"column:summary;type:text;not null;default:''"`
	// FixAgentID / FixAgentSyncID 是「需修改」要交给的那个修改人。
	FixAgentID     int64  `gorm:"column:fix_agent_id;type:bigint;not null;default:0"`
	FixAgentSyncID string `gorm:"column:fix_agent_sync_id;type:text;not null;default:''"`
	// ToAgentID / ToAgentSyncID 是 kind=requested 时被请来审阅的 agent。
	ToAgentID     int64  `gorm:"column:to_agent_id;type:bigint;not null;default:0"`
	ToAgentSyncID string `gorm:"column:to_agent_sync_id;type:text;not null;default:''"`
	MergeMethod   string `gorm:"column:merge_method;type:text;not null;default:''"`
	MergedSHA     string `gorm:"column:merged_sha;type:text;not null;default:''"`
	OK            bool   `gorm:"column:ok;type:boolean;not null;default:0"`
	Reason        string `gorm:"column:reason;type:text;not null;default:''"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Activity) TableName() string { return "review_activities" }

// IsRound 报告这条动态是否承载一整轮交付物快照（created 或 pushed）。
func (a *Activity) IsRound() bool {
	return a != nil && (a.Kind == sharedreview.ActivityCreated || a.Kind == sharedreview.ActivityPushed)
}

// Commits 解出这一轮包含的提交列表；坏 JSON 在边界报错。
func (a *Activity) Commits() ([]sharedreview.CommitInfo, error) {
	if a == nil {
		return nil, nil
	}
	items, err := decodeJSONList[syncwire.ReviewCommitPayload](a.CommitsJSON)
	if err != nil {
		return nil, err
	}
	return CommitsFromPayload(items), nil
}

// SetCommits 把提交列表写进 CommitsJSON。
func (a *Activity) SetCommits(commits []sharedreview.CommitInfo) error {
	raw, err := encodeJSONList(CommitsToPayload(commits))
	if err != nil {
		return err
	}
	a.CommitsJSON = raw
	return nil
}

// Attachments 解出动态携带的附件引用列表；坏 JSON 在边界报错。
func (a *Activity) Attachments() ([]sharedreview.Attachment, error) {
	if a == nil {
		return nil, nil
	}
	return DecodeAttachments(a.AttachmentsJSON)
}

// SetAttachments 把附件引用列表写进 AttachmentsJSON。
func (a *Activity) SetAttachments(attachments []sharedreview.Attachment) error {
	raw, err := encodeJSONList(AttachmentsToPayload(attachments))
	if err != nil {
		return err
	}
	a.AttachmentsJSON = raw
	return nil
}

// ThreadSyncIDs 解出随这次提交发布的对话串同步标识；坏 JSON 在边界报错。
func (a *Activity) ThreadSyncIDs() ([]string, error) {
	if a == nil {
		return nil, nil
	}
	return decodeJSONList[string](a.ThreadSyncIDsJSON)
}

// SetThreadSyncIDs 把随这次提交发布的对话串同步标识写进 ThreadSyncIDsJSON。
func (a *Activity) SetThreadSyncIDs(ids []string) error {
	raw, err := encodeJSONList(ids)
	if err != nil {
		return err
	}
	a.ThreadSyncIDsJSON = raw
	return nil
}

// Checklist 解出该轮完成清单；坏 JSON 在边界报错。
func (a *Activity) Checklist() ([]sharedreview.ChecklistItem, error) {
	if a == nil {
		return nil, nil
	}
	items, err := decodeJSONList[syncwire.ReviewChecklistItemPayload](a.ChecklistJSON)
	if err != nil {
		return nil, err
	}
	return ChecklistFromPayload(items), nil
}

// SetChecklist 把完成清单写进 ChecklistJSON。
func (a *Activity) SetChecklist(items []sharedreview.ChecklistItem) error {
	raw, err := encodeJSONList(ChecklistToPayload(items))
	if err != nil {
		return err
	}
	a.ChecklistJSON = raw
	return nil
}

// RoundContent 一次性解码一轮交付物的说明、附件、清单与代码提交；任一 JSON 损坏即报错。
func (a *Activity) RoundContent() (RoundContent, error) {
	if a == nil {
		return RoundContent{}, nil
	}
	atts, err := a.Attachments()
	if err != nil {
		return RoundContent{}, err
	}
	checklist, err := a.Checklist()
	if err != nil {
		return RoundContent{}, err
	}
	commits, err := a.Commits()
	if err != nil {
		return RoundContent{}, err
	}
	return RoundContent{
		Round:       a.Round,
		Note:        a.Note,
		Attachments: atts,
		Checklist:   checklist,
		HeadSHA:     a.HeadSHA,
		BaseSHA:     a.BaseSHA,
		Commits:     commits,
	}, nil
}
