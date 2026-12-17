package ctl_svc

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// CallerClass 是执行者认定的调用方类别（spec「Routing and approval」），决定写操作走哪条
// 审批路径。
type CallerClass int

const (
	// CallerHuman：握手 token，agrctl 上报 stdin 是 TTY —— 人在终端里，直接执行。
	CallerHuman CallerClass = iota + 1
	// CallerExternal：握手 token，stdin 不是 TTY（外部 AI / 脚本）—— 桌面端全局弹窗审批。
	CallerExternal
	// CallerSession：会话级 token（Agentre 会话里的 agent）—— 在该会话里审批。
	CallerSession
	// CallerExtIdentity：应用或插件专用身份令牌（agx_…）—— 所有请求由 extidentity.Policy 判定。
	CallerExtIdentity
)

// Caller 是一次请求经鉴权后的调用方。
type Caller struct {
	Class CallerClass
	// Session 是会话级 token 绑定的 (agent, session)；只在 Class == CallerSession 时有值。
	Session agenttool.Ref
	// Subject 是专用身份令牌对应的应用或插件主体；只在 Class == CallerExtIdentity 时有值。
	Subject extidentity.Subject
}

// SessionTokenVerifier 校验会话级 token 并解出绑定的 (agent, session)。
// *agenttool.TokenSigner 直接满足；签发与校验必须是同一个实例。
type SessionTokenVerifier interface {
	Lookup(tok string) (agenttool.Ref, bool)
}

// credential 是 bearer token 本身证明的身份：握手 token（全权）、会话级 token 或专用身份令牌。
type credential struct {
	session bool
	ref     agenttool.Ref
	ext     bool
	subject extidentity.Subject
}

// caller 结合 agrctl 上报的分类得出调用方。上报只是护栏（同一系统用户下可以伪造），
// 所以它只能在握手 token 内部区分人工与外部，不能把会话 token 或专用身份令牌抬成别的类别；
// 握手 token 却自称会话或没上报时，按要审批的外部调用处理。
func (c credential) caller(reported agentrewire.CtlCaller) Caller {
	switch {
	case c.ext:
		return Caller{Class: CallerExtIdentity, Subject: c.subject}
	case c.session:
		return Caller{Class: CallerSession, Session: c.ref}
	case reported == agentrewire.CtlCaller_CTL_CALLER_HUMAN:
		return Caller{Class: CallerHuman}
	default:
		return Caller{Class: CallerExternal}
	}
}

// authenticate 常量时间比对握手 token，其次按会话级 token 验签，再按专用身份令牌（agx_…）验签；
// 都不是则 !ok。握手 token 未装配(空)时不接受任何握手请求。
func (h *ctlHandler) authenticate(r *http.Request) (credential, bool) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		return credential{}, false
	}
	if h.token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(h.token)) == 1 {
		return credential{}, true
	}
	if h.sessions != nil {
		if ref, ok := h.sessions.Lookup(tok); ok {
			return credential{session: true, ref: ref}, true
		}
	}
	if h.ext != nil && h.ext.verifier != nil && strings.HasPrefix(tok, extidentity.TokenPrefix) {
		if sub, ok := h.ext.verifier.Verify(tok); ok && sub.Valid() {
			return credential{ext: true, subject: sub}, true
		}
	}
	return credential{}, false
}

// sessionRoutes 是会话级 token 能调用的端点（白名单：新端点默认不对会话开放）。
// stop、answer-permission、answer 不在其中——AI 不能停会话，也不能批准自己（Hard invariant 2）。
// send 对自己所在的会话另有拒绝（serveSend）；wait / tail 只读，任何可见会话都行。
var sessionRoutes = map[string]bool{
	"agents":    true,
	"projects":  true,
	"resources": true,
	// 运行会跑脚本、花一次 Agent 调用：与写走同一套审批分流，所以会话 token 可以调它。
	automationRunRoute: true,
	// 供应商测试 / 模型发现只读上游，不改资源。
	"provider-test":     true,
	"provider-discover": true,
	"sessions":          true,
	"send":              true,
	"stream":            true,
	"wait":              true,
	"tail":              true,
	// 会话与待处理项只读;answer 不在其中(会话里的 agent 不能回答待处理项)。
	"conversations": true,
	"conversation":  true,
	"messages":      true,
	"pending":       true,
	// 仅换取 1 小时有效的短期 git 凭据（可 push 当前账号的托管仓库），不暴露设备令牌。
	"git-credential": true,
}
