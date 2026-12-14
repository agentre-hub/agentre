package review_entity

import (
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// Activity 是审阅「概览」里的一条动态（发起 / 每轮推送 / 每次提交意见 / 状态变化 /
// 合并结果）。**仅追加**：本地没有改一条动态的入口，只有同步落地（UpsertFromSync）
// 会覆盖同一同步标识的已有行——对端可能先记下合并结果、本机再收到同一版。
//
// 读取 ActorAgentID / FixAgentID 时同样必须经 review_repo.Review().ResolveAgentIDs
// 与 ResolveAgentID：Agent 在动态之后才同步到达时，本地 ID 列保持 0。
type Activity struct {
	ID       int64 `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID int64 `gorm:"column:review_id;type:bigint;not null;default:0"`
	// Kind 是 created / pushed / submitted / merged / upstream / closed / reopened。
	Kind             string `gorm:"column:kind;type:text;not null;default:''"`
	ActorKind        string `gorm:"column:actor_kind;type:text;not null;default:''"`
	ActorAgentID     int64  `gorm:"column:actor_agent_id;type:bigint;not null;default:0"`
	ActorAgentSyncID string `gorm:"column:actor_agent_sync_id;type:text;not null;default:''"`
	At               int64  `gorm:"column:at;type:bigint;not null;default:0"`
	Round            int    `gorm:"column:round;type:int;not null;default:0"`
	HeadSHA          string `gorm:"column:head_sha;type:text;not null;default:''"`
	BaseSHA          string `gorm:"column:base_sha;type:text;not null;default:''"`
	// CommitsJSON 是这一轮包含的提交列表（[{sha,subject}]）。存成一列 JSON 而不是
	// 第五张表：它只随动态一起读写，没有单独查询它的地方。
	CommitsJSON string `gorm:"column:commits_json;type:text;not null;default:''"`
	// Verdict 是这次提交的结论（changes / approve）；CommentCount 是本轮新评论数。
	Verdict      string `gorm:"column:verdict;type:text;not null;default:''"`
	CommentCount int    `gorm:"column:comment_count;type:int;not null;default:0"`
	Summary      string `gorm:"column:summary;type:text;not null;default:''"`
	// FixAgentID / FixAgentSyncID 是「需修改」要交给的那个修改人（同 Review 的两列口径）。
	FixAgentID     int64  `gorm:"column:fix_agent_id;type:bigint;not null;default:0"`
	FixAgentSyncID string `gorm:"column:fix_agent_sync_id;type:text;not null;default:''"`
	MergeMethod    string `gorm:"column:merge_method;type:text;not null;default:''"`
	MergedSHA      string `gorm:"column:merged_sha;type:text;not null;default:''"`
	OK             bool   `gorm:"column:ok;type:boolean;not null;default:0"`
	Reason         string `gorm:"column:reason;type:text;not null;default:''"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Activity) TableName() string { return "review_activities" }

// Commits 解出这一轮包含的提交列表。空串（没有记录）与坏 JSON 都交回 nil：
// 概览少一段提交列表比让整个页面报错好。
func (a *Activity) Commits() []sharedreview.CommitInfo {
	if a == nil || a.CommitsJSON == "" {
		return nil
	}
	var out []sharedreview.CommitInfo
	if err := json.Unmarshal([]byte(a.CommitsJSON), &out); err != nil {
		return nil
	}
	return out
}

// SetCommits 把提交列表写进这一列。没有提交时写空串，不写 JSON null——空串与 null
// 在载荷里都省略，落库时保持同一种「没有」。
func (a *Activity) SetCommits(commits []sharedreview.CommitInfo) {
	if len(commits) == 0 {
		a.CommitsJSON = ""
		return
	}
	raw, err := json.Marshal(commits)
	if err != nil {
		a.CommitsJSON = ""
		return
	}
	a.CommitsJSON = string(raw)
}
