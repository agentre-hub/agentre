package chat_svc

import (
	"context"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
)

// resolveContextWindow 是会话此刻应展示的上下文长度(token):
//
//  1. sess.ContextWindow:后端自己报出来的;
//  2. cfg.ContextWindow:供应商模型的那一个 —— 用户填的,留空时取模型资料。它就是启动参数里
//     带给后端的数字,所以用量条与压缩上限说的是同一件事;
//  3. 模型资料里 model(此刻在跑的、否则最近一次回复实际用的模型,见 currentModel)的长度:没绑供应商的会话走到这里;
//  4. 都没有 → 0,不显示用量条。
func resolveContextWindow(sess *chat_entity.Session, cfg *agentruntime.EffectiveLLMConfig, model string) int {
	if sess != nil && sess.ContextWindow > 0 {
		return sess.ContextWindow
	}
	if cfg != nil && cfg.ContextWindow > 0 {
		return cfg.ContextWindow
	}
	return llmcatalog.ContextWindow(0, model)
}

// latestAssistantModel 反向扫描,取最近一条带模型 id 的 assistant 消息;都没有时返回空串。
func latestAssistantModel(msgs []*chat_entity.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i]; m != nil && m.Role == "assistant" && m.Model != "" {
			return m.Model
		}
	}
	return ""
}

// currentModel 是会话此刻在跑的模型:在跑的那一轮已经报过就是它 —— 消息上的要等收尾才写 ——
// 否则是最近一条回复的。
func (s *chatSvc) currentModel(sessionID int64, msgs []*chat_entity.Message) string {
	s.contextWindows.mu.Lock()
	live := s.contextWindows.turns[sessionID]
	s.contextWindows.mu.Unlock()
	if live != nil {
		return live.model
	}
	return latestAssistantModel(msgs)
}

// liveContextWindows 记着此刻哪些轮显示的是**查出来的**长度(后端没有自己的数字)。前端以流里
// 收到的数字为准,模型资料一换就要给这些流补发一次。
type liveContextWindows struct {
	mu    sync.Mutex
	turns map[int64]*liveContextWindow
}

type liveContextWindow struct {
	stream string
	sess   chat_entity.Session // 解析供应商用的快照;轮次的 goroutine 仍在改原来那一份
	be     *engine_profile_entity.Backend
	model  string
	shown  int
}

// 一个进程一份资料,只登记一次;换过服务实例时按当时注册的那个算。
var _ = llmcatalog.Default().OnChange(func() {
	if s, ok := defaultChat.(*chatSvc); ok && s != nil {
		s.refreshLiveContextWindows(context.Background())
	}
})

// takeContextWindow 接住一条上下文长度上报。后端没有自己的数字、只说了在跑什么模型时:以前存的
// 实测值作废,按供应商模型与模型资料解析出来的长度发给前端,但不写进会话行 —— 那一列只放后端
// 实测。报告是否已处理;后端自己的数字(Tokens > 0)照旧交给 dispatcher 落库与呈现。
func (s *chatSvc) takeContextWindow(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, stream string, ev agentruntime.Event,
) bool {
	report, ok := ev.(agentruntime.ContextWindowUpdated)
	if !ok {
		return false
	}
	if report.Tokens > 0 {
		s.dropLiveContextWindow(sess.ID)
		return false
	}
	if report.Model == "" {
		return true
	}
	if err := (contextWindowWriterAdapter{}).WriteContextWindow(context.WithoutCancel(ctx), sess, 0); err != nil {
		logger.Ctx(ctx).Warn("chat_svc: clear stale context window failed", zap.Int64("sessionId", sess.ID), zap.Error(err))
	}
	live := &liveContextWindow{stream: stream, sess: *sess, be: be, model: report.Model}
	s.contextWindows.mu.Lock()
	if s.contextWindows.turns == nil {
		s.contextWindows.turns = map[int64]*liveContextWindow{}
	}
	s.contextWindows.turns[sess.ID] = live
	s.contextWindows.mu.Unlock()
	s.showLiveContextWindow(ctx, live)
	return true
}

// dropLiveContextWindow 在轮次收尾、或后端给出自己的数字时撤掉登记。
func (s *chatSvc) dropLiveContextWindow(sessionID int64) {
	s.contextWindows.mu.Lock()
	defer s.contextWindows.mu.Unlock()
	delete(s.contextWindows.turns, sessionID)
}

func (s *chatSvc) refreshLiveContextWindows(ctx context.Context) {
	s.contextWindows.mu.Lock()
	turns := make([]*liveContextWindow, 0, len(s.contextWindows.turns))
	for _, live := range s.contextWindows.turns {
		turns = append(turns, live)
	}
	s.contextWindows.mu.Unlock()
	for _, live := range turns {
		s.showLiveContextWindow(ctx, live)
	}
}

// showLiveContextWindow 解析并发出一次。解析要读库,不占着锁;发送时再确认这一轮还登记着,
// 免得数字落进已经收尾的流。
func (s *chatSvc) showLiveContextWindow(ctx context.Context, live *liveContextWindow) {
	prov, _ := s.resolveEffectiveProvider(ctx, &live.sess, live.be)
	cfg, _ := s.effectiveLLMForTurn(ctx, prov, sessionModelKeyFor(&live.sess, live.be, prov))
	tokens := resolveContextWindow(&live.sess, cfg, live.model)

	s.contextWindows.mu.Lock()
	defer s.contextWindows.mu.Unlock()
	if s.contextWindows.turns[live.sess.ID] != live || tokens <= 0 || tokens == live.shown {
		return
	}
	live.shown = tokens
	(&dispatcherEmitter{svc: s}).Emit(ctx, live.stream, map[string]any{
		"kind": "session_status", "sessionStatus": map[string]any{"contextWindow": tokens},
	})
}
