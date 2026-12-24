package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent"
	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/agents/provider/providertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

const modelWait = 10 * time.Second

// fakeModel 是由用例一步步驱动的模型：每个请求都停在 next 里，等用例说怎么答。
type fakeModel struct {
	requests chan *modelCall
	cur      *modelCall
}

// modelTurn 是一轮里用的 provider。finishing 之后这一轮剩下的请求都直接收尾。
type modelTurn struct {
	*providertest.Mock
	model     *fakeModel
	finishing atomic.Bool
}

type modelCall struct {
	turn  *modelTurn
	ctx   context.Context
	req   *provider.CompletionRequest
	reply chan []provider.StreamChunk
}

func installFakeModel(t *testing.T) *fakeModel {
	t.Helper()
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	m := &fakeModel{requests: make(chan *modelCall, 64)}
	SetBuiltinProviderBuilderForTest(func(*llm_provider_entity.LLMProvider) (provider.Provider, error) {
		return &modelTurn{Mock: providertest.New(), model: m}, nil
	})
	t.Cleanup(ResetBuiltinProviderBuilderForTest)
	return m
}

var finalReply = []provider.StreamChunk{{ContentDelta: "done"}, {FinishReason: provider.FinishStop}}

func (p *modelTurn) ChatStream(ctx context.Context, req *provider.CompletionRequest) (<-chan provider.StreamChunk, error) {
	call := &modelCall{turn: p, ctx: ctx, req: req, reply: make(chan []provider.StreamChunk, 1)}
	if p.finishing.Load() {
		call.reply <- finalReply
	} else {
		p.model.requests <- call
	}
	out := make(chan provider.StreamChunk)
	go func() {
		defer close(out)
		var chunks []provider.StreamChunk
		select {
		case chunks = <-call.reply:
		case <-ctx.Done():
			return
		}
		for _, c := range chunks {
			select {
			case out <- c:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// next 等下一个请求，之后的 reply 都答它。
func (m *fakeModel) next(t *testing.T) *modelCall {
	t.Helper()
	select {
	case m.cur = <-m.requests:
		return m.cur
	case <-time.After(modelWait):
		t.Fatal("the model got no request")
		return nil
	}
}

func (m *fakeModel) callTools(calls ...[2]string) {
	chunks := make([]provider.StreamChunk, 0, len(calls)+2)
	chunks = append(chunks, provider.StreamChunk{ContentDelta: "working"})
	for i, c := range calls {
		chunks = append(chunks, provider.StreamChunk{ToolCallDelta: &provider.ToolCallDelta{Index: i, ID: "call-" + c[0] + c[1], Name: c[0], ArgsDelta: c[1]}})
	}
	m.cur.reply <- append(chunks, provider.StreamChunk{FinishReason: provider.FinishToolCalls})
}

func bash(command string) [2]string {
	args, _ := json.Marshal(map[string]string{"command": command})
	return [2]string{"bash", string(args)}
}

// lastUsers 是请求末尾那几条连着的用户消息：这一步新读到的输入。
func (c *modelCall) lastUsers() steertest.Message {
	var texts []string
	var out steertest.Message
	msgs := c.req.Messages
	for i := len(msgs) - 1; i >= 0 && msgs[i].Role == provider.RoleUser; i-- {
		text := msgs[i].Content
		for _, part := range msgs[i].MultiContent {
			text += part.Text
			if part.Image != nil {
				out.Images++
			}
		}
		texts = append([]string{text}, texts...)
	}
	out.Text = strings.Join(texts, "\n")
	return out
}

func (c *modelCall) toolResults() string {
	var out []string
	for _, m := range c.req.Messages {
		if m.Role == provider.RoleTool {
			out = append(out, m.Content)
		}
	}
	return strings.Join(out, "\n")
}

func (m *fakeModel) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	return m.next(t).lastUsers()
}

func (m *fakeModel) ReadInserted(t *testing.T) steertest.Message {
	t.Helper()
	m.callTools([2]string{"ls", `{}`})
	return m.next(t).lastUsers()
}

// TakeNow 让模型接着要跑一条很久的命令：「立即」不能等它。
func (m *fakeModel) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	m.callTools(bash("sleep 60"))
	return m.next(t).lastUsers()
}

// Spend 让当前请求带着用量答完,接着去跑一个工具,停在下一个请求上。
func (m *fakeModel) Spend(t *testing.T, input int64) {
	t.Helper()
	m.cur.reply <- []provider.StreamChunk{
		{ToolCallDelta: &provider.ToolCallDelta{ID: "spend", Name: "ls", ArgsDelta: `{}`}},
		{FinishReason: provider.FinishToolCalls, Usage: &provider.Usage{PromptTokens: int(input)}},
	}
	m.next(t)
}

func (m *fakeModel) Finish(*testing.T) {
	m.cur.turn.finishing.Store(true)
	m.cur.reply <- finalReply
}

func (m *fakeModel) Fail(*testing.T) {
	m.cur.reply <- []provider.StreamChunk{{Err: errors.New("model unavailable")}}
}

func (m *fakeModel) Stopped(t *testing.T) {
	t.Helper()
	select {
	case <-m.cur.ctx.Done():
	case <-time.After(modelWait):
		t.Fatal("the turn was not canceled")
	}
}

func steerTestRequest(t *testing.T) agentruntime.RunRequest {
	return agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 7, Type: "builtin", LLMProviderKey: "key-11"}},
		Provider:  &llm_provider_entity.LLMProvider{ID: 11, Type: string(llm_provider_entity.TypeAnthropic)},
		Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "key-11", ProviderType: string(llm_provider_entity.TypeAnthropic), ModelID: "claude-test"},
		AgentID:   99,
		SessionID: 42,
		UserText:  "work",
		Cwd:       t.TempDir(),
	}
}

func TestSteerContract(t *testing.T) {
	steertest.Run(t, func(t *testing.T) steertest.Fixture {
		return steertest.Fixture{Runtime: New(), Peer: installFakeModel(t), Request: steerTestRequest(t)}
	})
}

// 每次模型调用恰好记一笔,不论这一轮正常结束、停给重发、被用户停下还是出错。
func TestUsage_WhileMessagesAreDelivered(t *testing.T) {
	steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
		return steertest.Fixture{Runtime: New(), Peer: installFakeModel(t), Request: steerTestRequest(t)}
	}, nil)
}

func TestDeliveryProfile(t *testing.T) {
	assert.Equal(t, agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{
			agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow,
		},
		NowKeepsCommands: true,
		WithdrawInserted: true,
		Receipts:         true,
		ImagesMidTurn:    true,
	}, New().DeliveryProfile(42))
}

// steerTurn 是一轮在跑的对话；事件由后台抽干。
type steerTurn struct {
	r      *Runtime
	model  *fakeModel
	result *agentruntime.RunResult
	cwd    string
	done   chan struct{}

	mu       sync.Mutex
	consumed []agentruntime.ConsumedSteer
}

func startSteerTurn(t *testing.T) *steerTurn {
	t.Helper()
	turn := &steerTurn{r: New(), model: installFakeModel(t), done: make(chan struct{})}
	req := steerTestRequest(t)
	turn.cwd = req.Cwd
	events, result, err := turn.r.Run(context.Background(), req)
	require.NoError(t, err)
	turn.result = result
	go func() {
		defer close(turn.done)
		for ev := range events {
			if sc, ok := ev.(agentruntime.SteerConsumed); ok {
				turn.mu.Lock()
				turn.consumed = append(turn.consumed, sc.Steers...)
				turn.mu.Unlock()
			}
		}
	}()
	turn.model.next(t)
	return turn
}

func (s *steerTurn) steer(t *testing.T, id string, mode agentruntime.DeliveryMode) agentruntime.SteerReceipt {
	t.Helper()
	receipt, err := s.r.Steer(context.Background(), 42, agentruntime.SteerRequest{QueuedID: id, Text: "text-" + id, Mode: mode})
	require.NoError(t, err)
	return receipt
}

func (s *steerTurn) change(t *testing.T, id string, mode agentruntime.DeliveryMode) agentruntime.SteerReceipt {
	t.Helper()
	receipt, err := s.r.ChangeSteerMode(context.Background(), 42, id, mode)
	require.NoError(t, err)
	return receipt
}

func (s *steerTurn) wait(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(modelWait):
		t.Fatal("the turn did not end")
	}
}

func (s *steerTurn) reported() []agentruntime.ConsumedSteer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]agentruntime.ConsumedSteer(nil), s.consumed...)
}

func (s *steerTurn) drainIDs() []string {
	batch := s.r.DrainPending(context.Background(), 42)
	ids := make([]string, 0, len(batch))
	for _, st := range batch {
		ids = append(ids, st.QueuedID)
	}
	return ids
}

// 带图片的插话：文字和图片一起进当前轮，回执原样带回这条消息。
func TestSteerInsert_CarriesTextAndImagesAndReportsTheMessageOnce(t *testing.T) {
	s := startSteerTurn(t)
	req := agentruntime.SteerRequest{
		QueuedID: "m", Text: "look",
		Blocks: []blocks.ContentBlock{
			&blocks.TextBlock{Text: "look"},
			blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte("png")}},
		},
		SurfaceReplies: []agentruntime.SurfaceReply{{Digest: "d"}},
	}
	receipt, err := s.r.Steer(context.Background(), 42, req)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true,
	}, receipt)

	s.model.callTools([2]string{"ls", `{}`})
	msgs := s.model.next(t).req.Messages
	last := msgs[len(msgs)-1]
	assert.Equal(t, provider.RoleUser, last.Role)
	require.Len(t, last.MultiContent, 2)
	assert.Equal(t, "look", last.MultiContent[0].Text)
	assert.Equal(t, []byte("png"), last.MultiContent[1].Image.Inline)
	// 模型还没回一个字，回执就该到了：排队条靠它撤下这一条。
	require.Eventually(t, func() bool { return len(s.reported()) == 1 }, modelWait, time.Millisecond)

	s.model.Finish(t)
	s.wait(t)
	assert.Equal(t, []agentruntime.ConsumedSteer{req.Consumed()}, s.reported())
	assert.Empty(t, s.drainIDs())
}

// 「立即」只让 bash 让路，别的工具照常等它结束。
func TestSteerNow_WaitsForOtherTools(t *testing.T) {
	s := startSteerTurn(t)
	s.model.callTools([2]string{"subagent", `{"type":"explore","description":"d","prompt":"look around"}`})
	sub := s.model.next(t)
	require.Contains(t, sub.lastUsers().Text, "look around", "the subagent asks the model itself")
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true,
	}, s.steer(t, "m", agentruntime.DeliverNow))
	select {
	case <-s.model.requests:
		t.Fatal("the running tool was not waited for")
	case <-time.After(200 * time.Millisecond):
	}
	sub.reply <- []provider.StreamChunk{{ContentDelta: "found it"}, {FinishReason: provider.FinishStop}}

	got := s.model.next(t)
	assert.Contains(t, got.toolResults(), "found it")
	assert.Equal(t, "text-m", got.lastUsers().Text)
	s.model.Finish(t)
	s.wait(t)
}

func TestChangeSteerMode(t *testing.T) {
	t.Run("insert to after_turn takes it out of the running turn", func(t *testing.T) {
		s := startSteerTurn(t)
		s.steer(t, "m", agentruntime.DeliverInsert)
		assert.Equal(t, agentruntime.SteerReceipt{
			Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true,
		}, s.change(t, "m", agentruntime.DeliverAfterTurn))
		assert.Empty(t, s.model.ReadInserted(t).Text)
		s.model.Finish(t)
		s.wait(t)
		assert.Empty(t, s.reported())
		assert.Equal(t, []string{"m"}, s.drainIDs())
	})
	t.Run("after_turn to insert joins the running turn", func(t *testing.T) {
		s := startSteerTurn(t)
		s.steer(t, "m", agentruntime.DeliverAfterTurn)
		assert.Equal(t, agentruntime.DeliverInsert, s.change(t, "m", agentruntime.DeliverInsert).Mode)
		assert.Equal(t, "text-m", s.model.ReadInserted(t).Text)
		s.model.Finish(t)
		s.wait(t)
		assert.Len(t, s.reported(), 1)
		assert.Empty(t, s.drainIDs())
	})
	t.Run("insert to now stops waiting for the command", func(t *testing.T) {
		s := startSteerTurn(t)
		s.steer(t, "m", agentruntime.DeliverInsert)
		assert.Equal(t, agentruntime.DeliverNow, s.change(t, "m", agentruntime.DeliverNow).Mode)
		assert.Equal(t, "text-m", s.model.TakeNow(t).Text)
		s.model.Finish(t)
		s.wait(t)
		assert.Len(t, s.reported(), 1)
	})
}

// 这一轮用完步数就结束了，没有请求能带上它：排到下一轮的最前面。
func TestSteerInsert_MissedByTheTurnGoesFirstInTheNextOne(t *testing.T) {
	s := startSteerTurn(t)
	const maxSteps = 30 // cago 的默认步数上限
	for range maxSteps - 1 {
		s.model.ReadInserted(t)
	}
	s.steer(t, "later", agentruntime.DeliverAfterTurn)
	s.steer(t, "missed", agentruntime.DeliverInsert)
	s.model.callTools([2]string{"ls", `{}`})
	s.wait(t)

	require.NoError(t, s.result.StopErr)
	assert.Empty(t, s.reported())
	assert.Equal(t, []string{"missed", "later"}, s.drainIDs())
}

// 当前轮已经不收了、却还没收完尾：消息留给下一轮，不丢也不报错。
func TestSteer_WhileTheTurnIsClosingWaitsForTheNextOne(t *testing.T) {
	r := New()
	turn := newBuiltinActive(&fakeSteerable{steerErr: agent.ErrSteerNoActiveTurn}, nil, nil)
	r.register(42, turn)
	for id, mode := range map[string]agentruntime.DeliveryMode{"inserted": agentruntime.DeliverInsert, "urgent": agentruntime.DeliverNow} {
		receipt, err := r.Steer(context.Background(), 42, agentruntime.SteerRequest{QueuedID: id, Text: id, Mode: mode})
		require.NoError(t, err)
		assert.True(t, receipt.Cancellable)
		assert.False(t, receipt.CanSendNow)
	}
	_, err := r.ChangeSteerMode(context.Background(), 42, "inserted", agentruntime.DeliverNow)
	require.ErrorIs(t, err, agentruntime.ErrUnsupported)

	r.closeTurn(42, turn, true)
	batch := r.DrainPending(context.Background(), 42)
	require.Len(t, batch, 1, "「立即」的先走")
	assert.Equal(t, "urgent", batch[0].QueuedID)
	batch = r.DrainPending(context.Background(), 42)
	require.Len(t, batch, 1)
	assert.Equal(t, "inserted", batch[0].QueuedID)
}

// 交回一批之后、下一轮登记之前到的消息也接得住；下一轮起不来时一起作废。
func TestSteer_BetweenTurns(t *testing.T) {
	s := startSteerTurn(t)
	s.steer(t, "a", agentruntime.DeliverAfterTurn)
	s.model.Finish(t)
	s.wait(t)
	require.Equal(t, []string{"a"}, s.drainIDs())
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
	}, s.steer(t, "b", agentruntime.DeliverNow))

	_, _, err := s.r.Run(context.Background(), agentruntime.RunRequest{SessionID: 42})
	require.Error(t, err)
	assert.Empty(t, s.drainIDs())
	_, err = s.r.Steer(context.Background(), 42, agentruntime.SteerRequest{QueuedID: "c", Text: "c"})
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// 停止之后、这一轮收完尾之前到的消息没有轮可去。
func TestSteer_RefusedOnceStopped(t *testing.T) {
	r := New()
	turn := newBuiltinActive(&fakeSteerable{}, nil, func() {})
	r.register(42, turn)
	_, err := r.Abort(context.Background(), 42, 0)
	require.NoError(t, err)
	_, err = r.Steer(context.Background(), 42, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// 跑着工具时停止也按中止收场，与模型正在回话时一致。
func TestAbort_DuringAToolEndsAsAborted(t *testing.T) {
	s := startSteerTurn(t)
	s.model.callTools(bash("sleep 60"))
	time.Sleep(50 * time.Millisecond)
	_, err := s.r.Abort(context.Background(), 42, 0)
	require.NoError(t, err)
	s.wait(t)
	assert.ErrorIs(t, s.result.StopErr, agentruntime.ErrAborted)
}
