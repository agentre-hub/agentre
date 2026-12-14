// Package pluginevents 实现插件事件的过滤、正文裁剪、稳定去重标识、跨设备按序投递、
// 1 小时本地保留补送以及接收端去重与上下文信封推送。全部状态仅驻留内存，不落盘。
package pluginevents

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 事件种类常量，与跨任务契约一致。
const (
	KindTurnEnded      = "turn.ended"
	KindSessionWaiting = "session.waiting"
	KindSessionFailed  = "session.failed"
	KindAppStopped     = "app.stopped"
)

// PendingInfo.Type 的合法取值。
const (
	PendingTypeApproval = "approval"
	PendingTypeQuestion = "question"
)

// 默认配额与时间窗口。
const (
	DefaultMaxBodyBytes      = 16 * 1024
	BodyTruncatedMarker      = "\n…[truncated]"
	DefaultRetention         = time.Hour
	DefaultMaxQueuePerPlugin = 256
	DefaultMaxBatch          = 20
	DefaultDeliverTimeout    = 15 * time.Second
	DefaultDedupeTTL         = 2 * time.Hour
	DefaultMaxDedupeEntries  = 10000
)

// Clock 是时间与定时器的注入端口，便于测试确定性地驱动退避、保留与去重窗口。
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// AgentRef 是事件载荷中引用的 agent 摘要。
type AgentRef struct {
	SyncID string `json:"syncId"`
	Name   string `json:"name"`
}

// DeviceRef 是事件载荷中引用的执行设备摘要。
type DeviceRef struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
}

// PendingInfo 描述 session.waiting 事件对应的待处理审批或提问。
type PendingInfo struct {
	RequestID string   `json:"requestId"`
	Type      string   `json:"type"`
	Tool      string   `json:"tool,omitempty"`
	Summary   string   `json:"summary,omitempty"`
	Options   []string `json:"options,omitempty"`
}

// AppRef 是 app.stopped 事件引用的应用摘要。
type AppRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Origin 标识由哪个插件、代表哪位外部用户发起会话或触发本轮。
// 仅在发布侧用于推导单插件的 owned / startedBy，不直接序列化。
type Origin struct {
	PluginSyncID string
	ExternalID   string
}

// Event 是投递给插件的宿主事件结构，JSON 键名与跨任务契约逐字对应。
// app.stopped 没有会话，ConversationID 为空。
type Event struct {
	ID             string       `json:"id"`
	Kind           string       `json:"kind"`
	At             int64        `json:"at"`
	ConversationID string       `json:"conversationId,omitempty"`
	Title          string       `json:"title,omitempty"`
	Agent          *AgentRef    `json:"agent,omitempty"`
	Device         *DeviceRef   `json:"device,omitempty"`
	URL            string       `json:"url,omitempty"`
	Pending        *PendingInfo `json:"pending,omitempty"`
	Error          string       `json:"error,omitempty"`
	Body           string       `json:"body,omitempty"`
	App            *AppRef      `json:"app,omitempty"`
	Owned          bool         `json:"owned,omitempty"`
	StartedBy      string       `json:"startedBy,omitempty"`

	// TurnID、SessionOrigin、TurnOrigin 由发布方传入，用于生成稳定标识与判定归属。
	TurnID        string  `json:"-"`
	SessionOrigin *Origin `json:"-"`
	TurnOrigin    *Origin `json:"-"`
}

func (e Event) cloneForDelivery() Event {
	out := e
	out.TurnID = ""
	out.SessionOrigin = nil
	out.TurnOrigin = nil
	if e.Agent != nil {
		cp := *e.Agent
		out.Agent = &cp
	}
	if e.Device != nil {
		cp := *e.Device
		out.Device = &cp
	}
	if e.Pending != nil {
		cp := *e.Pending
		if e.Pending.Options != nil {
			cp.Options = append([]string(nil), e.Pending.Options...)
		}
		out.Pending = &cp
	}
	if e.App != nil {
		cp := *e.App
		out.App = &cp
	}
	return out
}

// Subscription 描述单个已启用插件在当前时刻的事件订阅快照。
// Kinds 仅包含插件清单声明过且用户打开的事件种类；IncludeBody 仅在清单声明且用户打开时为真；
// HasCallbacks 标明插件是否具备回调能力（跨设备时需由接收端 Inbox 结合本机归属判定自管事件）。
type Subscription struct {
	PluginSyncID      string
	Kinds             map[string]bool
	IncludeBody       bool
	HasCallbacks      bool
	DeviceFingerprint string
}

// ContextPerson 是插件上下文中的已绑定人员条目。
type ContextPerson struct {
	ExternalID string `json:"externalId"`
	Name       string `json:"name"`
}

// ContextAgent 是插件上下文中的可用 agent 条目。
type ContextAgent struct {
	SyncID string `json:"syncId"`
	Name   string `json:"name"`
}

// ContextCan 是插件上下文中的回调能力开关快照。
type ContextCan struct {
	Reply   bool `json:"reply"`
	Approve bool `json:"approve"`
	Create  bool `json:"create"`
}

// Context 是每次调用 agentre_events 时附带的宿主当前事实快照。
type Context struct {
	People       []ContextPerson `json:"people"`
	Agents       []ContextAgent  `json:"agents"`
	DefaultAgent *ContextAgent   `json:"defaultAgent"`
	Can          ContextCan      `json:"can"`
}

func (c *Context) normalize() *Context {
	if c == nil {
		return nil
	}
	out := &Context{
		People: make([]ContextPerson, len(c.People)),
		Agents: make([]ContextAgent, len(c.Agents)),
		Can:    c.Can,
	}
	copy(out.People, c.People)
	copy(out.Agents, c.Agents)
	if c.DefaultAgent != nil {
		cp := *c.DefaultAgent
		out.DefaultAgent = &cp
	}
	return out
}

// Envelope 是投递给插件 agentre_events 工具的完整信封（事件列表与宿主上下文）。
type Envelope struct {
	Events  []Event  `json:"events"`
	Context *Context `json:"context,omitempty"`
}

// StableEventID 根据事件种类、会话标识及调用方提供的轮次/请求标识推导稳定的去重 ID。
// 若调用方已显式填写 ID，则原样保留。
func StableEventID(ev Event) string {
	if ev.ID != "" {
		return ev.ID
	}
	var disc string
	switch {
	case ev.Pending != nil && ev.Pending.RequestID != "":
		disc = "req:" + ev.Pending.RequestID
	case ev.TurnID != "":
		disc = "turn:" + ev.TurnID
	case ev.App != nil && ev.App.ID != "":
		disc = "app:" + ev.App.ID + ":" + strconv.FormatInt(ev.At, 10)
	default:
		disc = "at:" + strconv.FormatInt(ev.At, 10)
	}

	var b strings.Builder
	writeField(&b, ev.Kind)
	writeField(&b, ev.ConversationID)
	writeField(&b, disc)
	sum := sha256.Sum256([]byte(b.String()))
	return "ev_" + hex.EncodeToString(sum[:16])
}

func writeField(b *strings.Builder, s string) {
	_, _ = fmt.Fprintf(b, "%d:%s|", len(s), s)
}

// TruncateBody 在不超过 maxBytes 字节的前提下按 UTF-8 字符边界裁剪正文，并在截断时附带标记。
func TruncateBody(body string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	if len(body) <= maxBytes {
		return body
	}
	if maxBytes <= len(BodyTruncatedMarker) {
		return BodyTruncatedMarker[:maxBytes]
	}
	cut := maxBytes - len(BodyTruncatedMarker)
	// 若切点落在多字节 UTF-8 字符中间，向左退到该字符起始字节，保证输出始终合法 UTF-8。
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return body[:cut] + BodyTruncatedMarker
}

func defaultBackoff(attempt int) time.Duration {
	const maxShift = 6 // 1<<6 = 64s，封顶 60s
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > maxShift {
		shift = maxShift
	}
	d := time.Second << uint(shift)
	if d > time.Minute {
		return time.Minute
	}
	return d
}
