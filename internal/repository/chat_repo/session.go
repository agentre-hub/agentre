// Package chat_repo 提供 chat session 的持久化访问 —— **只有会话**。消息 / 块的实体
// 与仓储归独立域 transcript_repo（决策 8，两个宿主共用一份），调用方直接引它，这里
// 连转发别名都不留：留一个 chat_repo.Message() 就是留一条「消息属于 chat 域」的线索,
// 下一个人会顺着它把第二份消息仓储写回来。由
// transcript_repo.TestChatRepoHoldsSessionsOnly 看住。
//
// 例外是 replacement_recovery.go：它按 session_id 搬动 / 清理 chat_messages 的**归属**
// （会话替换的崩溃恢复），改的是行属于哪条会话而不是消息内容本身，因此仍属会话域。
package chat_repo

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/internal/repository/repoquery"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source session.go -destination mock_chat_repo/mock_session.go

// SessionPin 是会话第一轮钉住的全部内容:引擎配置,以及在哪台设备上跑。设备为空 = 本机
// (ExecDeviceID 也为 0);ExecDeviceID 是这台设备在本机配对表里的行号,没有配对行时为 0。
type SessionPin struct {
	EngineProfileID       int64
	ExecDeviceID          int64
	ExecDeviceFingerprint devicefp.Carrier
}

// SameTarget 报告两份钉住是不是同一份引擎配置、同一台设备。配对行号只是设备在本机的寻址
// 方式(重新配对会变),不参与比较。
func (p SessionPin) SameTarget(other SessionPin) bool {
	return p.EngineProfileID == other.EngineProfileID && p.ExecDeviceFingerprint == other.ExecDeviceFingerprint
}

// SessionPinOutcome 是 PinSession 的结果。零值不是任何一种结果:漏填不会被当成已保存。
type SessionPinOutcome int

const (
	// SessionPinSaved 这次写入钉住了会话。
	SessionPinSaved SessionPinOutcome = iota + 1
	// SessionPinUnchanged 会话早已钉成同一份(重试或重放),什么都没写。
	SessionPinUnchanged
	// SessionPinConflict 会话已钉在别的引擎配置或设备上(例如并发的另一个第一轮),什么都没写。
	SessionPinConflict
	// SessionPinMissing 会话不存在或已软删,什么都没写。
	SessionPinMissing
)

// SessionPinResult 是 PinSession 的结果与会话行此刻的钉住(SessionPinMissing 时为零值)。
type SessionPinResult struct {
	Outcome SessionPinOutcome
	Stored  SessionPin
}

type SessionRepo interface {
	Find(ctx context.Context, id int64) (*chat_entity.Session, error)
	// FindAnyStatus 不看状态:软删的会话行照样交回(行不存在时是 nil)。只给要说出「已删的那条
	// 会话删除时叫什么」的读路径用 —— 分支会话头的「分叉自」(spec 2026-12-04)。
	FindAnyStatus(ctx context.Context, id int64) (*chat_entity.Session, error)
	// FindByIDs 一条 IN 查询取一组仍在的会话(已软删的不返回);没有 ID 时不查库。
	FindByIDs(ctx context.Context, ids []int64) ([]*chat_entity.Session, error)
	// FindByConversationID 按对话的全局身份取本机这一行(spec 2026-08-31 决策 12 那
	// 层「conversation_id ↔ 本地主键」翻译的唯一落点)。走 conversation_id 上的唯一
	// 索引,一次查询;没有这一行时交回 (nil, nil) —— 「不是一条对话身份」由调用方
	// 在 RPC 边界上先行校验,与「这条对话不在本机」是两个错误码。
	FindByConversationID(ctx context.Context, conversationID string) (*chat_entity.Session, error)
	ListByAgentPaged(ctx context.Context, agentID int64, offset, limit int) ([]*chat_entity.Session, error)
	ListIDsByAgents(ctx context.Context, agentIDs []int64) (map[int64][]int64, error)
	// ListRecentByAgents 批量返回每个 agent 最近 perAgent 条会话 —— 取代逐 agent 调用的
	// ListByAgent(已删除),ListChatAgents 侧栏原先在 agent 数上线性发 SQL(要求 18 /
	// A14)。口径不变:未软删、非子 agent 委派、按 last_message_at DESC, id DESC 排序、
	// 每 agent 截断 perAgent 条;换成窗口函数一次查完,SQL 条数与 agent 数无关(只随
	// agentIDs 按 resetIDChunk 分批增长)。空 agentIDs 不发 SQL。
	ListRecentByAgents(ctx context.Context, agentIDs []int64, perAgent int) (map[int64][]*chat_entity.Session, error)
	// ListAttentionByAgents 是已删除的 ListAttentionByAgent 的批量版本,同一理由(要求
	// 18):口径同原方法 —— 再叠 agent_status IN (running, waiting, error),其余同
	// ListRecentByAgents。
	ListAttentionByAgents(ctx context.Context, agentIDs []int64, perAgent int) (map[int64][]*chat_entity.Session, error)
	// ListIndexPaged 是会话索引全部收窄方式共用的分页查询：可见性口径（未软删 + 非
	// 子 agent 委派）与排序（最近活动优先）恒定，变的只有 SessionIndexFilter。
	// 「按时间」是空 filter，「随手对话」是 ProjectID = 0，机器轴是 DeviceID，
	// agent 的会话列表是 AgentID，搜索则在任意一维之上再叠 Keyword。
	ListIndexPaged(ctx context.Context, filter SessionIndexFilter, offset, limit int) ([]*chat_entity.Session, error)
	// ListForRollup 取活动统计要的那些会话：未删、非子 agent 委派、至少跑过一轮
	// （last_message_at > 0），且建立时刻不早于 createdFromMs（0 = 不设下界）。
	//
	// 下界必须下推到 SQL：统计按「建立日」分桶，而界面问的通常只是最近 30 天 ——
	// 在内存里过滤等于为一张 30 天的图把三年的会话全读一遍。
	ListForRollup(ctx context.Context, createdFromMs int64) ([]*chat_entity.Session, error)
	// CountIndex 是 ListIndexPaged 在同一个 filter 下的总数，供「还有 N 条」与翻页
	// 终止判断。两者必须收同一个 filter：拿未过滤的总数去配过滤后的列表，组头的
	// 「会话 N」就会和它下面的行自相矛盾。
	CountIndex(ctx context.Context, filter SessionIndexFilter) (int64, error)
	// ListForCleanup 给批量清理取候选：未软删、按 SessionCleanupFilter 收窄，按 id 升序。
	// 不按 agent_status 过滤 —— 进行中 / 等用户操作的会话也要读出来，由调用方记成「保留」。
	ListForCleanup(ctx context.Context, filter SessionCleanupFilter) ([]*chat_entity.Session, error)
	// ReassignProject 把 project_id 从 fromProjectID 整批改挂到 toProjectID（R11a
	// 的项目合并）。刻意**不带 status / purpose 过滤**：软删的会话与子 agent 委派
	// 会话在项目会话列表里都看不见（被 nonSubagentScope 排除），逐行改挂必然
	// 把它们漏在原地，而 R11a 要求合并后不留下任何指向已消失项目的引用。
	ReassignProject(ctx context.Context, fromProjectID, toProjectID int64) error
	CountByAgent(ctx context.Context, agentID int64) (int64, error)
	CountByAgents(ctx context.Context, agentIDs []int64) (map[int64]int64, error)
	CountRunningByAgents(ctx context.Context, agentIDs []int64) (map[int64]int, error)
	CountActiveByProject(ctx context.Context, projectID int64, agentStatuses []string) (int64, error)
	CountActive(ctx context.Context, agentStatuses []string) (int64, error)
	// ListActive 列出 status=ACTIVE 且 agent_status 在指定集合内的顶层会话(与 CountActive
	// 同一判据,排除子 agent 委派会话)。
	ListActive(ctx context.Context, agentStatuses []string) ([]*chat_entity.Session, error)
	Create(ctx context.Context, s *chat_entity.Session) error
	Update(ctx context.Context, s *chat_entity.Session) error
	UpdatePermissionMode(ctx context.Context, sessionID int64, mode string) error
	// UpdatePermissionModeAtLaunch sets the launched-mode snapshot for a session.
	// Called by the claudecode runner after spawning the CLI subprocess. Never
	// invoked through the user-facing SetPermissionMode IPC — that one only
	// touches permission_mode.
	UpdatePermissionModeAtLaunch(ctx context.Context, sessionID int64, mode string) error
	// UpdateModelTarget 改写会话级 LLM ModelTarget(provider_key + model_key 同一条
	// 原子语句,spec 2026-08-11 决策 1)。
	//   - providerKey 空 + modelKey 空 = inherit-agent(跟随 agent 绑定);
	//   - providerKey 非空 + modelKey 空 = provider-default(每轮解析该 Provider 当前默认);
	//   - 两者都非空 = fixed-model(解析指定启用子模型)。
	// 由 chat_svc.SetChatSessionModelTarget 调用;切换允许发生在轮中,所以只碰这两列,
	// 不走整行 Save —— 后者会把并发轮次正在写的状态列一起盖掉。同理这两列都在 Update
	// 的 Omit 清单里:轮次收尾的整行回写拿的是轮次开始时读出的旧实体。
	UpdateModelTarget(ctx context.Context, sessionID int64, providerKey, modelKey string) error
	// UpdateCLIModel 原子保存 CLI 选择并清空供应商目标。
	UpdateCLIModel(ctx context.Context, sessionID int64, mode, value string) error
	// UpdateReasoningEffort 改写会话级思考力度(chat_sessions.reasoning_effort,spec
	// 2026-09-01 决策 1)。空串 = 跟随该会话那一档 backend 的配置,是要**显式写下去**
	// 的值,不是「不改」。由 chat_svc.SetChatSessionReasoningEffort 调用;切换允许发生
	// 在轮中(新档位自下一轮 spawn 生效),所以只碰这一列,不走整行 Save —— 后者会把
	// 并发轮次正在写的状态列一起盖掉。同理这一列不在 sessionUpdateWhitelist 里。
	UpdateReasoningEffort(ctx context.Context, sessionID int64, effort string) error
	// UpdateContextWindow 落库 runtime 探到的 model 上下文窗口。轮内随时可能到帧,
	// 且**带外轮**(自主续轮 / 后台 subagent 活动轮)也会写它 —— 而带外轮手里的实体
	// 是它起步时读出的快照。走整行 Save 的话,用户在带外轮进行中发的新一轮刚写好的
	// agent_status=running / last_message_at 会被那份旧快照原样拍回去,会话在库里退
	// 回 idle(sess-2974)。所以这里只碰 context_window 一列。
	UpdateContextWindow(ctx context.Context, sessionID int64, tokens int) error
	// UpdateTitle 窄写 title 与 title_source，不碰轮中状态列。
	// onlyIfNotCustom=true 时在 WHERE 里守 title_source != 'custom'，保证并发手动改名
	// 不会被异步自动标题覆盖；返回是否真的更新了行。
	UpdateTitle(ctx context.Context, sessionID int64, title, titleSource string, onlyIfNotCustom bool) (updated bool, err error)
	// SaveMemorySnapshot 在会话首个回合存下它的记忆快照(spec 2026-11-11 决策 11),
	// 空串同样是一份快照:「这条会话不带记忆」也在首个回合定下。只在还没取过时写入,
	// saved=false 表示这条会话早已有快照(或已不存在),调用方应改用库里那份。快照两列
	// 不在 sessionUpdateWhitelist 里,整行回写碰不到它们。
	SaveMemorySnapshot(ctx context.Context, sessionID int64, snapshot string) (saved bool, err error)
	// CompleteFork 把分支首轮派生出来的新 provider 会话落成这条会话的正式会话,并在同一条
	// 语句里清空两列待派生(spec 2026-12-04「续聊」)。两列待派生刻意不在
	// sessionUpdateWhitelist 里(轮次收尾的整行回写拿的是轮次开始时读出的旧实体,会把它们
	// 拍回旧值),所以清空只能走这条窄写。三列必须一条语句:先写 id 再清待派生之间崩一次,
	// 下一次发送就会从源会话再派生一个新会话,分支上一轮的上下文整段丢掉。
	// providerSessionID 为空 = 不认领任何会话、只清待派生(重写还没派生的分支的第一轮,
	// 这一轮从头开新会话)。
	CompleteFork(ctx context.Context, sessionID int64, providerSessionID string) error
	// UpdateExecDaemon 更新一条**已经钉住**的会话此刻所在的配对行(paired_agentreds.id)与 daemon
	// 实例标识(sha256:<hex>)。两列同一条语句一并写入、都不在 Update 的白名单里,不拆成两个写入点
	// ——这是已经踩过的坑(见 session.go Update 上的注释)。实例标识变了时,event_cursor 在同一条
	// 语句里归零 —— 游标只在签发它的那个 daemon 实例里有意义。标识不变则原样保留游标。
	//
	// 条件在同一条语句的 WHERE 里,不靠先查再写:
	//   - 没钉住(engine_profile_id = 0)的会话不动:钉住只由 PinSession / 建行的 INSERT 写,只补
	//     设备就是只钉一半;
	//   - 已钉住的会话只在「同一个配对行」(daemon 重装后的新实例)或「同一个实例标识」(重新配对
	//     后的新行)时更新,不会被换到另一台设备。配对行号自增、不复用。
	// 一行都不符合不算错误。
	UpdateExecDaemon(ctx context.Context, sessionID int64, deviceID int64, daemonFingerprint devicefp.Carrier) error
	// UpdateEventCursor 记录桌面端已消费到的 daemon 通知 seq。只碰这一列,执行位置与
	// 实例标识由 UpdateExecDaemon 负责。daemonFingerprint 是签发这个 seq 的
	// daemon 实例标识,进 WHERE 做守卫:会话已改绑后老连接迟到的写入落空(不报错,同
	// MarkRead 的「写不进也算成功」),下次重连至多重复拉取,而不会跳过新实例的开头。
	UpdateEventCursor(ctx context.Context, sessionID int64, daemonFingerprint devicefp.Carrier, seq int64) error
	// PinSession 把第一轮派发出来的引擎配置与设备一次写进会话行(spec 2026-11-25 决策 10)。
	// engine_profile_id、exec_device_id、exec_device_fingerprint 在同一条语句里写,不会只写
	// 一半;换了设备时 event_cursor 在同一条语句里归零(与 UpdateExecDaemon 同一条规则)。
	//
	// 先写先得:只写未软删、还没钉引擎配置、且设备列为空或就是这台设备的会话;其余情况一列
	// 都不改,由 SessionPinResult.Outcome 说明原因。出错时调用方按「没钉上」处理。
	PinSession(ctx context.Context, sessionID int64, pin SessionPin) (SessionPinResult, error)
	// ListRemoteExecSessions 列出记录了远端执行位置的活跃会话(exec_device_id > 0 且
	// 带实例标识)。App 启动后的补齐靠它回答「该连谁」——(会话, daemon, 游标) 三者
	// 都在这一行上,不必再回头遍历 agent / backend 才知道会话跑在哪。
	//
	// 实例标识为空的行一并排除:游标只在签发它的那个 daemon 实例里有意义,标识为空时
	// LoadCursor 一律判失效,对它发起补齐只是白跑一轮 RPC。
	//
	// 取材是**有界**的(见 catchUpLimit):补齐会为每条会话装一个轮次消费方、加一份池
	// 连接引用、开一条自主轮监视,所以它不能返回「历史上曾远端执行过的每一条」。界是
	// 条数,不是时间 —— 一条本地停在 idle、远端却由后台任务续过轮的会话,日志今天还
	// 在(agentred 不再回收),按时间挡掉它就是永远补不回来。落在界外的会话不会被补齐、
	// 也不会被判定(一行都不碰),下次用户在它上面发消息时照常走 borrow → attach,该拉
	// 的日志一条不少。
	ListRemoteExecSessions(ctx context.Context) ([]*chat_entity.Session, error)
	// MarkRead 单调推进 last_read_at: 仅当 ts 严格大于当前值时写入。
	// 避免 stream-done 与 LoadSession 乱序时把已读时间冲回旧值。
	// 会话不存在 / 已软删 / ts 不更新 都算成功（不返回 ErrRecordNotFound）。
	MarkRead(ctx context.Context, sessionID int64, ts int64) error
	SoftDelete(ctx context.Context, id int64) error
	// ResetActiveSessions 启动期把所有 agent_status IN ('running','waiting') 且
	// 未软删除的 session 翻成 'error'。app crash / 强行
	// 重启 / wails dev hot-reload 都会留下 turn goroutine 死了但 DB 状态没收
	// 尾的"重启遗孤",前端 sidebar 会一直亮"运行中"。该清理不能在 bootstrap.Init
	// 里直接调用；主 Wails 实例 Startup 后再调,确保第二实例不会误伤仍在运行的 turn。
	// 返回受影响行数,仅供日志使用。
	//
	// **跑在远端 daemon 上的会话(exec_device_id > 0 且带实例标识)不在清理范围内**:
	// 它们的执行者是另一台机器上的进程,不随桌面 App 退出而消亡(R4)。在连上那台
	// daemon 之前无从知道它是不是还在跑,翻成 error 就是报一个假失败 —— 而一条在桌面端
	// 离线期间没产出任何新内容的会话不会被重放改写,那条假失败会永久留在界面上。
	// 它们改由 chat_svc.CatchUpRemoteSessions 按 daemon 交回的生命周期逐条收尾
	// (见 ResetActiveSessionsByIDs)。
	ResetActiveSessions(ctx context.Context) (int64, error)
	// ResetActiveSessionsByIDs 把点名的这些会话里还停在 running / waiting 的翻成
	// 'error',返回受影响行数。空列表不发 SQL;id 多了按 resetIDChunk 分批发,
	// 一条塞满的 IN ? 会撞上 SQLite 的预编译参数上限。
	//
	// 它是启动期清理在远端会话那一半的落点:补齐连上 daemon、拿到会话清单之后,
	// daemon 说不在跑的那些才由它收尾。
	ResetActiveSessionsByIDs(ctx context.Context, ids []int64) (int64, error)
	// ListIDsByProviderSessions 回答「这些 provider session 是不是已经在库里」，
	// 返回 provider_session_id → 会话 id（未命中的 key 不出现）。导入本地会话的判重
	// 走它（2026-08-26 spec 决策 18：来源标记只用于展示，判重一律以库里的
	// provider_session_id 为准）。
	//
	// 刻意**不挂 nonSubagentScope**：这一问不是「列表里该显示谁」，而是「这个 CLI
	// 会话有没有被认领过」。子 agent 委派会话同样占着一个 provider_session_id，把它
	// 排除掉就会让同一条 CLI 会话被导入第二次，两条 agentre 会话争同一个 resume 目标。
	//
	// 空串 / 全空白的入参被丢弃后才发 SQL：绝大多数会话的 provider_session_id 是空串
	// （还没跑过第一轮），一个空串候选会把它们全部命中。
	ListIDsByProviderSessions(ctx context.Context, providerSessionIDs []string) (map[string]int64, error)
}

var defaultSession SessionRepo

func Session() SessionRepo             { return defaultSession }
func RegisterSession(impl SessionRepo) { defaultSession = impl }
func NewSession() SessionRepo          { return &sessionRepo{} }

// nonSubagentScope 排除子 agent 委派会话(purpose='subagent_call')。这类会话由 agent_call
// 同步委派出来、一次性隔离, 不是用户顶层会话, 不应出现在任何 agent/项目的会话列表或计数里。
// 本 scope 必须无条件挂在每个列表/计数查询上, 否则子 agent 委派会话会从侧栏漏出来。
func nonSubagentScope(db *gorm.DB) *gorm.DB {
	return db.Where("purpose <> ?", chat_entity.SessionPurposeSubagent)
}

type sessionRepo struct{}

func (r *sessionRepo) Find(ctx context.Context, id int64) (*chat_entity.Session, error) {
	out := &chat_entity.Session{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out.ApplyDerivedFields()
	return out, nil
}

func (r *sessionRepo) FindAnyStatus(ctx context.Context, id int64) (*chat_entity.Session, error) {
	out := &chat_entity.Session{}
	err := db.Ctx(ctx).Where("id = ?", id).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out.ApplyDerivedFields()
	return out, nil
}

func (r *sessionRepo) FindByIDs(ctx context.Context, ids []int64) ([]*chat_entity.Session, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []*chat_entity.Session
	if err := db.Ctx(ctx).Where("id IN ? AND status = ?", ids, consts.ACTIVE).Find(&rows).Error; err != nil {
		return nil, err
	}
	applySessionDerivedFields(rows)
	return rows, nil
}

func (r *sessionRepo) FindByConversationID(ctx context.Context, conversationID string) (*chat_entity.Session, error) {
	if conversationID == "" {
		return nil, nil
	}
	out := &chat_entity.Session{}
	err := db.Ctx(ctx).Where("conversation_id = ? AND status = ?", conversationID, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out.ApplyDerivedFields()
	return out, nil
}

// ListByAgentPaged 按 last_message_at DESC 翻页返回 agent 的未删除会话。
// 服务层负责对 offset/limit 做边界裁剪；repo 只忠实按参数查。
func (r *sessionRepo) ListByAgentPaged(ctx context.Context, agentID int64, offset, limit int) ([]*chat_entity.Session, error) {
	var rows []*chat_entity.Session
	q := db.Ctx(ctx).
		Where("agent_id = ? AND status = ?", agentID, consts.ACTIVE).
		Scopes(nonSubagentScope)
	err := q.
		Order("last_message_at DESC, id DESC").
		Offset(offset).
		Limit(limit).
		Find(&rows).Error
	applySessionDerivedFields(rows)
	return rows, err
}

func (r *sessionRepo) ListIDsByAgents(ctx context.Context, agentIDs []int64) (map[int64][]int64, error) {
	out := make(map[int64][]int64, len(agentIDs))
	if len(agentIDs) == 0 {
		return out, nil
	}
	rows := []struct {
		AgentID int64 `gorm:"column:agent_id"`
		ID      int64 `gorm:"column:id"`
	}{}
	q := db.Ctx(ctx).
		Table("chat_sessions").
		Select("agent_id, id").
		Where("agent_id IN ? AND status = ?", agentIDs, consts.ACTIVE).
		Scopes(nonSubagentScope)
	err := q.
		Order("agent_id ASC, last_message_at DESC, id DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.AgentID] = append(out[row.AgentID], row.ID)
	}
	return out, nil
}

// sessionsWindowSQL 是 ListRecentByAgents / ListAttentionByAgents 共用的窗口查询:按
// agent_id 分区、组内 last_message_at DESC, id DESC 排序,取每个 agent 的前 N
// 条 —— 这与已删除的 ListByAgent / ListAttentionByAgent 逐 agent LIMIT 是同一个排序
// 语义,只是把 N 次查询压成 1 次(要求 18)。extraWhere 是 ListAttentionByAgents 在
// ListRecentByAgents 的口径之上叠的 agent_status 收窄(" AND agent_status IN
// (?)"),ListRecentByAgents 传空串。外层 ORDER BY 与内层分区序一致,好按 agent_id
// 分组收进 map 且组内顺序与原先逐 agent 查询一致。
func sessionsWindowSQL(extraWhere string) string {
	return "SELECT * FROM `chat_sessions` WHERE id IN (" +
		"SELECT id FROM (" +
		"SELECT id, ROW_NUMBER() OVER (PARTITION BY agent_id ORDER BY last_message_at DESC, id DESC) AS rn " +
		"FROM `chat_sessions` WHERE agent_id IN (?) AND status = ? AND purpose <> ?" + extraWhere +
		") t WHERE rn <= ?" +
		") ORDER BY agent_id ASC, last_message_at DESC, id DESC"
}

func (r *sessionRepo) ListRecentByAgents(ctx context.Context, agentIDs []int64, perAgent int) (map[int64][]*chat_entity.Session, error) {
	return r.listByAgentsWindow(ctx, agentIDs, perAgent, false)
}

func (r *sessionRepo) ListAttentionByAgents(ctx context.Context, agentIDs []int64, perAgent int) (map[int64][]*chat_entity.Session, error) {
	return r.listByAgentsWindow(ctx, agentIDs, perAgent, true)
}

// listByAgentsWindow 按 resetIDChunk 分批发窗口查询,把每批结果按 agent_id 分组追加进
// map。空 agentIDs 一条 SQL 都不发,与其余批量方法(CountByAgents / ListIDsByAgents)
// 同一口径。
func (r *sessionRepo) listByAgentsWindow(
	ctx context.Context, agentIDs []int64, perAgent int, attentionOnly bool,
) (map[int64][]*chat_entity.Session, error) {
	out := make(map[int64][]*chat_entity.Session, len(agentIDs))
	if len(agentIDs) == 0 {
		return out, nil
	}
	extraWhere := ""
	if attentionOnly {
		extraWhere = " AND agent_status IN (?)"
	}
	sqlStr := sessionsWindowSQL(extraWhere)
	for start := 0; start < len(agentIDs); start += resetIDChunk {
		chunk := agentIDs[start:min(start+resetIDChunk, len(agentIDs))]
		args := []any{chunk, consts.ACTIVE, chat_entity.SessionPurposeSubagent}
		if attentionOnly {
			args = append(args, []string{"running", "waiting", "error"})
		}
		args = append(args, perAgent)
		var rows []*chat_entity.Session
		if err := db.Ctx(ctx).Raw(sqlStr, args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		applySessionDerivedFields(rows)
		for _, row := range rows {
			out[row.AgentID] = append(out[row.AgentID], row)
		}
	}
	return out, nil
}

// CountByAgents 批量统计每个 agent 的未删除会话数。
// 用于 ListAgents 一次把侧栏「查看全部 N 个会话」需要的总数都查出来，
// 避免每个 agent 单独发一条 COUNT。
func (r *sessionRepo) CountByAgents(ctx context.Context, agentIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(agentIDs))
	if len(agentIDs) == 0 {
		return out, nil
	}
	rows := []struct {
		AgentID int64 `gorm:"column:agent_id"`
		N       int64 `gorm:"column:n"`
	}{}
	q := db.Ctx(ctx).
		Table("chat_sessions").
		Select("agent_id, COUNT(*) AS n").
		Where("agent_id IN ? AND status = ?", agentIDs, consts.ACTIVE).
		Scopes(nonSubagentScope)
	err := q.
		Group("agent_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.AgentID] = row.N
	}
	return out, nil
}

// CountByAgent 给 popover 拼 hasMore / "已加载 X / Y" 用。
func (r *sessionRepo) CountByAgent(ctx context.Context, agentID int64) (int64, error) {
	var n int64
	q := db.Ctx(ctx).
		Model(&chat_entity.Session{}).
		Where("agent_id = ? AND status = ?", agentID, consts.ACTIVE).
		Scopes(nonSubagentScope)
	err := q.Count(&n).Error
	return n, err
}

// CountRunningByAgents 统计每个 agent 处在 "running" 状态的未删除会话数,
// 用于侧栏判断 agent 是否真的正在跑 turn(对应 UI 上的"运行中"呼吸灯)。
// 注意:不要把 consts.ACTIVE(软删除位)误用为"运行中"语义 —— 那会让任何有历史会话的
// agent 一直亮灯。真实"是否在跑"由 chat_sessions.agent_status 表达。
//
// 挂 nonSubagentScope: 子 agent 委派会话从侧栏隐藏、点不进去,让它点亮呼吸灯会留下
// 「亮灯却无会话可看」的死角,故运行中的子 agent 轮不计入呼吸灯。
func (r *sessionRepo) CountRunningByAgents(ctx context.Context, agentIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(agentIDs))
	if len(agentIDs) == 0 {
		return out, nil
	}
	rows := []struct {
		AgentID int64 `gorm:"column:agent_id"`
		N       int   `gorm:"column:n"`
	}{}
	err := db.Ctx(ctx).
		Table("chat_sessions").
		Select("agent_id, COUNT(*) AS n").
		Where("agent_id IN ? AND agent_status = ? AND status = ?", agentIDs, "running", consts.ACTIVE).
		Scopes(nonSubagentScope).
		Group("agent_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.AgentID] = row.N
	}
	return out, nil
}

// SessionIndexFilter 是会话索引查询的收窄条件。每一维都可以缺省（nil / 空串），
// 缺省即「这一维不收窄」。
//
// 三个 id 维用指针而不是 -1 之类的哨兵：**0 在每一维上都是有意义的取值** ——
// ProjectID = 0 是「随手对话」，DeviceID = 0 是本机（chat_entity.Session 的约定，
// 绝大多数会话都在这一格）。哨兵会把它们连同「不收窄」一起吃掉。
//
// 三个 id 维在调用点上互斥（索引一次只按一根轴分组），但类型不去强制这一点：
// Keyword 必须能叠在其中任意一维上，而「哪一维 + 关键词」的组合由调用方决定。
type SessionIndexFilter struct {
	// ProjectID 收窄到某个项目；指向 0 即未挂项目的「随手对话」。
	ProjectID *int64
	// ProjectIDs 收窄到一组项目（如父项目及其子项目）；空 = 不收窄，含 0 表示包含未挂项目的会话。
	ProjectIDs []int64
	// DeviceID 收窄到会话**跑在哪台机器上**（exec_device_id）；指向 0 即本机。
	DeviceID *int64
	// AgentID 收窄到某个 agent 名下。
	AgentID *int64
	// ConversationIDs 收窄到点名的这几条对话（空 = 不收窄）。它是身份上的点查，不是
	// 又一个分组维度：调用方已经知道自己要哪几条时（远端详情页要一条摘要、账号要它
	// 保存过的那些），这比翻整份清单去找它们便宜一个数量级。
	ConversationIDs []string
	// Keyword 是索引搜索框里的查询，按空白（含全角空格）拆词，每个词都必须命中会话标题、
	// agent 名、项目名、conversation_id、provider_session_id，或可解析为 `sess-<正整数>` /
	// 纯正整数时的 chat_sessions.id —— 后两维名字靠 LEFT JOIN 取回，语义只有这一份。
	// 空串 / 全空白 = 不搜。
	Keyword string
}

// SessionCleanupFilter 是批量清理的收窄条件（spec 2026-11-12「批量清理」）。
// 三个数值维的 0 都是「不收窄」：ProjectID = 0 因此不是「随手对话」，未挂项目的会话
// 只属于「全部项目」。
type SessionCleanupFilter struct {
	// BeforeMs > 0 时只取最后活动早于它的会话；最后活动 = last_message_at，从没有过
	// 消息（0）的按 createtime。
	BeforeMs int64
	AgentID  int64
	// ProjectID > 0 收窄到该项目。
	ProjectID int64
	// Subagent 取反：false 取用户看得见的顶层会话，true 只取子 agent 委派会话
	// （它们随清理一起删，但不计入展示的数量）。
	Subagent bool
}

// parseSessionKeywordID 把 `sess-<正整数>`（大小写不敏感）或纯正整数解析成
// chat_sessions.id；不接受符号位、非数字字符、0 或溢出值。
func parseSessionKeywordID(kw string) (int64, bool) {
	raw := kw
	if len(raw) > len("sess-") && strings.EqualFold(raw[:len("sess-")], "sess-") {
		raw = raw[len("sess-"):]
	}
	if raw == "" {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// indexScope 是索引全部查询共用的 WHERE。列名一律带 `chat_sessions.` 前缀：
// 关键词分支会 JOIN 上 agents / projects，而这两张表同样有 name / status / id 列，
// 不限定表名的话 SQLite 直接报 ambiguous column。
func indexScope(f SessionIndexFilter) func(*gorm.DB) *gorm.DB {
	return func(d *gorm.DB) *gorm.DB {
		if f.ProjectID != nil {
			d = d.Where("chat_sessions.project_id = ?", *f.ProjectID)
		}
		if len(f.ProjectIDs) > 0 {
			d = d.Where("chat_sessions.project_id IN ?", f.ProjectIDs)
		}
		if f.DeviceID != nil {
			d = d.Where("chat_sessions.exec_device_id = ?", *f.DeviceID)
		}
		if f.AgentID != nil {
			d = d.Where("chat_sessions.agent_id = ?", *f.AgentID)
		}
		if len(f.ConversationIDs) > 0 {
			d = d.Where("chat_sessions.conversation_id IN ?", f.ConversationIDs)
		}
		d = d.
			Where("chat_sessions.status = ?", consts.ACTIVE).
			Where("chat_sessions.purpose <> ?", chat_entity.SessionPurposeSubagent)

		words := strings.Fields(f.Keyword)
		if len(words) == 0 {
			return d
		}
		// LEFT JOIN 而不是 INNER：agent / 项目档被删掉的会话照样要能按标题或 ID 搜到。
		d = d.
			Joins("LEFT JOIN agents ON agents.id = chat_sessions.agent_id").
			Joins("LEFT JOIN projects ON projects.id = chat_sessions.project_id")
		// 每个词各自成一组 OR（GORM 多 Where 自动加括号）再 AND，防止 OR 破坏前头的筛选条件优先级。
		const keywordLikeExpr = `chat_sessions.title LIKE ? ESCAPE '\' OR agents.name LIKE ? ESCAPE '\' OR projects.name LIKE ? ESCAPE '\' OR chat_sessions.conversation_id LIKE ? ESCAPE '\' OR chat_sessions.provider_session_id LIKE ? ESCAPE '\'`
		for _, w := range words {
			like := "%" + repoquery.EscapeLike(w) + "%"
			if id, ok := parseSessionKeywordID(w); ok {
				d = d.Where(`chat_sessions.id = ? OR `+keywordLikeExpr, id, like, like, like, like, like)
			} else {
				d = d.Where(keywordLikeExpr, like, like, like, like, like)
			}
		}
		return d
	}
}

// ListIndexPaged 见接口注释。
func (r *sessionRepo) ListIndexPaged(ctx context.Context, filter SessionIndexFilter, offset, limit int) ([]*chat_entity.Session, error) {
	var rows []*chat_entity.Session
	q := db.Ctx(ctx).Model(&chat_entity.Session{}).Scopes(indexScope(filter))
	if len(strings.Fields(filter.Keyword)) > 0 {
		// JOIN 之后 `SELECT *` 会把 agents / projects 的 id、name、status 一起选出来
		// 盖掉会话自己的列 —— 扫出来的 Session 会带着别人的 id。
		q = q.Select("chat_sessions.*")
	}
	err := q.
		Order("chat_sessions.last_message_at DESC, chat_sessions.id DESC").
		Offset(offset).
		Limit(limit).
		Find(&rows).Error
	applySessionDerivedFields(rows)
	return rows, err
}

// ListForRollup 见接口注释。
func (r *sessionRepo) ListForRollup(ctx context.Context, createdFromMs int64) ([]*chat_entity.Session, error) {
	var rows []*chat_entity.Session
	q := db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("status = ?", consts.ACTIVE).
		Where("purpose <> ?", chat_entity.SessionPurposeSubagent).
		Where("last_message_at > ?", 0)
	if createdFromMs > 0 {
		q = q.Where("createtime >= ?", createdFromMs)
	}
	err := q.Order("createtime ASC, id ASC").Find(&rows).Error
	applySessionDerivedFields(rows)
	return rows, err
}

// CountIndex 见接口注释。
func (r *sessionRepo) CountIndex(ctx context.Context, filter SessionIndexFilter) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Model(&chat_entity.Session{}).
		Scopes(indexScope(filter)).
		Count(&n).Error
	return n, err
}

// ListForCleanup 见接口注释。
func (r *sessionRepo) ListForCleanup(ctx context.Context, f SessionCleanupFilter) ([]*chat_entity.Session, error) {
	var rows []*chat_entity.Session
	q := db.Ctx(ctx).Model(&chat_entity.Session{}).Where("status = ?", consts.ACTIVE)
	if f.Subagent {
		q = q.Where("purpose = ?", chat_entity.SessionPurposeSubagent)
	} else {
		q = q.Where("purpose <> ?", chat_entity.SessionPurposeSubagent)
	}
	if f.AgentID > 0 {
		q = q.Where("agent_id = ?", f.AgentID)
	}
	if f.ProjectID > 0 {
		q = q.Where("project_id = ?", f.ProjectID)
	}
	if f.BeforeMs > 0 {
		q = q.Where("CASE WHEN last_message_at > 0 THEN last_message_at ELSE createtime END < ?", f.BeforeMs)
	}
	err := q.Order("id ASC").Find(&rows).Error
	applySessionDerivedFields(rows)
	return rows, err
}

// ReassignProject 见接口注释：WHERE 里只有 project_id，没有 status / purpose。
func (r *sessionRepo) ReassignProject(ctx context.Context, fromProjectID, toProjectID int64) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("project_id = ?", fromProjectID).
		Updates(map[string]any{
			"project_id": toProjectID,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

// CountActiveByProject 统计项目下 status=ACTIVE 且 agent_status 在指定集合内的会话数。
// project_svc.Delete 用它做守门：还有 running/waiting 会话时拒绝删项目。
// 子 agent 委派会话仍被 nonSubagentScope 排除。
func (r *sessionRepo) CountActiveByProject(ctx context.Context, projectID int64, agentStatuses []string) (int64, error) {
	q := db.Ctx(ctx).
		Model(&chat_entity.Session{}).
		Where("project_id = ? AND status = ?", projectID, consts.ACTIVE)
	if len(agentStatuses) > 0 {
		q = q.Where("agent_status IN ?", agentStatuses)
	}
	q = q.Scopes(nonSubagentScope)
	var n int64
	err := q.Count(&n).Error
	return n, err
}

// CountActive 统计 status=ACTIVE 且 agent_status 在指定集合内的会话总数(跨所有 agent/项目)。
// 退出二次确认用它判断是否还有进行中的会话:agentStatuses 传 {"running","waiting"}。
func (r *sessionRepo) CountActive(ctx context.Context, agentStatuses []string) (int64, error) {
	var n int64
	err := db.Ctx(ctx).
		Model(&chat_entity.Session{}).
		Where("status = ? AND agent_status IN ?", consts.ACTIVE, agentStatuses).
		Scopes(nonSubagentScope).
		Count(&n).Error
	return n, err
}

// ListActive 列出 status=ACTIVE 且 agent_status 在指定集合内的顶层会话(跨所有 agent/项目)。
// 与 CountActive 同一判据,给「同一份代码上在跑」找候选用。
func (r *sessionRepo) ListActive(ctx context.Context, agentStatuses []string) ([]*chat_entity.Session, error) {
	var rows []*chat_entity.Session
	err := db.Ctx(ctx).
		Where("status = ? AND agent_status IN ?", consts.ACTIVE, agentStatuses).
		Scopes(nonSubagentScope).
		Find(&rows).Error
	applySessionDerivedFields(rows)
	return rows, err
}

func (r *sessionRepo) Create(ctx context.Context, s *chat_entity.Session) error {
	// 建档即有身份(spec 2026-08-31 决策 1)。铸在这里而不是在 5 个建行调用方各铸
	// 一次:漏掉的那一个不会有任何编译期或运行期症状,只是那条对话在线上没有身份。
	// 调用方已经给了号(浏览器铸的 v7、导入交回的 id)时原样收下 —— 另铸一个会让
	// 同一条对话在两侧有两个身份。铸号无 I/O、无网络,未登录 / 离线照样建得起。
	if s.ConversationID == "" {
		id, err := conversationid.New()
		if err != nil {
			return err
		}
		s.ConversationID = id
	}
	now := time.Now().UnixMilli()
	if s.Createtime == 0 {
		s.Createtime = now
	}
	s.Updatetime = now
	err := db.Ctx(ctx).Create(s).Error
	s.ApplyDerivedFields()
	return err
}

// sessionUpdateWhitelist 是整行回写 Update 允许落库的「配置列」(决策 23)。
//
// Save 是整行回写:调用方通常只改了 title / agent_status / last_message_at 之类
// 的一两个字段,却会把手上那份实体的**每一列**都写回去。这份清单曾经反过来写
// (Omit 黑名单:枚举「不许写」的列),但黑名单是手工维护的、漏一列就是静默事故——
// 它曾经漏了 context_window(有专用窄写方法 UpdateContextWindow,却不在 Omit 清单
// 里),导致每轮收尾都把运行时刚探到的上下文窗口拍回轮次开始时读出的旧值。
//
// 现在反过来列「只许写」的列:凡是有专用窄写方法覆盖、或只在建档时写入一次的列,
// 都不在这份白名单里,漏掉一个**配置**列的后果是那次写入不发生、测试立刻抓到,
// 而不是像黑名单那样静默覆盖别人的并发写入:
//   - permission_mode / permission_mode_at_launch —— 运行中切换的模式与 spawn 快照,
//     由 UpdatePermissionMode(AtLaunch) 窄写;
//   - exec_device_id / exec_device_fingerprint / event_cursor(R12)/
//     engine_profile_id —— 轮次开始时读出的实体这几列还是零值,轮次中途
//     PinSession / UpdateExecDaemon / UpdateEventCursor 才把真值写进去,整行
//     回写若碰它们会把「这条会话跑在哪台 daemon 上、钉住哪份引擎配置、消费到哪」一起
//     抹成 0 / 空串 / 0;
//   - provider_key / model_key —— 会话级 ModelTarget 允许在轮中切换(2026-08-10
//     决策 8 / 2026-08-11 决策 1),由 UpdateModelTarget 窄写;
//   - reasoning_effort —— 会话级思考力度同样允许在轮中切换(2026-09-01 决策 1),
//     由 UpdateReasoningEffort 窄写;
//   - cwd —— 会话钉住的工作目录,只在建档时由导入写入(spec 2026-08-26「续跑」),
//     此后没有第二个写入点;
//   - context_window —— 由 UpdateContextWindow 窄写(Problem 18 的现存缺陷);
//   - status —— 软删由 SoftDelete 窄写;整行回写若碰它,一份读得早、状态还是
//     ACTIVE 的旧实体会把并发软删的会话拍回 ACTIVE;
//   - last_read_at —— 由 MarkRead 窄写;
//   - title —— 由 UpdateTitle 窄写(建档时随 Create 写入)。轮次进行中用户照样能改名,
//     收尾手里的是开轮时读的旧名字,写回去就把用户的改名静默撤销了;
//   - project_id —— 由 ReassignProject 窄写,同理:轮次中途合并项目后不得写回旧项目。
//
// 这份白名单里的列在服务层都有「写实体再整行 Update」的路径,Select 不会丢掉谁的
// 写入。
var sessionUpdateWhitelist = []string{
	"agent_id", "agent_status", "last_message_at",
	"provider_session_id", "purpose", "updatetime",
}

func (r *sessionRepo) Update(ctx context.Context, s *chat_entity.Session) error {
	s.Updatetime = time.Now().UnixMilli()
	err := db.Ctx(ctx).Select(sessionUpdateWhitelist).Save(s).Error
	s.ApplyDerivedFields()
	return err
}

func (r *sessionRepo) UpdatePermissionMode(ctx context.Context, sessionID int64, mode string) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{
			"permission_mode": mode,
			"updatetime":      time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) UpdatePermissionModeAtLaunch(ctx context.Context, sessionID int64, mode string) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{
			"permission_mode_at_launch": mode,
			"updatetime":                time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) UpdateModelTarget(ctx context.Context, sessionID int64, providerKey, modelKey string) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{
			"provider_key":   providerKey,
			"model_key":      modelKey,
			"cli_model_mode": "",
			"cli_model":      "",
			"updatetime":     time.Now().UnixMilli(),
		}).Error
}

// UpdateCLIModel 只写互斥的模型选择，不覆盖轮中状态。
func (r *sessionRepo) UpdateCLIModel(ctx context.Context, sessionID int64, mode, value string) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{"cli_model_mode": mode, "cli_model": value, "provider_key": "", "model_key": "", "updatetime": time.Now().UnixMilli()}).Error
}

func (r *sessionRepo) UpdateReasoningEffort(ctx context.Context, sessionID int64, effort string) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{
			"reasoning_effort": effort,
			"updatetime":       time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) UpdateTitle(ctx context.Context, sessionID int64, title, titleSource string, onlyIfNotCustom bool) (bool, error) {
	q := db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE)
	if onlyIfNotCustom {
		q = q.Where("title_source != ?", chat_entity.TitleSourceCustom)
	}
	res := q.Updates(map[string]any{
		"title":        title,
		"title_source": titleSource,
		"updatetime":   time.Now().UnixMilli(),
	})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *sessionRepo) UpdateContextWindow(ctx context.Context, sessionID int64, tokens int) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{
			"context_window": tokens,
			"updatetime":     time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) CompleteFork(ctx context.Context, sessionID int64, providerSessionID string) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ?", sessionID, consts.ACTIVE).
		Updates(map[string]any{
			"provider_session_id":              providerSessionID,
			"pending_fork_provider_session_id": "",
			"pending_fork_anchor":              "",
			"updatetime":                       time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) SaveMemorySnapshot(ctx context.Context, sessionID int64, snapshot string) (bool, error) {
	res := db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND memory_snapshot_taken = ?", sessionID, false).
		Updates(map[string]any{
			"memory_snapshot":       snapshot,
			"memory_snapshot_taken": true,
			"updatetime":            time.Now().UnixMilli(),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *sessionRepo) UpdateExecDaemon(ctx context.Context, sessionID int64, deviceID int64, daemonFingerprint devicefp.Carrier) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ? AND engine_profile_id > ?", sessionID, consts.ACTIVE, 0).
		Where("exec_device_id = ? OR exec_device_fingerprint = ?", deviceID, daemonFingerprint).
		Updates(map[string]any{
			"exec_device_id":          deviceID,
			"exec_device_fingerprint": daemonFingerprint,
			"event_cursor":            cursorKeptFor(daemonFingerprint),
			"updatetime":              time.Now().UnixMilli(),
		}).Error
}

// cursorKeptFor 是改写执行设备时 event_cursor 的取值:换了一台 daemon 实例(含改回本机的空
// 标识)就在同一条语句里归零 —— 记下的游标指的是上一台 daemon 实例上的位置,留着会被下次
// LoadCursor 当成对新 daemon 有效。SQL 的 SET 右值一律读改写前的行值,所以这里比的是改写
// 前的标识。
func cursorKeptFor(fingerprint devicefp.Carrier) clause.Expr {
	return gorm.Expr("CASE WHEN exec_device_fingerprint = ? THEN event_cursor ELSE 0 END", fingerprint)
}

// catchUpLimit 一次启动补齐最多认领多少条会话。补齐会为**每条**会话装一个轮次消费方、
// 加一份池连接引用、开一条自主轮监视 goroutine,而 releaseCatchUpRefs 只还得掉 daemon
// 说不在跑的那些 —— 剩下的引用要占到进程退出,开销随「历史上远端跑过的会话数」线性
// 增长。那个数如今没有上界(转录不回收、会话也不过期),所以这条上限是取材唯一
// 的界,不能跟着时间窗一起去掉。
//
// 200 条远超「一台 daemon 上还可能有新内容的会话」的实际量级。收尾那一步的 SQL 参数
// 上限与它无关,由 resetIDChunk 自己分片扛住。
const catchUpLimit = 200

func (r *sessionRepo) ListRemoteExecSessions(ctx context.Context) ([]*chat_entity.Session, error) {
	var rows []*chat_entity.Session
	err := db.Ctx(ctx).
		Where("exec_device_id > ? AND exec_device_fingerprint <> ? AND status = ?",
			int64(0), "", consts.ACTIVE).
		// 排序决定上限砍掉谁:等判据的排最前(只有 daemon 能给它们判据,漏掉一条就是
		// 界面上一条永远转圈的会话),其余按最近活动。
		Order("CASE WHEN agent_status IN ('running','waiting') THEN 0 ELSE 1 END, updatetime DESC, id DESC").
		Limit(catchUpLimit).
		Find(&rows).Error
	applySessionDerivedFields(rows)
	return rows, err
}

func (r *sessionRepo) PinSession(ctx context.Context, sessionID int64, pin SessionPin) (SessionPinResult, error) {
	res := db.Ctx(ctx).Model(&chat_entity.Session{}).
		// 设备列可能在第一轮之前就有值(从别的设备导入的会话):会话不能换设备,只有还没有设备、
		// 或就是这台时才写。
		Where("id = ? AND status = ? AND engine_profile_id = ? AND exec_device_fingerprint IN ?",
			sessionID, consts.ACTIVE, 0, []devicefp.Carrier{"", pin.ExecDeviceFingerprint}).
		Updates(map[string]any{
			"engine_profile_id":       pin.EngineProfileID,
			"exec_device_id":          pin.ExecDeviceID,
			"exec_device_fingerprint": pin.ExecDeviceFingerprint,
			"event_cursor":            cursorKeptFor(pin.ExecDeviceFingerprint),
			"updatetime":              time.Now().UnixMilli(),
		})
	if res.Error != nil {
		return SessionPinResult{}, res.Error
	}
	if res.RowsAffected > 0 {
		return SessionPinResult{Outcome: SessionPinSaved, Stored: pin}, nil
	}
	// 一行都没写:读回来看是哪一种。读不回来就报错,不猜。
	sess, err := r.Find(ctx, sessionID)
	if err != nil {
		return SessionPinResult{}, err
	}
	if sess == nil {
		return SessionPinResult{Outcome: SessionPinMissing}, nil
	}
	stored := SessionPin{
		EngineProfileID:       sess.EngineProfileID,
		ExecDeviceID:          sess.ExecDeviceID,
		ExecDeviceFingerprint: sess.ExecDeviceFingerprint,
	}
	if stored.SameTarget(pin) {
		return SessionPinResult{Outcome: SessionPinUnchanged, Stored: stored}, nil
	}
	return SessionPinResult{Outcome: SessionPinConflict, Stored: stored}, nil
}

func (r *sessionRepo) UpdateEventCursor(ctx context.Context, sessionID int64, daemonFingerprint devicefp.Carrier, seq int64) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ? AND exec_device_fingerprint = ?", sessionID, consts.ACTIVE, daemonFingerprint).
		Updates(map[string]any{
			"event_cursor": seq,
			"updatetime":   time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) MarkRead(ctx context.Context, sessionID int64, ts int64) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ? AND status = ? AND last_read_at < ?", sessionID, consts.ACTIVE, ts).
		Updates(map[string]any{
			"last_read_at": ts,
			"updatetime":   time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) ResetActiveSessions(ctx context.Context) (int64, error) {
	res := db.Ctx(ctx).Model(&chat_entity.Session{}).
		// 后半截把远端跑的会话排除在启动期清理之外,理由见接口注释。判据与
		// ListRemoteExecSessions 的取材条件互补:那边取的行,这边一行不碰。
		Where("agent_status IN ? AND status = ? AND (exec_device_id <= ? OR exec_device_fingerprint = ?)",
			[]string{"running", "waiting"}, consts.ACTIVE, int64(0), "").
		Updates(map[string]any{
			"agent_status": "error",
			"updatetime":   time.Now().UnixMilli(),
		})
	return res.RowsAffected, res.Error
}

// resetIDChunk 一条 IN ? 最多塞多少个 id。SQLite 的预编译参数上限最保守是 999
// (SQLITE_MAX_VARIABLE_NUMBER),SET 与其余 WHERE 还要占几个 —— 攒够会话之后整条
// 语句会被直接拒掉,补齐判定的结果一条都落不了库。
const resetIDChunk = 400

func (r *sessionRepo) ResetActiveSessionsByIDs(ctx context.Context, ids []int64) (int64, error) {
	// 空列表发出去是 WHERE id IN ()：不同方言下要么语法错、要么退化成全表更新。
	// 下面的循环对空列表天然一条 SQL 都不发。
	var affected int64
	for start := 0; start < len(ids); start += resetIDChunk {
		res := db.Ctx(ctx).Model(&chat_entity.Session{}).
			Where("agent_status IN ? AND status = ? AND id IN ?",
				[]string{"running", "waiting"}, consts.ACTIVE, ids[start:min(start+resetIDChunk, len(ids))]).
			Updates(map[string]any{
				"agent_status": "error",
				"updatetime":   time.Now().UnixMilli(),
			})
		if res.Error != nil {
			return affected, res.Error
		}
		affected += res.RowsAffected
	}
	return affected, nil
}

func (r *sessionRepo) SoftDelete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&chat_entity.Session{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     consts.DELETE,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func applySessionDerivedFields(rows []*chat_entity.Session) {
	for _, row := range rows {
		row.ApplyDerivedFields()
	}
}

func (r *sessionRepo) ListIDsByProviderSessions(ctx context.Context, providerSessionIDs []string) (map[string]int64, error) {
	out := map[string]int64{}
	// 去重 + 丢掉空串：见接口注释。顺序保持入参顺序，SQL 参数因此是可预期的。
	keys := make([]string, 0, len(providerSessionIDs))
	seen := make(map[string]struct{}, len(providerSessionIDs))
	for _, id := range providerSessionIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		keys = append(keys, id)
	}
	// 空列表天然一条 SQL 都不发（同 ResetActiveSessionsByIDs 的理由）。
	for start := 0; start < len(keys); start += resetIDChunk {
		var rows []struct {
			ProviderSessionID string
			ID                int64
		}
		err := db.Ctx(ctx).Model(&chat_entity.Session{}).
			Select("provider_session_id", "id").
			Where("provider_session_id IN ? AND status = ?",
				keys[start:min(start+resetIDChunk, len(keys))], consts.ACTIVE).
			Find(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			// 同一个 provider session 理论上只该有一行；真出现多行时取 id 最小的那条
			// （最早认领的），让"打开"稳定指向同一条会话而不是随查询顺序漂移。
			if prev, ok := out[row.ProviderSessionID]; ok && prev <= row.ID {
				continue
			}
			out[row.ProviderSessionID] = row.ID
		}
	}
	return out, nil
}
