package agentruntime

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// DeliveryMode 是用户给「AI 还在跑时发的一条消息」选的送达方式。
type DeliveryMode string

const (
	// DeliverInsert 插入当前轮：等当前步骤结束就给模型看。
	DeliverInsert DeliveryMode = "insert"
	// DeliverAfterTurn 完成后发送：这一轮结束后按先后作为下一轮发出。
	DeliverAfterTurn DeliveryMode = "after_turn"
	// DeliverNow 立即：不等当前步骤。会不会中止正在跑的命令见 DeliveryProfile.NowKeepsCommands。
	DeliverNow DeliveryMode = "now"
)

// SteerState 是一条还没送达的消息此刻的状态。
type SteerState string

const (
	// SteerWaitingStep 等当前步骤结束（「立即」的等当前步骤让出来）。
	SteerWaitingStep SteerState = "waiting_step"
	// SteerAfterTurn 等这一轮结束。
	SteerAfterTurn SteerState = "after_turn"
	// SteerSent 已交给引擎、还没有回执说 AI 读到了。
	SteerSent SteerState = "sent"
)

// SteerNote 注明一条写进转录的消息是在什么情况下写进去的，空 = 引擎确认读取。
type SteerNote string

const (
	// SteerNoteUnconfirmed 引擎不给回执，轮次正常结束时按已送达写入。
	SteerNoteUnconfirmed SteerNote = "unconfirmed"
	// SteerNoteSentBeforeStop 停止（或出错）之前已送出、撤不回来，AI 之后可能会看到。
	SteerNoteSentBeforeStop SteerNote = "sent_before_stop"
)

// SteerRequest 是交给 Steerer 的一条消息。
type SteerRequest struct {
	// QueuedID 由宿主生成，撤回、改送达方式与送达回执都按它认。
	QueuedID string
	Text     string
	// Blocks 与 RunRequest.UserBlocks 同义：非空时是这条消息的完整内容（含文字），
	// Text 只作文本索引。纯文字消息留空。
	Blocks []blocks.ContentBlock
	// Mode 空 = 引擎的默认方式，见 DeliveryProfile.Default。
	Mode           DeliveryMode
	SurfaceReplies []SurfaceReply
	// SourcePeer / SourceName / Origin 是真正提交它的一方：另一台设备，应用、插件或 agrctl。都空 =
	// 宿主这台设备自己的界面。只有把消息转交给另一个执行端的 runtime 看它们。
	SourcePeer devicefp.Initiator
	SourceName string
	Origin     *TurnOrigin
}

// Consumed 把这条消息写成送达后的样子。
func (r SteerRequest) Consumed() ConsumedSteer {
	return ConsumedSteer{QueuedID: r.QueuedID, Text: r.Text, Blocks: r.Blocks, SurfaceReplies: r.SurfaceReplies}
}

// SteerReceipt 是引擎收下一条消息（或改了它的送达方式）之后的说法。
type SteerReceipt struct {
	// Mode 是实际采用的方式，可能与请求的不同（见 DeliveryProfile.Resolve；/compact 总要
	// 自己占一轮，请求什么都是 DeliverAfterTurn）。
	Mode  DeliveryMode
	State SteerState
	// Cancellable 报告这一条此刻撤不撤得回来。
	Cancellable bool
	// CanSendNow 报告这一条此刻能不能改成 DeliverNow。
	CanSendNow bool
}

// DeliveryProfile 是一条会话上能用哪些送达方式、各自到什么程度。
type DeliveryProfile struct {
	// Modes 是这条会话支持的送达方式；空 = 运行中发不了消息。
	Modes []DeliveryMode `json:"modes,omitempty"`
	// NowKeepsCommands：DeliverNow 不会中止正在跑的命令。
	NowKeepsCommands bool `json:"nowKeepsCommands,omitempty"`
	// WithdrawInserted：插进当前轮、还没被读到的消息撤得回来。
	WithdrawInserted bool `json:"withdrawInserted,omitempty"`
	// Receipts：插进当前轮的消息，引擎会报告 AI 读到了哪一条。
	Receipts bool `json:"receipts,omitempty"`
	// ImagesMidTurn：图片可以插进当前轮。
	ImagesMidTurn bool `json:"imagesMidTurn,omitempty"`
}

// Supports 报告是否支持一种送达方式。
func (p DeliveryProfile) Supports(mode DeliveryMode) bool { return slices.Contains(p.Modes, mode) }

// Default 是没点名送达方式时用的那一种：能插入就插入，否则等这一轮完成；都不支持时为空。
func (p DeliveryProfile) Default() DeliveryMode {
	for _, mode := range []DeliveryMode{DeliverInsert, DeliverAfterTurn} {
		if p.Supports(mode) {
			return mode
		}
	}
	return ""
}

// Resolve 定下一条消息实际采用的送达方式。点名了不支持的方式就拒绝；当前轮收不了图片时，
// 带图片的插入改成完成后发送，那也不行时拒绝，绝不丢掉图片只送文字。
//
// 带图片的 DeliverNow 不在这里改：停止并重发另开一轮，图片总送得到；不中止命令的引擎自己
// 决定要不要为图片换成停止并重发。
func (p DeliveryProfile) Resolve(req SteerRequest) (DeliveryMode, error) {
	mode := req.Mode
	if mode == "" {
		mode = p.Default()
	}
	if mode == DeliverInsert && !p.ImagesMidTurn && hasImage(req.Blocks) {
		mode = DeliverAfterTurn
	}
	if !p.Supports(mode) {
		return "", ErrUnsupported
	}
	return mode, nil
}

func hasImage(bs []blocks.ContentBlock) bool {
	return slices.ContainsFunc(bs, func(b blocks.ContentBlock) bool {
		switch b.(type) {
		case blocks.ImageBlock, *blocks.ImageBlock:
			return true
		}
		return false
	})
}

// Steerer 由运行中收得下消息的 runtime 实现。没有在跑的一轮时返回 ErrNoActiveTurn，
// 调用方照常发起一轮；送达方式不支持时返回 ErrUnsupported。返回错误 = 没有收下，之后不会
// 再送达。
//
// 同一条会话上宿主按到达的先后逐条调（turnhandover.Table.InOrder），前一次返回了才有下一次：
// 实现不用替同时等着的几条排先后。
//
// 压缩命令（IsCompactCommand）只有自己占一轮才会执行：实现不得把它、也不得把排在它后面的
// 插进当前这一轮，它们经 SteerDrainer 交回；后端此刻收不了的（codex / pi 压缩期间）同理。
type Steerer interface {
	Steer(ctx context.Context, sessionID int64, req SteerRequest) (SteerReceipt, error)
}

// SteerModeChanger 由能给一条还没送达的消息改送达方式的 runtime 实现。已经读走、撤回或
// 不认识的编号返回 ErrSteerNotFound；这一条此刻改不成那种方式时返回 ErrUnsupported。
// 出错时这一条保持原样。
type SteerModeChanger interface {
	ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode DeliveryMode) (SteerReceipt, error)
}

// DeliveryProfiler 报告一条会话的 DeliveryProfile。同一个后端在不同会话上可以不同
// （claudecode 看那条会话的 CLI 版本）；不认识的会话按这个后端通常的情况答。
type DeliveryProfiler interface {
	DeliveryProfile(sessionID int64) DeliveryProfile
}

// DeliveryProfileOf 替任意 runner 回答：不实现 DeliveryProfiler 就是运行中发不了。
func DeliveryProfileOf(rt any, sessionID int64) DeliveryProfile {
	if p, ok := rt.(DeliveryProfiler); ok {
		return p.DeliveryProfile(sessionID)
	}
	return DeliveryProfile{}
}

// TurnPreempt 记着一轮有没有被「停止并重发」要求停下。每轮一个：Run 登记这一轮时建，这一轮
// 关掉事件流之前 Settle。
type TurnPreempt struct {
	// inflight 数着正在下发的停止；Settle 等它们落地，见 Settle。
	inflight sync.WaitGroup

	mu      sync.Mutex
	stopped bool
}

// NewTurnPreempt 返回一轮的新记录。
func NewTurnPreempt() *TurnPreempt { return &TurnPreempt{} }

// stop 下发停止；这一轮已经停过就不再发。ErrNoActiveTurn = 它自己先结束了，算停下。
func (t *TurnPreempt) stop(send func() error) error {
	defer t.inflight.Done()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return nil
	}
	if err := send(); err != nil && !errors.Is(err, ErrNoActiveTurn) {
		return err
	}
	t.stopped = true
	return nil
}

// Settle 定下这一轮怎么收场，交回它是不是停给重发的。停给重发的一轮不算出错
// （StopErr 清空、Preempted 置真），宿主因此照正常结束取走排着的消息。userStopped 为真
// （用户点了停止）时用户的停止说了算，什么都不改。
//
// 调用次序是约定的一半：先在 runtime 的锁里摘掉这一轮，再 Settle，最后关事件流。摘掉之后
// 不会再有新的停止冲着这一轮来；Settle 等已经在下发的那次落地，下一轮才开得起来 ——
// 否则迟到的停止会打断刚重发的那一轮。
func (t *TurnPreempt) Settle(result *RunResult, userStopped bool) bool {
	t.inflight.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.stopped || userStopped {
		return false
	}
	result.Preempted, result.StopErr = true, nil
	return true
}

// StopAndResend 是各引擎共用的「停止当前步骤并发送」：先把消息放好，再停下当前这一轮；
// 这一轮结束后由宿主按平常的路径（SteerDrainer）把它作为下一轮发出。消息在停止之前就放好，
// 所以这一轮自己先结束也恰好重发一次。
//
// place 在 mu（runtime 护着在飞轮次与队列的那把锁）里执行：判定有没有在跑的一轮、把消息放到
// 该在的位置，交回那一轮与放错时的还原。交回的 turn 为 nil 表示没有轮要停，消息留在队里即可。
//
// stop 在锁外向引擎下发停止，写出去就返回，不能等这一轮结束（Settle 在等它）。它失败时消息被还原并返回错误；引擎说已经没有轮可停
// （ErrNoActiveTurn）不算失败。
func StopAndResend(mu sync.Locker, place func() (turn *TurnPreempt, undo func(), err error), stop func() error) error {
	mu.Lock()
	turn, undo, err := place()
	if err != nil || turn == nil {
		mu.Unlock()
		return err
	}
	turn.inflight.Add(1)
	mu.Unlock()

	if err := turn.stop(stop); err != nil {
		mu.Lock()
		undo()
		mu.Unlock()
		return err
	}
	return nil
}
