package extidentity

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

type stubGrants struct {
	mu      sync.RWMutex
	apps    map[string]AppGrant
	plugins map[string]PluginGrant
}

func (g *stubGrants) App(id string) (AppGrant, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	v, ok := g.apps[id]
	return v, ok
}

func (g *stubGrants) Plugin(syncID string) (PluginGrant, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	v, ok := g.plugins[syncID]
	return v, ok
}

type stubSessions struct {
	mu       sync.RWMutex
	owners   map[string]Subject
	running  map[Subject]int
	notified map[string]map[string]bool
}

func (s *stubSessions) Owner(conversationID string) (Subject, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.owners[conversationID]
	return v, ok
}

func (s *stubSessions) Running(sub Subject) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running[sub]
}

func (s *stubSessions) Notified(pluginSyncID, conversationID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.notified[pluginSyncID][conversationID]
}

func TestPolicy_AppRules(t *testing.T) {
	appSub := Subject{Kind: KindApp, ID: "app-1"}
	otherApp := Subject{Kind: KindApp, ID: "app-2"}
	grants := &stubGrants{
		apps: map[string]AppGrant{
			"app-1": {Enabled: true, AgentSyncIDs: []string{"agent-a", "agent-b"}},
		},
	}
	sessions := &stubSessions{
		owners: map[string]Subject{
			"conv-own":   appSub,
			"conv-other": otherApp,
		},
		running: map[Subject]int{appSub: 1},
	}
	pol := NewPolicy(grants, sessions)

	// 1. 允许用已授权的 agent 开会话；未授权的 agent 拒绝；带 as 参数拒绝。
	if err := pol.AllowCreate(appSub, "agent-a", ""); err != nil {
		t.Fatalf("AllowCreate granted agent failed: %v", err)
	}
	if err := pol.AllowCreate(appSub, "agent-c", ""); !errors.Is(err, ErrAgentNotAllowed) || CodeOf(err) != "agent_not_allowed" {
		t.Fatalf("AllowCreate ungranted agent = %v, want ErrAgentNotAllowed", err)
	}
	if err := pol.AllowCreate(appSub, "agent-a", "ext-1"); !errors.Is(err, ErrNotAllowed) || CodeOf(err) != "not_allowed" {
		t.Fatalf("AllowCreate with as = %v, want ErrNotAllowed", err)
	}

	// 2. 只能操作自己的会话，不能回答审批。
	for _, op := range []SessionOp{OpRead, OpSend, OpStop, OpWait, OpPending, OpAnswerQuestion} {
		if err := pol.AllowSession(appSub, "conv-own", "", op); err != nil {
			t.Fatalf("AllowSession own %q failed: %v", op, err)
		}
		if err := pol.AllowSession(appSub, "conv-other", "", op); !errors.Is(err, ErrNotYourSession) || CodeOf(err) != "not_your_session" {
			t.Fatalf("AllowSession other %q = %v, want ErrNotYourSession", op, err)
		}
		if err := pol.AllowSession(appSub, "conv-missing", "", op); !errors.Is(err, ErrNotYourSession) {
			t.Fatalf("AllowSession missing %q = %v, want ErrNotYourSession", op, err)
		}
	}
	if err := pol.AllowSession(appSub, "conv-own", "", OpApprove); !errors.Is(err, ErrApprovalForbidden) || CodeOf(err) != "approval_forbidden" {
		t.Fatalf("AllowSession app approve = %v, want ErrApprovalForbidden", err)
	}
	if err := pol.AllowApprovalDecision(appSub, DecisionOnce); !errors.Is(err, ErrApprovalForbidden) {
		t.Fatalf("AllowApprovalDecision app = %v, want ErrApprovalForbidden", err)
	}

	// 3. 资源列表只允许 agents / sessions / conversations，其他资源一律拒绝。
	for _, res := range []string{ResourceAgents, ResourceSessions, ResourceConversations} {
		if err := pol.AllowList(appSub, res); err != nil {
			t.Fatalf("AllowList(%q) failed: %v", res, err)
		}
	}
	for _, res := range []string{"projects", "providers", "apps", "plugins", "memories"} {
		if err := pol.AllowList(appSub, res); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("AllowList(%q) = %v, want ErrNotAllowed", res, err)
		}
	}

	// 4. 实时读取授权：关闭授权立即生效。
	grants.mu.Lock()
	grants.apps["app-1"] = AppGrant{Enabled: false, AgentSyncIDs: []string{"agent-a"}}
	grants.mu.Unlock()

	if err := pol.AllowCreate(appSub, "agent-a", ""); !errors.Is(err, ErrNotGranted) || CodeOf(err) != "not_granted" {
		t.Fatalf("AllowCreate after disable = %v, want ErrNotGranted", err)
	}
	if err := pol.AllowSession(appSub, "conv-own", "", OpSend); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("AllowSession after disable = %v, want ErrNotGranted", err)
	}
	if err := pol.AllowList(appSub, ResourceSessions); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("AllowList after disable = %v, want ErrNotGranted", err)
	}
}

func TestPolicy_PluginRules(t *testing.T) {
	pluginSub := Subject{Kind: KindPlugin, ID: "plug-tg"}
	grants := &stubGrants{
		plugins: map[string]PluginGrant{
			"plug-tg": {
				Enabled:            true,
				CanReply:           true,
				CanApprove:         true,
				CanCreate:          true,
				CreateAgentSyncIDs: []string{"agent-x"},
				People: []Person{
					{ExternalID: "tg:42", Name: "Alice", BoundAt: 1000},
				},
			},
		},
	}
	sessions := &stubSessions{
		owners: map[string]Subject{
			"conv-started": pluginSub,
			"conv-other":   {Kind: KindApp, ID: "app-1"},
		},
		running: map[Subject]int{},
		notified: map[string]map[string]bool{
			"plug-tg": {"conv-notified": true},
		},
	}
	pol := NewPolicy(grants, sessions)

	// 1. 绑定核对：缺少或未绑定的 as 返回 ErrNotBound。
	if err := pol.AllowCreate(pluginSub, "agent-x", ""); !errors.Is(err, ErrNotBound) || CodeOf(err) != "not_bound" {
		t.Fatalf("AllowCreate missing as = %v, want ErrNotBound", err)
	}
	if err := pol.AllowCreate(pluginSub, "agent-x", "tg:999"); !errors.Is(err, ErrNotBound) {
		t.Fatalf("AllowCreate unbound as = %v, want ErrNotBound", err)
	}
	if p, ok := pol.BoundPerson("plug-tg", "tg:42"); !ok || p.Name != "Alice" {
		t.Fatalf("BoundPerson = (%+v, %v), want Alice", p, ok)
	}

	// 2. 开新会话：已授权 agent 允许，未授权拒绝；关掉 CanCreate 立即拒绝。
	if err := pol.AllowCreate(pluginSub, "agent-x", "tg:42"); err != nil {
		t.Fatalf("AllowCreate allowed agent failed: %v", err)
	}
	if err := pol.AllowCreate(pluginSub, "agent-y", "tg:42"); !errors.Is(err, ErrAgentNotAllowed) {
		t.Fatalf("AllowCreate ungranted agent = %v, want ErrAgentNotAllowed", err)
	}

	// 3. 会话操作：对收到过事件的会话或自己发起的会话可 send / answerQuestion / pending / approve；
	//    对未关联会话返回 ErrNotYourSession；stop 只允许停止自己发起的会话；不支持 read / wait。
	for _, conv := range []string{"conv-started", "conv-notified"} {
		for _, op := range []SessionOp{OpSend, OpAnswerQuestion, OpPending, OpApprove} {
			if err := pol.AllowSession(pluginSub, conv, "tg:42", op); err != nil {
				t.Fatalf("AllowSession(%s, %s) failed: %v", conv, op, err)
			}
		}
	}
	if err := pol.AllowSession(pluginSub, "conv-other", "tg:42", OpSend); !errors.Is(err, ErrNotYourSession) {
		t.Fatalf("AllowSession unrelated conv = %v, want ErrNotYourSession", err)
	}
	if err := pol.AllowSession(pluginSub, "conv-started", "tg:42", OpStop); err != nil {
		t.Fatalf("AllowSession plugin stop own session failed: %v", err)
	}
	for _, conv := range []string{"conv-notified", "conv-other"} {
		if err := pol.AllowSession(pluginSub, conv, "tg:42", OpStop); !errors.Is(err, ErrNotYourSession) {
			t.Fatalf("AllowSession plugin stop %s = %v, want ErrNotYourSession", conv, err)
		}
	}
	if err := pol.AllowSession(pluginSub, "conv-started", "tg:999", OpStop); !errors.Is(err, ErrNotBound) {
		t.Fatalf("AllowSession plugin stop unbound = %v, want ErrNotBound", err)
	}
	for _, op := range []SessionOp{OpRead, OpWait} {
		if err := pol.AllowSession(pluginSub, "conv-started", "tg:42", op); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("AllowSession plugin disallowed op %q = %v, want ErrNotAllowed", op, err)
		}
	}

	// 4. 审批决定只能是 once 或 deny；session / always 禁止。
	for _, dec := range []ApprovalDecision{DecisionOnce, DecisionDeny} {
		if err := pol.AllowApprovalDecision(pluginSub, dec); err != nil {
			t.Fatalf("AllowApprovalDecision(%q) failed: %v", dec, err)
		}
	}
	for _, dec := range []ApprovalDecision{DecisionSession, DecisionAlways, ApprovalDecision("other")} {
		if err := pol.AllowApprovalDecision(pluginSub, dec); !errors.Is(err, ErrApprovalForbidden) {
			t.Fatalf("AllowApprovalDecision(%q) = %v, want ErrApprovalForbidden", dec, err)
		}
	}

	// 5. 插件不能列资源。
	if err := pol.AllowList(pluginSub, ResourceSessions); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("AllowList plugin = %v, want ErrNotAllowed", err)
	}

	// 6. 开关实时生效：关闭 CanApprove / CanReply / CanCreate 或解除绑定立刻拦截。
	grants.mu.Lock()
	g := grants.plugins["plug-tg"]
	g.CanApprove = false
	g.CanCreate = false
	grants.plugins["plug-tg"] = g
	grants.mu.Unlock()

	if err := pol.AllowSession(pluginSub, "conv-notified", "tg:42", OpApprove); !errors.Is(err, ErrApprovalForbidden) {
		t.Fatalf("AllowSession approve after CanApprove=false = %v, want ErrApprovalForbidden", err)
	}
	if err := pol.AllowCreate(pluginSub, "agent-x", "tg:42"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("AllowCreate after CanCreate=false = %v, want ErrNotAllowed", err)
	}

	// 解除绑定后立即返回 ErrNotBound。
	grants.mu.Lock()
	g = grants.plugins["plug-tg"]
	g.People = nil
	grants.plugins["plug-tg"] = g
	grants.mu.Unlock()

	if err := pol.AllowSession(pluginSub, "conv-notified", "tg:42", OpSend); !errors.Is(err, ErrNotBound) {
		t.Fatalf("AllowSession after unbind = %v, want ErrNotBound", err)
	}
}

func TestPolicy_ReserveConcurrencyLimit(t *testing.T) {
	appSub := Subject{Kind: KindApp, ID: "app-busy"}
	grants := &stubGrants{
		apps: map[string]AppGrant{
			"app-busy": {Enabled: true, AgentSyncIDs: []string{"agent-a"}},
		},
	}
	sessions := &stubSessions{
		running: map[Subject]int{appSub: 2},
	}
	pol := NewPolicy(grants, sessions)

	// 已有 2 个运行中会话时，并发发起两个 Reserve：恰好一个成功、一个返回 ErrBusy。
	var passed atomic.Int32
	var busy atomic.Int32
	var releases sync.Mutex
	var rels []func()

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rel, err := pol.Reserve(appSub)
			if err == nil {
				passed.Add(1)
				releases.Lock()
				rels = append(rels, rel)
				releases.Unlock()
				return
			}
			if errors.Is(err, ErrBusy) && CodeOf(err) == "busy" {
				busy.Add(1)
				return
			}
			t.Errorf("unexpected Reserve error: %v", err)
		}()
	}
	close(start)
	wg.Wait()

	if passed.Load() != 1 || busy.Load() != 1 {
		t.Fatalf("parallel Reserve at 2/3: passed=%d, busy=%d, want 1 and 1", passed.Load(), busy.Load())
	}

	// 预留期间 AllowCreate 也看到已达上限。
	if err := pol.AllowCreate(appSub, "agent-a", ""); !errors.Is(err, ErrBusy) {
		t.Fatalf("AllowCreate while 3rd slot reserved = %v, want ErrBusy", err)
	}

	// 多次调用 release 是幂等的，释放后可以再次预留。
	rels[0]()
	rels[0]()

	rel2, err := pol.Reserve(appSub)
	if err != nil {
		t.Fatalf("Reserve after release failed: %v", err)
	}
	rel2()
}
