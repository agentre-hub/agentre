// Package session_repo 提供 agentred 侧 daemon_sessions 表的持久化访问 —— 会话在这台
// daemon 上的**身份与生命周期**:「这条会话是谁的、在跑什么、处于哪一步」。转录不在
// 本包,在与桌面端共用的 transcript_repo。
//
// 会话身份是 conversation_id 一列:它是这条对话在桌面端、agentred 与 server 三套库以及
// 线格式上共用的全局唯一标识(规格 2026-08-31「身份键收缩为一列」),因此不再需要拿对端
// 指纹去消歧。peer_fingerprint 退出主键、保留为普通列,继续承担来源标注与授权 —— 读路径
// 仍按它收窄,一个对端看不见另一个对端名下的会话。
//
// 生命周期取值由调用方给(见 internal/daemon/handlers 的 SessionRecord 与 daemon.go 的
// 启动清扫):本包只负责存取,不解释状态机 —— 状态字符串同时是过线协议的一部分
// (wire.SessionLifecycle*),把它固化进仓储会让两处定义迟早漂移。
//
// 「某会话最新的 seq」也不在本包里:它由转录的帧编号台账报出(见
// handlers.DurableFrameReaderPort 的 LatestSeq)。
package session_repo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source session.go -destination mock_session_repo/mock_session.go

// DaemonSession 对应 daemon_sessions 的一行。主键 (ConversationID)。
//
// Title / AgentSyncID 是 R7 的新列:会话标题与所属 Agent 的账号级同步标识,每轮由调用
// 方携带、幂等覆盖;老会话缺字段时保持空串。ProviderSessionID 是决策 8 的新列:daemon
// 每轮从 RunAck 路径收回并落库,续话不再需要调用方提供。
type DaemonSession struct {
	// ID 是这条对话在**本机**的数字主键,与全局标识 ConversationID 是两件事
	// (规格 2026-09-05 决策 9)。它存在的理由只有一个:两个宿主共用的消息实体
	// (transcript_entity.Message.SessionID)按数字主键挂靠转录,daemon 不补这一格
	// 就无法共用同一份存储。它**不过线**,也从不参与身份判定 —— 对外仍只有
	// ConversationID(桌面端 chat_entity/session.go 上写的是同一条纪律)。
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// ConversationID 是这条对话的全局唯一标识(uuid),库上是一条 UNIQUE 约束:
	// 身份仍然只按它认人,Upsert 的冲突目标也是它。
	ConversationID string `gorm:"column:conversation_id"`
	// PeerFingerprint 是把这条对话交到本机执行的对端 —— 来源标注与授权,不再是身份的
	// 一部分。它在建行那一次落下,此后的幂等覆盖不再改写(见 Upsert)。
	PeerFingerprint devicefp.Initiator `gorm:"column:peer_fingerprint"`
	AgentID         int64              `gorm:"column:agent_id"`
	Cwd             string             `gorm:"column:cwd"`
	BackendType     string             `gorm:"column:backend_type"`
	LifecycleState  string             `gorm:"column:lifecycle_state"`
	Title           string             `gorm:"column:title"`
	AgentSyncID     string             `gorm:"column:agent_sync_id"`
	// ProjectSyncID 是这条会话所属项目的账号级同步标识,由发起方在起手时携带。
	//
	// 此前这一列不存在,项目归属只能由服务端按 (指纹, cwd) 反推(agent_sessions 的
	// 决策 12)。反推那条路要求 cwd 上行,而日活跃统计走的是一条不带任何路径的纯计数
	// 通道 —— 项目因此必须在发起那一刻就记下来,而不是事后从路径猜。
	//
	// 空串 = 发起方没报(老会话,或那条会话本来就不属于任何项目),不是「未知待推导」。
	ProjectSyncID     string `gorm:"column:project_sync_id"`
	ProviderSessionID string `gorm:"column:provider_session_id"`
	// EngineProfileSyncID 是这条会话**建立时**钉住的账号级引擎配置(同步身份)。
	// 只存同步身份这一个字符串:配置本体(可能带 argv / 环境变量 / 凭据)只在内存里。
	// 空串 = 这条会话还没有钉住任何账号配置(桌面端直连的第一轮)。写入是**先到先得**:
	// 之后每轮起手的 Upsert 只能补空,不能改写或清空 —— 一条会话从不换配置。
	EngineProfileSyncID string `gorm:"column:engine_profile_sync_id"`
	// ProviderKey / ModelKey 是会话级 ModelTarget 的两格(两者皆空 = 跟随 Agent
	// 绑定)。它们**不在 Upsert 的赋值列里**:每轮起手都幂等覆盖会把轮中刚选好的
	// 模型冲回旧值 —— 桌面端 chat_entity 的 ModelKey 注释写的是同一条纪律。改这
	// 两格只有 SetModelTarget 一条路。
	ProviderKey string `gorm:"column:provider_key"`
	ModelKey    string `gorm:"column:model_key"`
	// ReasoningEffort 是会话级思考力度这一格(空 = 跟随后端配置)。它与上面两格同一
	// 条纪律:**不在 Upsert 的赋值列里**,改它只有 SetReasoningEffort 一条路 —— 每轮
	// 起手幂等覆盖会把用户轮中刚选好的档位冲回旧值。
	ReasoningEffort string `gorm:"column:reasoning_effort"`
	// 会话三态只由 SetCLIModel 改写，轮次元数据 Upsert 不覆盖用户刚保存的选择。
	CLIModelMode string `gorm:"column:cli_model_mode"`
	CLIModel     string `gorm:"column:cli_model"`
	Createtime   int64  `gorm:"column:createtime"`
	// LastMessageAt 是这条会话最后一次活动的时刻（毫秒 epoch）。它**不叫**
	// UpdatedAt：那个名字会被 GORM 认作行更新时刻、在每一次写入上自动改写，而这一
	// 格是会话清单的排序键与线格式 SessionSummary.last_message_at 的唯一真相源。
	LastMessageAt int64 `gorm:"column:last_message_at"`
}

func (*DaemonSession) TableName() string { return "daemon_sessions" }

// ListFilter 是会话清单的收窄条件,零值 = 不收窄(整份)。
//
// 两格合成一个值而不是各占一个参数:清单与它的 COUNT 必须收**同一份**条件 ——
// 一个值传两处,两者天然对得上;拆成并列参数则每加一格就多一处可以漏传的地方,
// 而漏在 COUNT 上的收窄会让「查看全部 N」下面挂着另一批行。
type ListFilter struct {
	// Keyword 按标题的大小写不敏感子串收窄(空串 / 全空白 = 不收窄)。匹配面只有
	// title —— daemon 存的是 agent_sync_id / project_sync_id,手上根本没有 agent 名
	// 与项目名。
	Keyword string
	// ConversationIDs 收窄到点名的这几条对话(空 = 不收窄)。它是身份上的点查而不是
	// 搜索:调用方手上已经有名单,再把整台机器的清单读出来在内存里挑,是这条查询
	// 最大的一次白读 —— 一台机器上可能有几千条对话。
	ConversationIDs []string
}

// SessionRepo 存取会话的身份与生命周期。
type SessionRepo interface {
	// Upsert 建行或更新会话的元数据与生命周期。一轮执行起手时调用;同一会话跑第二轮时
	// 更新同一行而不是撞主键 —— 会话 id 在整个会话寿命内复用。
	Upsert(ctx context.Context, s *DaemonSession) error

	// UpdateLifecycle 只推进这条对话的生命周期状态。会话不存在时不报错
	// (影响 0 行):调用方是轮末回调,会话行有没有建成不该反过来影响一轮执行的收尾。
	UpdateLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, state string) error

	// SetModelTarget 改写这条会话钉的 ModelTarget,返回受影响行数(0 = 没有这条
	// 会话)。两格都空是**要写下去的值**(改回跟随 Agent 绑定),所以不能用「非空
	// 才写」的部分更新。刻意不走 Upsert:那是每轮起手跑的,见本文件 DaemonSession
	// 上 ProviderKey / ModelKey 的说明。
	SetModelTarget(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, providerKey, modelKey string) (int64, error)

	// SetReasoningEffort 改写这条会话钉的思考力度,返回受影响行数(0 = 没有这条
	// 会话)。空串是**要写下去的值**(改回跟随后端配置),所以同样不能用「非空才写」
	// 的部分更新;刻意不走 Upsert,理由同 SetModelTarget。
	SetReasoningEffort(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, reasoningEffort string) (int64, error)

	// SetCLIModel 写入三态选择并清空互斥的供应商目标；空值是重置。
	SetCLIModel(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, mode, value string) (int64, error)

	// Find 取某个对端名下的一条会话;不存在返回 (nil, nil)。
	Find(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID string) (*DaemonSession, error)

	// FindByConversation 不分对端取这条对话的行;不存在返回 (nil, nil)。conversation_id
	// 是库上的 UNIQUE 约束,至多一行。它只服务已经过账号授权的调用方(server 删除时
	// 不点名发起端,要先找出这条对话属于哪个对端),配对对端的读写一律走按对端收窄的 Find。
	FindByConversation(ctx context.Context, conversationID string) (*DaemonSession, error)

	// ListByPeer 列出某个对端在本 daemon 上的会话,最近活动的在前,再按 filter 收窄。
	//
	// 收窄放在这一层而不是调用方: 对端要的往往只是其中几条,整份回传既费带宽也把
	// 无关会话的标题送了出去。
	//
	// offset and limit are pushed to SQL; limit <= 0 preserves unpaged behavior.
	ListByPeer(ctx context.Context, peerFingerprint devicefp.Initiator, filter ListFilter, offset, limit int) ([]*DaemonSession, error)

	// CountByPeer uses the same filter as ListByPeer.
	CountByPeer(ctx context.Context, peerFingerprint devicefp.Initiator, filter ListFilter) (int64, error)

	// ListAll returns visible peers, newest activity first.
	ListAll(ctx context.Context, filter ListFilter, offset, limit int) ([]*DaemonSession, error)

	// CountAll uses the same filter as ListAll.
	CountAll(ctx context.Context, filter ListFilter) (int64, error)

	// ListByPeerLifecycle 列出该对端名下停在某个生命周期上的会话,最近活动优先,
	// 至多 limit 条(limit<=0 = 不设上限)。
	//
	// 它服务的是「这台机器此刻忙不忙」那三个数(session.counts):正在跑的那几条本来
	// 就是个小集合,而「在等用户」只有问过 runtime 才知道 —— 拿整份清单去数,等于
	// 为三个数把一台机器的摘要全搬一遍。
	ListByPeerLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, state string, limit int) ([]*DaemonSession, error)

	// ListAllByLifecycle 是 ListByPeerLifecycle 的跨对端版本,语义同 ListAll。
	ListAllByLifecycle(ctx context.Context, state string, limit int) ([]*DaemonSession, error)

	// ListCreatedSince 取建立时刻不早于 createdFromMs 的会话(0 = 不设下界),
	// 最近活动优先。活动统计按「建立日」分桶,而调用方问的通常只是最近一段 ——
	// 把整张表读进内存再按天丢掉不要的,是为一张 30 天的图读三年的会话。
	ListCreatedSince(ctx context.Context, createdFromMs int64) ([]*DaemonSession, error)

	// CountByPeerLifecycle 数该对端名下停在某个生命周期上的会话有几条。
	CountByPeerLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, state string) (int64, error)

	// CountByLifecycle 数一数此刻停在某个生命周期上的会话有几条。
	//
	// 它服务的是本机状态查询(`agentred status` 的「活跃会话数」):daemon 记着的
	// 生命周期就是「这台机器此刻在为谁干活」的真相源 —— 一轮起手置 running、轮末
	// 置 idle、进程重启把非终态一律标 interrupted。数 COUNT 而不是把行查出来在内存
	// 里数:这一列只用来印一个数字,没有理由把整张表搬出库。
	CountByLifecycle(ctx context.Context, state string) (int64, error)

	// Delete 删掉这一条 (对端, 对话) 的会话行,返回删除行数。会话不存在时删掉零行、
	// 不报错:删除必须幂等 —— 调用方(server 那条删除待办)会重放同一条指令,报错会让
	// 它永远重放下去。
	//
	// 它只删身份行;那条会话的转录由 handlers.TranscriptPurgePort 清(各管各的表)。
	Delete(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID string) (int64, error)

	// InterruptAll 把库中所有还不是 interruptedState 的会话一次改成该状态,返回受影响
	// 行数(R10 的启动清扫)。它按状态而不是按对端 / 会话枚举:daemon 刚起时内存里一条
	// 会话都没有,库里的行就是唯一的来源。
	InterruptAll(ctx context.Context, interruptedState string) (int64, error)

	// LocalID 交回这条对话在本机的数字主键;库里没有这一行时交回 0(不报错)。
	//
	// 它是转录挂靠的那一格(决策 9):共用的消息实体按数字主键归属会话,而线上的
	// 身份是 conversation_id。不按对端收窄 —— 调用方是本机的转录写入侧,它拿到的
	// conversation_id 已经过了各自入口的授权;再收窄一次只会让「同一条对话换个对端
	// 接管」写不进转录。
	LocalID(ctx context.Context, conversationID string) (int64, error)
}

var defaultSession SessionRepo

// Session 取默认仓储单例。
func Session() SessionRepo { return defaultSession }

// RegisterSession 注入仓储实现,由 daemon 启动流程调用一次。
func RegisterSession(impl SessionRepo) { defaultSession = impl }

type sessionRepo struct{}

// NewSession 构造默认 GORM 实现。
func NewSession() SessionRepo { return &sessionRepo{} }

func (r *sessionRepo) LocalID(ctx context.Context, conversationID string) (int64, error) {
	var id int64
	if err := db.Ctx(ctx).
		Raw("SELECT COALESCE(MAX(id), 0) FROM daemon_sessions WHERE conversation_id = ?", conversationID).
		Row().Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

func (r *sessionRepo) Upsert(ctx context.Context, s *DaemonSession) error {
	now := time.Now().UnixMilli()
	if s.Createtime == 0 {
		s.Createtime = now
	}
	s.LastMessageAt = now
	// 主键冲突时更新元数据与生命周期,保留最初的 createtime。title / agent_sync_id /
	// project_sync_id / provider_session_id 一并幂等覆盖 —— 每轮起手都携带当轮的值
	// (R7 / 决策 8)。项目也在这一批里:会话可以换项目,只插不更新就再也改不回来。
	//
	// 冲突目标必须逐字落在库上那个 PK / UNIQUE 约束上,否则 SQLite 在**运行期**报
	// 「ON CONFLICT clause does not match any PRIMARY KEY or UNIQUE constraint」——
	// 本包的 sqlmock 单测按 SQL 文本匹配,对面没有 schema,这一格由
	// daemon_test.go 的真库用例守着。peer_fingerprint 不在赋值列里:它标的是这条对话
	// 最初交进来的那个对端,不随后来的每一轮改写。
	assignments := clause.Set(clause.AssignmentColumns([]string{
		"agent_id", "cwd", "backend_type", "lifecycle_state", "title", "agent_sync_id",
		"project_sync_id", "provider_session_id", "last_message_at",
	}))
	// engine_profile_sync_id 是**先到先得**:第一条非空值就是这条会话钉住的配置,之后
	// 每一轮起手的 Upsert 只能补空,既不改写也不清空(一条会话从不换配置)。
	if strings.TrimSpace(s.EngineProfileSyncID) != "" {
		assignments = append(assignments, clause.Assignment{
			Column: clause.Column{Name: "engine_profile_sync_id"},
			Value:  gorm.Expr("CASE WHEN engine_profile_sync_id = '' THEN excluded.engine_profile_sync_id ELSE engine_profile_sync_id END"),
		})
	}
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "conversation_id"}},
		DoUpdates: assignments,
	}).Create(s).Error
}

func (r *sessionRepo) SetModelTarget(
	ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, providerKey, modelKey string,
) (int64, error) {
	// 用 map 而不是结构体:结构体的零值会被 GORM 当成「没设」跳过,而两格都空正是
	// 「改回跟随 Agent 绑定」这个有含义的取值,跳过就等于这次改动没发生。
	res := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("peer_fingerprint = ? AND conversation_id = ?", peerFingerprint, conversationID).
		Updates(map[string]any{
			"provider_key":    providerKey,
			"model_key":       modelKey,
			"cli_model_mode":  "",
			"cli_model":       "",
			"last_message_at": time.Now().UnixMilli(),
		})
	return res.RowsAffected, res.Error
}

func (r *sessionRepo) SetCLIModel(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, mode, value string) (int64, error) {
	res := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("peer_fingerprint = ? AND conversation_id = ?", peerFingerprint, conversationID).
		Updates(map[string]any{"cli_model_mode": mode, "cli_model": value, "provider_key": "", "model_key": "", "last_message_at": time.Now().UnixMilli()})
	return res.RowsAffected, res.Error
}

func (r *sessionRepo) SetReasoningEffort(
	ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, reasoningEffort string,
) (int64, error) {
	// 同 SetModelTarget 用 map:结构体的零值会被 GORM 当成「没设」跳过,而空串正是
	// 「改回跟随后端配置」这个有含义的取值,跳过就等于这次改动没发生。
	res := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("peer_fingerprint = ? AND conversation_id = ?", peerFingerprint, conversationID).
		Updates(map[string]any{
			"reasoning_effort": reasoningEffort,
			"last_message_at":  time.Now().UnixMilli(),
		})
	return res.RowsAffected, res.Error
}

func (r *sessionRepo) UpdateLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, state string) error {
	return db.Ctx(ctx).Model(&DaemonSession{}).
		Where("peer_fingerprint = ? AND conversation_id = ?", peerFingerprint, conversationID).
		Updates(map[string]any{
			"lifecycle_state": state,
			"last_message_at": time.Now().UnixMilli(),
		}).Error
}

func (r *sessionRepo) Find(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID string) (*DaemonSession, error) {
	row := &DaemonSession{}
	err := db.Ctx(ctx).
		Where("peer_fingerprint = ? AND conversation_id = ?", peerFingerprint, conversationID).
		First(row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (r *sessionRepo) FindByConversation(ctx context.Context, conversationID string) (*DaemonSession, error) {
	row := &DaemonSession{}
	err := db.Ctx(ctx).Where("conversation_id = ?", conversationID).First(row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

// titleKeywordScope 把关键词变成标题上的 LIKE。空串 / 全空白不发这一段 ——
// 一个只按了空格的搜索框不该把整台机器筛空。
//
// LIKE 元字符一律转成字面量: 不转的话「100%」会退化成「1、0、0 加任意后缀」,
// 搜得越具体命中反而越宽。
func titleKeywordScope(keyword string) func(*gorm.DB) *gorm.DB {
	return func(d *gorm.DB) *gorm.DB {
		kw := strings.TrimSpace(keyword)
		if kw == "" {
			return d
		}
		escaper := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
		return d.Where(`title LIKE ? ESCAPE '\'`, "%"+escaper.Replace(kw)+"%")
	}
}

// conversationIDScope 把点名的那几条对话收成一段 IN。空名单不发这一段 —— 空 =
// 「没有点名」而不是「一条都不要」,发出去会把整份清单筛成 0 条。
//
// 收窄一律发到 SQL 上:conversation_id 是库上的一条 UNIQUE 约束,IN 走的是索引点查;
// 而取回整份再在内存里 find 一遍,正是这一格存在的理由要消灭的东西。
func conversationIDScope(ids []string) func(*gorm.DB) *gorm.DB {
	return func(d *gorm.DB) *gorm.DB {
		if len(ids) == 0 {
			return d
		}
		return d.Where("conversation_id IN ?", ids)
	}
}

// filterScope 是一次清单查询的全部收窄条件。清单与它的 COUNT 都经这一个入口,
// 两者因此不可能收到不同的条件。
func filterScope(filter ListFilter) func(*gorm.DB) *gorm.DB {
	return func(d *gorm.DB) *gorm.DB {
		return d.Scopes(titleKeywordScope(filter.Keyword), conversationIDScope(filter.ConversationIDs))
	}
}

// pageScope applies pagination when limit > 0; otherwise it leaves the query unpaged.
func pageScope(offset, limit int) func(*gorm.DB) *gorm.DB {
	return func(d *gorm.DB) *gorm.DB {
		if limit <= 0 {
			return d
		}
		if offset > 0 {
			d = d.Offset(offset)
		}
		return d.Limit(limit)
	}
}

func (r *sessionRepo) ListByPeer(ctx context.Context, peerFingerprint devicefp.Initiator, filter ListFilter, offset, limit int) ([]*DaemonSession, error) {
	var rows []*DaemonSession
	err := db.Ctx(ctx).
		Where("peer_fingerprint = ?", peerFingerprint).
		Scopes(filterScope(filter), pageScope(offset, limit)).
		Order("last_message_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionRepo) CountByPeer(ctx context.Context, peerFingerprint devicefp.Initiator, filter ListFilter) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("peer_fingerprint = ?", peerFingerprint).
		Scopes(filterScope(filter)).
		Count(&n).Error
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (r *sessionRepo) ListAll(ctx context.Context, filter ListFilter, offset, limit int) ([]*DaemonSession, error) {
	var rows []*DaemonSession
	err := db.Ctx(ctx).
		Scopes(filterScope(filter), pageScope(offset, limit)).
		Order("last_message_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionRepo) CountAll(ctx context.Context, filter ListFilter) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Model(&DaemonSession{}).
		Scopes(filterScope(filter)).
		Count(&n).Error
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (r *sessionRepo) ListByPeerLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, state string, limit int) ([]*DaemonSession, error) {
	var rows []*DaemonSession
	err := db.Ctx(ctx).
		Where("peer_fingerprint = ? AND lifecycle_state = ?", peerFingerprint, state).
		Scopes(pageScope(0, limit)).
		Order("last_message_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionRepo) ListAllByLifecycle(ctx context.Context, state string, limit int) ([]*DaemonSession, error) {
	var rows []*DaemonSession
	err := db.Ctx(ctx).
		Where("lifecycle_state = ?", state).
		Scopes(pageScope(0, limit)).
		Order("last_message_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionRepo) ListCreatedSince(ctx context.Context, createdFromMs int64) ([]*DaemonSession, error) {
	var rows []*DaemonSession
	q := db.Ctx(ctx)
	if createdFromMs > 0 {
		q = q.Where("createtime >= ?", createdFromMs)
	}
	// 无 ORDER BY:唯一调用方(handlers.ActivityHandlers.ActivityRollup)把整份结果直接
	// 喂进 activityrollup.Aggregate 按天/维度计数,从不读行的返回顺序 —— 排序的输出没有
	// 消费者,留着只是白算一次 TEMP B-TREE(决策 5 之外的另一处「不是活动」:这里干脆
	// 是不需要顺序)。
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionRepo) CountByPeerLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, state string) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("peer_fingerprint = ? AND lifecycle_state = ?", peerFingerprint, state).
		Count(&n).Error
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (r *sessionRepo) CountByLifecycle(ctx context.Context, state string) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("lifecycle_state = ?", state).
		Count(&n).Error
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (r *sessionRepo) Delete(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID string) (int64, error) {
	tx := db.Ctx(ctx).
		Where("peer_fingerprint = ? AND conversation_id = ?", peerFingerprint, conversationID).
		Delete(&DaemonSession{})
	return tx.RowsAffected, tx.Error
}

func (r *sessionRepo) InterruptAll(ctx context.Context, interruptedState string) (int64, error) {
	// 只写 lifecycle_state(决策 5,用户决定):启动清扫不是「活动」。写 last_message_at
	// 会把这一批会话真实的活动顺序拍平到重启那一毫秒,清单排序与「最后活动」的展示都会
	// 因为一次重启而失真(要求 7)。
	tx := db.Ctx(ctx).Model(&DaemonSession{}).
		Where("lifecycle_state <> ?", interruptedState).
		Updates(map[string]any{
			"lifecycle_state": interruptedState,
		})
	return tx.RowsAffected, tx.Error
}
