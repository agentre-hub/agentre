package chat_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
)

// validateDraftCLIModel 在建行前拒绝矛盾或不支持的草稿选择。
func validateDraftCLIModel(ctx context.Context, req *SendRequest, be *engine_profile_entity.Backend) error {
	if !chat_entity.ValidCLIModelChoice(req.CLIModelMode, req.CLIModel) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if req.CLIModelMode == "" {
		return nil
	}
	if req.ProviderKey != "" || req.ModelKey != "" || be.LLMProviderKey != "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, ok := agentruntime.RuntimeFor(engine_profile_entity.BackendType(be.Type)).(agentruntime.CLIModelSetter); !ok {
		return agentruntime.ErrUnsupported
	}
	return nil
}

func applySessionCLIModel(req *agentruntime.RunRequest, sess *chat_entity.Session) {
	req.CLIModelMode, req.CLIModel = sess.CLIModelMode, sess.CLIModel
}

// refreshCLIModelChoice 自动续轮不能复用上一轮开始时的选择快照。
func refreshCLIModelChoice(ctx context.Context, sess *chat_entity.Session) error {
	if sess.ID <= 0 {
		return nil
	}
	latest, err := chat_repo.Session().Find(ctx, sess.ID)
	if err != nil {
		return err
	}
	if latest == nil {
		return i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	sess.CLIModelMode, sess.CLIModel = latest.CLIModelMode, latest.CLIModel
	sess.ProviderKey, sess.ModelKey = latest.ProviderKey, latest.ModelKey
	return nil
}

// cliModelDeviation 按 CLI 目录解析别名后再比较，不能把 sonnet 与完整 ID 的正常映射报成偏离。
// CLI 报的正是所选值时不算偏离（codex 的 id 与 model 可以不同，线程模型记的是下发的 id）。
// 目录读不到（catalogKnown=false）时无从解析别名，不猜，不追加提示。
func cliModelDeviation(req agentruntime.RunRequest, actual string, models []agentruntime.CLIModel, catalogKnown bool) *blocks.NoticeBlock {
	if req.CLIModelMode != agentruntime.CLIModelModeFixed || actual == "" || actual == req.CLIModel || !catalogKnown {
		return nil
	}
	expected := req.CLIModel
	for _, model := range models {
		if model.Value == req.CLIModel && model.ModelID != "" {
			expected = model.ModelID
			break
		}
	}
	if expected == actual {
		return nil
	}
	text, _ := json.Marshal(view.ProviderNotice{Kind: view.NoticeKindCLIModelDeviation, CLIModel: req.CLIModel, ActualModel: actual})
	return &blocks.NoticeBlock{Level: "warning", Text: string(text)}
}

// hasModelFallbackNotice 报告这一轮是否已经提示过安全拦截切换模型。提示过就不必再追加一条
// 「所选模型未生效」说同一件事。
func hasModelFallbackNotice(bs []blocks.ContentBlock) bool {
	for _, b := range bs {
		notice, ok := b.(*blocks.NoticeBlock)
		if !ok {
			continue
		}
		if p, ok := view.DecodeProviderNotice(notice.Text); ok && p.Kind == agentruntime.ModelFallbackNoticeKind {
			return true
		}
	}
	return false
}

// cliModelStateReader 取这条会话 CLI 模型账的读侧。远端只看本机已开着的那条连接
// （pairedDeviceID 是调用方已解析好的配对行，0 = 本机没配对那台设备），不为打开会话
// 拨号、占池引用或改执行归属；与 remotePendingSessionWaiters 不同，轮间 lease 已还给池
// 也照样读那条连接上的 runtime（peekRemoteRuntime）—— 账在轮末记下，用户正是在轮与轮
// 之间看 pill。没有连接时交 nil，pill 不猜实际模型。
func (s *chatSvc) cliModelStateReader(ctx context.Context, be *engine_profile_entity.Backend, sessionID, pairedDeviceID int64) agentruntime.CLIModelStateReader {
	var runner agentruntime.Runtime
	if backendTargetsRemote(be) {
		if pairedDeviceID <= 0 {
			return nil
		}
		if rt := s.peekRemoteRuntime(pairedDeviceID); rt != nil {
			runner = rt
		}
	} else if r, err := s.selectRunner(ctx, be, sessionID); err == nil {
		runner = r
	}
	reader, _ := runner.(agentruntime.CLIModelStateReader)
	return reader
}

// cliModelPending 判这条会话的 CLI 模型选择是否还挂着没落到进程上（pill 的「挂起」
// 与排队消息是否留给下一轮同用这一处）。
func cliModelPending(state agentruntime.CLIModelState, sess *chat_entity.Session, be *engine_profile_entity.Backend) bool {
	wanted := agentruntime.CLIModelChoiceValue(sess.CLIModelMode, sess.CLIModel, be.DefaultModel)
	return state.Active && state.AppliedValue != wanted && sess.ProviderKey == "" && be.LLMProviderKey == ""
}

// queuedSteerMode 定下一条排队消息请求的送达方式。Pi 会自己在本轮里消费插话：轮中切了
// 模型之后再插进去就跑在旧模型上，所以切换还挂着时改成留给下一轮（与手动发送同一保证：开轮
// 前先应用挂起的模型）。
func queuedSteerMode(
	ctx context.Context, runner agentruntime.Runtime, sess *chat_entity.Session,
	be *engine_profile_entity.Backend, mode agentruntime.DeliveryMode,
) agentruntime.DeliveryMode {
	if !be.IsPiAgent() || backendTargetsRemote(be) || (mode != "" && mode != agentruntime.DeliverInsert) {
		return mode
	}
	if reader, ok := runner.(agentruntime.CLIModelStateReader); ok && cliModelPending(reader.CLIModelState(ctx, sess.ID), sess, be) {
		return agentruntime.DeliverAfterTurn
	}
	return mode
}

func (s *chatSvc) modelChoiceLock(id int64) *sync.Mutex {
	v, _ := s.modelChoiceLocks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// SetChatSessionCLIModel 空闲先经 CLI 确认再落库，轮中只保存下一轮的选择。
func (s *chatSvc) SetChatSessionCLIModel(ctx context.Context, req *SetChatSessionCLIModelRequest) (*SetChatSessionCLIModelResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	mode, value := strings.TrimSpace(req.Mode), strings.TrimSpace(req.Value)
	if !chat_entity.ValidCLIModelChoice(mode, value) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	lk := s.modelChoiceLock(req.SessionID)
	lk.Lock()
	defer lk.Unlock()
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	be, err := sessionProviderBackend(ctx, sess)
	if err != nil {
		return nil, err
	}
	// 已绑供应商的后端不显示 CLI 段，也不能经直接调用绕过。
	if be.LLMProviderKey != "" {
		return nil, agentruntime.ErrUnsupported
	}
	runner, release, err := s.selectTurnRunner(ctx, sess, be)
	if err != nil {
		return nil, err
	}
	defer release()
	setter, ok := runner.(agentruntime.CLIModelSetter)
	if !ok {
		return nil, agentruntime.ErrUnsupported
	}
	if sess.CLIModelMode == mode && sess.CLIModel == value && sess.ProviderKey == "" && sess.ModelKey == "" {
		return &SetChatSessionCLIModelResponse{Mode: mode, Value: value}, nil
	}
	next := agentruntime.CLIModelChoiceValue(mode, value, be.DefaultModel)
	applied := false
	// 从供应商目标切回 CLI 须走下一轮的启动身份边界，不能在旧网关进程上换模型。
	if sess.AgentStatus != "running" && sess.AgentStatus != "waiting" && sess.ProviderKey == "" {
		applyErr := setter.SetCLIModel(ctx, sess.ID, next)
		applied = applyErr == nil
		if err := applyErr; err != nil && !errors.Is(err, agentruntime.ErrNoActiveTurn) {
			logger.Ctx(ctx).Warn("chat_svc.SetChatSessionCLIModel: CLI rejected model", zap.Int64("sessionId", sess.ID), zap.Error(err))
			return nil, err
		}
	}
	if err := chat_repo.Session().UpdateCLIModel(ctx, sess.ID, mode, value); err != nil {
		if applied {
			previous := agentruntime.CLIModelChoiceValue(sess.CLIModelMode, sess.CLIModel, be.DefaultModel)
			if rollbackErr := setter.SetCLIModel(context.WithoutCancel(ctx), sess.ID, previous); rollbackErr != nil {
				logger.Ctx(ctx).Error("chat_svc.SetChatSessionCLIModel: rollback failed", zap.Int64("sessionId", sess.ID), zap.Error(rollbackErr))
			}
		}
		return nil, operationFailedWithCause(ctx, err)
	}
	sess.CLIModelMode, sess.CLIModel = mode, value
	sess.ProviderKey, sess.ModelKey = "", ""
	logger.Ctx(ctx).Info("chat_svc.SetChatSessionCLIModel: session model switched", zap.Int64("sessionId", sess.ID), zap.String("mode", mode), zap.String("model", value))
	s.appendSessionNotice(ctx, sess, be, "chat_svc.SetChatSessionCLIModel", view.EncodeCLIModelSwitch(mode, value))
	return &SetChatSessionCLIModelResponse{Mode: mode, Value: value}, nil
}
