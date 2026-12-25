package chat_svc

import (
	"context"
	"html"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/ipc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
)

// sessionTitleFromFirstMessage 从首条用户消息派生会话标题。
// @ 提及会把 `<agent id="1">名字</agent>` 这类 XML 写进消息正文，正文里是对的，
// 但标题会显示在 tab / 侧栏 / 标题栏 —— 直接用会露出一坨裸 XML。这里把标签还原成可读的 `@名字`。
func sessionTitleFromFirstMessage(text string) string {
	out := mentionXMLRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := mentionXMLRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		return "@" + html.UnescapeString(sub[2])
	})
	return strings.TrimSpace(out)
}

// textOfMessage 交回一条消息的全部文字。用户的一行可以有好几段(见 joinOpening)。
func textOfMessage(m *chat_entity.Message) string {
	bs, _ := m.GetBlocks()
	var texts []string
	for _, b := range bs {
		if tb, ok := b.(blocks.TextBlock); ok && tb.Text != "" {
			texts = append(texts, tb.Text)
		}
		if tb, ok := b.(*blocks.TextBlock); ok && tb != nil && tb.Text != "" {
			texts = append(texts, tb.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

func (s *chatSvc) Rename(ctx context.Context, req *RenameRequest) (*RenameResponse, error) {
	title := strings.TrimSpace(req.Title)
	if utf8.RuneCountInString(title) > renameTitleMaxRunes {
		return nil, i18n.NewError(ctx, code.ChatTitleTooLong)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	if _, err := chat_repo.Session().UpdateTitle(ctx, req.SessionID, title, chat_entity.TitleSourceCustom, false); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	s.emitSessionTitle(ctx, req.SessionID, title)
	s.syncSessionTitleToRuntime(ctx, sess, title)
	return &RenameResponse{}, nil
}

// SessionDeletedHook 在会话被彻底删除后调用,用于让宿主做与会话无关的善后(如回收
// 数据库空闲页)。它跑在独立 goroutine 里、返回的错误只记日志,不影响 Delete 的结果。
type SessionDeletedHook func(ctx context.Context) error

var sessionDeletedHook SessionDeletedHook

// RegisterSessionDeletedHook 由 bootstrap 注入;传 nil 清除。
func RegisterSessionDeletedHook(h SessionDeletedHook) { sessionDeletedHook = h }

// SessionDeletedCleanup 是宿主持有的、属于某条会话的资源的善后(如这条会话开的终端):
// 会话被删除后以它的 ID 调用,跑在 fireSessionDeleted 的 goroutine 里。
type SessionDeletedCleanup func(ctx context.Context, sessionID int64)

var (
	sessionCleanupsMu  sync.Mutex
	sessionCleanups    = map[int]SessionDeletedCleanup{}
	sessionCleanupNext int
)

// RegisterSessionDeletedCleanup 登记一份会话删除后的善后,交回注销函数。
func RegisterSessionDeletedCleanup(fn SessionDeletedCleanup) (unregister func()) {
	sessionCleanupsMu.Lock()
	defer sessionCleanupsMu.Unlock()
	id := sessionCleanupNext
	sessionCleanupNext++
	sessionCleanups[id] = fn
	return func() {
		sessionCleanupsMu.Lock()
		defer sessionCleanupsMu.Unlock()
		delete(sessionCleanups, id)
	}
}

// fireSessionDeleted 异步跑会话的善后与钩子:不阻塞 Delete,panic/错误都吞掉并记日志。
func fireSessionDeleted(ctx context.Context, sessionID int64) {
	sessionCleanupsMu.Lock()
	cleanups := make([]SessionDeletedCleanup, 0, len(sessionCleanups))
	for _, fn := range sessionCleanups {
		cleanups = append(cleanups, fn)
	}
	sessionCleanupsMu.Unlock()
	h := sessionDeletedHook
	if h == nil && len(cleanups) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Ctx(ctx).Warn("chat_svc.fireSessionDeleted: hook panicked", zap.Int64("sessionId", sessionID), zap.Any("panic", r))
			}
		}()
		for _, fn := range cleanups {
			fn(ctx, sessionID)
		}
		if h == nil {
			return
		}
		if err := h(ctx); err != nil {
			logger.Ctx(ctx).Warn("chat_svc.fireSessionDeleted: hook failed", zap.Int64("sessionId", sessionID), zap.Error(err))
		}
	}()
}

// Delete 软删会话行，并物理清除它的转录（消息/块）、帧编号台账、替换恢复状态、认领的工作根、派发关系与任务关联
// （规格「可观察的要求」6）：会话删除后不留可恢复的转录残余，只有 chat_sessions 行
// 本身保持软删（不回填历史上已软删的会话，见决策 6）。任一清理步骤失败都直接把错误
// 返回给调用方，不吞掉——调用方（含 server 侧的删除重试）据此重放。
func (s *chatSvc) Delete(ctx context.Context, req *DeleteRequest) (*DeleteResponse, error) {
	if err := chat_repo.Session().SoftDelete(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 软删即退出「在跑」集合;没有轮次在飞时(库里停在 running 的遗孤、只剩后台活动)
	// 没有轮次收尾替它发 RunStateEvent,在这里发。
	s.emitRunStateChanged(req.SessionID)
	// DB 已删，释放该 session 的常驻 CLI 子进程（best-effort，cache miss 时 no-op）。
	// 按 runtime 注册表广播而不是逐个后端点名：点名的写法每加一个有常驻子进程的
	// 后端就会静默漏一处，漏掉的表现是机器上多一个永不退出的 CLI。
	agentruntime.CloseSessionEverywhere(ctx, req.SessionID)
	// 子进程已关，撤销并清掉它的常驻 gateway token（token 寿命跟随子进程）。
	s.revokeChatToken(req.SessionID)

	if err := s.cancelAndAwaitTurn(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 在那一轮收尾之后:它会把没送到的转成「未发送」。
	s.turnHandover.Forget(req.SessionID)
	s.forgetHostedQueue(req.SessionID)

	if _, err := transcript_repo.FrameSeq().DeleteBySession(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if _, err := transcript_repo.Message().DeleteFromSeq(ctx, req.SessionID, 0); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if _, err := chat_repo.ReplacementRecoveryCleanup().DeleteReplacementRecovery(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 会话认领的工作根集合(spec 2026-11-24「会话删除时关联清理」):库里的行与认领方、
	// 本服务在本进程里为它记着的认领 / 位置状态。
	if err := s.workRootsPort().ForgetSession(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	s.aiLocations.forget(req.SessionID)
	// 派发关系(本会话派发出去的与派发了本会话的,spec 2026-11-24 决策 21)。
	if err := session_dispatch_repo.SessionDispatch().DeleteBySession(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// 会话 ↔ 看板任务关联(只存本机,spec 2026-11-24 决策 23)。
	if err := session_issue_link_repo.SessionIssueLink().DeleteBySession(ctx, req.SessionID); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	fireSessionDeleted(ctx, req.SessionID)
	return &DeleteResponse{}, nil
}

// DeleteByUser 是用户在桌面端删除一条对话：先照 Delete 删本机那一份（失败照旧报错，
// 不发起其它删除），再把删除带到 server 与执行端的副本（见 delete_propagation.go）。
// 别处删不掉不影响返回，只留一笔待删除。入站删除不走这里，走 Delete（决策 10）。
func (s *chatSvc) DeleteByUser(ctx context.Context, req *DeleteRequest) (*DeleteResponse, error) {
	// 删除前先读出对话身份与执行端：软删之后按主键就读不到了。
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	resp, err := s.Delete(ctx, req)
	if err != nil {
		return nil, err
	}
	if sess != nil {
		s.propagateDelete(ctx, sess, dispatch_svc.SelfOnce())
	}
	return resp, nil
}

// turnSettlePollInterval 是 cancelAndAwaitTurn 两次尝试拿会话锁之间的间隔。
const turnSettlePollInterval = 20 * time.Millisecond

// cancelAndAwaitTurn 取消会话在飞的那一轮，并等它收尾、放开会话锁之后才返回。
//
// CloseSessionEverywhere 只是尽力终止子进程；它返回时，仍在飞的那一轮的 goroutine
// 可能还在把收尾写入(assistant 消息/块、会话状态)落库——它从起手到收尾全程持有
// s.lockFor(sessionID)（见 acquireTurnGate / chat.go 的 defer lock.Unlock()）。借同一把
// 锁跟它串行：拿到锁即意味着它已经收尾完，清理才不会跟它的最后一次写入交错。
//
// 只等不取消不行：CloseSessionEverywhere 管不到的后端(builtin / remote / openclaw)上，
// 一轮在等工具审批或一段很长的回答时，删除会一直挂着。每次拿不到锁都重新取消一次——
// 起手的同步段已经占住锁、却还没登记控制柄时，前一次取消会扑空。ctx 结束就不再等：
// 会话行已经软删，重试会重新走到这里和后面的清理。
func (s *chatSvc) cancelAndAwaitTurn(ctx context.Context, sessionID int64) error {
	lock := s.lockFor(sessionID)
	for !lock.TryLock() {
		if control, ok := s.takeActiveTurn(sessionID); ok && control != nil && control.cancel != nil {
			control.cancel()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(turnSettlePollInterval):
		}
	}
	lock.Unlock()
	return nil
}

// MarkSessionRead 推进会话 last_read_at 到至少 req.Timestamp (unix ms)。
// Timestamp <= 0 时改用 time.Now()。repo 层 MarkRead 自带「仅当新 ts 严格大于旧值时
// 才写入」的单调语义，所以乱序到达的 stream-done 不会把已读时间冲回旧值。
func (s *chatSvc) MarkSessionRead(ctx context.Context, req *MarkSessionReadRequest) (*MarkSessionReadResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	ts := req.Timestamp
	if ts <= 0 {
		ts = time.Now().UnixMilli()
	}
	if err := chat_repo.Session().MarkRead(ctx, req.SessionID, ts); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	return &MarkSessionReadResponse{}, nil
}

func (s *chatSvc) EnsureSession(ctx context.Context, req *EnsureSessionRequest) (*EnsureSessionResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	switch req.Purpose {
	case SessionPurposeSubagentCall:
		return s.createSubagentSession(ctx, req)
	case SessionPurposeUserChat:
		return s.createUserChatSession(ctx, req)
	default:
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
}

// createUserChatSession 建一个普通用户会话(每次新建)。与 createSubagentSession 同形, 唯一区别:
// Purpose 留空 —— 这是用户在侧栏可见、可继续对话的正常会话, 不是隐藏的隔离子会话。
// 供 ! 命令在「新会话占位态」(还没 sessionId)先坐实会话, 之后命令有 cwd 可解析、卡片有 transcript 可渲染;
// 也供 agrctl send 派发可见会话。
func (s *chatSvc) createUserChatSession(ctx context.Context, req *EnsureSessionRequest) (*EnsureSessionResponse, error) {
	if req.AgentID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	permissionMode := s.launchPermissionMode(ctx, req.AgentID, req.EngineProfileID)
	sess := &chat_entity.Session{
		AgentID:                req.AgentID,
		ProjectID:              req.ProjectID,
		PermissionMode:         permissionMode,
		PermissionModeAtLaunch: permissionMode,
		Title:                  strings.TrimSpace(req.Title),
		AgentStatus:            "idle",
		Status:                 consts.ACTIVE,
		// Purpose 留空 = 普通用户会话。
	}
	if err := chat_repo.Session().Create(ctx, sess); err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("agentId", req.AgentID))
	}
	if s.emitter != nil {
		s.emitter.Emit(ctx, SessionsChangedEvent, sess.ID)
	}
	return &EnsureSessionResponse{SessionID: sess.ID, Created: true}, nil
}

// createSubagentSession 为子 agent 调用建一个全新的一次性隔离会话(每次新建)。
// 不做幂等复用 —— 每次 agent_call 都要干净的隔离上下文。
func (s *chatSvc) createSubagentSession(ctx context.Context, req *EnsureSessionRequest) (*EnsureSessionResponse, error) {
	if req.AgentID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	permissionMode := s.launchPermissionMode(ctx, req.AgentID, req.EngineProfileID)
	sess := &chat_entity.Session{
		AgentID:                req.AgentID,
		ProjectID:              req.ProjectID,
		Purpose:                chat_entity.SessionPurposeSubagent,
		PermissionMode:         permissionMode,
		PermissionModeAtLaunch: permissionMode,
		Title:                  strings.TrimSpace(req.Title),
		AgentStatus:            "idle",
		Status:                 consts.ACTIVE,
	}
	if err := chat_repo.Session().Create(ctx, sess); err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("agentId", req.AgentID))
	}
	return &EnsureSessionResponse{SessionID: sess.ID, Created: true}, nil
}

// launchPermissionMode 解析新建会话的默认权限模式:engineProfileID>0 时按这条会话会钉住的
// 那份引擎配置,否则按 agent 生效的那份。只做轻量只读解析(引擎配置 → CreatePermissionMode),
// 不做 provider/gateway 可聊性校验 —— 那些属于 send 起手时的职责。解析不出(agent/后端缺失或
// 后端无权限模式概念)时返回空串, 由 runtime 首轮回填 at_launch 兜底。
func (s *chatSvc) launchPermissionMode(ctx context.Context, agentID, engineProfileID int64) string {
	profile, err := s.newSessionEngineProfile(ctx, agentID, engineProfileID)
	if err != nil || profile == nil {
		return ""
	}
	mode, err := ipc.CreatePermissionMode(ctx, engine_profile_entity.NewBackend(profile, ""), "")
	if err != nil {
		return ""
	}
	return mode
}

// newSessionEngineProfile 是新会话起手用的引擎配置:点名了就是那份,否则是 agent 生效的那份。
func (s *chatSvc) newSessionEngineProfile(
	ctx context.Context, agentID, engineProfileID int64,
) (*engine_profile_entity.EngineProfile, error) {
	if engineProfileID > 0 {
		return engine_profile_repo.EngineProfile().Find(ctx, engineProfileID)
	}
	a, err := agent_repo.Agent().Find(ctx, agentID)
	if err != nil || a == nil {
		return nil, err
	}
	return sessionengine.Effective(ctx, a)
}
