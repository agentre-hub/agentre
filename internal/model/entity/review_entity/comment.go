package review_entity

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// Thread 是锚定在代码行、说明行、文本附件行、图片坐标、整个附件或完成清单项上的对话串。
// 草稿只有发起人自己看得见、可编辑 / 删除；发布之后靠 Resolved 折叠。
// ChatReply* 记录 agent 仅在会话里答复而未在审阅里回复的回链。
type Thread struct {
	ID       int64 `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID int64 `gorm:"column:review_id;type:bigint;not null;default:0"`
	// Round 是写这条评论时审阅所处的轮次。
	Round int `gorm:"column:round;type:int;not null;default:0"`
	// Anchor 是 code / note_line / file_line / image / file / checklist。
	Anchor string `gorm:"column:anchor;type:text;not null;default:''"`
	// Path 是代码文件路径，或 file_line / image / file 对应的附件名。
	Path string `gorm:"column:path;type:text;not null;default:''"`
	// AttachmentSHA256 记录被评论那一刻附件的版本哈希，用于后续轮次替换时标「已过时」。
	AttachmentSHA256 string  `gorm:"column:attachment_sha256;type:text;not null;default:''"`
	Side             string  `gorm:"column:side;type:text;not null;default:''"`
	StartLine        int     `gorm:"column:start_line;type:int;not null;default:0"`
	EndLine          int     `gorm:"column:end_line;type:int;not null;default:0"`
	X                float64 `gorm:"column:x;type:real;not null;default:0"`
	Y                float64 `gorm:"column:y;type:real;not null;default:0"`
	ItemID           string  `gorm:"column:item_id;type:text;not null;default:''"`
	// Snippet 是被评论的那段原始内容。
	Snippet  string `gorm:"column:snippet;type:text;not null;default:''"`
	Resolved bool   `gorm:"column:resolved;type:boolean;not null;default:0"`
	Draft    bool   `gorm:"column:draft;type:boolean;not null;default:0"`

	ChatReplyConversation string `gorm:"column:chat_reply_conversation;type:text;not null;default:''"`
	ChatReplyMessage      string `gorm:"column:chat_reply_message;type:text;not null;default:''"`
	ChatReplyAgentID      int64  `gorm:"column:chat_reply_agent_id;type:bigint;not null;default:0"`
	ChatReplyAgentSyncID  string `gorm:"column:chat_reply_agent_sync_id;type:text;not null;default:''"`
	ChatReplyAt           int64  `gorm:"column:chat_reply_at;type:bigint;not null;default:0"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Thread) TableName() string { return "review_threads" }

func (t *Thread) IsDraft() bool    { return t != nil && t.Draft }
func (t *Thread) IsResolved() bool { return t != nil && t.Resolved }

// Check 按锚点类型校验对话串定位参数，直接复用共享规则包里的 ValidateThread。
func (t *Thread) Check(ctx context.Context) error {
	if t == nil || t.ReviewID < 0 || t.ChatReplyAgentID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := sharedreview.ValidateThread(sharedreview.ThreadInput{
		Anchor:    t.Anchor,
		Path:      t.Path,
		Side:      t.Side,
		StartLine: t.StartLine,
		EndLine:   t.EndLine,
		X:         t.X,
		Y:         t.Y,
		ItemID:    t.ItemID,
	}); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}

// Comment 是对话串里的一条回复，或 ThreadID == 0 时表示概览时间线上的普通评论。
// 草稿对话串的首条评论在提交前可编辑正文；普通评论可带附件、@ 多个 agent，并记录投递排队回链。
// 读取 ActorAgentID 与 ToAgentSyncIDs 时必须经 review_repo.Review().ResolveAgentIDs 解析。
type Comment struct {
	ID                    int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID              int64  `gorm:"column:review_id;type:bigint;not null;default:0"`
	ThreadID              int64  `gorm:"column:thread_id;type:bigint;not null;default:0"`
	ActorKind             string `gorm:"column:actor_kind;type:text;not null;default:''"`
	ActorAgentID          int64  `gorm:"column:actor_agent_id;type:bigint;not null;default:0"`
	ActorAgentSyncID      string `gorm:"column:actor_agent_sync_id;type:text;not null;default:''"`
	Body                  string `gorm:"column:body;type:text;not null;default:''"`
	AttachmentsJSON       string `gorm:"column:attachments_json;type:text;not null;default:''"`
	ToAgentsJSON          string `gorm:"column:to_agents_json;type:text;not null;default:''"`
	DeliveredConversation string `gorm:"column:delivered_conversation;type:text;not null;default:''"`
	DeliveredQueueID      string `gorm:"column:delivered_queue_id;type:text;not null;default:''"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Comment) TableName() string { return "review_comments" }

// IsPlain 报告这条评论是否属于概览时间线上的普通评论（不挂在任何对话串下）。
func (c *Comment) IsPlain() bool { return c != nil && c.ThreadID == 0 }

// Attachments 解出评论附件引用列表；坏 JSON 在边界报错。
func (c *Comment) Attachments() ([]sharedreview.Attachment, error) {
	if c == nil {
		return nil, nil
	}
	return DecodeAttachments(c.AttachmentsJSON)
}

// SetAttachments 把评论附件引用列表写入 AttachmentsJSON。
func (c *Comment) SetAttachments(attachments []sharedreview.Attachment) error {
	raw, err := encodeJSONList(AttachmentsToPayload(attachments))
	if err != nil {
		return err
	}
	c.AttachmentsJSON = raw
	return nil
}

// ToAgentSyncIDs 解出 @ 的 agent 同步标识列表；坏 JSON 在边界报错。
func (c *Comment) ToAgentSyncIDs() ([]string, error) {
	if c == nil {
		return nil, nil
	}
	return decodeJSONList[string](c.ToAgentsJSON)
}

// SetToAgentSyncIDs 把 @ 的 agent 同步标识列表写入 ToAgentsJSON。
func (c *Comment) SetToAgentSyncIDs(ids []string) error {
	raw, err := encodeJSONList(ids)
	if err != nil {
		return err
	}
	c.ToAgentsJSON = raw
	return nil
}

// Check 校验正文/附件至少一项、操作者枚举与 JSON 列合法性。
func (c *Comment) Check(ctx context.Context) error {
	if c == nil || c.ReviewID < 0 || c.ThreadID < 0 || c.ActorAgentID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if c.ActorKind != sharedreview.ActorUser && c.ActorKind != sharedreview.ActorAgent {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	atts, err := c.Attachments()
	if err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, err := c.ToAgentSyncIDs(); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(c.Body) == "" && len(atts) == 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}
