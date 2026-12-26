// Package remote — reconnect.go 是桌面端的断连重连状态机。
//
// 连接关闭 → 会话转入重连态(会话不关闭、事件 channel 不关闭)→ 退避重连 → 连上后
// 校验 daemon 实例标识 → 补齐三步(attach → pull → pendingWaiters)→ 回到实时。
// 重连尝试超上限、重连端口宣告放弃、或这条会话的游标失效时,才走今天的老路:注入
// ErrDaemonDisconnected 并 close events。
//
// 补齐的通知**喂回与实时同一套 handler**(notifyHandlers 是唯一注册来源),所以
// 「补齐后的序列与全程不断连时逐条相等」是结构性成立的,不只是被测试覆盖。
package remote

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// ConnState 是一条远端会话此刻的**通道**状态。它是运行态之上的一层修饰,不是第五种
// 运行状态 —— 会话在重连期间仍然是「运行中」,只是通道断了。
type ConnState string

const (
	// ConnStateConnected 实时推送可用(含补齐完成后回到实时)。
	ConnStateConnected ConnState = "connected"
	// ConnStateReconnecting 通道断了,远端仍在跑,客户端正在退避重连。
	ConnStateReconnecting ConnState = "reconnecting"
	// ConnStateLost 重连放弃(超上限 / 端口宣告放弃 / 游标失效),会话已按
	// 今天的语义收尾(注入 ErrDaemonDisconnected 并 close events)。
	ConnStateLost ConnState = "lost"
)

// SessionConnState 是一次连接态变化的完整描述。上层(chat_svc)据此向前端播一条
// 会话级连接态事件 —— 连接态不进 AgentStatus,那个联合类型仍然只有四个取值。
type SessionConnState struct {
	State ConnState
	// Replayed 本次补齐重放的通知条数,仅 ConnStateConnected 有意义。
	Replayed int
	// PendingDecisions 补齐后该会话仍在阻塞的待决策条数,仅 ConnStateConnected 有意义。
	PendingDecisions int
}

// ReconnectPort 重新拨通**同一台** daemon,返回一条已鉴权的新连接与该 daemon 的实例
// 标识("sha256:<hex>" 指纹形,与 chat_sessions.exec_device_fingerprint 同形)。
//
// 按 DIP 声明在消费方:internal/pkg 是叶子层,拨号要用的设备行 / keychain / 连接池
// 都在 service 层,实现由 chat_svc 在构造 Runtime 时注入。
type ReconnectPort interface {
	Reconnect(ctx context.Context) (client.ProtobufConnection, devicefp.Carrier, error)
}

// ReconnectFunc 是 ReconnectPort 的函数式实现。
type ReconnectFunc func(ctx context.Context) (client.ProtobufConnection, devicefp.Carrier, error)

// Reconnect 实现 ReconnectPort。
func (f ReconnectFunc) Reconnect(ctx context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
	return f(ctx)
}

// ConnStateObserver 接收会话级连接态变化。
type ConnStateObserver interface {
	OnSessionConnState(sessionID int64, st SessionConnState)
}

// ConnStateFunc 是 ConnStateObserver 的函数式实现。
type ConnStateFunc func(sessionID int64, st SessionConnState)

// OnSessionConnState 实现 ConnStateObserver。
func (f ConnStateFunc) OnSessionConnState(sessionID int64, st SessionConnState) { f(sessionID, st) }

// PreviewSink 接收**预览帧**里那条事件:逐片段增量与过场状态,即时呈现用。
//
// 它与 Run 交回的那条事件流是两件事,而这正是规格 2026-09-05「两级帧与补齐」定下的
// 分工:预览帧只用于即时呈现,**不得进转录**;转录与游标的唯一来源是持久帧。两者
// 走同一条 channel 的话,消费方就分不出「这一段该不该累积」——它今天只有追加语义,
// 于是同一段内容既按预览追加一次、又随持久帧再来一次,重连补齐就重发对端已经看过
// 的内容(硬不变量 1 的「重」)。
//
// 没接 sink 时预览帧就地丢弃:它按定义丢失即丢失、不补。宿主要逐 token 呈现就接一只
// (桌面端在 chat_svc 接,见 previewSink)。
type PreviewSink interface {
	OnPreviewEvent(sessionID int64, ev agentruntime.Event)
}

// PreviewSinkFunc 是 PreviewSink 的函数式实现。
type PreviewSinkFunc func(sessionID int64, ev agentruntime.Event)

// OnPreviewEvent 实现 PreviewSink。
func (f PreviewSinkFunc) OnPreviewEvent(sessionID int64, ev agentruntime.Event) { f(sessionID, ev) }

// Option 是 New 的可选配置。
type Option func(*Runtime)

// WithPreviewSink 注入预览帧的呈现出口。不接则预览帧就地丢弃(见 PreviewSink)。
func WithPreviewSink(sink PreviewSink) Option {
	return func(r *Runtime) { r.previewSink = sink }
}

// WithReconnect 注入重连端口。**没有它就没有重连**:断连一律回落到今天的
// 「注入 ErrDaemonDisconnected 并 close events」。
func WithReconnect(p ReconnectPort) Option { return func(r *Runtime) { r.reconnect = p } }

// WithDaemonFingerprint 声明当前这条连接背后的 daemon 实例标识(指纹形)。
func WithDaemonFingerprint(fp devicefp.Carrier) Option { return func(r *Runtime) { r.daemonFP = fp } }

// WithConnStateObserver 注入连接态观察者。
func WithConnStateObserver(o ConnStateObserver) Option {
	return func(r *Runtime) { r.connObserver = o }
}

// WithSessionCursor 覆盖游标端口(默认取 agentruntime.SessionCursor())。
func WithSessionCursor(p agentruntime.SessionCursorPort) Option {
	return func(r *Runtime) { r.cursorPort = p }
}

// WithReconnectBackoff 覆盖退避重连的节奏表;档数即最大尝试次数。
func WithReconnectBackoff(schedule []time.Duration) Option {
	return func(r *Runtime) { r.backoff = schedule }
}

// WithCursorFlushInterval 覆盖游标落库的防抖间隔;<=0 表示同步落库(测试用)。
func WithCursorFlushInterval(d time.Duration) Option {
	return func(r *Runtime) { r.cursorFlush = d }
}

// defaultReconnectBackoff 退避重连的节奏表:总跨度约 1 分钟,足够跨过一次 Wi-Fi
// 漫游 / VPN 重拨,又不会让一台真的关机了的 daemon 把会话无限期吊着。
var defaultReconnectBackoff = []time.Duration{
	time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
	15 * time.Second, 15 * time.Second, 15 * time.Second,
}

// defaultCursorFlushInterval 游标落库的防抖间隔。SaveCursor 一次一个事务且会 bump
// updatetime,而它落在通知热路径上(每条通知一次)—— 按间隔合并写。
const defaultCursorFlushInterval = 2 * time.Second

// ErrReconnectAbandoned 让重连端口宣告「不必再试了」:设备已被解除配对、凭据已撤销、
// 连接池已关停 —— 这类失败重试多少次都是同一个结果,继续按退避表试只会把会话在
// 「重连中」多吊几十秒。返回它(或 wrap 它)会立刻走「注入 ErrDaemonDisconnected」。
var ErrReconnectAbandoned = errors.New("agentruntime/runtimes/remote: reconnect abandoned")

// errSessionUnrecoverable 这条会话接不回去了(daemon 侧已中断 / 不存在 / 游标失效),
// 但连接本身是好的:只收尾这一条会话,别的会话照常补齐。
var errSessionUnrecoverable = errors.New("agentruntime/runtimes/remote: session cannot be resumed")

// sessionSync 是一条会话的补齐状态。cursor 跨轮存活(sessions 只活在一轮之内),
// mu 串行化「实时投递」与「补齐重放」——两条路径喂的是同一套 handler,不串起来
// 会把顺序搅乱,而顺序正是本规格的硬不变量。
//
// 纪律:持 mu 期间**绝不**发 RPC。通知是在读循环里同步分发的(rpc/conn.go:118),
// 持锁调 Call 会让应答帧永远读不回来。
type sessionSync struct {
	mu     sync.Mutex
	cursor int64
	loaded bool
	// filling 补洞在飞。同一会话任一时刻至多一次拉取。
	filling bool
	// floorSeq / floorGen 是「这条会话的帧高水位在**哪一代连接**上探到过、探到多少」
	// (见 turnStartFloor)。按连接代作废:换了连接就可能错过了 daemon 在断连期间新增
	// 的行,那时候的旧值会偏小。
	floorSeq int64
	floorGen int64
}

// floorOnConn 交出这条会话在 gen 这代连接上已知的帧高水位:探到过的那个值与游标取
// 较大者 —— 游标只由 daemon 真的发过的 seq 推进,它本身就是一份「帧至少编到这里」的
// 证据,而且比探测那一刻更新。本代还没探过时 ok 为 false。
func (s *sessionSync) floorOnConn(gen int64) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.floorGen != gen {
		return 0, false
	}
	return max(s.floorSeq, s.cursor), true
}

// rememberFloor 记下这一代连接上探到的高水位,并交出与游标取较大者后的开轮位置。
func (s *sessionSync) rememberFloor(gen, seq int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.floorGen, s.floorSeq = gen, seq
	return max(seq, s.cursor)
}

// cursorNow 读一眼当前游标。
func (s *sessionSync) cursorNow() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}

// stateFor 取(或建)某会话的补齐状态,**不**碰游标端口。
func (r *Runtime) stateFor(sid int64) *sessionSync {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	ss, ok := r.sessionState[sid]
	if !ok {
		ss = &sessionSync{}
		r.sessionState[sid] = ss
	}
	return ss
}

// syncFor 取(或建)某会话的补齐状态,并保证游标已从端口读过一次。
func (r *Runtime) syncFor(ctx context.Context, sid int64) *sessionSync {
	ss := r.stateFor(sid)
	r.ensureCursorLoaded(ctx, sid, ss)
	return ss
}

// ensureCursorLoaded 惰性把持久化游标读进内存。读不到(会话不是远端跑的 / 实例标识
// 对不上 / 端口没接)时游标留在 0 —— 后续第一条实时帧就会看成跳号并整段补齐,
// 这正是想要的兜底。
func (r *Runtime) ensureCursorLoaded(ctx context.Context, sid int64, ss *sessionSync) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.loaded {
		return
	}
	ss.loaded = true
	port := r.cursor()
	if port == nil {
		return
	}
	seq, ok, err := port.LoadCursor(ctx, sid, r.fingerprint())
	if err != nil {
		logger.Ctx(ctx).Warn("remote.Runtime: load session cursor failed",
			zap.Int64("sessionId", sid), zap.Error(err))
		return
	}
	if ok && seq > ss.cursor {
		ss.cursor = seq
	}
}

// ── 通知分发(实时 + 补齐共用)────────────────────────────────────────────────

// dispatchNotification 是五类通知的统一入口。R6 的三条规则都在这里,而它们**只**
// 管持久帧(spec 2026-09-05 决策 4):
//   - seq == 游标 + 1  → 消费并推进游标
//   - seq >  游标 + 1  → **不消费**,改从游标发起一次增量拉取,拉平后再继续
//   - seq <= 游标      → 丢弃(重复投递)
//
// 第二条只管实时帧;拉取页走 dispatchPulled,见那里。
//
// 预览帧在闸门**之前**放行:它按定义不属于这条编号时间线,既不推进游标也不参与去重,
// 只为即时呈现而来(覆盖同一内容的持久帧随后到达时以持久帧为准)。判别取帧上显式的
// preview 这一格,不看 seq —— 预览帧本就不带 seq,若拿 seq=0 当判据,一条恰好带上
// 编号的预览帧就会被读成「不大于游标」而整条吞掉,正是决策 4 点名要避免的形态。
//
// 剩下的 seq == 0 是「这条帧没有序号」:没有游标可言,直接消费。
func (r *Runtime) dispatchNotification(
	ctx context.Context,
	method string,
	h notifyHandler,
	frame any,
) (any, error) {
	return r.dispatch(ctx, method, h, frame, false)
}

// dispatchPulled 交付拉取页里的一条。它与实时帧只差一条规则:高于游标的号一律消费,
// 游标越过页里没有的号直接落到这一条上。
//
// 这不会漏:Pull 按序列出游标之后**全部**现存帧,页里没有的号就不属于任何现存帧 ——
// 帧账本每个位置只留最大的号、号永不复用,离线期间被原地改写的位置在旧号上留下永久
// 空洞(transcript_repo.NumberFrames)。按实时闸门处理拉取页,空洞之后的每一条都被判成
// 跳号,补洞又原样拉回同一页,agentred 的终态因此永远写不回来。单条实时帧证明不了
// 「缺的号已不存在」—— 缺的可能正是还在路上的帧 —— 所以实时帧仍守连续闸。
func (r *Runtime) dispatchPulled(ctx context.Context, method string, h notifyHandler, frame any) (any, error) {
	return r.dispatch(ctx, method, h, frame, true)
}

func (r *Runtime) dispatch(ctx context.Context, method string, h notifyHandler, frame any, pulled bool) (any, error) {
	head, ok := frameRoute(frame)
	if !ok || head.Preview || head.Seq == 0 {
		return h(r, ctx, frame)
	}
	// 序号闸门按**本进程认识的那条会话**记游标:线上身份是 conversation_id,进程内
	// 的游标表仍按 int64 索引(决策 6)。翻不出来的对话本进程从未为它发过请求,没有
	// 游标可言 —— 交给 handler 自己按未知会话处理。
	sid := r.localSessionID(head.ConversationID)
	if sid == 0 {
		return h(r, ctx, frame)
	}
	ss := r.syncFor(ctx, sid)

	ss.mu.Lock()
	switch {
	case head.Seq <= ss.cursor:
		ss.mu.Unlock()
		logger.Ctx(ctx).Debug("remote.Runtime: duplicate notification dropped",
			zap.Int64("sessionId", sid), zap.Int64("seq", head.Seq),
			zap.String("method", method))
		return nil, nil
	case head.Seq > ss.cursor+1 && !pulled:
		cursor := ss.cursor
		ss.mu.Unlock()
		// 只在真的起了一次拉取时打一行:一个洞后面跟着的每一条实时帧都会走到这里,
		// 按帧打就是在通知循环里打日志(observability.md:「不要在循环内打日志」)。
		if r.scheduleGapFill(sid, ss) {
			logger.Ctx(ctx).Warn("remote.Runtime: notification seq gap, pulling",
				zap.Int64("sessionId", sid), zap.Int64("cursor", cursor),
				zap.Int64("seq", head.Seq), zap.String("method", method))
		}
		return nil, nil
	}
	res, err := h(r, ctx, frame)
	ss.cursor = head.Seq
	// 待落库值与内存游标在同一把 ss.mu 之下更新,见 recordCursor。
	r.recordCursor(sid, head.Seq)
	ss.mu.Unlock()
	// cursorFlush<=0 是同步落库模式(测试用)。轮末那一条则不能压在防抖窗口里:用户
	// 拿到答案随手关窗(2 秒内进程就没了),库里的游标会停在这一轮的中段,下一轮的第
	// 一条实时帧对着它判成跳号,把上一轮的尾巴整段重放进新的一轮 —— 硬不变量的
	// 「无重复」当场破掉。
	if r.cursorFlush <= 0 || terminalNotifyMethods[method] {
		r.flushCursors()
	}
	return res, err
}

// terminalNotifyMethods 是「一轮到此为止」的两类通知。它们之后不再有同轮通知,
// 所以此刻的游标就是这一轮的终值,值得一次同步落库(每轮一次,不在热路径上)。
var terminalNotifyMethods = map[string]bool{
	wire.NotifyRunResultDone:      true,
	wire.NotifyAutonomousTurnDone: true,
}

// scheduleGapFill 起一次补洞拉取。必须异步:通知在读循环里同步分发,就地发 RPC
// 会让应答帧永远读不回来(rpc/conn.go:118 的注释写明了这条纪律)。
//
// 同一会话任一时刻至多一次拉取;返回值告诉调用方本次是否真的起了一次(调用方据此
// 决定要不要打日志 —— 一个洞后面的每一条实时帧都会走到这里)。
func (r *Runtime) scheduleGapFill(sid int64, ss *sessionSync) bool {
	ss.mu.Lock()
	if ss.filling {
		ss.mu.Unlock()
		return false
	}
	ss.filling = true
	ss.mu.Unlock()
	go func() {
		defer func() {
			ss.mu.Lock()
			ss.filling = false
			ss.mu.Unlock()
		}()
		ctx := context.Background()
		if _, err := r.pullUntilCaughtUp(ctx, sid, ss); err != nil {
			logger.Default().Warn("remote.Runtime: gap fill failed",
				zap.Int64("sessionId", sid), zap.Error(err))
		}
	}()
	return true
}

// pullUntilCaughtUp 按游标翻页拉取并重放,直到 daemon 说没有更多。返回重放的转录条数,
// 用量帧不计 —— 用户没有因为它错过任何内容。
//
// 每页拉完才重放,重放期间**不持** ss.mu(dispatchPulled 自己按帧取):实时帧与重放帧
// 因此可以任意交错而不出错 —— 两条路径都只交付高于游标的号、交付即把游标推到它,
// 同一个号不会交付两次。
//
// 页里的每一条(包括映射不出来、只占一格的那些)严格按页序处理:游标按页规则会越过
// 跳过的号,先处理靠后的一条会把排在它前面的帧当成重复丢掉。
func (r *Runtime) pullUntilCaughtUp(ctx context.Context, sid int64, ss *sessionSync) (int, error) {
	replayed := 0
	for {
		before := ss.cursorNow()

		// 发 RPC 时绝不持 ss.mu,见 sessionSync 的纪律注释。
		response, err := wirecall.SessionPull(ctx, r.conn(), &agentrewire.SessionPullRequest{ConversationId: r.conversationID(sid), Cursor: before, PeerFingerprint: string(r.originFor(sid))})
		if err != nil {
			return replayed, fromProtobufError(err)
		}
		r.dropCursorBelowOldest(ctx, sid, ss, response.GetOldestSeq())
		for _, item := range response.GetNotifications() {
			protowire.SetNotificationSeq(item.GetPayload(), item.GetSeq())
			method, params, conversionErr := protowire.ProtoNotificationToWire(item.GetPayload())
			if conversionErr != nil {
				logger.Ctx(ctx).Warn("remote.Runtime: replay skipped unknown Protobuf notification",
					zap.Int64("seq", item.GetSeq()), zap.Error(conversionErr))
				r.skipSeq(sid, ss, item.GetSeq())
				continue
			}
			delivered, err := r.replay(ctx, sid, ss, wire.DurableNotification{Seq: item.GetSeq(), Method: method, Params: params})
			if err != nil {
				return replayed, err
			}
			if delivered && !isUsageFrame(params) {
				replayed++
			}
		}
		// 空页、daemon 说没有更多、或游标根本没前进(daemon 一直交同一页)都停。最后一条
		// 同时是防死循环的闸:每一圈都必须把游标推前。
		if len(response.GetNotifications()) == 0 || !response.GetHasMore() || ss.cursorNow() <= before {
			return replayed, nil
		}
	}
}

// replay 把补齐页里的一条喂回与实时同一套 handler(经 dispatchPulled),重复的照样被丢;
// 与实时帧不同的只有页规则 —— 页里跳过的号不触发补洞,见 dispatchPulled。
//
// 补齐页里的 payload **不含 seq**(seq 是另记的一格),直接喂进去每一帧都解出
// seq=0,闸门会当成「对端没盖 seq」放行却不推进游标 —— 补齐看似成功,游标
// 却原地不动,下一条实时帧立刻判成跳号,把刚补的这段再重放一遍(重复投递)。
// 所以必须按 method 解成对应的帧、盖上 seq、再重新序列化。
func (r *Runtime) replay(ctx context.Context, sid int64, ss *sessionSync, n wire.DurableNotification) (bool, error) {
	h, ok := notifyHandlers[n.Method]
	if !ok {
		// 未知 method:新版 daemon 加了第六类通知而本客户端还不认识。跳过而不是
		// 整段补齐失败 —— 停在这里会让后面所有已知通知也丢掉。
		logger.Ctx(ctx).Warn("remote.Runtime: replay skipped unknown notification method",
			zap.String("method", n.Method), zap.Int64("seq", n.Seq))
		r.skipSeq(sid, ss, n.Seq)
		return false, nil
	}
	if !stampSeq(n.Params, n.Seq) {
		return false, fmt.Errorf("no frame mapping for %s", n.Method)
	}
	if _, err := r.dispatchPulled(ctx, n.Method, h, n.Params); err != nil {
		return false, err
	}
	return true, nil
}

// skipSeq 让拉取页里一条交付不出去的通知照样占掉它那一格游标,规则与 dispatchPulled
// 一致(高于游标就推进到它,连同页里跳过的号)。
//
// 不推进的后果不是「少一条」而是「一条也不剩」:游标停在它前面,补洞拉取原样把这条
// 认不得的通知再拉回来 —— 会话就此卡在同一页上,连终态帧都收不到。
func (r *Runtime) skipSeq(sid int64, ss *sessionSync, seq int64) {
	ss.mu.Lock()
	if seq <= ss.cursor {
		ss.mu.Unlock()
		return
	}
	ss.cursor = seq
	r.recordCursor(sid, seq)
	ss.mu.Unlock()
	if r.cursorFlush <= 0 { // 同步落库模式(测试用)
		r.flushCursors()
	}
}

// adoptDispatchedUserMessageSeq 把游标推进到宿主为**本端刚派发的那条用户消息**分配的
// 持久帧号。那条内容是本端自己写下的,补齐不必也不该再交回来 —— 游标的含义从此是
// 「我已经持有的内容」,而不是「宿主发过什么」(spec 2026-09-07 决策 1)。
//
// 一条用户消息可能占不止一帧(带附件),所以宿主回的是一个闭区间 [minSeq, maxSeq]:
// 区间里的每一帧都是本端自己写下的那条消息。
//
// 闸门与实时帧的连续闸同一条,只是比的是**最低号**:minSeq 必须不高于「游标 + 1」——
// 也就是它与游标之间不许有洞。一个落后的消费方(重连后补齐还没跑完就发了新一轮)
// 若无条件跳过去,中间那几帧就被永久跳过,那是硬不变量 1 的「漏」,比「重」更糟。
// 闸门成立时落点是 maxSeq:区间内的帧本端全都持有,游标该盖住整段
// (spec 2026-09-07-host-transcript-user-input 决策 4)。
//
// 两个号任一为 0 都不推进:宿主拒绝了该轮、在落库前失败,或对端是只认最高号那一格的
// 旧构建 —— 判不出有没有洞就不动游标,行为退回决策 4 之前。
//
// 「内存游标已经涵盖这个号」是**常态**,不是意外:宿主是在应答**之前**把用户那一帧
// 作为通知推上来的(agentred 的 beginTranscript 先 publish 再 return ack),而本端的
// 读循环同步分发通知、随后才交付应答 —— 到这里时游标通常已经被那一帧推到 seq 了。
// 此刻没有游标可推进,但**落库照样要做**:热路径那次推进只记进了防抖批次,而本轮
// 要治的场景就是「派发完立刻被杀」。落的是通知路径在 ss.mu 之下记下的那个值,这里
// 不另造号,也不会把一个本端并不持有的位置写进库。
func (r *Runtime) adoptDispatchedUserMessageSeq(ctx context.Context, sid, minSeq, maxSeq int64) {
	if minSeq <= 0 || maxSeq < minSeq || r.cursor() == nil {
		return
	}
	ss := r.syncFor(ctx, sid)
	ss.mu.Lock()
	if minSeq > ss.cursor+1 {
		cursor := ss.cursor
		ss.mu.Unlock()
		logger.Ctx(ctx).Debug("remote.Runtime.adoptDispatchedUserMessageSeq: a hole sits before it; cursor left alone",
			zap.Int64("sessionId", sid), zap.Int64("cursor", cursor),
			zap.Int64("userMessageMinSeq", minSeq), zap.Int64("userMessageSeq", maxSeq))
		return
	}
	// maxSeq 不高于游标是**常态**而非意外(见上面「内存游标已经涵盖」那一段):此刻
	// 没有游标可推进,但落库照样要做。
	if maxSeq > ss.cursor {
		ss.cursor = maxSeq
		r.recordCursor(sid, maxSeq)
	}
	ss.mu.Unlock()
	// 这一格**当场落库**,不进防抖批次:本轮要治的场景就是「派发完立刻被杀」,进程活不到
	// 防抖窗口到期,库里那份于是仍停在派发之前 —— 重连补齐照旧把这条自己写下的用户消息
	// 交回来,决策 1 等于没落地。代价是一轮一次事务(通知热路径那边照旧攒批)。
	r.flushCursors()
}

// frameRoute 读出一条通知帧的路由信息:会话、序号,以及它属于哪一级(预览 / 持久)。
// 四类帧都带会话与序号,但它们是各自独立的结构体、没有公共接口 —— 按 ISP 在消费方
// 做一次类型分派,wire 那边不必为此多长出一组访问器。
//
// 只有事件帧分级。终态与开轮那三类帧不分级也不带编号:它们是轮次的生命周期信号,
// 不是转录的一部分(补齐重放的是块投影出的持久事件帧),所以照旧走 seq == 0 那条
// 「没有序号,直接消费」的路。
func frameRoute(frame any) (struct {
	ConversationID string
	Seq            int64
	Preview        bool
}, bool) {
	type route = struct {
		ConversationID string
		Seq            int64
		Preview        bool
	}
	switch f := frame.(type) {
	case *wire.EventFrame:
		return route{f.ConversationID, f.Seq, f.Preview}, true
	case *wire.RunResultDoneFrame:
		return route{ConversationID: f.ConversationID, Seq: f.Seq}, true
	case *wire.AutonomousTurnStartedFrame:
		return route{ConversationID: f.ConversationID, Seq: f.Seq}, true
	case *wire.TurnStartedFrame:
		return route{ConversationID: f.ConversationID, Seq: f.Seq}, true
	}
	return route{}, false
}

// stampSeq 把补齐页里那一条自己的 seq 盖到帧上。
//
// 补齐页里的 params **不含 seq**(编号另记),所以补齐重放必须先盖再喂,
// 否则每一帧都解出 seq=0,被「不大于游标就丢弃」的规则整段吞掉(R6)。
//
// 从前这一步要 json.Unmarshal 出帧、盖上、再 json.Marshal 回去;帧现在就是帧,
// 盖一下即可。
func stampSeq(frame any, seq int64) bool {
	f, ok := frame.(interface{ SetSeq(int64) })
	if !ok {
		return false
	}
	f.SetSeq(seq)
	return true
}

// ── 重连状态机 ──────────────────────────────────────────────────────────────

// watchClose 是连接生命周期的主循环:一条连接死了就退避重连、补齐、接着监听新连接。
// 只有「不具备重连能力」或「重连彻底失败」才走 failAllSessions —— 今天的那条老路。
func (r *Runtime) watchClose(closed <-chan struct{}) {
	defer r.retire()
	for {
		select {
		case <-closed:
		case <-r.stopped:
			return
		}
		select {
		case <-r.stopped:
			return
		default:
		}
		if !r.canReconnect() || !r.hasLiveRun() {
			r.failAllSessions()
			return
		}
		r.setCatchingUp(true)
		r.enterReconnecting()
		next, ok := r.reconnectAndCatchUp()
		if !ok {
			r.failAllSessions()
			// 可能只是补齐一直没成,连接本身还通着:之后开的轮次还会用它,得继续看着它断没断。
			next = stillOpen(r.conn())
		}
		r.setCatchingUp(false)
		if next == nil {
			return
		}
		closed = next
	}
}

// stillOpen 交回 conn 的断线信号;已经断了、或它没有这个信号时交回 nil。
func stillOpen(conn client.ProtobufConnection) <-chan struct{} {
	closed := conn.Closed()
	select {
	case <-closed:
		return nil
	default:
		return closed
	}
}

// canReconnect 有没有重连的资格:装了重连端口就有。
func (r *Runtime) canReconnect() bool { return r.reconnect != nil }

// hasLiveRun 有没有在飞的一轮 —— per-Run 的那一轮,或某条会话上正在流的自主续轮。
// 没有就不值得重连:连接池在 refcount 归零后会主动 idle 回收连接,那时重连只会再借
// 一条谁也不会归还的连接,把套接字永久钉住。
//
// 自主续轮必须算进来:r.sessions 在 runResultDone 时就清空了,而 CLI 发起的自主轮
// (后台任务续轮)整段都发生在那之后 —— 只看 r.sessions 会让这类断连直接走
// failAllSessions → closeAllAutoSessions,在流中途 close(cur.events) 且 StopErr
// 仍是 nil,chat_svc 于是把一条**被截断的**助手消息当作正常完成的轮次持久化。
// 这也正是 liveSessionIDs 为 enterReconnecting / catchUpAll 并上 autoSessions 的理由。
//
// 但看的必须是「有没有在飞的那一轮」(a.cur)而不是「有没有条目」:autoSessions 的
// 条目在订阅(AutonomousTurns)时创建、直到 conn close 才删,按条目设闸会让运行时在
// 空闲之后永远重连下去。
//
// 快照后再取 a.mu:持 r.mu 期间去拿 a.mu,会与「持 a.mu 投递事件」的通知路径叠成
// 一条不必要的等待链(autoturn.go 的既有纪律是先在 r.mu 下快照,再逐个上 a.mu)。
//
// 主对话之外还有工作在跑也算:它的变化与跑完后的自主续轮都要靠这条连接送来。还有排队中或未发送的
// 消息同理:别处随时可能处理掉它们。
func (r *Runtime) hasLiveRun() bool {
	if len(r.sessionsWithBackgroundWork()) > 0 || len(r.sessionsWithQueuedMessages()) > 0 {
		return true
	}
	r.mu.RLock()
	// tracked 是 App 启动时按 exec_device_id 找回来、正在补齐的那些会话:它们在本
	// 进程里没有轮次,却恰恰是本轮要接住的对象 —— 不算进来,重启后断一次线就再也
	// 接不回去了(watchClose 会走 failAllSessions 并退出循环)。
	if len(r.sessions) > 0 || len(r.tracked) > 0 {
		r.mu.RUnlock()
		return true
	}
	autos := make([]*autoSession, 0, len(r.autoSessions))
	for _, a := range r.autoSessions {
		autos = append(autos, a)
	}
	r.mu.RUnlock()
	for _, a := range autos {
		a.mu.Lock()
		live := a.cur != nil
		a.mu.Unlock()
		if live {
			return true
		}
	}
	return false
}

// reconnectAndCatchUp 按退避表重连并补齐。成功返回新连接的 Closed() 通道。
func (r *Runtime) reconnectAndCatchUp() (<-chan struct{}, bool) {
	ctx := context.Background()
	for attempt, delay := range r.backoff {
		select {
		case <-time.After(delay):
		case <-r.wake:
		case <-r.stopped:
			return nil, false
		}
		cli, fp, err := r.reconnect.Reconnect(ctx)
		if errors.Is(err, ErrReconnectAbandoned) {
			logger.Default().Warn("remote.Runtime: reconnect abandoned by port",
				zap.Int("attempt", attempt+1), zap.Int64s("sessionIds", r.liveSessionIDs()), zap.Error(err))
			return nil, false
		}
		if err != nil || cli == nil {
			logger.Default().Warn("remote.Runtime: reconnect attempt failed",
				zap.Int("attempt", attempt+1), zap.Int64s("sessionIds", r.liveSessionIDs()), zap.Error(err))
			continue
		}
		r.adoptConn(cli, fp)
		if err := r.catchUpAll(ctx); err != nil {
			logger.Default().Warn("remote.Runtime: catch-up failed, retrying",
				zap.Int("attempt", attempt+1), zap.String("daemonFingerprint", string(fp)),
				zap.Int64s("sessionIds", r.liveSessionIDs()), zap.Error(err))
			continue
		}
		closed := cli.Closed()
		if closed == nil {
			closed = make(chan struct{})
		}
		return closed, true
	}
	logger.Default().Warn("remote.Runtime: reconnect attempts exhausted",
		zap.Int("attempts", len(r.backoff)), zap.Int64s("sessionIds", r.liveSessionIDs()))
	return nil, false
}

// adoptConn 换上新连接:五类通知 + MCP 隧道的 handler 要在新连接上原样再挂一遍
// (新连接自带一张空的 handler 表)。补齐没成而连接还通着时,重试拿到的还是同一条:
// 它上面已经挂好了,再挂一遍 protorpc 会 panic。
func (r *Runtime) adoptConn(cli client.ProtobufConnection, fp devicefp.Carrier) {
	r.connMu.Lock()
	same := r.client.Conn() == cli.Conn()
	r.client = cli
	if fp != "" {
		r.daemonFP = fp
	}
	// 连接代 +1:开轮位置的那份已知(sessionSync.floorSeq)只在探到它的那条连接上作数
	// —— 断连期间 daemon 可能又落了几行,旧值会偏小(见 turnStartFloor)。
	r.connGen++
	r.connMu.Unlock()
	r.dropQueuesOfOtherRuns()
	if !same {
		r.registerHandlers(cli)
	}
	r.connMu.Lock()
	defer r.connMu.Unlock()
	r.connStateChangedLocked()
}

// AwaitConnection 等这个 Runtime 用上 conn 这条连接,并让正等着退避表的重连立刻去试。调用方手上已经有
// 通往同一台设备的新连接:它若另造一个 Runtime,这一个随后重连上来,两个就会在同一条连接上登记同一批
// handler。Runtime 确定不再重连时返回 ErrDaemonDisconnected,这时才可以另造。
func (r *Runtime) AwaitConnection(ctx context.Context, conn client.ProtobufConnection) error {
	return r.awaitConnState(ctx, func(current client.ProtobufConnection, _ bool) bool {
		if current.Conn() == conn.Conn() {
			return true
		}
		select {
		case r.wake <- struct{}{}:
		default:
		}
		return false
	})
}

// AwaitCaughtUp 等断线重连后自己那趟补齐做完(没断线就立刻返回)。别的补齐要在它之后:它会把接不回去的
// 会话收场,同时进行的话,放出来的内容会落进一条刚被它关掉、没人在收的流。不再重连时返回
// ErrDaemonDisconnected。
func (r *Runtime) AwaitCaughtUp(ctx context.Context) error {
	return r.awaitConnState(ctx, func(_ client.ProtobufConnection, catchingUp bool) bool {
		return !catchingUp && r.Connected()
	})
}

// awaitConnState 等到 reached 对此刻的连接与补齐状态说是。先问它、再看是否已经收场:收场之前可能刚好够到。
func (r *Runtime) awaitConnState(
	ctx context.Context, reached func(current client.ProtobufConnection, catchingUp bool) bool,
) error {
	for {
		retired := r.isRetired()
		r.connMu.Lock()
		current, catchingUp, changed := r.client, r.catchingUp, r.connChanged
		r.connMu.Unlock()
		if reached(current, catchingUp) {
			return nil
		}
		if retired {
			return ErrDaemonDisconnected
		}
		select {
		case <-changed:
		case <-r.retired:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (r *Runtime) setCatchingUp(v bool) {
	r.connMu.Lock()
	defer r.connMu.Unlock()
	r.catchingUp = v
	r.connStateChangedLocked()
}

// connStateChangedLocked 叫醒 awaitConnState 的等待方。调用方持 connMu。
func (r *Runtime) connStateChangedLocked() {
	close(r.connChanged)
	r.connChanged = make(chan struct{})
}

// retire 宣布不再重连。此后的订阅当场得到一条已经关掉的流(见 getOrCreateAutoSession)。
func (r *Runtime) retire() {
	r.mu.Lock()
	r.ended = true
	r.mu.Unlock()
	r.closeAllAutoSessions(ErrDaemonDisconnected)
	close(r.retired)
}

func (r *Runtime) isRetired() bool {
	select {
	case <-r.retired:
		return true
	default:
		return false
	}
}

// catchUpAll 对每条本地还认得的会话跑一遍补齐三步:在飞的一轮、自主续轮镜像,以及
// App 启动时按 exec_device_id 找回来、本进程内并没有轮次在跑的那些(见 catchup.go)。
func (r *Runtime) catchUpAll(ctx context.Context) error {
	return r.catchUpEach(ctx, r.catchUpSessionIDs())
}

// catchUpEach 逐条补齐:单条会话接不回去只收尾它,别的错误整体放弃这一次补齐。
func (r *Runtime) catchUpEach(ctx context.Context, sids []int64) error {
	for _, sid := range sids {
		err := r.catchUpSession(ctx, sid)
		switch {
		case err == nil:
		case errors.Is(err, errSessionUnrecoverable):
			// 只这一条接不回去:按今天的语义收尾它,别的会话照常补齐。
			logger.Ctx(ctx).Warn("remote.Runtime: session cannot be resumed, ending it",
				zap.Int64("sessionId", sid))
			r.failSession(sid)
		default:
			return err
		}
	}
	return nil
}

// catchUpSession 是补齐三步。顺序是硬的:
//  0. 钉游标 —— 校验实例标识并读回游标,**必须在 attach 之前**(见 pinCursorFor:
//     接管一受理,daemon 就把实时帧推到这条连接上并并发推进游标,越界守卫要比对的
//     是接管那一刻的值)。这一步只读桌面库、不发 RPC,期间 daemon 落下的通知照常
//     进日志,随后的 pull 一条不落地取回来;
//  1. attach —— 认领实时推送流 **与** 控制面(少了它,补齐完仍收不到实时通知,
//     提交决策还会被 daemon 的幂等折叠吞掉,会话永久挂起);
//  2. 按游标翻页拉取并重放;
//  3. pendingWaiters —— 断连前就已阻塞、宣告事件早在游标之前的那些待决策,
//     只能靠这一步找回来。
func (r *Runtime) catchUpSession(ctx context.Context, sid int64) error {
	ss, pinned, err := r.pinCursorFor(ctx, sid)
	if err != nil {
		return err
	}
	highWater, err := r.attachSession(ctx, sid)
	if err != nil {
		return err
	}
	r.dropCursorAboveHighWater(ctx, sid, ss, pinned, highWater)
	replayed, err := r.pullUntilCaughtUp(ctx, sid, ss)
	if err != nil {
		return err
	}
	pend, err := r.PendingWaiters(ctx, sid)
	if err != nil {
		// 待决策查询失败不推翻已经补齐的转录:重放已经落定,卡片最差是少一张,
		// 用户仍可看到全部历史。
		logger.Ctx(ctx).Warn("remote.Runtime: pending waiters query failed",
			zap.Int64("sessionId", sid), zap.Error(err))
	}
	pending := len(pend.ToolPermissions) + len(pend.AskUserQuestions)
	logger.Ctx(ctx).Info("remote.Runtime: session caught up",
		zap.Int64("sessionId", sid), zap.Int("replayed", replayed),
		zap.Int("pendingDecisions", pending))
	r.setSessionConnState(sid, SessionConnState{
		State: ConnStateConnected, Replayed: replayed, PendingDecisions: pending,
	})
	return nil
}

// attachSession 显式接管:声明「这条会话此后由我消费」。可反复发起 —— 桌面端同时
// 握着 2-3 条同指纹连接(连接池 / 心跳 / 刷新探测),每条新连接都会把 runtime.*
// 重新注册进 daemon 的共享 registry 并带一张空的会话表,把上一次接管静默还原。
//
// 返回接管时 daemon 交回的高水位(该会话此刻的帧编号末尾),补齐据它校验
// 本地游标有没有越界(见 dropCursorAboveHighWater)。失败时返 0。
func (r *Runtime) attachSession(ctx context.Context, sid int64) (int64, error) {
	att, err := wirecall.SessionAttach(ctx, r.conn(), &agentrewire.SessionAttachRequest{ConversationId: r.conversationID(sid), PeerFingerprint: string(r.originFor(sid))})
	if err == nil {
		return att.GetLatestSeq(), nil
	}
	sentinel := wire.FromRPCError(err)
	if errors.Is(sentinel, agentruntime.ErrSessionNotFound) {
		r.clearMessageQueue(sid)
	}
	if errors.Is(sentinel, agentruntime.ErrSessionNotFound) || errors.Is(sentinel, agentruntime.ErrNoActiveTurn) {
		// daemon 侧已把它标成中断态(进程重启),或它根本不在这台 daemon 上。
		return 0, errSessionUnrecoverable
	}
	return 0, sentinel
}

// pinCursorFor 在**接管之前**把这条会话的游标钉住:校验实例标识、读回持久化游标、与
// 内存里的取较大者,交回钉住的那个值(越界守卫唯一该比对的东西)。
//
// 为什么非在接管之前不可:daemon 在 Attach 受理之后**立刻**把本连接认领为该会话的推送
// 目标(daemon.go:739),此后的实时帧由读循环消费并推进 ss.cursor —— 一条已经完全补齐、
// 仍在流式输出的会话(游标 == 高水位)重连时,认领后紧跟着的那一条就会把游标推过高水位。
// 越界守卫若比对这个被并发推进过的值,就把一次**正常的实时推进**判成日志回退:整本重放、
// 用户正在看的回答被再追加一遍、库里还落一个 0 让下次启动照做一遍。接管之前 daemon 还没
// 认领本连接,这条会话一条实时帧也进不来,钉在这里的值没人能并发推进它。
//
// 两种失败要分开:实例标识对不上是 R12 的**判定**(errSessionUnrecoverable,这条
// 会话就此收尾);读不出来只是这一次没读到(库正忙、事务冲突),交出普通错误让整轮
// 补齐按退避表重来 —— 把它也算作失效,等于一次 sqlite busy 就杀掉一条远端还在跑的
// 会话,正是 R4 要消灭的行为。
//
// 内存游标与库里的取较大者:库里的那份是防抖落库的,进程内已经消费到更远是常事,
// 用旧值会把已经交付过的通知再重放一遍 —— 那是重复,同样破坏硬不变量。
func (r *Runtime) pinCursorFor(ctx context.Context, sid int64) (*sessionSync, int64, error) {
	r.stateMu.Lock()
	ss, ok := r.sessionState[sid]
	if !ok {
		ss = &sessionSync{}
		r.sessionState[sid] = ss
	}
	r.stateMu.Unlock()

	port := r.cursor()
	if port == nil {
		ss.mu.Lock()
		ss.loaded = true
		pinned := ss.cursor
		ss.mu.Unlock()
		return ss, pinned, nil
	}
	seq, valid, err := port.LoadCursor(ctx, sid, r.fingerprint())
	if err != nil {
		logger.Ctx(ctx).Warn("remote.Runtime: load session cursor failed on reconnect",
			zap.Int64("sessionId", sid), zap.Error(err))
		return nil, 0, fmt.Errorf("load session cursor: %w", err)
	}
	if !valid {
		// R12:实例标识对不上(daemon 重装 / 换机 / 数据目录被清)。记录的游标指向
		// 另一个 daemon 实例的帧编号,拿它去拉会静默跳过整段转录,只能按已中断处理。
		return nil, 0, errSessionUnrecoverable
	}
	ss.mu.Lock()
	ss.loaded = true
	if seq > ss.cursor {
		ss.cursor = seq
	}
	pinned := ss.cursor
	ss.mu.Unlock()
	return ss, pinned, nil
}

// dropCursorAboveHighWater 拿接管交回的高水位校验游标。游标只可能来自 daemon 发过的
// seq,正常永远不会越过高水位;一旦越过,说明那台 daemon 的帧编号退了 —— agentred.db
// 被恢复 / 截断而 state.json(连同 TOFU 指纹)还在,R12 的指纹校验因此照常放行。
//
// 比对的是 pinned —— pinCursorFor 在接管之前钉住的那个快照,**不是**此刻的 ss.cursor:
// 接管一受理,daemon 就开始把实时帧推到这条连接上,读循环对每条顺序帧都推进 ss.cursor,
// 拿它去比等于把「帧编号正常地长出了下一条」判成「帧编号退了」。
//
// 不管的后果不是丢几条:此后每一条实时帧都满足 seq <= 游标,在 dispatchNotification
// 的第一条规则里被静默丢弃,会话没有跳号、没有错误、Debug 以上没有任何日志地冻住。
// 所以把游标归零、从头补齐,并留一条 Warn 让人看得见。
//
// 库里那份也要一并作废,否则下一次进程启动会把越界的老值原样读回来,同一个冻结重演
// 一遍。记(在 ss.mu 之下)+ 立刻 flush:防抖表里可能正压着一条更大的推进,只作废内存
// 那份会让它随后落库,把刚作废掉的值又写回去(见 recordCursor / flushCursors)。
func (r *Runtime) dropCursorAboveHighWater(ctx context.Context, sid int64, ss *sessionSync, pinned, highWater int64) {
	if pinned <= highWater {
		return
	}
	ss.mu.Lock()
	ss.cursor = 0
	r.recordCursor(sid, 0)
	ss.mu.Unlock()
	logger.Ctx(ctx).Warn("remote.Runtime: cursor beyond daemon high-water, restarting catch-up from scratch",
		zap.Int64("sessionId", sid), zap.Int64("cursor", pinned), zap.Int64("latestSeq", highWater))
	r.flushCursors()
}

// dropCursorBelowOldest 把落在「已经不存在的那一段」里的游标抬到现存最老的一行之前。
//
// agentred 不回收转录(规格 2026-08-18 决策 8,2026-09-05 未改),但它的库可能被从外部
// 恢复或截断,老前缀因此仍可能消失。落后不止一格的客户端,它的游标正指向那段已经不存在的区间。
// 拉取页本身按页规则越过它(dispatchPulled),但页规则分不出「这段内容被截掉了」与「这些号
// 被原地改写留下了空洞」—— 前者丢的是真内容。
//
// 那截尾巴是真的没有了,拿不回来。所以在重放之前按 daemon 交回的下界复位,从现存最老的一行
// 接着补,并留一条 Warn 让「这段转录已经不在 daemon 那边了」在日志里看得见。
//
// 只在游标真的落在下界之下时动它:正常补齐里 oldest == 游标+1(甚至更小),一动就是把
// 已经交付过的通知再重放一遍。oldest 为 0 表示这次没读到下界,一律不动。
func (r *Runtime) dropCursorBelowOldest(ctx context.Context, sid int64, ss *sessionSync, oldest int64) {
	if oldest <= 0 {
		return
	}
	ss.mu.Lock()
	if ss.cursor >= oldest-1 {
		ss.mu.Unlock()
		return
	}
	stale := ss.cursor
	ss.cursor = oldest - 1
	r.recordCursor(sid, oldest-1)
	ss.mu.Unlock()
	logger.Ctx(ctx).Warn("remote.Runtime: cursor below daemon's oldest surviving seq, that range was reclaimed",
		zap.Int64("sessionId", sid), zap.Int64("cursor", stale), zap.Int64("oldestSeq", oldest))
	r.flushCursors()
}

// ── 会话收尾 ────────────────────────────────────────────────────────────────

// failAllSessions 是今天的那条老路:给每条在飞会话注入 ErrDaemonDisconnected、
// close events,并拆掉自主续轮镜像。只在「没有重连资格」或「重连彻底失败」时走。
func (r *Runtime) failAllSessions() {
	r.mu.Lock()
	told := r.sessionIDsLocked(false) // enterReconnecting 播过「重连中」的就是这些
	live := make([]*remoteSession, 0, len(r.sessions))
	liveSids := make([]int64, 0, len(r.sessions))
	for sid, sess := range r.sessions {
		live = append(live, sess)
		liveSids = append(liveSids, sid)
		delete(r.sessions, sid)
	}
	r.mu.Unlock()
	// 关键失败模式:daemon 进程崩 / 网络断 / 重连超上限,客户端单方面感知到通道死了,
	// 给在飞 session 注 ErrDaemonDisconnected 解锁前端「生成中」。同步落一条 Warn
	// 让运维事后能在日志里看到"哪几个 session 是被断连兜底关掉的"。
	if len(live) > 0 {
		// goroutine 无请求 ctx,按 observability.md 用 logger.Default()。
		logger.Default().Warn("remote.Runtime: giving up on daemon, injecting StopErr to live sessions",
			zap.Int("liveCount", len(live)),
			zap.Int64s("sessionIds", liveSids))
	} else {
		logger.Default().Debug("remote.Runtime: daemon disconnected, no live sessions")
	}
	for i, sess := range live {
		closeSessionWithErr(sess, ErrDaemonDisconnected)
		r.setSessionConnState(liveSids[i], SessionConnState{State: ConnStateLost})
	}
	// 自主续轮镜像也随之拆掉:close 每个 out → chat_svc 的 watcher 退出;
	// 在飞的那轮 events 也 close 并带上同一个终止理由,driveAutonomousTurn 才能把它
	// 落成终态而不是「正常跑完」。见 autoturn.go。
	r.closeAllAutoSessions(ErrDaemonDisconnected)
	for _, sid := range told {
		if !slices.Contains(liveSids, sid) {
			r.setSessionConnState(sid, SessionConnState{State: ConnStateLost})
		}
	}
	r.closeAllSessionHints()
	// 执行端的状态从此无从得知,不能一直显示「运行中」;它重新上线时由补齐再接回来。
	for _, sid := range r.sessionsWithBackgroundWork() {
		r.setBackgroundWork(sid, bgwork.Counts{})
	}
	r.flushCursors()
}

// failSession 只收尾一条会话(它接不回去了,但连接是好的)。
//
// 终止理由是 ErrRunInterrupted 而不是 ErrDaemonDisconnected:走到这里意味着 daemon
// 重启后把它标成了中断态(R10)、它不在这台 daemon 上、或实例标识对不上导致游标失效
// (R12 判「按已中断处理」)—— 连接明明是通的,说「连不上了」是错的。R15 要求这两种
// 情形由消息文案区分,而文案的唯一依据就是这里交出去的哨兵。
func (r *Runtime) failSession(sid int64) {
	r.mu.Lock()
	sess := r.sessions[sid]
	delete(r.sessions, sid)
	auto := r.autoSessions[sid]
	delete(r.autoSessions, sid)
	// 这条会话在这台 daemon 上到此为止:摘掉补齐登记,否则此后每次重连都会为一条
	// 已经收尾的会话再 attach 一次,而每次都注定失败。
	delete(r.tracked, sid)
	r.mu.Unlock()
	if sess != nil {
		closeSessionWithErr(sess, ErrRunInterrupted)
	}
	if auto != nil {
		closeAutoSession(auto, ErrRunInterrupted)
	}
	r.closeSessionHints(sid)
	r.setBackgroundWork(sid, bgwork.Counts{})
	r.setSessionConnState(sid, SessionConnState{State: ConnStateLost})
}

// closeSessionWithErr 收尾一条在飞会话:把终止理由写进 RunResult.StopErr 再 close
// events。cause 决定上层给出哪一句终态文案,已经有理由(终态帧到过)时不覆盖。
func closeSessionWithErr(sess *remoteSession, cause error) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	// generation ctx 与会话同生共死:即便这一轮已经收过尾,也要让还在飞的
	// 准备 / 启动 RPC 立刻返回,不留下没人接的远端 generation。
	if sess.cancel != nil {
		sess.cancel()
	}
	if sess.closed {
		return
	}
	sess.closed = true
	if sess.result != nil && sess.result.StopErr == nil {
		sess.result.StopErr = cause
	}
	sess.events.Close()
}

// ── 连接态 ──────────────────────────────────────────────────────────────────

// enterReconnecting 把所有还活着的会话翻成重连态并播给观察者。
func (r *Runtime) enterReconnecting() {
	sids := r.liveSessionIDs()
	logger.Default().Warn("remote.Runtime: daemon connection dropped, reconnecting",
		zap.Int64s("sessionIds", sids))
	r.flushCursors()
	for _, sid := range sids {
		r.setSessionConnState(sid, SessionConnState{State: ConnStateReconnecting})
	}
}

// setSessionConnState 播一次连接态变化。Runtime **不**自己留一份可查询的副本:
// 唯一的消费方 chat_svc 维护它自己的缓存,因为那份还要按「本进程里这条会话有没有在飞的
// turn」过滤(activeCancels),而 Runtime 这一侧看不到那个集合 —— 留第二份只会变成一个
// 谁都不该读、读了还会答错的真相源。
func (r *Runtime) setSessionConnState(sid int64, st SessionConnState) {
	if r.connObserver != nil {
		r.connObserver.OnSessionConnState(sid, st)
	}
}

// liveSessionIDs 本地还认得的会话:在飞的一轮 + 自主续轮镜像。
func (r *Runtime) liveSessionIDs() []int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sessionIDsLocked(false)
}

// catchUpSessionIDs 补齐要覆盖的会话:liveSessionIDs 再并上「本进程没有轮次在跑、
// 但 App 启动时按 exec_device_id 找回来」的那些(见 CatchUpSessions)。
//
// 两者必须分开:liveSessionIDs 还负责决定连接态播给谁,而只有真的有活信号要修饰的
// 会话才该收到重连态。补齐的范围比它宽 —— 一条会话在 daemon 上跑着、在本进程里
// 一轮都没起,正是本轮要修的那个场景。
func (r *Runtime) catchUpSessionIDs() []int64 {
	working := append(r.sessionsWithBackgroundWork(), r.sessionsWithQueuedMessages()...)
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := r.sessionIDsLocked(true)
	for _, sid := range working {
		if !slices.Contains(ids, sid) {
			ids = append(ids, sid)
		}
	}
	return ids
}

// sessionIDsLocked 调用方必须持 r.mu(读或写)。
func (r *Runtime) sessionIDsLocked(withTracked bool) []int64 {
	seen := make(map[int64]struct{}, len(r.sessions)+len(r.autoSessions)+len(r.tracked))
	out := make([]int64, 0, len(seen))
	add := func(sid int64) {
		if _, dup := seen[sid]; dup {
			return
		}
		seen[sid] = struct{}{}
		out = append(out, sid)
	}
	for sid := range r.sessions {
		add(sid)
	}
	for sid := range r.autoSessions {
		add(sid)
	}
	if withTracked {
		for sid := range r.tracked {
			add(sid)
		}
	}
	return out
}

// ── 开轮定位 ────────────────────────────────────────────────────────────────

// turnStartFloor 在开轮前读一眼这条会话此刻在 daemon 上的帧高水位,交给
// remoteSession.startSeq 当作**本轮**在 seq 时间线上的位置:凡是不比它新的通知,
// 都是上一轮(或更早)留下的。
//
// 为什么非问一次不可:一轮的开始是 runtime.run 这条 RPC,而它不在通知的 seq 时间线上
// —— RunAck 不带 seq,持久帧载荷里也没有轮次身份(seq 是另记的一格)。客户端因此没有
// 别的办法把「我刚起的这一轮」与「还没读到的那些旧持久帧」排出先后,而补齐回放的
// 区间里恰恰可能整段夹着上一轮的终态帧(见 handleRunResultDone)。
//
// 为什么用 runtime.session.list:规格明写它无副作用,而补齐族里另外两个入口都有作用
// —— attach 会改推送目标、pull 会推游标。
//
// 读不到就返 0(这一次没拨通):守卫退化成今天的行为,绝不会因为读不到就把
// 一轮吊死 —— 高水位只可能偏小,永远不会把本轮自己的终态帧挡在外面。没装重连端口时连
// 调用都不发:那些调用方没有重连,凭空给每一轮加一次 RPC 只是纯开销。
//
// 清单只点名这一条对话:daemon 要对返回的**每条**会话各读一遍转录求最新 seq
// (LatestSeqs),外加逐条的 PendingWaiters 探测,不点名时成本随这个对端(账号级时是
// 整台机器)的全部会话增长,而这里唯一消费的只是这条会话的 LatestSeq。
//
// 一条会话在**同一代连接**上只问一次,之后由游标接着跟(见 floorOnConn):即便点名了,
// 这仍是开轮热路径上的一次往返。
// 探过之后游标追得上高水位:本连接是该会话的推送属主,daemon 新增的每一行都推给它,
// 推不动的那一刻这条连接就死了 —— 而换代重连(adoptConn)会把这份已知作废、重新探。
func (r *Runtime) turnStartFloor(ctx context.Context, sid int64) int64 {
	if r.reconnect == nil {
		return 0
	}
	r.connMu.Lock()
	gen := r.connGen
	r.connMu.Unlock()
	// 只取状态、不惰性读库:这里要的是「本连接上探过没有」,而游标该由谁读、什么时候读
	// 自有它的路径(第一条通知 / 补齐前的 pinCursorFor)。
	ss := r.stateFor(sid)
	if floor, known := ss.floorOnConn(gen); known {
		return floor
	}
	cid := r.conversationID(sid)
	summaries, err := r.sessionSummaries(ctx, []string{cid})
	if err != nil {
		// 网络抖动之类:这一轮不设下限,下一轮再问。一次拨不通不该把持久化关掉。
		logger.Ctx(ctx).Debug("remote.Runtime: session list before turn inconclusive", zap.Error(err))
		return 0
	}
	// 清单里没有这条会话:它在这台 daemon 上还一条通知都没发过,高水位就是 0。
	return ss.rememberFloor(gen, summaries[cid].LatestSeq)
}

// sessionSummaries 是补齐三步的第一步:问一眼点名的这几条对话在这台 daemon 上的
// 生命周期状态、是否正在等输入、帧高水位到哪。规格明写它无副作用。
//
// 只问点名的那几条(SessionListRequest.conversation_ids):daemon 对返回的每条会话都要
// 读一遍转录、探一次待决策,而调用方从来只消费自己点名的那几格。对话身份全局唯一,
// daemon 在「只列调用方自己」与「账号级列全部对端」两支上收的是同一份条件,所以别的
// 对端发起的会话照样点得到、照样记下 origin。不认这一格的老宿主回的是超集,按身份
// 取格的调用方照样对。
//
// 空串(解不出身份的会话)不进名单;名单为空时一个请求都不发 —— 空名单在线上的意思是
// 「不收窄」,发出去就是整台机器的清单。对端拒收超过 SessionListMaxIDs 条的名单(报错
// 而不是截断),所以按上限分批,任何一批失败整体报错。
func (r *Runtime) sessionSummaries(ctx context.Context, conversationIDs []string) (map[string]wire.SessionSummary, error) {
	named := make([]string, 0, len(conversationIDs))
	seen := make(map[string]struct{}, len(conversationIDs))
	for _, cid := range conversationIDs {
		if cid == "" {
			continue
		}
		if _, dup := seen[cid]; dup {
			continue
		}
		seen[cid] = struct{}{}
		named = append(named, cid)
	}
	out := make(map[string]wire.SessionSummary, len(named))
	for start := 0; start < len(named); start += wire.SessionListMaxIDs {
		batch := named[start:min(start+wire.SessionListMaxIDs, len(named))]
		res, err := wirecall.SessionList(ctx, r.conn(), &agentrewire.SessionListRequest{ConversationIds: batch})
		if err != nil {
			return nil, wire.FromRPCError(err)
		}
		for _, value := range res.GetSessions() {
			s := summaryFromProto(value)
			if s.ConversationID == "" {
				// 没有身份的行没法索引,也没法为它发 attach / pull。跳过它而不是让它顶掉
				// 表里的零值格。
				continue
			}
			// 这张表按 conversation_id 索引。账号级清单(R12)里两个对端各有一条**同号**
			// 会话曾经是常态,靠"自己那条胜出"的特判躲开并轨;对话身份全局唯一之后,那类
			// 并轨由构造消失 —— 不是被更好地防住了,是没有了。
			out[s.ConversationID] = s
			r.rememberOrigin(s.ConversationID, s.PeerFingerprint)
		}
	}
	return out, nil
}

// summaryFromProto 保留成一层薄转发,字段映射本身住在 protowire 里。摘要的编解码此前
// 被手抄了四份,而 proto3 分辨不了「没发这一格」与「发了零值」—— 漏解一格在整条补齐
// 链路上是静默的,只有用户的清单会露面。真相源因此只留一处,见
// protowire/session_summary.go。
func summaryFromProto(value *agentrewire.SessionSummary) wire.SessionSummary {
	return protowire.SessionSummaryFromProto(value)
}

// rememberOrigin 记下清单里学到的会话发起对端(R12 桌面侧)。下游的 attach / pull /
// pendingWaiters / 控制请求都要按它把 PeerFingerprint 原样带过去,daemon 据此解析到
// 发起对端;记到空值 = 未登录 daemon / 自己对端,请求省略该字段(daemon 把缺省读成调用方自己)。
func (r *Runtime) rememberOrigin(conversationID string, fp devicefp.Initiator) {
	if conversationID == "" {
		return
	}
	r.originMu.Lock()
	r.origins[conversationID] = fp
	r.originMu.Unlock()
}

// originFor 交出这条会话学到的发起对端;没学过(本地 Run 起的会话、清单还没含它)返
// 空串,调用方据此省略 PeerFingerprint —— 空 origin 在 daemon 侧解析为调用方自己对端,
// 正好是自己发的会话。
func (r *Runtime) originFor(sid int64) devicefp.Initiator {
	return r.originForConversation(r.conversationID(sid))
}

// originForConversation 同上,但直接按对话身份问。
func (r *Runtime) originForConversation(conversationID string) devicefp.Initiator {
	r.originMu.Lock()
	defer r.originMu.Unlock()
	return r.origins[conversationID]
}

// ── 游标落库(防抖)─────────────────────────────────────────────────────────

// recordCursor 记下待落库的游标。SaveCursor 一次一个事务且 bump updatetime,而这里是
// 每条通知都会走的热路径 —— 只记不写,真正落库交给 flushCursors 按 cursorFlush 合并。
//
// 纪律:**调用方必须持 ss.mu**。待落库值与内存游标必须在同一把锁下更新,否则「顺序帧
// 推进」与「守卫作废」各自记各自的,谁后落库由调度说了算 —— 库里那份就会与内存对不上
// (作废归零之后又被一条更早的推进覆盖回去,下次启动照着它把整段转录再重放一遍)。
//
// 也因此这里覆盖而不是取较大者:两条作废路径本来就是要把一个更小的值写下去,取较大者
// 会让它永远写不进库;定序由 ss.mu 给出 —— 最后记下的那个,就是最后写进内存游标的那个。
func (r *Runtime) recordCursor(sid, seq int64) {
	if r.cursor() == nil {
		return
	}
	r.cursorMu.Lock()
	if r.cursorDirty == nil {
		r.cursorDirty = map[int64]int64{}
	}
	r.cursorDirty[sid] = seq
	if r.cursorFlush > 0 && r.cursorTimer == nil {
		r.cursorTimer = time.AfterFunc(r.cursorFlush, r.flushCursors)
	}
	r.cursorMu.Unlock()
}

// flushCursors 把攒下的游标一次性落库。断连、放弃、Close、游标作废时都会主动调一次。
//
// 取走脏表与真正落库合在 cursorFlushMu 之下:两次并发 flush 各自取走一份快照后,落库
// 先后由调度决定,后写的那次可能拿的是更早取走的那份 —— 库里于是停在一个已经被覆盖掉
// 的值上。串起来之后「最后一次落库写的就是最后记下的那个值」才成立。
//
// 写库在 cursorMu 之外:它是一次事务,压在攒批锁里会把持 ss.mu 的通知热路径按在库上。
func (r *Runtime) flushCursors() {
	r.cursorFlushMu.Lock()
	defer r.cursorFlushMu.Unlock()
	r.cursorMu.Lock()
	if r.cursorTimer != nil {
		r.cursorTimer.Stop()
		r.cursorTimer = nil
	}
	dirty := r.cursorDirty
	r.cursorDirty = nil
	r.cursorMu.Unlock()
	for sid, seq := range dirty {
		r.saveCursor(sid, seq)
	}
}

func (r *Runtime) saveCursor(sid, seq int64) {
	port := r.cursor()
	if port == nil {
		return
	}
	ctx := context.Background()
	if err := port.SaveCursor(ctx, sid, r.fingerprint(), seq); err != nil {
		logger.Default().Warn("remote.Runtime: save session cursor failed",
			zap.Int64("sessionId", sid), zap.Int64("seq", seq), zap.Error(err))
	}
}

// cursor 取生效的游标端口:构造时注入的优先,否则取进程级注册的那个。
func (r *Runtime) cursor() agentruntime.SessionCursorPort {
	if r.cursorPort != nil {
		return r.cursorPort
	}
	return agentruntime.SessionCursor()
}

// fingerprint 当前连上的 daemon 实例标识。
func (r *Runtime) fingerprint() devicefp.Carrier {
	r.connMu.Lock()
	defer r.connMu.Unlock()
	return r.daemonFP
}

// conn 当前这条连接。重连会换掉它,所以每次用都要重新取,不能捕获。
func (r *Runtime) conn() client.ProtobufConnection {
	r.connMu.Lock()
	defer r.connMu.Unlock()
	return r.client
}

// Connected 报告此刻手上的连接是不是还通;正在重连与放弃了重连都不算。
func (r *Runtime) Connected() bool {
	select {
	case <-r.conn().Conn().Done():
		return false
	default:
		return true
	}
}
