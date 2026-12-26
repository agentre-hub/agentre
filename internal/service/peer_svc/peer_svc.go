package peer_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"

	"go.uber.org/zap"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"

	"github.com/agentre-hub/agentre/internal/peer"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// freshConversationID 为「在对端桌面端上新建一条对话」铸号(决策 1:发起端铸,
// 对端从不发号)。对端按「本机查无这条对话」判定新建,见 chat_svc.runFreshPeerSession。
// v7 全局唯一,从此不必再靠一个大随机数去躲开对端的自增主键。
func freshConversationID() (string, error) {
	return conversationid.New()
}

var defaultSvc PeerSvc

type service struct {
	dialer   Dialer
	emitter  Emitter
	self     FingerprintProvider
	agents   AgentLookup
	projects ProjectLookup

	mu    sync.Mutex
	conns map[devicefp.Carrier]*connEntry
	// queues 是每条对端会话最后发来的队列。断线时留着:界面仍显示最后看到的那份。
	queues map[sessionKey]PeerMessageQueue
}

type sessionKey struct {
	fingerprint    devicefp.Carrier
	conversationID string
}

type connEntry struct {
	out      *peer.Outbound
	sessions map[string]struct{}
}

// New 构造 peer_svc。Production wiring 在 internal/app（composition root）：dialer
// 是 server_svc.Server()、emitter 是 Wails EventsEmit 适配、self 是 remote_device_svc、
// agents/projects 是 agent_repo / project_repo 的单例。单测注入假 dialer + spy。
func New(dialer Dialer, emitter Emitter, self FingerprintProvider, agents AgentLookup, projects ProjectLookup) PeerSvc {
	return &service{
		dialer:   dialer,
		emitter:  emitter,
		self:     self,
		agents:   agents,
		projects: projects,
		conns:    map[devicefp.Carrier]*connEntry{},
		queues:   map[sessionKey]PeerMessageQueue{},
	}
}

// dialShort 拨一条到目标桌面端的短连接（list / run 用：连上、调一次、关掉）。
func (s *service) dialShort(ctx context.Context, fingerprint devicefp.Carrier) (*peer.Outbound, func(), error) {
	fp, err := s.selfFingerprint()
	if err != nil {
		return nil, nil, err
	}
	// fingerprint 是要连的那台桌面(承载者),fp 是本机在这条通道上出示的身份 ——
	// 对端会把它记成会话的发起方。两个相邻参数,两个不同的角色。
	c, err := s.dialer.DialDesktopRelay(ctx, fingerprint, devicefp.Initiator(fp))
	if err != nil {
		return nil, nil, err
	}
	return peer.NewOutbound(c, fingerprint), func() { _ = c.Close() }, nil
}

func (s *service) selfFingerprint() (devicefp.Carrier, error) {
	fp, err := s.self.DeviceFingerprint()
	if err != nil {
		return "", fmt.Errorf("peer_svc.selfFingerprint: read device fingerprint: %w", err)
	}
	return fp, nil
}

// ensureConn 取（或建）到一台远端桌面端的常驻连接。新建时挂上事件订阅：对端把
// attached 会话的 canonical 帧推回时，经 Emitter 按会话路由给前端。连接断掉后从表里
// 摘除，下次 Attach 重新拨号（断连重连语义，R11）。
func (s *service) ensureConn(ctx context.Context, fingerprint devicefp.Carrier) (*connEntry, error) {
	s.mu.Lock()
	if e, ok := s.conns[fingerprint]; ok {
		s.mu.Unlock()
		return e, nil
	}
	s.mu.Unlock()

	out, _, err := s.dialShort(ctx, fingerprint)
	if err != nil {
		return nil, err
	}
	out.HandleEvent(func(f wire.EventFrame) error {
		// 这里是**唯一**该把密封事件序列化成 JSON 的地方:再往前一步是 Wails
		// 事件,前端只吃 JSON。传输链路本身(daemon ↔ 桌面)全程走 Protobuf,
		// 不再经手中间那层 json.RawMessage。
		raw, err := json.Marshal(f.Event)
		if err != nil {
			return err
		}
		s.emitter.Emit(PeerEvent{
			Fingerprint:    fingerprint,
			ConversationID: f.ConversationID,
			Seq:            f.Seq,
			Preview:        f.Preview,
			Event:          raw,
		})
		return nil
	})
	out.HandleTurn(func(turn peer.TurnBoundary) {
		s.emitter.Emit(PeerEvent{
			Fingerprint: fingerprint, ConversationID: turn.ConversationID,
			Turn: &PeerTurn{Ended: turn.Ended, OK: turn.Ended && turn.StopErr == ""},
		})
	})
	out.HandleQueue(func(conversationID string, snapshot turnhandover.Snapshot) {
		queue := PeerMessageQueue{Fingerprint: fingerprint, ConversationID: conversationID, Snapshot: snapshot}
		s.mu.Lock()
		s.queues[sessionKey{fingerprint, conversationID}] = queue
		s.mu.Unlock()
		s.emitter.EmitQueue(queue)
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.conns[fingerprint]; ok {
		// 竞态输家：期间已有别人建好，关掉自己这条。
		_ = out.Close()
		return e, nil
	}
	e := &connEntry{out: out, sessions: map[string]struct{}{}}
	s.conns[fingerprint] = e
	go s.watchClosed(fingerprint, e, out.Closed())
	return e, nil
}

// watchClosed 在常驻中继连接断掉时把对应 entry 从表里摘除（引用不保留，下次重拨），并告诉前端哪几条
// 会话不再收到实时事件。本端自己关的（Detach / Close）先摘了 entry，不算断线。
func (s *service) watchClosed(fingerprint devicefp.Carrier, e *connEntry, closed <-chan struct{}) {
	<-closed
	var gone []string
	s.mu.Lock()
	if s.conns[fingerprint] == e {
		delete(s.conns, fingerprint)
		gone = slices.Sorted(maps.Keys(e.sessions))
	}
	s.mu.Unlock()
	if len(gone) > 0 {
		s.emitter.EmitDisconnected(PeerDisconnected{Fingerprint: fingerprint, ConversationIDs: gone})
	}
	logger.Default().Info("peer_svc.watchClosed: relay connection dropped",
		zap.String("fingerprint", string(fingerprint)))
}

func (s *service) ListSessions(ctx context.Context, req ListSessionsRequest) (*wire.SessionListResult, error) {
	if req.Fingerprint == "" {
		return nil, errors.New("peer_svc.ListSessions: empty fingerprint")
	}
	out, release, err := s.dialShort(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	defer release()
	return out.ListSessions(ctx, wire.SessionListParams{Cursor: req.Cursor, Limit: req.Limit})
}

func (s *service) RunFresh(ctx context.Context, req RunFreshRequest) (wire.RunAck, error) {
	if req.Fingerprint == "" {
		return wire.RunAck{}, errors.New("peer_svc.RunFresh: empty fingerprint")
	}
	images, err := chat_svc.EncodeSendImages(ctx, req.Images)
	if err != nil {
		return wire.RunAck{}, err
	}
	agent, err := s.agents.Find(ctx, req.AgentID)
	if err != nil {
		return wire.RunAck{}, err
	}
	if agent == nil {
		return wire.RunAck{}, fmt.Errorf("peer_svc.RunFresh: agent %d not found", req.AgentID)
	}
	cwd := ""
	if req.ProjectID > 0 {
		p, perr := s.projects.Find(ctx, req.ProjectID)
		if perr != nil {
			return wire.RunAck{}, perr
		}
		if p != nil && !p.LocalPathMissing {
			cwd = p.Path
		}
	}
	out, release, err := s.dialShort(ctx, req.Fingerprint)
	if err != nil {
		return wire.RunAck{}, err
	}
	defer release()
	fp, err := s.selfFingerprint()
	if err != nil {
		return wire.RunAck{}, err
	}
	conversationID, err := freshConversationID()
	if err != nil {
		return wire.RunAck{}, err
	}
	return out.RunFresh(ctx, wire.RunParams{
		ConversationID:      conversationID,
		AgentSyncID:         agent.SyncID,
		Cwd:                 cwd,
		Title:               req.Title,
		UserText:            req.UserText,
		UserBlocks:          images,
		PermissionMode:      req.PermissionMode,
		LLMProviderKey:      req.ProviderKey,
		LLMModelKey:         req.ModelKey,
		ReasoningEffort:     req.ReasoningEffort,
		CLIModelMode:        req.CLIModelMode,
		CLIModel:            req.CLIModel,
		EngineProfileSyncID: req.EngineProfileSyncID,
		// 本机的承载者身份在这里换角色:这一轮由本机**发起**交给对端桌面执行,
		// 对端会把它当发起方记在会话上,而不是当承载者去解析机器名。
		SourceDevice: devicefp.Initiator(fp),
	})
}

func (s *service) Attach(ctx context.Context, req AttachRequest) (*wire.SessionAttachResult, error) {
	e, err := s.ensureConn(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	result, err := e.out.Attach(ctx, wire.SessionAttachParams{ConversationID: req.ConversationID})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	e.sessions[req.ConversationID] = struct{}{}
	dropped := s.conns[req.Fingerprint] != e
	s.mu.Unlock()
	if dropped { // 应答一到连接就断了,watchClosed 那时还不认得这一条
		s.emitter.EmitDisconnected(PeerDisconnected{Fingerprint: req.Fingerprint, ConversationIDs: []string{req.ConversationID}})
	}
	return &result, nil
}

func (s *service) Pull(ctx context.Context, req PullRequest) (*wire.SessionPullResult, error) {
	e, err := s.ensureConn(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	result, err := e.out.Pull(ctx, wire.SessionPullParams{
		ConversationID: req.ConversationID,
		Cursor:         req.Cursor,
		Limit:          req.Limit,
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *service) Steer(ctx context.Context, req SteerRequest) (wire.SteerResult, error) {
	images, err := chat_svc.EncodeSendImages(ctx, req.Images)
	if err != nil {
		return wire.SteerResult{}, err
	}
	e, err := s.ensureConn(ctx, req.Fingerprint)
	if err != nil {
		return wire.SteerResult{}, err
	}
	receipt, err := e.out.Steer(ctx, wire.SteerParams{
		ConversationID: req.ConversationID, QueuedID: req.QueuedID, Text: req.Text, Mode: req.Mode, UserBlocks: images,
		SurfaceReplies: req.SurfaceReplies, SourceDeviceName: selfName(),
	})
	return receipt, queueError(ctx, err, code.ChatSteerUnsupported)
}

// selfName 是这台电脑的名字,对端据它标明消息从哪里来;取不到时对端只认得指纹。
func selfName() string {
	host, _ := os.Hostname()
	return host
}

// queueError 把对端对排队消息的拒绝说成本机会话的同一句：对端的原话随它自己的界面语言变，
// 前端按那几句认「已被 AI 读走」「这一轮已经结束」。对端没有答复,或它自己没等到会话
// 所在的 agentred 答复的,是结果未知。
func queueError(ctx context.Context, err error, unsupported int) error {
	var answered *rpcerror.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentruntime.ErrNoActiveTurn):
		return i18n.NewError(ctx, code.ChatSteerNoActive)
	case errors.Is(err, agentruntime.ErrSteerNotFound):
		return i18n.NewError(ctx, code.ChatCancelNotFound)
	case errors.Is(err, agentruntime.ErrUnsupported):
		return i18n.NewError(ctx, unsupported)
	case !errors.As(err, &answered), answered.Code == wire.ErrCodeOutcomeUnknown:
		return &unansweredError{cause: err}
	}
	return err
}

// unansweredError 是不知道执行端收没收到的那一类失败:带 RemoteRunnerConnectionLost 码,说明仍是原来那句。
type unansweredError struct{ cause error }

func (e *unansweredError) Error() string { return e.cause.Error() }

func (e *unansweredError) Unwrap() []error {
	return []error{&httputils.Error{Code: code.RemoteRunnerConnectionLost, Msg: e.cause.Error()}, e.cause}
}

// queueConn 同 ensureConn,给动对端队列的几个操作用。拨不通也算结果未知:上一次可能已经送达,只是应答
// 丢了。
func (s *service) queueConn(ctx context.Context, fingerprint devicefp.Carrier) (*connEntry, error) {
	e, err := s.ensureConn(ctx, fingerprint)
	if err != nil {
		return nil, &unansweredError{cause: err}
	}
	return e, nil
}

func (s *service) ChangeSteerMode(ctx context.Context, req ChangeSteerModeRequest) (wire.SteerResult, error) {
	e, err := s.queueConn(ctx, req.Fingerprint)
	if err != nil {
		return wire.SteerResult{}, err
	}
	receipt, err := e.out.Steer(ctx, wire.SteerParams{
		ConversationID: req.ConversationID, QueuedID: req.QueuedID, Mode: req.Mode, ChangeMode: true,
	})
	return receipt, queueError(ctx, err, code.ChatSteerUnsupported)
}

func (s *service) ClaimQueued(ctx context.Context, req ClaimQueuedRequest) (*chat_svc.ClaimQueuedMessagesResponse, error) {
	e, err := s.queueConn(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	claim := chat_svc.ClaimQueuedMessagesRequest{Scope: req.Scope, IDs: req.IDs, Discard: req.Discard}
	msgs, err := turnhandover.ClaimAll(req.ClaimID, func(claimID string) (turnhandover.Claimed, error) {
		claim.ClaimID = claimID
		got, err := e.out.ClaimQueued(ctx, req.ConversationID, claim)
		if err != nil {
			err = queueError(ctx, err, code.ChatCancelUnsupported)
			logger.Ctx(ctx).Warn("peer_svc.ClaimQueued: claim failed",
				zap.String("conversationId", req.ConversationID), zap.String("scope", string(req.Scope)), zap.Error(err))
		}
		return got, err
	}, func(err error) bool {
		var unanswered *unansweredError
		return errors.As(err, &unanswered)
	})
	if err != nil {
		return nil, err
	}
	return &chat_svc.ClaimQueuedMessagesResponse{Messages: chat_svc.ClaimedMessagesOf(msgs)}, nil
}

func (s *service) MessageQueue(fingerprint devicefp.Carrier, conversationID string) *PeerMessageQueue {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue, ok := s.queues[sessionKey{fingerprint, conversationID}]
	if !ok {
		return nil
	}
	return &queue
}

func (s *service) Capabilities(ctx context.Context, req CapabilitiesRequest) (*SessionCapabilities, error) {
	e, err := s.ensureConn(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	result, err := e.out.Capabilities(ctx, wire.CapabilitiesParams{ConversationID: req.ConversationID, BackendType: req.BackendType})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(result.Capabilities.Set))
	for name, enabled := range result.Capabilities.Set {
		if enabled {
			names = append(names, string(name))
		}
	}
	slices.Sort(names)
	return &SessionCapabilities{Capabilities: names, Delivery: result.Delivery}, nil
}

func (s *service) SubmitAnswer(ctx context.Context, req SubmitAnswerRequest) (*wire.PeerSessionControlResult, error) {
	e, err := s.ensureConn(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	answers := make([]agentruntime.AskAnswer, 0, len(req.Answers))
	for _, a := range req.Answers {
		answers = append(answers, agentruntime.AskAnswer{
			QuestionIndex: a.QuestionIndex,
			Labels:        a.Labels,
			OtherText:     a.OtherText,
		})
	}
	result, err := e.out.SubmitAnswer(ctx, wire.SubmitAnswerParams{
		ConversationID: req.ConversationID,
		RequestID:      req.RequestID,
		Answers:        answers,
		Skipped:        req.Skipped,
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *service) SubmitToolPermission(ctx context.Context, req SubmitToolPermissionRequest) (*wire.PeerSessionControlResult, error) {
	e, err := s.ensureConn(ctx, req.Fingerprint)
	if err != nil {
		return nil, err
	}
	result, err := e.out.SubmitToolPermission(ctx, wire.SubmitToolPermissionParams{
		ConversationID:     req.ConversationID,
		RequestID:          req.RequestID,
		Allow:              req.Allow,
		AlwaysAllowSession: req.AlwaysAllowSession,
		DenyReason:         req.DenyReason,
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *service) Detach(ctx context.Context, fingerprint devicefp.Carrier, conversationID string) error {
	s.mu.Lock()
	delete(s.queues, sessionKey{fingerprint, conversationID})
	e, ok := s.conns[fingerprint]
	if !ok {
		s.mu.Unlock()
		return nil
	}
	delete(e.sessions, conversationID)
	if len(e.sessions) > 0 {
		s.mu.Unlock()
		return nil
	}
	delete(s.conns, fingerprint)
	s.mu.Unlock()
	_ = e.out.Close()
	logger.Default().Info("peer_svc.Detach: last session detached, relay connection closed",
		zap.String("fingerprint", string(fingerprint)), zap.String("conversationId", conversationID))
	return nil
}

func (s *service) Close() error {
	s.mu.Lock()
	conns := s.conns
	s.conns = map[devicefp.Carrier]*connEntry{}
	s.mu.Unlock()
	var firstErr error
	for _, e := range conns {
		if err := e.out.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
