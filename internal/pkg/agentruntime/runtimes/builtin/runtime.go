// Package builtin 是 in-process agent runtime,通过 cago agents/app/coding 跑工具
// 循环,emit sealed agentruntime.Event。本包 init() 时把 *Runtime 注册到
// agentruntime.RuntimeFor。
package builtin

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cago-frame/agents/agent"
	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/app/coding"
	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentprovider"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/shellloc"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

var defaultRuntime = New()

func init() {
	agentruntime.RegisterRuntime(engine_profile_entity.TypeBuiltin, defaultRuntime)
}

// builtinEffectiveModel 统一模型解析规则(builtin 版):#26 会话级模型覆盖已移除,
// effectiveModel 取执行侧解析结果(EffectiveLLMConfig v1 seam)的 ModelID。builtin
// 强制要求绑 provider (Run 里 nil 检查),且 backend 无默认模型字段(DefaultModel
// 仅 claudecode 用)。
func builtinEffectiveModel(req agentruntime.RunRequest) string {
	return req.EffectiveModelID()
}

// builtinProviderBuilder 是 agentprovider.Build 的间接引用;测试时换成 fake provider,
// 避免真打 LLM 网络。
var builtinProviderBuilder = func(p *llm_provider_entity.LLMProvider) (provider.Provider, error) {
	return agentprovider.Build(p)
}

// SetBuiltinProviderBuilderForTest 仅供单测用。
func SetBuiltinProviderBuilderForTest(b func(*llm_provider_entity.LLMProvider) (provider.Provider, error)) {
	builtinProviderBuilder = b
}

// ResetBuiltinProviderBuilderForTest 恢复默认。
func ResetBuiltinProviderBuilderForTest() {
	builtinProviderBuilder = func(p *llm_provider_entity.LLMProvider) (provider.Provider, error) {
		return agentprovider.Build(p)
	}
}

type builtinActive struct {
	sessionID int64
	runner    builtinSteerable
	// backgroundCommands 把正在跑的前台 bash 命令转成后台任务,交回任务编号;没有可转的交空。
	backgroundCommands func() []string
	// inserted 是进了 runner 队列、还没报告读到的消息,按编号。以下三个字段由 Runtime.mu 护着。
	inserted map[string]agentruntime.SteerRequest
	// yielding 表示已经有协程在替「立即」的消息让路,见 yieldStepLocked。
	yielding bool
	// stopped 表示用户停止了这一轮。
	stopped bool
	// cancel 取消本轮 turn 的 ctx。Run 用 context.WithCancel 派生 turnCtx 给
	// runner.Send,cago 的 LLM 调用监听 ctx 退出。Abort 通过它解锁阻塞读。
	cancel context.CancelFunc
	// turnToken 本会话当前活跃轮的 per-turn token(决策 1):每轮 Run 入口递增,值随
	// RunResult 暴露给 chat_svc。Abort(turnToken!=0) 只在该 token 仍是当前活跃轮时
	// 才中断,否则 stale no-op。builtin 每会话同时至多一轮、只有用户轮。
	turnToken atomic.Uint64
	// done 在本轮的收尾协程(含关闭 runner / 应用、即 bash 命令已结束)退出后关闭,
	// CloseAllSessions 靠它等轮次真正结束。
	done chan struct{}
}

func newBuiltinActive(runner builtinSteerable, backgroundCommands func() []string, cancel context.CancelFunc) *builtinActive {
	return &builtinActive{
		runner: runner, backgroundCommands: backgroundCommands, cancel: cancel,
		inserted: map[string]agentruntime.SteerRequest{}, done: make(chan struct{}),
	}
}

// Runtime in-process cago runtime 实现。
type Runtime struct {
	mu     sync.Mutex
	active map[int64]*builtinActive
	// turns 是所有在跑的轮次,含 SessionID<=0 的(它们不进 active);宿主收尾时据此取消并等待。
	turns map[*builtinActive]struct{}
	// held 是等下一轮的消息,由 mu 护着。
	held *agentruntime.NextTurnSteers
	// locations 按会话给工具事件标上所在目录(builtin 没有结构化位置信号,从 bash 命令
	// 文本识别)。
	locations shellloc.Registry
}

// New 构造一个新 Runtime。
func New() *Runtime {
	// cago 的 bash 工具每次调用都是新进程、cwd 固定在会话工作目录:cd 只作用于它所在的那次调用。
	return &Runtime{
		active:    map[int64]*builtinActive{},
		turns:     map[*builtinActive]struct{}{},
		held:      agentruntime.NewNextTurnSteers(engine_profile_entity.TypeBuiltin),
		locations: shellloc.Registry{Fresh: true},
	}
}

// CloseSession 在会话被删除时由释放广播调到(agentruntime.CloseSessionEverywhere):
// builtin 没有常驻子进程,只丢掉这条会话的位置跟踪与排着的消息。
func (r *Runtime) CloseSession(_ context.Context, sessionID int64) {
	r.mu.Lock()
	r.held.Forget(sessionID)
	r.mu.Unlock()
	r.locations.Forget(sessionID)
}

// CloseAllSessions 在宿主收尾(退出应用 / 停止 agentred)时取消每一个在跑的轮次,并等它们
// 结束 —— 轮次结束时才算它启动的 bash 命令(各自一个进程组)已经被现有的取消机制收掉。
// 含 SessionID<=0 的轮次(不进 active 表,Abort 够不着)。ctx 到期就不再等。
func (r *Runtime) CloseAllSessions(ctx context.Context) {
	r.mu.Lock()
	turns := make([]*builtinActive, 0, len(r.turns))
	for a := range r.turns {
		turns = append(turns, a)
	}
	r.mu.Unlock()

	for _, a := range turns {
		if a.cancel != nil {
			a.cancel()
		}
	}
	for _, a := range turns {
		select {
		case <-a.done:
		case <-ctx.Done():
			return
		}
	}
}

// Capabilities 返回 builtin runtime 的能力矩阵。
//
// 见 runtime_test.go 的 TestBuiltinCapabilities 注释:steer / cancel / drain / abort
// 是 in-process 单 provider 模式天生支持的;fork_session 也成立 —— 重新生成 /
// 编辑与分叉都靠重建历史,转录就在库里,分叉只是复制到分叉点的转录。其它 cap
// 都不参与。
func (r *Runtime) Capabilities() capability.Capabilities {
	return capability.Capabilities{
		Set: map[capability.Capability]bool{
			capability.CapSteer:       true,
			capability.CapCancelSteer: true,
			capability.CapDrainSteer:  true,
			capability.CapAbort:       true,
			capability.CapImageInput:  true,
			// 力度直接交给 cago runner 的模型参数(见 Run 里的 ReasoningEffort 分支)。
			capability.CapReasoningEffort: true,
			// 没有常驻 provider 会话要派生:历史全在仓库里。
			capability.CapForkSession: true,
		},
	}
}

// Abort 中止当前正在跑的 turn:
//  1. 清空所有还没读到的消息,之后这一轮不再收;
//  2. cancel turnCtx —— cago Runner.Send 监听 ctx,events channel 关闭,drain
//     goroutine 退出。
//
// turnToken 语义(决策 1):0 = 中断当前活跃轮;非 0 = 仅当该轮仍是当前活跃轮才中断,
// 否则 stale no-op。builtin 只有用户轮,被中断轮类型恒为 userTurn。
//
// 幂等;并发安全。
func (r *Runtime) Abort(_ context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	r.mu.Lock()
	a := r.active[sessionID]
	if a == nil {
		r.mu.Unlock()
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	if turnToken != 0 && a.turnToken.Load() != turnToken {
		r.mu.Unlock()
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}
	a.stopped = true
	if a.runner != nil {
		a.withdraw("")
	}
	r.held.Withdraw(sessionID, "")
	r.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

func (r *Runtime) register(sessionID int64, a *builtinActive) {
	r.mu.Lock()
	a.sessionID = sessionID
	r.turns[a] = struct{}{}
	if sessionID > 0 {
		r.active[sessionID] = a
		r.held.EndHandoff(sessionID)
	}
	r.mu.Unlock()
}

// Run in-process 跑一轮 cago agent;emit 新 sealed agentruntime.Event。
//
// 事件处理:
//   - 用 translate() 把 cago agent.Event 翻成 0/1 个 sealed Event;
//   - 同安全点连续到达的多帧 SteerConsumed 在 Run() 层合并(per Part 0 §1.10),
//     保持单批 emit 的 wire 行为(避免下游被迫处理多条窄帧)。
//
// chat history 由 chat_svc 透传,cago Session 无持久化,所以每轮 LoadConversation
// 重建。
func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	events, result, err := r.run(ctx, req)
	if err != nil {
		r.dropHeld(req.SessionID)
	}
	return events, result, err
}

func (r *Runtime) run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, nil, err
	}
	if req.Backend == nil {
		return nil, nil, fmt.Errorf("agentruntime/runtimes/builtin: nil backend")
	}
	if req.Provider == nil {
		return nil, nil, fmt.Errorf("agentruntime/runtimes/builtin: nil provider")
	}
	p, err := builtinProviderBuilder(req.Provider)
	if err != nil {
		logger.Ctx(ctx).Error("builtin runtime: provider builder failed",
			zap.Int64("sessionID", req.SessionID),
			zap.String("providerType", req.Provider.Type),
			zap.String("model", req.EffectiveModelID()), zap.Error(err))
		return nil, nil, err
	}

	cwd := req.Cwd
	if cwd == "" {
		cwd, err = agentruntime.ResolveAgentCwd(req.AgentID, req.AgentSyncID)
		if err != nil {
			logger.Ctx(ctx).Error("builtin runtime: agent cwd resolve failed",
				zap.Int64("sessionID", req.SessionID),
				zap.Int64("agentID", req.AgentID), zap.Error(err))
			return nil, nil, err
		}
	}

	out := make(chan agentruntime.Event, 32)
	meter := newCallMeter(p, req.Provider.Type, func(e usage.Entry) {
		out <- agentruntime.UsageReported{Entries: []usage.Entry{e}}
	})
	opts := []coding.Option{markSubagentCalls()}
	if sys := strings.TrimSpace(req.SystemPrompt); sys != "" {
		opts = append(opts, coding.AppendSystem(sys))
	}
	if model := builtinEffectiveModel(req); model != "" {
		opts = append(opts, coding.WithModel(model))
	}
	if eff := req.Backend.ReasoningEffort; eff != "" {
		opts = append(opts, coding.WithThinking(&provider.ThinkingConfig{
			Effort: provider.ThinkingEffort(eff),
		}))
	}
	sysApp, err := coding.New(ctx, meter, cwd, opts...)
	if err != nil {
		logger.Ctx(ctx).Error("builtin runtime: coding.New failed",
			zap.Int64("sessionID", req.SessionID),
			zap.String("cwd", cwd), zap.Error(err))
		return nil, nil, err
	}

	history := historyMessages(req.History)
	convID := req.ProviderSessionID
	if convID == "" {
		convID = fmt.Sprintf("builtin-%d", req.SessionID)
	}
	conv := agent.LoadConversation(convID, history)
	runner, err := sysApp.Agent().TryRunner(conv)
	if err != nil {
		logger.Ctx(ctx).Error("builtin runtime: TryRunner failed",
			zap.Int64("sessionID", req.SessionID),
			zap.String("convID", convID), zap.Error(err))
		_ = sysApp.Close(ctx)
		return nil, nil, err
	}

	turnCtx, cancelTurn := context.WithCancel(ctx)
	var events iter.Seq[agent.Event]
	var sendErr error
	if len(req.UserBlocks) > 0 {
		events, sendErr = runner.Send(turnCtx, "", agent.WithBlocks(valueBlocks(req.UserBlocks)...))
	} else {
		events, sendErr = runner.Send(turnCtx, req.UserText)
	}
	if sendErr != nil {
		logger.Ctx(ctx).Error("builtin runtime: runner.Send failed",
			zap.Int64("sessionID", req.SessionID), zap.Error(sendErr))
		cancelTurn()
		_ = runner.Close()
		_ = sysApp.Close(ctx)
		return nil, nil, sendErr
	}
	logger.Ctx(ctx).Info("builtin.Runtime: turn started",
		zap.Int64("sessionId", req.SessionID),
		zap.String("convID", convID),
		zap.Int("historyLen", len(history)))

	ba := newBuiltinActive(runner, sysApp.BackgroundRunning, cancelTurn)
	r.register(req.SessionID, ba)
	// 收尾可能恰好在上面的检查之后开始、且 CloseAllSessions 已经取过快照:登记之后再看一次,
	// 此时收尾标志必已先于快照置位,直接取消本轮,不让它漏网。
	if agentruntime.AdmitTurn() != nil {
		cancelTurn()
	}

	result := &agentruntime.RunResult{
		ProviderSessionID: convID,
		Model:             builtinEffectiveModel(req),
		TurnToken:         ba.turnToken.Add(1),
	}
	go func() {
		defer close(ba.done)
		defer close(out)
		defer func() { r.closeTurn(req.SessionID, ba, result.StopErr == nil && ctx.Err() == nil) }()
		defer meter.finish()
		defer cancelTurn()
		defer func() { _ = runner.Close() }()
		defer func() { _ = sysApp.Close(ctx) }()

		// steerBatch 收集同安全点的连续 SteerConsumed,一次性 flush 成单帧 emit:队列读空就
		// 发(宿主凭它撤下排队条,不等模型开口),最迟到下一个非 steer 事件。
		var steerBatch []agentruntime.ConsumedSteer
		flushSteers := func() {
			if len(steerBatch) == 0 {
				return
			}
			out <- agentruntime.SteerConsumed{Steers: steerBatch}
			steerBatch = nil
		}

		loc := r.locations.For(req.SessionID, cwd)
		for ev := range events {
			translated := translate(ev)
			for _, t := range translated {
				t = stampLocation(loc, t)
				if sc, ok := t.(agentruntime.SteerConsumed); ok {
					batchDone := false
					for _, st := range sc.Steers {
						st, batchDone = r.takeConsumed(ba, st)
						steerBatch = append(steerBatch, st)
					}
					if batchDone {
						flushSteers()
					}
					continue
				}
				flushSteers()
				out <- t
			}
			// 终态写回 *RunResult:Usage 在 EventTurnEnd 携带;StopErr 在
			// EventError(ErrorEvent 已经通过 translate 下发,这里只补 RunResult)或
			// EventCancelled(停止与退出应用都走取消,宿主据此不当成正常完成)。
			switch ev.Kind {
			case agent.EventTurnEnd:
				if ev.Usage != nil {
					result.Usage = ev.Usage
				}
			case agent.EventError:
				if ev.Error != nil {
					result.StopErr = ev.Error
				}
			case agent.EventCancelled:
				result.StopErr = agentruntime.ErrAborted
			}
		}
		flushSteers()
		logger.Ctx(ctx).Info("builtin.Runtime: turn completed",
			zap.Int64("sessionId", req.SessionID),
			zap.String("providerSessionId", result.ProviderSessionID),
			zap.String("model", result.Model),
			zap.Bool("usageAvailable", result.Usage != nil),
		)
	}()
	return out, result, nil
}

// historyMessages 把落库历史翻成喂给模型的对话。bash 调用落库的入参里带着
// shellloc.WorktreeAddKey —— 那是认领用的标记,模型从没发过它,喂回去之前去掉
// (换一份副本,不改落库的块)。
func historyMessages(in []agentruntime.HistoryMessage) []agent.Message {
	history := make([]agent.Message, 0, len(in))
	for _, h := range in {
		content := withoutLocationMarkers(h.Blocks)
		if agent.Role(h.Role) != agent.RoleAssistant {
			history = append(history, agent.Message{Role: agent.Role(h.Role), Content: content})
			continue
		}
		history = append(history, splitToolRounds(content)...)
	}
	return history
}

// splitToolRounds 把落库的一轮拆回模型当时看到的样子。落库时一轮是一条助手消息,工具调用与结果
// 交错排在里面;模型协议要的是「助手消息带调用,紧跟着每个结果各一条 tool 消息」,一条消息也只
// 放得下一个结果,不拆的话前面的调用就成了没有结果的,上游直接拒绝。
//
// 结果紧跟在发起它的那条之后,哪怕落库时排得更晚(并行调用先后返回)。
func splitToolRounds(content []blocks.ContentBlock) []agent.Message {
	results := map[string]blocks.ContentBlock{}
	for _, b := range content {
		if id, ok := toolResultID(b); ok {
			results[id] = b
		}
	}
	if len(results) == 0 {
		return []agent.Message{{Role: agent.RoleAssistant, Content: content}}
	}
	var out []agent.Message
	var cur []blocks.ContentBlock
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, agent.Message{Role: agent.RoleAssistant, Content: cur})
		for _, b := range cur {
			if id, ok := toolUseID(b); ok && results[id] != nil {
				out = append(out, agent.Message{Role: agent.RoleTool, Content: []blocks.ContentBlock{results[id]}})
			}
		}
		cur = nil
	}
	for _, b := range content {
		if _, ok := toolResultID(b); ok {
			flush()
			continue
		}
		cur = append(cur, b)
	}
	flush()
	return out
}

func toolUseID(b blocks.ContentBlock) (string, bool) {
	switch v := b.(type) {
	case blocks.ToolUseBlock:
		return v.ID, true
	case *blocks.ToolUseBlock:
		if v != nil {
			return v.ID, true
		}
	}
	return "", false
}

func toolResultID(b blocks.ContentBlock) (string, bool) {
	switch v := b.(type) {
	case blocks.ToolResultBlock:
		return v.ToolUseID, true
	case *blocks.ToolResultBlock:
		if v != nil {
			return v.ToolUseID, true
		}
	}
	return "", false
}

func withoutLocationMarkers(in []blocks.ContentBlock) []blocks.ContentBlock {
	var out []blocks.ContentBlock
	for i, b := range in {
		var tu blocks.ToolUseBlock
		switch v := b.(type) {
		case blocks.ToolUseBlock:
			tu = v
		case *blocks.ToolUseBlock:
			if v == nil {
				continue
			}
			tu = *v
		default:
			continue
		}
		if _, marked := tu.Input[shellloc.WorktreeAddKey]; !marked {
			continue
		}
		if out == nil {
			out = append(make([]blocks.ContentBlock, 0, len(in)), in...)
		}
		input := make(map[string]any, len(tu.Input)-1)
		for k, v := range tu.Input {
			if k != shellloc.WorktreeAddKey {
				input[k] = v
			}
		}
		tu.Input = input
		if _, ptr := b.(*blocks.ToolUseBlock); ptr {
			out[i] = &tu
		} else {
			out[i] = tu
		}
	}
	if out == nil {
		return in
	}
	return out
}
