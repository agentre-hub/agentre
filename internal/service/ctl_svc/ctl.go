// Package ctl_svc exposes a loopback control API (mounted on the httpgateway
// under /ctl/) that the external `agrctl ctl` CLI drives to list agents /
// projects and dispatch a task to an agent by creating a chat session and
// starting a turn — the same primitives the in-turn subagent MCP uses, but
// reachable from outside a running turn so a human (or a plain shell command)
// can "@ an agent and hand it a task" without injecting an MCP server.
//
// Auth recognizes two bearer tokens: the process-lifetime handshake token the
// desktop writes (plus the gateway's actual URL) to the ctlendpoint handshake
// file (see internal/pkg/ctlendpoint), and session-scoped tokens bound to one
// (agent, session) that are injected into every CLI agent subprocess. See
// caller.go for how the two map onto caller classes.
package ctl_svc

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

type ctlSvc struct {
	token string
	// sessions 签发并校验会话级 token；密钥 per-instance，签发与校验都走它。
	sessions *agenttool.TokenSigner

	mu        sync.RWMutex
	agents    AgentGateway
	projects  ProjectGateway
	chat      ChatGateway
	resources Resources
	// conversations 按 conversation_id 定位与操作会话;nil = 按请求现取 chat_svc。
	conversations Conversations
	// cards 把 send --wait 的子会话升级成父转录里的子代理卡(nil = 不升级)。
	cards SubagentCards
	// dispatches 登记会话间的派发关系(nil = 不登记)。
	dispatches chat_svc.DispatchRecorder
	// approvals / external 是写操作的两条审批通路（会话审批卡 / 桌面端弹窗队列）。
	approvals SessionApprovals
	external  ExternalApprovals
	// gitCreds 换取仅限 /git/* 的短期凭据；nil 时默认回落到 ServerGitCredentialMinter()。
	gitCreds GitCredentialMinter
	// apps 是本机程序应用管理器（供 create/list/update/delete app 使用）。
	apps AppGateway
	// ext 是应用与插件专用身份（agx_…）的验签、策略与宿主端口。
	ext *ctlExtIdentity
	// endpoint 是注入会话的控制 API base URL；空 = 还没发布，不签会话凭证。
	endpoint string
	// uploads 是跨请求的分块上传会话与上传记录：ControlHandler 每个请求现建 ctlHandler，
	// 这份状态必须挂在服务上才能让后续分块找到同一个上传。
	uploads *attachmentUploadStore
}

var defaultCtl = newCtlSvc()

func newCtlSvc() *ctlSvc {
	return &ctlSvc{
		token: mustRandToken(), sessions: agenttool.NewTokenSigner(), resources: ProductionResources(),
		approvals: chatApprovals{}, uploads: newAttachmentUploadStore(),
	}
}

// Default 取默认服务单例。
func Default() *ctlSvc { return defaultCtl }

// RegisterDeps bootstrap 接线(生产传 agent_repo.Agent() + ProjectSvcGateway() +
// ChatSvcGateway());测试可注 fake。
func (s *ctlSvc) RegisterDeps(agents AgentGateway, projects ProjectGateway, chat ChatGateway) {
	s.mu.Lock()
	s.agents, s.projects, s.chat = agents, projects, chat
	s.mu.Unlock()
}

// RegisterResources 替换资源网关（默认是 ProductionResources；测试可注 fake）。
func (s *ctlSvc) RegisterResources(r Resources) {
	s.mu.Lock()
	s.resources = r
	s.mu.Unlock()
}

// RegisterApps 注册本机程序应用管理器，供 agrctl 管理本机程序应用。
func (s *ctlSvc) RegisterApps(apps AppGateway) {
	s.mu.Lock()
	s.apps = apps
	s.mu.Unlock()
}

// RegisterExtIdentity 注册应用与插件专用身份的验签、策略与宿主端口。
func (s *ctlSvc) RegisterExtIdentity(cfg ExtIdentityConfig) {
	s.mu.Lock()
	if cfg.Verifier == nil && cfg.Policy == nil && cfg.Host == nil {
		s.ext = nil
	} else {
		s.ext = newCtlExtIdentity(cfg)
	}
	s.mu.Unlock()
}

// RegisterSessionApprovals 替换会话审批卡网关（默认是 chat_svc；测试可注 fake）。
func (s *ctlSvc) RegisterSessionApprovals(a SessionApprovals) {
	s.mu.Lock()
	s.approvals = a
	s.mu.Unlock()
}

// RegisterExternalApprovals 装上桌面端全局审批弹窗背后的待审批队列。没装之前，外部调用
// 的写操作一律 503（不会悬着等一个不存在的弹窗）。
func (s *ctlSvc) RegisterExternalApprovals(q ExternalApprovals) {
	s.mu.Lock()
	s.external = q
	s.mu.Unlock()
}

// RegisterGitCredentials 替换短期 git 凭据换取器（默认走 server_svc；测试可注 fake）。
func (s *ctlSvc) RegisterGitCredentials(m GitCredentialMinter) {
	s.mu.Lock()
	s.gitCreds = m
	s.mu.Unlock()
}

// AnswerExternalApproval 转发桌面端全局审批弹窗的作答（internal/app 的 Wails binding
// 调这个）；队列还没注册时报错，不悬着。
func (s *ctlSvc) AnswerExternalApproval(requestID string, allow bool) error {
	s.mu.RLock()
	ext := s.external
	s.mu.RUnlock()
	if ext == nil {
		return errors.New("ctl_svc: external approvals not registered")
	}
	return ext.Answer(requestID, allow)
}

// PendingExternalApprovals 是桌面端全局审批弹窗此刻的待审批快照（internal/app 的 Wails
// binding 调这个，弹窗挂载时补齐订阅之前入队的请求）；队列还没注册时为空。
func (s *ctlSvc) PendingExternalApprovals() []DesktopApprovalItem {
	s.mu.RLock()
	ext := s.external
	s.mu.RUnlock()
	if ext == nil {
		return []DesktopApprovalItem{}
	}
	return ext.Pending()
}

// Token 返回本进程的控制 token；桌面在 gateway 起好后连同 URL 写进 ctlendpoint 握手文件。
func (s *ctlSvc) Token() string { return s.token }

// SessionToken 为 (agent, session) 签会话级 token（确定性：同一对每次相同）。
func (s *ctlSvc) SessionToken(agentID, sessionID int64) string {
	return s.sessions.MintToken(agentID, sessionID)
}

// VerifySessionToken 校验本实例签的会话级 token，解出绑定的 (agent, session)。
func (s *ctlSvc) VerifySessionToken(tok string) (agenttool.Ref, bool) {
	return s.sessions.Lookup(tok)
}

// PublishSessionEndpoint 记下控制 API 的 base URL，并把本服务注册为 CLI 子进程的会话凭证
// 来源：此后每个 CLI agent 子进程都带上 AGENTRE_CTL_ENDPOINT 与会话级 AGENTRE_CTL_TOKEN。
// 桌面在 gateway 起好、拿到实际 URL 时调用。
func (s *ctlSvc) PublishSessionEndpoint(baseURL string) {
	s.mu.Lock()
	s.endpoint = baseURL
	s.mu.Unlock()
	agentruntime.RegisterCtlCredentialSource(s.SessionCredentials)
}

// SessionCredentials 是 (agent, session) 的会话凭证；端点未发布时为零值（不注入）。
func (s *ctlSvc) SessionCredentials(agentID, sessionID int64) agentruntime.CtlCredentials {
	s.mu.RLock()
	endpoint := s.endpoint
	s.mu.RUnlock()
	if endpoint == "" {
		return agentruntime.CtlCredentials{}
	}
	return agentruntime.CtlCredentials{Endpoint: endpoint, Token: s.SessionToken(agentID, sessionID)}
}

// ControlHandler 返回挂到 gateway /ctl/ 的 HTTP handler。未 RegisterDeps 时各端点返 503。
//
// 返回的 handler **不持有 deps 快照**（每次请求现读）：bootstrap 起 gateway 时就要挂上它，
// 而 deps 要等 app.Startup(registerChatService → RegisterChat 之后)才 RegisterDeps。
// 若在构造时把 deps 拷进 handler，挂上去的那份永远是 nil，各端点恒 503 —— 单测直接
// 直接构造 ctlHandler 传 deps 是抓不到的。
func (s *ctlSvc) ControlHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		res := s.resources
		if res.Apps == nil {
			res.Apps = s.apps
		}
		h := &ctlHandler{
			token: s.token, sessions: s.sessions,
			agents: s.agents, projects: s.projects, chat: s.chat, resources: res, cards: s.cards, dispatches: s.dispatches,
			conversations: s.conversationsPort(),
			approvals:     s.approvals, external: s.external, gitCreds: s.gitCreds,
			uploads: s.uploads, ext: s.ext,
		}
		s.mu.RUnlock()
		h.ServeHTTP(w, r)
	})
}

// mustRandToken 生成 32 字节随机 token；crypto/rand 失败直接 panic(不可恢复的环境故障)。
func mustRandToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("ctl_svc: crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
