package extidentity

import (
	"crypto/subtle"
	"slices"
	"strings"
	"sync"
)

// DefaultMaxRunning 是单个应用或插件允许同时运行的最大会话数。
const DefaultMaxRunning = 3

// SessionOp 表示对已有会话发起的操作类型。
type SessionOp string

const (
	OpRead           SessionOp = "read"
	OpSend           SessionOp = "send"
	OpStop           SessionOp = "stop"
	OpWait           SessionOp = "wait"
	OpPending        SessionOp = "pending"
	OpAnswerQuestion SessionOp = "answerQuestion"
	OpApprove        SessionOp = "approve"
)

// ApprovalDecision 表示审批回答的档位。
type ApprovalDecision string

const (
	DecisionOnce    ApprovalDecision = "once"
	DecisionSession ApprovalDecision = "session"
	DecisionAlways  ApprovalDecision = "always"
	DecisionDeny    ApprovalDecision = "deny"
)

// 应用允许列出查询的资源名称。
const (
	ResourceAgents        = "agents"
	ResourceSessions      = "sessions"
	ResourceConversations = "conversations"
)

// AppGrant 描述某应用使用 agent 的实时授权状态。
type AppGrant struct {
	Enabled      bool
	AgentSyncIDs []string
}

// PluginGrant 描述某插件回调与绑定关系的实时状态。
type PluginGrant struct {
	Enabled            bool
	CanReply           bool
	CanApprove         bool
	CanCreate          bool
	CreateAgentSyncIDs []string
	People             []Person
}

// Grants 由宿主实现，每次策略校验都会实时读取，确保关闭授权或解除绑定立即生效。
type Grants interface {
	App(id string) (AppGrant, bool)
	Plugin(syncID string) (PluginGrant, bool)
}

// Sessions 由宿主实现，提供会话归属、当前运行数与插件事件送达记录。
type Sessions interface {
	Owner(conversationID string) (Subject, bool)
	Running(subject Subject) int
	Notified(pluginSyncID, conversationID string) bool
}

// Policy 是专用身份的纯决策层，并负责无竞态的并发会话名额预留。
type Policy struct {
	grants     Grants
	sessions   Sessions
	maxRunning int

	mu       sync.Mutex
	inflight map[Subject]int
}

// NewPolicy 创建策略判定器，默认并发上限为 DefaultMaxRunning (3)。
func NewPolicy(grants Grants, sessions Sessions) *Policy {
	return &Policy{
		grants:     grants,
		sessions:   sessions,
		maxRunning: DefaultMaxRunning,
		inflight:   make(map[Subject]int),
	}
}

// AllowCreate 校验主体是否允许用指定 agent 开启新会话。
func (p *Policy) AllowCreate(subject Subject, agentSyncID, as string) error {
	if !subject.Valid() || p.grants == nil {
		return ErrNotAllowed
	}

	switch subject.Kind {
	case KindApp:
		if as != "" {
			return ErrNotAllowed
		}
		grant, ok := p.grants.App(subject.ID)
		if !ok || !grant.Enabled {
			return ErrNotGranted
		}
		if agentSyncID == "" || !slices.Contains(grant.AgentSyncIDs, agentSyncID) {
			return ErrAgentNotAllowed
		}
	case KindPlugin:
		grant, ok := p.grants.Plugin(subject.ID)
		if !ok || !grant.Enabled {
			return ErrNotAllowed
		}
		if _, bound := findBoundPerson(grant.People, as); !bound {
			return ErrNotBound
		}
		if !grant.CanCreate {
			return ErrNotAllowed
		}
		if agentSyncID == "" || !slices.Contains(grant.CreateAgentSyncIDs, agentSyncID) {
			return ErrAgentNotAllowed
		}
	default:
		return ErrNotAllowed
	}

	if p.atCapacity(subject) {
		return ErrBusy
	}
	return nil
}

// AllowSession 校验主体是否允许对指定会话执行给定操作。
func (p *Policy) AllowSession(subject Subject, conversationID, as string, op SessionOp) error {
	if !subject.Valid() || p.grants == nil {
		return ErrNotAllowed
	}

	switch subject.Kind {
	case KindApp:
		if as != "" {
			return ErrNotAllowed
		}
		grant, ok := p.grants.App(subject.ID)
		if !ok || !grant.Enabled {
			return ErrNotGranted
		}
		if op == OpApprove {
			return ErrApprovalForbidden
		}
		switch op {
		case OpRead, OpSend, OpStop, OpWait, OpPending, OpAnswerQuestion:
		default:
			return ErrNotAllowed
		}
		if conversationID == "" || p.sessions == nil {
			return ErrNotYourSession
		}
		owner, ok := p.sessions.Owner(conversationID)
		if !ok || owner != subject {
			return ErrNotYourSession
		}
		return nil

	case KindPlugin:
		grant, ok := p.grants.Plugin(subject.ID)
		if !ok || !grant.Enabled {
			return ErrNotAllowed
		}
		if _, bound := findBoundPerson(grant.People, as); !bound {
			return ErrNotBound
		}
		switch op {
		case OpSend, OpAnswerQuestion:
			if !grant.CanReply {
				return ErrNotAllowed
			}
		case OpPending:
			if !grant.CanReply && !grant.CanApprove {
				return ErrNotAllowed
			}
		case OpApprove:
			if !grant.CanApprove {
				return ErrApprovalForbidden
			}
		case OpStop:
			// 插件只允许停止自己发起的会话，不允许停止仅收到过通知的他人会话。
			if conversationID == "" || p.sessions == nil {
				return ErrNotYourSession
			}
			owner, owned := p.sessions.Owner(conversationID)
			if !owned || owner != subject {
				return ErrNotYourSession
			}
			return nil
		default:
			return ErrNotAllowed
		}
		if conversationID == "" || p.sessions == nil {
			return ErrNotYourSession
		}
		owner, owned := p.sessions.Owner(conversationID)
		if (!owned || owner != subject) && !p.sessions.Notified(subject.ID, conversationID) {
			return ErrNotYourSession
		}
		return nil

	default:
		return ErrNotAllowed
	}
}

// AllowList 校验主体是否允许列出某类资源。
// 应用只允许列出 agents / sessions / conversations（具体条目仍由宿主按授权过滤）；插件不可列资源。
func (p *Policy) AllowList(subject Subject, resource string) error {
	if !subject.Valid() || p.grants == nil {
		return ErrNotAllowed
	}
	if subject.Kind != KindApp {
		return ErrNotAllowed
	}
	grant, ok := p.grants.App(subject.ID)
	if !ok || !grant.Enabled {
		return ErrNotGranted
	}
	switch resource {
	case ResourceAgents, ResourceSessions, ResourceConversations:
		return nil
	default:
		return ErrNotAllowed
	}
}

// AllowApprovalDecision 校验专用身份提交的审批决定：应用禁止审批，插件只允许 once 或 deny。
func (p *Policy) AllowApprovalDecision(subject Subject, decision ApprovalDecision) error {
	if !subject.Valid() {
		return ErrNotAllowed
	}
	if subject.Kind != KindPlugin {
		return ErrApprovalForbidden
	}
	switch decision {
	case DecisionOnce, DecisionDeny:
		return nil
	default:
		return ErrApprovalForbidden
	}
}

// BoundPerson 查询插件下与 externalID 匹配的已绑定账号，便于宿主展示来源信息。
func (p *Policy) BoundPerson(pluginSyncID, externalID string) (Person, bool) {
	if p.grants == nil || pluginSyncID == "" {
		return Person{}, false
	}
	grant, ok := p.grants.Plugin(pluginSyncID)
	if !ok || !grant.Enabled {
		return Person{}, false
	}
	return findBoundPerson(grant.People, externalID)
}

// BoundPersonName 返回外部账号绑定时的人名；没绑定或插件已停用、移除时为空，调用方不要退回显示外部标识。
func BoundPersonName(grants Grants, pluginSyncID, externalID string) string {
	person, ok := NewPolicy(grants, nil).BoundPerson(pluginSyncID, strings.TrimSpace(externalID))
	if !ok {
		return ""
	}
	return strings.TrimSpace(person.Name)
}

// Reserve 原子地为主体预留一个并发会话名额，防止并行创建突破上限。
// 返回的 release 函数幂等，调用方在会话创建完成（已计入 Sessions.Running）或失败后必须调用它。
func (p *Policy) Reserve(subject Subject) (func(), error) {
	if !subject.Valid() {
		return nil, ErrNotAllowed
	}

	p.mu.Lock()
	running := 0
	if p.sessions != nil {
		running = p.sessions.Running(subject)
	}
	if running+p.inflight[subject] >= p.maxRunning {
		p.mu.Unlock()
		return nil, ErrBusy
	}
	p.inflight[subject]++
	p.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			p.mu.Lock()
			if p.inflight[subject] > 1 {
				p.inflight[subject]--
			} else {
				delete(p.inflight, subject)
			}
			p.mu.Unlock()
		})
	}
	return release, nil
}

func (p *Policy) atCapacity(subject Subject) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	running := 0
	if p.sessions != nil {
		running = p.sessions.Running(subject)
	}
	return running+p.inflight[subject] >= p.maxRunning
}

func findBoundPerson(people []Person, externalID string) (Person, bool) {
	if externalID == "" {
		return Person{}, false
	}
	for _, person := range people {
		if person.ExternalID != "" && subtle.ConstantTimeCompare([]byte(person.ExternalID), []byte(externalID)) == 1 {
			return person, true
		}
	}
	return Person{}, false
}
