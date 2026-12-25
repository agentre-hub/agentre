// Package transcript_repo 提供转录（消息 + 块）的持久化访问：写入、块拆分、
// CheckpointBlocks 差分、按定位键与类型的点查、按筛选条件收窄的删除。两个宿主
// （桌面端 / agentred）各自一个 SQLite 库，按 db.Ctx(ctx) 写，共用同一份实现（决策 8）；
// chat_repo 只留会话。
package transcript_repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
)

// sessionMutexes 是 per-session 的 read-modify-write 锁。FlipSubagentStatus 与
// AppendSubagentChildren 在同一会话里并发对同一条 launch 消息行做「Find → 改写 →
// Update」时,按会话粒度串行化,避免互相覆盖对方的写入。
// key: sessionID(int64),value: *sync.Mutex。
var sessionMutexes sync.Map

// lockForSession 返回会话 ID 对应的 *sync.Mutex。锁在会话存续期间常驻(不被 GC);
// 会话数实践上有限,不构成问题。
func lockForSession(sessionID int64) *sync.Mutex {
	v, _ := sessionMutexes.LoadOrStore(sessionID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

//go:generate mockgen -source message.go -destination mock_transcript_repo/mock_message.go

type MessageRepo interface {
	// List 取回整条会话的消息**连同全部正文**。它是 ListMeta + FillBlocks 的合体,
	// 留给「本来就要读整条转录」的调用方(如导出、builtin 历史重放);读路径(LoadSession)
	// 不再走它 —— 见 ListMeta 的说明。
	List(ctx context.Context, sessionID int64) ([]*transcript_entity.Message, error)
	// ListMeta 只取消息元数据,不碰块表。读路径是「元数据全量 + 块按需取」(决策 6):
	// 元数据全量保证前端能看到的信息集合不缩水(轮次、token 计数、错误、时间),
	// 正文则由 FillBlocks 按窗口补,一条 8k 块的会话不再整条搬进内存。
	// 返回的实体 BlocksJSON 是空串,表示「这条消息的正文没补过」。
	ListMeta(ctx context.Context, sessionID int64) ([]*transcript_entity.Message, error)
	// ListMetaBefore 取 seq < beforeSeq 的消息元数据,按 seq 降序最多 limit 条(供上翻分页,
	// 决策见要求 12)。调用方传 limit+1 探测「是否还有更早的」,自己按 HasMore 截断/反转。
	// 走 (session_id, seq) 索引的 keyset 分页:只读末尾这一段,不再把整条会话的元数据
	// 读回内存再切片 —— 长会话（几千条消息）打开一次向上滚动不再是 O(会话长度)。
	ListMetaBefore(ctx context.Context, sessionID int64, beforeSeq, limit int) ([]*transcript_entity.Message, error)
	// ListMetaSince 只取版本(updatetime)大于 sinceVersion 的消息元数据,按 seq 升序。
	// 增量读的取数:前端带上手上最大的版本,只拿那之后新增或被改写过的消息。版本由
	// 每一次写入在写锁内签发(见 nextVersion),旧消息的块被后来改写同样推进它的版本。
	ListMetaSince(ctx context.Context, sessionID, sinceVersion int64) ([]*transcript_entity.Message, error)
	// ListVersions 只取本会话每条消息的 (id, 版本),按 seq 升序,不读其余元数据、不碰块表。
	// 增量读据它告诉前端「现在有哪些消息」(删除 / 截断由此可见),写过路径的缓存据它判断
	// 哪几条消息需要重读。
	ListVersions(ctx context.Context, sessionID int64) ([]MessageVersion, error)
	// FillBlocks 给点名的这几条消息补上全部正文(一次 IN 查询)。就地改写传入的实体。
	FillBlocks(ctx context.Context, msgs []*transcript_entity.Message) error
	// FillBlocksByType 只补指定类型的块。派生视图(后台任务面板 / 大纲 / 变更)按类型
	// 点查它需要的那一类块,而不是把整条转录搬到前端自己遍历;块表的 type 列让这件事
	// 成为索引点查。types 为空时不发查询,所有消息拿到空正文。
	FillBlocksByType(ctx context.Context, msgs []*transcript_entity.Message, types []string) error
	Find(ctx context.Context, id int64) (*transcript_entity.Message, error)
	NextSeq(ctx context.Context, sessionID int64) (int, error)
	Create(ctx context.Context, m *transcript_entity.Message) error
	// CreateAtNextSeq 在一个事务里取号并建行:SELECT MAX(seq) 与各条消息(连同块行)的
	// INSERT 同处一个写事务,msgs 依次拿到连续的 seq。取号与建行分开做(NextSeq 后再
	// Create)时,另一个事务可以插进两步之间拿到同一个号 —— (session_id, seq) 索引不是
	// 唯一索引,重号会静默落库。msgs 必须属于同一会话;为空时不发任何语句。
	CreateAtNextSeq(ctx context.Context, msgs ...*transcript_entity.Message) error
	// LatestBeforeSeq 取某会话里 seq < beforeSeq、角色为 role 的最后一条消息(连同全部
	// 正文);没有 → (nil, nil)。重新生成找 user 锚点只要这一条,不必读回整条转录。
	LatestBeforeSeq(ctx context.Context, sessionID int64, role string, beforeSeq int) (*transcript_entity.Message, error)
	// FirstByRole 取某会话里角色为 role、seq 最小的第一条消息(连同全部正文);没有 → (nil, nil)。
	// 用于在不加载整条转录的前提下读取会话首条用户消息的来源标记。
	FirstByRole(ctx context.Context, sessionID int64, role string) (*transcript_entity.Message, error)
	Update(ctx context.Context, m *transcript_entity.Message) error
	// CheckpointBlocks 把消息推进到 m 的当前状态,正文按差分只写变化的块行。
	// prevBlocksJSON 是上一次落库的那份正文(调用方在 SetBlocks 覆写前留下来的)。
	//
	// 与 Update 的区别只在正文写法:Update 整表替换(DELETE 全部 + INSERT 全部),
	// 用在一轮一次的收尾;CheckpointBlocks 用在轮内每个 ToolResult 之后的高频
	// checkpoint —— 整表替换在那里是 O(N²),理由见 syncBlocks 的注释。
	CheckpointBlocks(ctx context.Context, m *transcript_entity.Message, prevBlocksJSON string) error
	// UpsertBlocks 把消息推进到 m 的当前状态,正文只写调用方交来的块行。
	//
	// 与 CheckpointBlocks 的区别是谁来算差分:CheckpointBlocks 拿两份整条正文自己解开比较
	// (每次 O(消息大小)),UpsertBlocks 信任调用方 —— 轮内累加器记着哪些块是新增 / 被改动
	// 的,只把这几块编成行交来(transcript_entity.BlockRow),于是一次 checkpoint 的代价与
	// 消息长度无关。rows 按 (message_id, idx) upsert;truncateFrom >= 0 时先删掉
	// idx >= truncateFrom 的残块,-1 表示不截断。元数据整行 Save(更新 updatetime)。
	UpsertBlocks(ctx context.Context, m *transcript_entity.Message, rows []*transcript_entity.MessageBlock, truncateFrom int) error
	// UpdateUsage 只写 token 计数那几列。
	//
	// 不要退回 Update:整行 Save 会把调用方手上那份实体的正文一起重写(整批块行删了重插),
	// 而 usage 帧是**每个 API call 一帧**、一条长轮次消息的正文是 MB 级的(实测单条最大
	// 12.9 MB),于是「存 6 个整数」被放大成「重写整条正文」,一个 30 次工具调用的轮次要
	// 重写几十遍。理由与 Session().UpdateContextWindow 同源,只是这里的载荷大三个量级。
	UpdateUsage(ctx context.Context, id int64, u MessageUsage) error
	// UpdateErrorText 只写 error_text 一列,理由同 UpdateUsage。
	UpdateErrorText(ctx context.Context, id int64, text string) error
	// DeleteFromSeq 删除指定 session 下 seq >= fromSeq 的所有消息，返回被删除的行数。
	// 用于「从第 N 条消息开始重新生成」时一次性截断后续记录。
	DeleteFromSeq(ctx context.Context, sessionID int64, fromSeq int) (int64, error)
	// FlipSubagentStatus 定向把本会话里 tool_call_id==toolCallID 的 subagent_state 块状态改成
	// status(后台 bash 在之后的自主轮才完成,无法走 per-turn accumulator)。summary 非空时
	// 同时写入块的 summary 字段。toolCallID 找不到卡且 taskID 非空时,按 CLI task_id 找回
	// 原卡 —— SendMessage 恢复的那一段带的是新 tool call,恢复与完成落在不同的轮里时
	// 只剩 task_id 能认出它。交回实际翻转的那张卡的 tool_call_id;都找不到则静默交回
	// ("", nil)(任务可能已 evict / 非本会话)。
	FlipSubagentStatus(ctx context.Context, sessionID int64, toolCallID, taskID, status, summary string) (string, error)
	// ResumeSubagentByTaskID 按 CLI task_id 把本会话里承载它的 subagent_state 块推回运行态,
	// 交回该块的 tool_call_id(调用方据此把恢复段的新 tool call 路由到原卡)。
	//
	// CLI 恢复一个被中断的子代理(SendMessage)时沿用**同一个 task_id**、换一个 tool_use_id;
	// 恢复若发生在后一轮,原卡早已落库、过不了当轮 accumulator。被覆盖的那一段终态
	// (status + summary)收进块的 resumes 数组留证,status 改成 status,summary 清空
	// —— 上一段的结论留着会让恢复后仍在跑的卡显示上一次的中断原因。
	//
	// task_id 为空或找不到承载它的块时不写库、交回空串。
	ResumeSubagentByTaskID(ctx context.Context, sessionID int64, taskID, status string) (string, error)
	// PatchSubagentProgress 定向把 parent_tool_call_id==toolCallID 的 subagent_state 块的
	// 运行时进度字段更新为最新快照。后台 subagent 在会话**空闲态**跑,发起它的那一轮
	// accumulator 早已收尾,进度只能这样落回发起消息(否则重开会话看到的永远是派遣那一刻
	// 的旧数字)。p 的零值字段跳过;全零 / 找不到命中块则静默返回 nil。
	PatchSubagentProgress(ctx context.Context, sessionID int64, toolCallID string, p SubagentProgress) error
	// PatchSubagentState 定向改写本会话里 tool_call_id==toolCallID 的 subagent_state 块:把
	// 落库的那块解出来交给 mutate,mutate 交回 true 才写回那一个块行。父轮结束后宿主改写
	// 原消息里的派遣卡(agrctl send 绑定的卡在父轮结束后的步骤、进度与收尾)走这里。
	// 与 FlipSubagentStatus / PatchSubagentProgress / AppendSubagentChildren 同一把会话锁:
	// 读-改-写之间对方的写入不会丢,mutate 看到的总是最新那份。mutate 在锁内运行,不得做 IO。
	// 交回是否定位到了那块;toolCallID 空 / 无命中时 (false, nil),mutate 不被调用。
	PatchSubagentState(ctx context.Context, sessionID int64, toolCallID string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error)
	// PatchSubagentStateFor 同 PatchSubagentState,update 是这次改写写下的状态(不带结果的改写为空):
	// 同一会话里几张卡共用这个 tool_call_id 时,在同一把会话锁里按共用规则(handlers.RouteSharedCard)
	// 挑出能接住它的那张再改。卡在、但没有一张能接住时 (true, nil),mutate 不被调用。
	PatchSubagentStateFor(ctx context.Context, sessionID int64, toolCallID, update string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error)
	// AppendSubagentChildren 把后台 subagent 内部产生的子块追加进发起消息里对应
	// subagent_state 块的 nested_tool_call_ids,同时把 childBlocksJSON 里的 StoredBlock
	// 作为新块行追加到该消息正文末尾。childIDs 自动去重(跳过已在数组中的 id)。
	// 找不到命中块则静默返回 nil。
	AppendSubagentChildren(ctx context.Context, sessionID int64, parentToolCallID, childBlocksJSON string, childIDs []string) error
	// FindAssistantBySubagentToolCallID 按定位键点查本会话里 type=="subagent_state" 且
	// tool_call_id==toolCallID 的块,返回它的宿主消息(后台 subagent 的发起卡所在消息)。
	// toolCallID 空 / 无命中 / 该会话没有这类块时返回 (nil, nil)。仅读取定位,不改写。
	FindAssistantBySubagentToolCallID(ctx context.Context, sessionID int64, toolCallID string) (*transcript_entity.Message, error)
	// FindAssistantForSubagentUpdate 同 FindAssistantBySubagentToolCallID,但交回的是一次状态为 update
	// 的改写会落到的那张卡所在的消息:同一会话里几张卡共用这个 tool_call_id 时,按共用规则
	// (handlers.RouteSharedCard)挑。没有一张能接住它时 (nil, nil)。
	FindAssistantForSubagentUpdate(ctx context.Context, sessionID int64, toolCallID, update string) (*transcript_entity.Message, error)
	// FindAssistantBySubagentTaskID 按 CLI task_id 找回承载它的 subagent_state 块所在的消息
	// (连同全部正文),认的是按 task_id 翻转 / 恢复会改写的那同一张卡(新消息在前的第一张)。
	// 调用方在改写之前读出它,改写之后才比得出哪些帧变了。taskID 空 / 无命中时 (nil, nil)。
	FindAssistantBySubagentTaskID(ctx context.Context, sessionID int64, taskID string) (*transcript_entity.Message, error)
	// FindSubagentToolCallIDByTaskID 按 CLI task_id 认出承载它的 subagent_state 块的 tool_call_id,
	// 认的是同一张卡(新消息在前的第一张)。只读定位。taskID 空 / 无命中时 ("", nil)。
	FindSubagentToolCallIDByTaskID(ctx context.Context, sessionID int64, taskID string) (string, error)
	// LatestAssistant 取某会话 seq 最大的一条 assistant 消息(无 → nil,nil)。
	// 用于 peek 运行中子任务的当前输出（read 工具的 running 分支）。
	LatestAssistant(ctx context.Context, sessionID int64) (*transcript_entity.Message, error)
	// FindSubagentState 按 tool_call_id==toolCallID 定位本会话里的 subagent_state 块,返回它
	// 记录的 CLI task_id + 当前 status(供 StopBackgroundTask 下发 stop_task)。定位方式同
	// FlipSubagentStatus(块表索引点查),只读不改。toolCallID 空 / 无命中时返回 (found=false)。
	FindSubagentState(ctx context.Context, sessionID int64, toolCallID string) (taskID, status string, found bool, err error)
	// ListOpenAgrctlCards 列出仍处于 running / waiting 的 agrctl 绑定卡(subagent_state
	// 块,origin=agrctl)的定位键。桌面启动清理用它决定哪些卡要收尾、哪些异步卡还要
	// 按子会话的真实状态继续跟。本机父会话的卡全部列出;执行位置在 agentred 的会话只
	// 列异步卡 —— 远端 --wait 卡的状态归 agentred,与 ResetActiveSessions 同一判据。
	// 块表按 type 点查、JSON 判据在 SQL 里收窄,不读任何消息正文。解不开的块跳过
	// (记 warn),不挡住其余的卡。
	ListOpenAgrctlCards(ctx context.Context) ([]OpenAgrctlCard, error)
	// ListUnfinishedNativeCards 列出**本机执行**的会话里、宿主消息建于 createdBefore 之前、
	// 状态为 running / waiting 或旧值 stopped 的原生卡(origin 不是 agrctl)的定位键。桌面
	// 启动清理用它找上一个进程留下、再没有人会给它写终态的卡。界限看宿主消息的 createtime:
	// 改卡会推宿主消息的版本(updatetime),那一列说明不了卡是什么时候建的。本机判据与
	// ListOpenAgrctlCards 相同;压缩过的块在 Go 里解码再判,解不开的块跳过(记 warn)。
	ListUnfinishedNativeCards(ctx context.Context, createdBefore time.Time) ([]UnfinishedCard, error)
	// ListAllUnfinishedNativeCards 同上,给没有 chat_sessions 的 agentred 库用:不限会话、
	// 不设时间界限(它在接受连接之前清扫,此时库里没有这次运行的卡)。
	ListAllUnfinishedNativeCards(ctx context.Context) ([]UnfinishedCard, error)
	// ListSessionUnfinishedNativeCards 同上,只列 sessionID 这一条会话(不看执行位置、不设时间
	// 界限):agent 进程退出时宿主据它找这个进程在那条会话里可能还拥有的卡。
	ListSessionUnfinishedNativeCards(ctx context.Context, sessionID int64) ([]UnfinishedCard, error)
	// SettleSubagentState 把本会话里 tool_call_id==toolCallID 的那张卡按
	// handlers.SettleUnfinishedSubagent 收尾(agent 进程已不在、任务没有结果时的终态),在同一把
	// 会话锁里读-判-写:只改卡与各运行的 status,块里其余字段(含本版本不认识的)原样保留,
	// 压缩过的块照样解出再按阈值写回;改了才写,并推宿主消息的版本。交回收尾后的卡;找不到卡
	// 或卡不需要改时 (nil, nil)。
	SettleSubagentState(ctx context.Context, sessionID int64, toolCallID string) (*blocks.SubagentStateBlock, error)
	// SettleUnfinishedCard 与 SettleSubagentState 同一规则、同一种写法,但认的是清单交出的那一块
	// (card 的会话、消息与下标,tool_call_id 也要对上),不按 tool_call_id 另找:同一会话里可能有
	// 好几张卡共用一个 tool_call_id,按它找只认得最新的那张。块已不在或已有结果时 (nil, nil)。
	SettleUnfinishedCard(ctx context.Context, card UnfinishedCard) (*blocks.SubagentStateBlock, error)
}

// MessageVersion 是一条消息的 id 与它当前的版本(chat_messages.updatetime)。
type MessageVersion struct {
	ID      int64 `gorm:"column:id"`
	Version int64 `gorm:"column:updatetime"`
}

// UnfinishedCard 是一张没有结果的原生卡的定位键(可直接交给 SettleUnfinishedCard),连同它的
// CLI task_id(可能为空),宿主据此判断这次运行里有没有进程接手过这个任务。
//
// 块自己的身份是 MessageID + BlockIdx:同一会话里几张卡可能共用一个 tool_call_id(常见的是一张
// 已完成、一张仍在运行中),只凭 tool_call_id 分不出它们。
type UnfinishedCard struct {
	SessionID  int64
	MessageID  int64
	BlockIdx   int
	ToolCallID string
	TaskID     string
}

// OpenAgrctlCard 是一张未收尾 agrctl 卡的定位键,可直接交给 PatchSubagentState。
type OpenAgrctlCard struct {
	SessionID  int64
	ToolCallID string
	// Kind 是卡片的 kind:agrctl_async 表示异步 send,重启后要跟着子会话。
	Kind string
	// ChildSessionID 是 send 建出的子会话;重启后按它的真实状态收尾。
	ChildSessionID int64
	// Remote 表示父会话在 agentred 上执行(卡片归远端转录)。
	Remote bool
	// ToolUses 是卡片此刻已记下的子会话步数;重启后继续跟时接着这个数往下记。
	ToolUses int
}

var defaultMessage MessageRepo

func Message() MessageRepo             { return defaultMessage }
func RegisterMessage(impl MessageRepo) { defaultMessage = impl }
func NewMessage() MessageRepo          { return &messageRepo{} }

type messageRepo struct{}

func (r *messageRepo) List(ctx context.Context, sessionID int64) ([]*transcript_entity.Message, error) {
	rows, err := r.ListMeta(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := r.FillBlocks(ctx, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *messageRepo) ListMeta(ctx context.Context, sessionID int64) ([]*transcript_entity.Message, error) {
	var rows []*transcript_entity.Message
	if err := db.Ctx(ctx).
		Where("session_id = ?", sessionID).
		Order("seq ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *messageRepo) ListMetaSince(ctx context.Context, sessionID, sinceVersion int64) ([]*transcript_entity.Message, error) {
	var rows []*transcript_entity.Message
	if err := db.Ctx(ctx).
		Where("session_id = ? AND updatetime > ?", sessionID, sinceVersion).
		Order("seq ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *messageRepo) ListVersions(ctx context.Context, sessionID int64) ([]MessageVersion, error) {
	var rows []MessageVersion
	if err := db.Ctx(ctx).
		Model(&transcript_entity.Message{}).
		Select("id, updatetime").
		Where("session_id = ?", sessionID).
		Order("seq ASC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *messageRepo) ListMetaBefore(ctx context.Context, sessionID int64, beforeSeq, limit int) ([]*transcript_entity.Message, error) {
	var rows []*transcript_entity.Message
	if err := db.Ctx(ctx).
		Where("session_id = ? AND seq < ?", sessionID, beforeSeq).
		Order("seq DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *messageRepo) FillBlocks(ctx context.Context, msgs []*transcript_entity.Message) error {
	return fillBlocks(ctx, msgs, nil)
}

func (r *messageRepo) FillBlocksByType(ctx context.Context, msgs []*transcript_entity.Message, types []string) error {
	if len(types) == 0 {
		// 一个类型都没点名 = 什么都不该取。这里若退化成 fillBlocks(nil) 就是整条转录
		// 全量读回,正是本轮要消灭的形态;空正文交出去,调用方拿到的是「没有这类块」。
		for _, m := range msgs {
			if m != nil {
				m.BlocksJSON = "[]"
			}
		}
		return nil
	}
	return fillBlocks(ctx, msgs, types)
}

func (r *messageRepo) NextSeq(ctx context.Context, sessionID int64) (int, error) {
	var next int
	err := db.Ctx(ctx).
		Table("chat_messages").
		Select("COALESCE(MAX(seq), 0) + 1").
		Where("session_id = ?", sessionID).
		Row().Scan(&next)
	if err != nil {
		return 0, err
	}
	return next, nil
}

func (r *messageRepo) Create(ctx context.Context, m *transcript_entity.Message) error {
	// 元数据行与它的块行必须一起成立:半条消息(有元数据、没正文)对上层是不可修复的。
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return insertMessage(db.WithContextDB(ctx, tx), m, time.Now().UnixMilli())
	})
}

// CreateAtNextSeq 见接口注释。取号直接复用 NextSeq 的语句,只是跑在同一个事务里;
// 桌面端 DSN 带 _txlock=immediate,BEGIN 即取写锁,事务内的 MAX(seq) 不会被别的写者抢号。
func (r *messageRepo) CreateAtNextSeq(ctx context.Context, msgs ...*transcript_entity.Message) error {
	if len(msgs) == 0 {
		return nil
	}
	sessionID := msgs[0].SessionID
	for _, m := range msgs[1:] {
		if m.SessionID != sessionID {
			return errors.New("transcript_repo.CreateAtNextSeq: messages span more than one session")
		}
	}
	now := time.Now().UnixMilli()
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		next, err := r.NextSeq(txCtx, sessionID)
		if err != nil {
			return err
		}
		for i, m := range msgs {
			m.Seq = next + i
			if err := insertMessage(txCtx, m, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// insertMessage 在调用方已经开好的事务里写一条消息的元数据行与全部块行。
// 不自己开事务:Create / CreateAtNextSeq 各自持有外层事务,这里再嵌套只会多出 SAVEPOINT。
func insertMessage(txCtx context.Context, m *transcript_entity.Message, now int64) error {
	if m.Createtime == 0 {
		m.Createtime = now
	}
	m.Updatetime = nextVersion()
	if err := db.Ctx(txCtx).Create(m).Error; err != nil {
		return err
	}
	return insertBlocks(txCtx, m.ID, m.BlocksJSON)
}

func (r *messageRepo) LatestBeforeSeq(ctx context.Context, sessionID int64, role string, beforeSeq int) (*transcript_entity.Message, error) {
	var m transcript_entity.Message
	err := db.Ctx(ctx).
		Where("session_id = ? AND role = ? AND seq < ?", sessionID, role, beforeSeq).
		Order("seq DESC").
		Limit(1).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := fillBlocks(ctx, []*transcript_entity.Message{&m}, nil); err != nil {
		return nil, err
	}
	return &m, nil
}

func (r *messageRepo) FirstByRole(ctx context.Context, sessionID int64, role string) (*transcript_entity.Message, error) {
	var m transcript_entity.Message
	err := db.Ctx(ctx).
		Where("session_id = ? AND role = ?", sessionID, role).
		Order("seq ASC").
		Limit(1).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := fillBlocks(ctx, []*transcript_entity.Message{&m}, nil); err != nil {
		return nil, err
	}
	return &m, nil
}

// CheckpointBlocks 见接口注释:元数据整行 Save,正文只写差分。
func (r *messageRepo) CheckpointBlocks(ctx context.Context, m *transcript_entity.Message, prevBlocksJSON string) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		m.Updatetime = nextVersion()
		if err := tx.Save(m).Error; err != nil {
			return err
		}
		return syncBlocks(txCtx, m.ID, prevBlocksJSON, m.BlocksJSON)
	})
}

// UpsertBlocks 见接口注释。
func (r *messageRepo) UpsertBlocks(ctx context.Context, m *transcript_entity.Message, rows []*transcript_entity.MessageBlock, truncateFrom int) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		m.Updatetime = nextVersion()
		if err := tx.Save(m).Error; err != nil {
			return err
		}
		return writeBlockRows(txCtx, m.ID, rows, truncateFrom)
	})
}

func (r *messageRepo) Update(ctx context.Context, m *transcript_entity.Message) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		m.Updatetime = nextVersion()
		if err := tx.Save(m).Error; err != nil {
			return err
		}
		return replaceBlocks(txCtx, m.ID, m.BlocksJSON)
	})
}

// MessageUsage 是一帧 usage 要落库的那几列的取值(累加语义由调用方在内存实体上完成,
// 这里只负责把最终值写进对应列)。
type MessageUsage struct {
	PromptTokens        int
	CompletionTokens    int
	CachedTokens        int
	CacheCreationTokens int
	ReasoningTokens     int
	TotalInputTokens    int
}

func (r *messageRepo) UpdateUsage(ctx context.Context, id int64, u MessageUsage) error {
	return updateMessageColumns(ctx, id, map[string]any{
		"prompt_tokens":         u.PromptTokens,
		"completion_tokens":     u.CompletionTokens,
		"cached_tokens":         u.CachedTokens,
		"cache_creation_tokens": u.CacheCreationTokens,
		"reasoning_tokens":      u.ReasoningTokens,
		"total_input_tokens":    u.TotalInputTokens,
	})
}

func (r *messageRepo) UpdateErrorText(ctx context.Context, id int64, text string) error {
	return updateMessageColumns(ctx, id, map[string]any{"error_text": text})
}

// updateMessageColumns 只写一条消息的这几列,并在同一个写事务里推进它的版本。
// 版本在事务内签发(见 nextVersion):gorm 自带的单语句事务里,map 的值在 BEGIN 之前
// 就算好了,版本会早于写锁签出。
func updateMessageColumns(ctx context.Context, id int64, cols map[string]any) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		cols["updatetime"] = nextVersion()
		return tx.Model(&transcript_entity.Message{}).Where("id = ?", id).Updates(cols).Error
	})
}

func (r *messageRepo) Find(ctx context.Context, id int64) (*transcript_entity.Message, error) {
	var m transcript_entity.Message
	if err := db.Ctx(ctx).Where("id = ?", id).First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := fillBlocks(ctx, []*transcript_entity.Message{&m}, nil); err != nil {
		return nil, err
	}
	return &m, nil
}

func (r *messageRepo) LatestAssistant(ctx context.Context, sessionID int64) (*transcript_entity.Message, error) {
	var m transcript_entity.Message
	err := db.Ctx(ctx).
		Where("session_id = ? AND role = ?", sessionID, "assistant").
		Order("seq DESC").
		Limit(1).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := fillBlocks(ctx, []*transcript_entity.Message{&m}, nil); err != nil {
		return nil, err
	}
	return &m, nil
}

func (r *messageRepo) FindSubagentState(ctx context.Context, sessionID int64, toolCallID string) (string, string, bool, error) {
	row, err := findSubagentStateBlock(ctx, sessionID, toolCallID)
	if err != nil || row == nil {
		return "", "", false, err
	}
	data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
	if err != nil {
		return "", "", false, err
	}
	taskID, status, err := SubagentStateFromBlockData(data)
	if err != nil {
		return "", "", false, err
	}
	return taskID, status, true, nil
}

// SubagentStateFromBlockData 从一个 subagent_state 块的正文里读出 task_id + status。
// 遵循与 patchSubagentStateData 相同的 UseNumber 解码纪律。导出以便直接单测。
func SubagentStateFromBlockData(data []byte) (string, string, error) {
	decoded, err := decodeBlockObject(data)
	if err != nil {
		return "", "", err
	}
	taskID, _ := decoded["task_id"].(string)
	status, _ := decoded["status"].(string)
	return taskID, status, nil
}

// rewriteSubagentBlock 按定位键点查后台任务发起卡所在的 subagent_state 块,把 rewrite
// 改写后的正文写回**那一个块行**,不再读出并重写宿主消息的全部块。rewrite 返回
// (重写后的正文, 是否改写过, error)。命中不到目标块时静默返回 (false, nil):任务可能已
// evict / 非本会话。
//
// update 是这次改写写下的状态(不带结果的改写为空):同一会话里几张卡共用这个 tool_call_id 时,
// 按它挑出能合法接住的那张(findRoutedSubagentStateBlock)。卡在、但没有一张能接住时 (true, nil),
// 什么都不写。
func (r *messageRepo) rewriteSubagentBlock(
	ctx context.Context, sessionID int64, toolCallID, update string,
	rewrite func(data []byte) ([]byte, bool, error),
) (bool, error) {
	// serialize read-modify-write per session to avoid lost-update races between
	// FlipSubagentStatus / PatchSubagentProgress / AppendSubagentChildren.
	mu := lockForSession(sessionID)
	mu.Lock()
	defer mu.Unlock()

	row, located, err := findRoutedSubagentStateBlock(ctx, sessionID, toolCallID, update)
	if err != nil || row == nil {
		return located && err == nil, err
	}
	return true, rewriteBlockRow(ctx, row, rewrite)
}

// rewriteBlockRow 解出一个块行的正文交给 rewrite,改写过才写回。
func rewriteBlockRow(
	ctx context.Context, row *transcript_entity.MessageBlock,
	rewrite func(data []byte) ([]byte, bool, error),
) error {
	data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
	if err != nil {
		return err
	}
	rewritten, changed, err := rewrite(data)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return rewriteBlockData(ctx, row, rewritten)
}

// rewriteBlockData 改写一个已落库的块行,并在同一个写事务里推进宿主消息的版本。
//
// 走这里的都是「轮次早已收尾之后才改写旧消息」的路(后台任务翻转 / 进度 / 恢复 /
// agrctl 卡):不推版本,增量读按游标取数时就看不见这次改写。
func rewriteBlockData(ctx context.Context, row *transcript_entity.MessageBlock, data []byte) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := updateBlockData(txCtx, row, data); err != nil {
			return err
		}
		return touchMessage(txCtx, row.MessageID)
	})
}

func (r *messageRepo) FlipSubagentStatus(
	ctx context.Context, sessionID int64, toolCallID, taskID, status, summary string,
) (string, error) {
	if toolCallID == "" || status == "" {
		return "", nil
	}
	logger.Ctx(ctx).Info("chat_repo.FlipSubagentStatus: flipping subagent_state status",
		zap.Int64("sessionId", sessionID), zap.String("toolUseId", toolCallID), zap.String("status", status))

	flip := func(data []byte) ([]byte, bool, error) {
		return FlipSubagentInBlockData(data, status, summary)
	}
	hit, err := r.rewriteSubagentBlock(ctx, sessionID, toolCallID, status, flip)
	if err != nil {
		return "", err
	}
	if hit {
		return toolCallID, nil
	}
	if taskID == "" {
		return "", nil
	}
	// toolCallID 找不到卡:SendMessage 恢复的那一段带的是新 tool call,而「新 id → 原卡」
	// 的别名只活在恢复发生的那一轮里。完成落在后一轮时只能按 task_id 找回原卡(sess-4198)。
	return r.flipSubagentByTaskID(ctx, sessionID, taskID, flip)
}

// flipSubagentByTaskID 按 CLI task_id 找到承载它的 subagent_state 块(新消息在前)并改写,
// 交回该块的 tool_call_id;找不到交回空串。
func (r *messageRepo) flipSubagentByTaskID(
	ctx context.Context, sessionID int64, taskID string,
	rewrite func(data []byte) ([]byte, bool, error),
) (string, error) {
	mu := lockForSession(sessionID)
	mu.Lock()
	defer mu.Unlock()

	row, err := findSubagentStateBlockByTaskID(ctx, sessionID, taskID)
	if err != nil || row == nil {
		return "", err
	}
	logger.Ctx(ctx).Info("chat_repo.FlipSubagentStatus: located subagent card by task id",
		zap.Int64("sessionId", sessionID), zap.String("taskId", taskID),
		zap.String("toolUseId", row.ToolCallID))
	return row.ToolCallID, rewriteBlockRow(ctx, row, rewrite)
}

// findSubagentStateBlockByTaskID 交回本会话里承载 taskID 的第一个 subagent_state 块行(新消息
// 在前);没有时 nil。按 task_id 翻转与找回宿主消息共用这一处,ResumeSubagentByTaskID 按同一
// 顺序认的也是这第一张 —— 改写之前读出的宿主消息因此正是会被改写的那一条。
func findSubagentStateBlockByTaskID(ctx context.Context, sessionID int64, taskID string) (*transcript_entity.MessageBlock, error) {
	rows, err := findSubagentStateBlocks(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		data, err := transcript_entity.DecodeBlockData(rows[i].Codec, rows[i].Data)
		if err != nil {
			return nil, err
		}
		got, _, err := SubagentStateFromBlockData(data)
		if err != nil {
			return nil, err
		}
		if got == taskID {
			return &rows[i], nil
		}
	}
	return nil, nil
}

func (r *messageRepo) ResumeSubagentByTaskID(
	ctx context.Context, sessionID int64, taskID, status string,
) (string, error) {
	if taskID == "" || status == "" {
		return "", nil
	}
	// 与 rewriteSubagentBlock 同一把会话级锁:这条路同样是 read-modify-write,
	// 和 FlipSubagentStatus / PatchSubagentProgress 抢同一批块行。
	mu := lockForSession(sessionID)
	mu.Lock()
	defer mu.Unlock()

	rows, err := findSubagentStateBlocks(ctx, sessionID)
	if err != nil {
		return "", err
	}
	for i := range rows {
		row := &rows[i]
		data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
		if err != nil {
			return "", err
		}
		rewritten, changed, err := ResumeSubagentInBlockData(data, taskID, status)
		if err != nil {
			return "", err
		}
		if !changed {
			continue
		}
		logger.Ctx(ctx).Info("chat_repo.ResumeSubagentByTaskID: reopening earlier subagent card",
			zap.Int64("sessionId", sessionID), zap.String("taskId", taskID),
			zap.String("toolUseId", row.ToolCallID))
		if err := rewriteBlockData(ctx, row, rewritten); err != nil {
			return "", err
		}
		return row.ToolCallID, nil
	}
	return "", nil
}

// ResumeSubagentInBlockData 就地把一个 subagent_state 块推回运行态 —— 仅当它的
// task_id 等于 taskID。返回重写后的正文 + 是否改写过。导出以便直接单测改写逻辑。
func ResumeSubagentInBlockData(data []byte, taskID, status string) ([]byte, bool, error) {
	return patchSubagentStateData(data, func(decoded map[string]any) bool {
		if got, _ := decoded["task_id"].(string); got != taskID {
			return false
		}
		prev := map[string]any{"status": decoded["status"]}
		if summary, ok := decoded["summary"].(string); ok && summary != "" {
			prev["summary"] = summary
		}
		existing, _ := decoded["resumes"].([]any)
		decoded["resumes"] = append(existing, prev)
		decoded["status"] = status
		// 上一段的结论已收进 resumes;留着它会让恢复后仍在跑的卡片显示上一次的
		// 中断原因,新的结论到达前这里应当是空的。
		delete(decoded, "summary")
		return true
	})
}

func (r *messageRepo) PatchSubagentProgress(ctx context.Context, sessionID int64, toolCallID string, p SubagentProgress) error {
	if toolCallID == "" || p.IsZero() {
		return nil
	}
	_, err := r.rewriteSubagentBlock(ctx, sessionID, toolCallID, "", func(data []byte) ([]byte, bool, error) {
		return PatchSubagentProgressInBlockData(data, p)
	})
	return err
}

func (r *messageRepo) PatchSubagentState(
	ctx context.Context, sessionID int64, toolCallID string, mutate func(*blocks.SubagentStateBlock) bool,
) (bool, error) {
	return r.PatchSubagentStateFor(ctx, sessionID, toolCallID, "", mutate)
}

func (r *messageRepo) PatchSubagentStateFor(
	ctx context.Context, sessionID int64, toolCallID, update string, mutate func(*blocks.SubagentStateBlock) bool,
) (bool, error) {
	if toolCallID == "" || mutate == nil {
		return false, nil
	}
	return r.rewriteSubagentBlock(ctx, sessionID, toolCallID, update, mutateSubagentState(mutate))
}

// mutateSubagentState 把块正文解成 SubagentStateBlock 交给 mutate,mutate 交回 true 才重新编码写回。
func mutateSubagentState(mutate func(*blocks.SubagentStateBlock) bool) func(data []byte) ([]byte, bool, error) {
	return func(data []byte) ([]byte, bool, error) {
		var sb blocks.SubagentStateBlock
		if err := json.Unmarshal(data, &sb); err != nil {
			return data, false, err
		}
		if !mutate(&sb) {
			return data, false, nil
		}
		buf, err := json.Marshal(&sb)
		if err != nil {
			return data, false, err
		}
		return buf, true, nil
	}
}

// decodeBlockObject 把一个块的正文解成 map。数字字段(total_tokens / duration_ms /
// tool_uses)用 json.Decoder + UseNumber() 保持 json.Number,避免经 map[string]any 的
// float64 强转把整数重写成科学计数(如 1e+04)。
func decodeBlockObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var decoded map[string]any
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

// patchSubagentStateData 就地改写一个 subagent_state 块的正文(apply 返回 false 表示
// 这块没动),返回重写后的正文 + 是否改写过。仓储层不依赖 service 的 block 类型,
// 只按该块的少数已知字段操作;未被 apply 触碰的字段原样保留。
func patchSubagentStateData(data []byte, apply func(data map[string]any) bool) ([]byte, bool, error) {
	decoded, err := decodeBlockObject(data)
	if err != nil {
		return data, false, err
	}
	if !apply(decoded) {
		return data, false, nil
	}
	buf, err := json.Marshal(decoded)
	if err != nil {
		return data, false, err
	}
	return buf, true, nil
}

// FlipSubagentInBlockData 就地翻转一个 subagent_state 块的 status,返回重写后的正文 +
// 是否改写过。summary 非空时同时写入 summary 字段。只触碰 status / summary 两个字段。
// 导出以便直接单测改写逻辑。
//
// 翻转的发起方是 CLI(跨消息到达的完成 / 停止通知)。落在 agrctl 绑定的卡上时按那张卡的
// 写入分工来(flipAgrctlCard),不再无条件改写。
func FlipSubagentInBlockData(data []byte, status, summary string) ([]byte, bool, error) {
	decoded, err := decodeBlockObject(data)
	if err != nil {
		return data, false, err
	}
	if origin, _ := decoded["origin"].(string); origin == agentruntime.SubagentOriginAgrctl {
		return flipAgrctlCard(data, status, summary)
	}
	return patchSubagentStateData(data, func(decoded map[string]any) bool {
		decoded["status"] = status
		if summary != "" {
			decoded["summary"] = summary
		}
		return true
	})
}

// flipAgrctlCard 把 CLI 的一次跨消息翻转按 agrctl 卡的写入分工落下(规则与累加器那一侧
// 同一份:handlers.ApplyAgrctlInfo):前台卡上 CLI 什么都不写;后台卡的状态与退出码文本
// 归 CLI,但已收尾的卡不被取消覆盖(resume 前奏补发的 stopped),单运行快照跟着翻。
func flipAgrctlCard(data []byte, status, summary string) ([]byte, bool, error) {
	var sb blocks.SubagentStateBlock
	if err := json.Unmarshal(data, &sb); err != nil {
		return data, false, err
	}
	if !handlers.FlipAgrctlCard(&sb, status, summary) {
		return data, false, nil
	}
	buf, err := json.Marshal(&sb)
	if err != nil {
		return data, false, err
	}
	return buf, true, nil
}

// SubagentProgress 是 subagent_state 块的运行时进度快照。零值字段代表「这一帧没带这项」,
// patch 时跳过 —— CLI 的 task_progress 偶尔缺 usage,不该把已经攒起来的工具数 / token
// 抹回 0。
type SubagentProgress struct {
	TotalTokens  int
	ToolUses     int
	DurationMs   int
	LastToolName string
	// Model 是子代理内部帧解析出的实际模型(R2)。first-wins 在上游 SubagentModelHandler
	// 已经保证,这里只是把它跟其它进度字段一起搬进跨轮补丁;空值代表"这一轮没有新模型
	// 可写",patch 时跳过,不抹掉已记录的值。
	Model string
}

// IsZero 表示这份快照没带任何进度信息,调用方可据此跳过一次读-改-写。
func (p SubagentProgress) IsZero() bool {
	return p.TotalTokens == 0 && p.ToolUses == 0 && p.DurationMs == 0 && p.LastToolName == "" && p.Model == ""
}

// PatchSubagentProgressInBlockData 就地更新一个 subagent_state 块的进度字段,返回重写后的
// 正文 + 是否改写过。零值字段跳过(见 SubagentProgress)。导出以便直接单测改写逻辑。
func PatchSubagentProgressInBlockData(data []byte, p SubagentProgress) ([]byte, bool, error) {
	if p.IsZero() {
		return data, false, nil
	}
	return patchSubagentStateData(data, func(decoded map[string]any) bool {
		if p.TotalTokens > 0 {
			decoded["total_tokens"] = json.Number(strconv.Itoa(p.TotalTokens))
		}
		if p.ToolUses > 0 {
			decoded["tool_uses"] = json.Number(strconv.Itoa(p.ToolUses))
		}
		if p.DurationMs > 0 {
			decoded["duration_ms"] = json.Number(strconv.Itoa(p.DurationMs))
		}
		if p.LastToolName != "" {
			decoded["last_tool_name"] = p.LastToolName
		}
		if p.Model != "" {
			decoded["model"] = p.Model
		}
		return true
	})
}

// AppendNestedToolCallIDsInBlockData 把 childIDs 去重追加进一个 subagent_state 块的
// nested_tool_call_ids,返回重写后的正文 + 是否改写过。导出以便直接单测改写逻辑。
func AppendNestedToolCallIDsInBlockData(data []byte, childIDs []string) ([]byte, bool, error) {
	return patchSubagentStateData(data, func(decoded map[string]any) bool {
		existing := map[string]bool{}
		ids, _ := decoded["nested_tool_call_ids"].([]any)
		for _, v := range ids {
			if s, ok := v.(string); ok {
				existing[s] = true
			}
		}
		for _, id := range childIDs {
			if !existing[id] {
				ids = append(ids, id)
				existing[id] = true
			}
		}
		decoded["nested_tool_call_ids"] = ids
		return true
	})
}

// AppendSubagentChildren 见接口注释。父块的 nested_tool_call_ids 改写与子块追加必须
// 「同时生效,要么都不生效」(要求 3):两步原本是各自 autocommit 的独立语句,子块追加
// 失败时父块的改写已经落库,留下「父块说有这个子块,但块表里没有」的不一致。这里把
// 定位查询 + UPDATE + 子块的 SELECT MAX + INSERT 全部包进一个事务。
func (r *messageRepo) AppendSubagentChildren(ctx context.Context, sessionID int64, parentToolCallID, childBlocksJSON string, childIDs []string) error {
	if parentToolCallID == "" || childBlocksJSON == "" {
		return nil
	}
	// serialize read-modify-write per session to avoid lost-update races with FlipSubagentStatus.
	mu := lockForSession(sessionID)
	mu.Lock()
	defer mu.Unlock()

	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		row, err := findSubagentStateBlock(txCtx, sessionID, parentToolCallID)
		if err != nil || row == nil {
			return err
		}
		data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
		if err != nil {
			return err
		}
		rewritten, changed, err := AppendNestedToolCallIDsInBlockData(data, childIDs)
		if err != nil {
			return err
		}
		if changed {
			if err := updateBlockData(txCtx, row, rewritten); err != nil {
				return err
			}
		}
		if err := appendBlocks(txCtx, row.MessageID, childBlocksJSON); err != nil {
			return err
		}
		return touchMessage(txCtx, row.MessageID)
	})
}

func (r *messageRepo) FindAssistantBySubagentToolCallID(ctx context.Context, sessionID int64, toolCallID string) (*transcript_entity.Message, error) {
	row, err := findSubagentStateBlock(ctx, sessionID, toolCallID)
	if err != nil || row == nil {
		return nil, err
	}
	return r.Find(ctx, row.MessageID)
}

func (r *messageRepo) FindAssistantForSubagentUpdate(ctx context.Context, sessionID int64, toolCallID, update string) (*transcript_entity.Message, error) {
	if toolCallID == "" {
		return nil, nil
	}
	row, _, err := findRoutedSubagentStateBlock(ctx, sessionID, toolCallID, update)
	if err != nil || row == nil {
		return nil, err
	}
	return r.Find(ctx, row.MessageID)
}

func (r *messageRepo) FindAssistantBySubagentTaskID(ctx context.Context, sessionID int64, taskID string) (*transcript_entity.Message, error) {
	if taskID == "" {
		return nil, nil
	}
	row, err := findSubagentStateBlockByTaskID(ctx, sessionID, taskID)
	if err != nil || row == nil {
		return nil, err
	}
	return r.Find(ctx, row.MessageID)
}

func (r *messageRepo) FindSubagentToolCallIDByTaskID(ctx context.Context, sessionID int64, taskID string) (string, error) {
	if taskID == "" {
		return "", nil
	}
	row, err := findSubagentStateBlockByTaskID(ctx, sessionID, taskID)
	if err != nil || row == nil {
		return "", err
	}
	return row.ToolCallID, nil
}

func (r *messageRepo) DeleteFromSeq(ctx context.Context, sessionID int64, fromSeq int) (int64, error) {
	var deleted int64
	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		// 先删块行,再删宿主消息 —— 反过来会让块行在两条语句之间成为孤儿。
		if err := DeleteBlocksOfMessages(txCtx, "session_id = ? AND seq >= ?", sessionID, fromSeq); err != nil {
			return err
		}
		res := tx.Where("session_id = ? AND seq >= ?", sessionID, fromSeq).Delete(&transcript_entity.Message{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// openAgrctlCardRow 是 ListOpenAgrctlCards 的取材行:定位键 + 块正文(要解码确认)+ 父会话
// 的执行位置(本地判据与远端 async 放行都要它)。
type openAgrctlCardRow struct {
	SessionID             int64  `gorm:"column:session_id"`
	ToolCallID            string `gorm:"column:tool_call_id"`
	Codec                 int    `gorm:"column:codec"`
	Data                  []byte `gorm:"column:data"`
	ExecDeviceID          int64  `gorm:"column:exec_device_id"`
	ExecDeviceFingerprint string `gorm:"column:exec_device_fingerprint"`
}

func (r *messageRepo) ListOpenAgrctlCards(ctx context.Context) ([]OpenAgrctlCard, error) {
	// 判据都在 SQL 里收窄,只取少数几行块:subagent_state 块本身很小(未压缩的 JSON),
	// origin / status / kind / 会话执行位置用 json_extract 判。压缩过的块(codec≠0)SQL
	// 判不了,放行到 Go 里解码再判,不因此漏掉。本机父会话与 ResetActiveSessions 同源;
	// 远端父会话只放行异步卡(压缩行在 Go 里再筛)。
	var rows []openAgrctlCardRow
	err := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Select("`chat_messages`.`session_id` AS session_id, `chat_message_blocks`.`tool_call_id` AS tool_call_id, "+
			"`chat_message_blocks`.`codec` AS codec, `chat_message_blocks`.`data` AS data, "+
			"`chat_sessions`.`exec_device_id` AS exec_device_id, `chat_sessions`.`exec_device_fingerprint` AS exec_device_fingerprint").
		Joins("JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`").
		Joins("JOIN `chat_sessions` ON `chat_sessions`.`id` = `chat_messages`.`session_id`").
		Where("`chat_message_blocks`.`type` = ? AND `chat_message_blocks`.`tool_call_id` <> ''",
			transcript_entity.BlockTypeSubagentState).
		Where("`chat_sessions`.`status` = ? AND (`chat_sessions`.`exec_device_id` <= ? OR `chat_sessions`.`exec_device_fingerprint` = ? OR "+
			"`chat_message_blocks`.`codec` <> ? OR "+
			"json_extract(CAST(`chat_message_blocks`.`data` AS TEXT), '$.kind') = ?)",
			consts.ACTIVE, int64(0), "", transcript_entity.BlockCodecRaw, agentruntime.SubagentKindAgrctlAsync).
		Where("(`chat_message_blocks`.`codec` <> ? OR ("+
			"json_extract(CAST(`chat_message_blocks`.`data` AS TEXT), '$.origin') = ? AND "+
			"json_extract(CAST(`chat_message_blocks`.`data` AS TEXT), '$.status') IN ?))",
			transcript_entity.BlockCodecRaw, agentruntime.SubagentOriginAgrctl, []string{"running", "waiting"}).
		Order("`chat_messages`.`session_id`, `chat_message_blocks`.`message_id`, `chat_message_blocks`.`idx`").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	var out []OpenAgrctlCard
	for _, row := range rows {
		// 一块解不开只跳过它:这是一次清扫,不能因为一张坏卡让其余孤儿卡永远停在运行中。
		data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
		var decoded map[string]any
		if err == nil {
			decoded, err = decodeBlockObject(data)
		}
		if err != nil {
			logger.Ctx(ctx).Warn("transcript_repo.ListOpenAgrctlCards: undecodable subagent_state block skipped",
				zap.Int64("sessionId", row.SessionID),
				zap.String("toolUseId", row.ToolCallID),
				zap.Error(err))
			continue
		}
		origin, _ := decoded["origin"].(string)
		status, _ := decoded["status"].(string)
		if origin != agentruntime.SubagentOriginAgrctl || (status != "running" && status != "waiting") {
			continue
		}
		kind, _ := decoded["kind"].(string)
		remote := row.ExecDeviceID > 0 && row.ExecDeviceFingerprint != ""
		if remote && kind != agentruntime.SubagentKindAgrctlAsync {
			continue
		}
		out = append(out, OpenAgrctlCard{
			SessionID: row.SessionID, ToolCallID: row.ToolCallID, Kind: kind,
			ChildSessionID: decodedInt64(decoded["child_session_id"]), Remote: remote,
			ToolUses: int(decodedInt64(decoded["tool_uses"])),
		})
	}
	return out, nil
}

// decodedInt64 读 JSON 里的整数(decodeBlockObject 用 UseNumber,数字是 json.Number)。
func decodedInt64(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return i
	case float64:
		return int64(n)
	}
	return 0
}
