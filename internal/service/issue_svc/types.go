package issue_svc

import (
	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 项目范围的三档（见 spec「项目范围」）。空串等同 ScopeAll。
const (
	ScopeAll        = "all"        // 全部项目：不加任何项目条件
	ScopeUnassigned = "unassigned" // 未归属：project_id = 0 那一档
	ScopeProject    = "project"    // 某个项目**及其整棵子树**
)

// ExecutionAssignment 执行归属（Agent / 引擎配置 / 设备 / 模型），全是可选项。从任务开
// 会话时，引擎配置与设备分别作为本会话的引擎配置与手动指定的设备，规则同新会话（spec
// 2026-11-25「看板任务」）；保存任务本身不启动任何执行。
//
// 旧的「执行后端」（issues.agent_backend_id）不在这里：表单不再写它，已有的值原样留在行上。
type ExecutionAssignment struct {
	AssigneeAgentID int64
	// EngineProfileID 0 = 不指定（按成员生效的那份）。非 0 且与已存的不同时必须是活的配置。
	EngineProfileID int64
	// DeviceFingerprint 空 = 不指定（按派发规则自动选）。非空且与已存的不同时必须是参与派发
	// 的设备。
	DeviceFingerprint devicefp.Carrier
	LLMProviderKey    string
	LLMModelKey       string
}

type CreateIssueRequest struct {
	ProjectID int64
	Title     string
	Body      string
	Stage     string // "" = todo
	LabelIDs  []int64
	// Execution 执行归属；零值 = 不指定（跟随 Agent 绑定）。
	Execution ExecutionAssignment
}

type MoveIssueRequest struct {
	ID      int64
	Stage   string
	AfterID int64 // 0 = 落在目标列顶部
}

type UpdateIssueRequest struct {
	ID        int64
	ProjectID int64
	Title     string
	Body      string
	// Stage "" = 不改阶段。编辑态里阶段仍可改（表单从列继承默认值，之后仍能换列）。
	Stage    string
	LabelIDs []int64
	// Execution 执行归属；零值 = 不指定（跟随 Agent 绑定）。
	Execution ExecutionAssignment
}

// ListIssuesRequest 看板的六个筛选条件。「项目」是 Scope + ProjectID 这一对，其余
// 五个逐条落到 issue_repo.ListFilter 上。
type ListIssuesRequest struct {
	Scope     string // "" / ScopeAll / ScopeUnassigned / ScopeProject
	ProjectID int64  // 只在 Scope == ScopeProject 时有意义
	// Keyword 匹配标题、描述与 `#编号`。
	Keyword string
	// LabelIDs + LabelMatchAll = 「任意一个」/「全部满足」；NoLabel = 只看没有标签的。
	LabelIDs      []int64
	LabelMatchAll bool
	NoLabel       bool
	// 更新时间 / 创建时间各一段闭区间（毫秒 epoch，0 = 该端不限）。
	UpdatedFrom int64
	UpdatedTo   int64
	CreatedFrom int64
	CreatedTo   int64
	// DoneWithinDays 「已完成保留多久」：30 / 90，0 = 全部。它替代了写死的
	// 「只显示最近 N 个」，是一个能被摘掉的条件。
	DoneWithinDays int
	Sort           string
}

// IssueDetail issue + 已水合标签。
type IssueDetail struct {
	Issue  *issue_entity.Issue
	Labels []*issue_entity.Label
}

// LabelDetail 标签 + 「被 N 个任务使用」。删除标签前要说清的爆炸半径就是这个数。
type LabelDetail struct {
	Label      *issue_entity.Label
	UsageCount int64
}

// LabelRequest 建标签（ID = 0）与改名 / 换色（ID != 0）共用。
type LabelRequest struct {
	ID   int64
	Name string
	Tone string
}

// ListIssuesResponse 看板一次查询的全部结果。
type ListIssuesResponse struct {
	Issues []*IssueDetail
	// StageCounts 各列的**命中**数（吃全部筛选条件）。
	StageCounts map[string]int64
	// StageTotals 各列的**全部**数（只吃项目范围）。列头显示「命中 / 全部」，两个
	// 数一起随筛选缩水的话分母就没有意义了。
	StageTotals map[string]int64
	// ProjectCounts 每个项目**及其子树**里未完成的任务数（键 0 = 未归属），
	// **不随筛选变化** —— 打开项目选择器的目的就是判断该切到哪。
	ProjectCounts map[int64]int64
}

// CreateLinkedRequest 关联工具窗「新建任务」:在「待办」阶段创建并立即关联到会话。
type CreateLinkedRequest struct {
	SessionID int64
	// Title 为空(去空白后)时取会话标题;从搜索列表进入时是搜索词。
	Title string
}

// LinkedIssueView 关联窗里一条已关联任务。
type LinkedIssueView struct {
	Issue *issue_entity.Issue
	// OtherSessionCount 是除本会话外还关联了这个任务的会话数(「另有 N 个会话」)。
	OtherSessionCount int64
}

// LinkedSessionView 看板卡片上一条关联会话。AgentStatus 取会话自己的 agent_status
// (idle / running / waiting / error),与会话列表的状态标记同一来源。
type LinkedSessionView struct {
	SessionID   int64
	Title       string
	AgentID     int64
	AgentName   string
	AgentStatus string
}

// LinkCandidate 「关联任务」搜索列表的一项。
type LinkCandidate struct {
	Issue  *issue_entity.Issue
	Linked bool
}
