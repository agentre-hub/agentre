package handlers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

func setupPluginTurn(t *testing.T) (*CtlSessions, *turnTranscript, *memTranscript, *eventSink) {
	t.Helper()
	ctl := NewCtlSessions(func() string { return "http://127.0.0.1:9999" }).
		WithAnswerAuth(func(context.Context) error { return nil })
	ctl.bind(runtimeSessionID(ctlTestConversation), "fp-owner", ctlTestConversation, DesktopCtlSession{}, false)

	mem := &memTranscript{assistant: &transcript_entity.Message{ID: 7, SessionID: 11, Role: "assistant", BlocksJSON: "[]"}}
	sink := &eventSink{}
	h := NewRuntimeHandlers(RuntimeDeps{
		Transcript: mem,
		Ctl:        ctl,
		NotifyFor:  func(devicefp.Initiator) NotifierPort { return sink },
	})
	em := h.newEmitterFor(context.Background(), ctlTestConversation, "fp-owner")
	scribe, _, _ := h.beginTranscript(em, "", nil, transcript.UserSource{}, 0)
	require.NotNil(t, scribe)
	return ctl, scribe, mem, sink
}

// Given agentred 正在跑一轮会话，插件发起审批请求，
// When  外部经 ToolApprovalAnswerRequest 以四选 / 旧 allow / 非法值 / 重复作答，
// Then  首次回答生效、未开放的 session/always 降级为 once、二次回答报错、持久帧带 decision/offers/answered_by。
func TestCtlSessions_RequestPluginApproval_FourChoicesAndWireFrames(t *testing.T) {
	for _, tc := range []struct {
		name       string
		offers     []string
		req        *agentrewire.ToolApprovalAnswerRequest
		wantKind   agenttool.DecisionKind
		wantStatus string
	}{
		{
			name:       "四选 session",
			req:        &agentrewire.ToolApprovalAnswerRequest{ConversationId: ctlTestConversation, RequestId: "p-1", Decision: "session"},
			wantKind:   agenttool.DecisionSession,
			wantStatus: "approved",
		},
		{
			name:       "四选 always",
			req:        &agentrewire.ToolApprovalAnswerRequest{ConversationId: ctlTestConversation, RequestId: "p-1", Decision: "always"},
			wantKind:   agenttool.DecisionAlways,
			wantStatus: "approved",
		},
		{
			name:       "旧客户端 allow=true 映射为 once",
			req:        &agentrewire.ToolApprovalAnswerRequest{ConversationId: ctlTestConversation, RequestId: "p-1", Allow: true},
			wantKind:   agenttool.DecisionOnce,
			wantStatus: "approved",
		},
		{
			name:       "旧客户端 allow=false 映射为 deny",
			req:        &agentrewire.ToolApprovalAnswerRequest{ConversationId: ctlTestConversation, RequestId: "p-1", Allow: false},
			wantKind:   agenttool.DecisionDeny,
			wantStatus: "denied",
		},
		{
			name:       "未开放 always 时降级为 once",
			offers:     []string{"once", "deny"},
			req:        &agentrewire.ToolApprovalAnswerRequest{ConversationId: ctlTestConversation, RequestId: "p-1", Decision: "always"},
			wantKind:   agenttool.DecisionOnce,
			wantStatus: "approved",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctl, _, _, notifier := setupPluginTurn(t)
			ctx := context.Background()

			type result struct {
				dec agenttool.Decision
				err error
			}
			resCh := make(chan result, 1)
			go func() {
				dec, err := ctl.RequestPluginApproval(ctx, ctlTestConversation, agenttool.PluginApprovalRequest{
					RequestID:    "p-1",
					PluginSyncID: "plg-gh",
					PluginName:   "GitHub",
					PluginIcon:   "gh.svg",
					ToolName:     "create_pr",
					ToolInput:    map[string]any{"title": "fix"},
					Offers:       tc.offers,
				})
				resCh <- result{dec, err}
			}()

			require.Eventually(t, func() bool {
				return len(ctl.PendingApprovals(ctlTestConversation)) == 1
			}, time.Second, 5*time.Millisecond)
			assert.Equal(t, agenttool.KeyPlugin, ctl.PendingApprovals(ctlTestConversation)[0].Kind)

			_, err := ctl.AnswerToolApproval(ctx, tc.req)
			require.NoError(t, err)
			// 先到先得，第二次回答报 no pending approval。
			_, err = ctl.AnswerToolApproval(ctx, tc.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "no pending tool approval")

			got := <-resCh
			require.NoError(t, got.err)
			assert.Equal(t, tc.wantKind, got.dec.Kind)
			assert.Empty(t, ctl.PendingApprovals(ctlTestConversation))

			// 持久帧含 ToolApprovalRequested(带插件归属与 offers) 与 ToolApprovalResolved(带 decision)。
			var sawReq *agentruntime.ToolApprovalRequested
			var sawRes *agentruntime.ToolApprovalResolved
			for _, ev := range notifier.snapshot() {
				switch ev := ev.(type) {
				case agentruntime.ToolApprovalRequested:
					cp := ev
					sawReq = &cp
				case agentruntime.ToolApprovalResolved:
					cp := ev
					sawRes = &cp
				}
			}
			require.NotNil(t, sawReq)
			assert.Equal(t, "plg-gh", sawReq.PluginSyncID)
			assert.Equal(t, "GitHub", sawReq.PluginName)
			assert.Equal(t, "gh.svg", sawReq.PluginIcon)
			if len(tc.offers) > 0 {
				assert.Equal(t, tc.offers, sawReq.Offers)
			} else {
				assert.Equal(t, agenttool.PluginApprovalOffers(), sawReq.Offers)
			}
			require.NotNil(t, sawRes)
			assert.Equal(t, tc.wantStatus, sawRes.Status)
			assert.Equal(t, string(tc.wantKind), sawRes.Decision)
		})
	}

	t.Run("非法 decision 返回 CodeInvalidParams", func(t *testing.T) {
		ctl, _, _, _ := setupPluginTurn(t)
		_, err := ctl.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
			ConversationId: ctlTestConversation, RequestId: "p-bad", Decision: "unknown",
		})
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, protorpc.CodeInvalidParams, rpcErr.Code)
	})
}

func TestCtlSessions_RequestPluginApproval_ExpireOnCancelOrTurnFinish(t *testing.T) {
	t.Run("ctx 取消置为 expired", func(t *testing.T) {
		ctl, _, _, notifier := setupPluginTurn(t)
		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)
		go func() {
			_, err := ctl.RequestPluginApproval(ctx, ctlTestConversation, agenttool.PluginApprovalRequest{
				RequestID: "p-cancel", PluginSyncID: "p1", PluginName: "P", ToolName: "t",
			})
			errCh <- err
		}()
		require.Eventually(t, func() bool { return len(ctl.PendingApprovals(ctlTestConversation)) == 1 }, time.Second, 5*time.Millisecond)
		cancel()
		require.ErrorIs(t, <-errCh, context.Canceled)

		var sawExpired bool
		for _, ev := range notifier.snapshot() {
			if ev, ok := ev.(agentruntime.ToolApprovalResolved); ok && ev.RequestID == "p-cancel" && ev.Status == "expired" {
				sawExpired = true
			}
		}
		assert.True(t, sawExpired)
	})

	t.Run("轮次收口置为 expired 并唤醒", func(t *testing.T) {
		ctl, scribe, _, _ := setupPluginTurn(t)

		errCh := make(chan error, 1)
		go func() {
			_, err := ctl.RequestPluginApproval(context.Background(), ctlTestConversation, agenttool.PluginApprovalRequest{
				RequestID: "p-end", PluginSyncID: "p1", PluginName: "P", ToolName: "t",
			})
			errCh <- err
		}()
		require.Eventually(t, func() bool { return len(ctl.PendingApprovals(ctlTestConversation)) == 1 }, time.Second, 5*time.Millisecond)
		scribe.finish(context.Background(), wire.RunResultDoneFrame{})
		require.ErrorIs(t, <-errCh, ErrToolApprovalExpired)
	})
}

func TestCtlSessions_AppendPluginPageAndNotice(t *testing.T) {
	ctl, _, _, notifier := setupPluginTurn(t)
	ctx := context.Background()

	// 超出 1 MiB 拒绝，不落块不发帧。
	err := ctl.AppendPluginPage(ctx, ctlTestConversation, transcriptblocks.PluginPageBlock{
		PluginSyncID: "plg-db", PluginName: "数据库", Tool: "query", CallID: "c-big",
		HTML: strings.Repeat("a", transcriptblocks.MaxPluginPageHTMLBytes+1),
	})
	require.ErrorIs(t, err, transcriptblocks.ErrPluginPageTooLarge)
	assert.Empty(t, notifier.snapshot())

	// 合法 notice 与 page 落块并推出持久帧。
	require.NoError(t, ctl.AppendPluginNotice(ctx, ctlTestConversation, transcriptblocks.PluginNoticeBlock{
		PluginSyncID: "plg-gh", PluginName: "GitHub", State: "needs_config", Reason: "缺少令牌",
	}))
	require.NoError(t, ctl.AppendPluginPage(ctx, ctlTestConversation, transcriptblocks.PluginPageBlock{
		PluginSyncID: "plg-db", PluginName: "数据库", Tool: "query", CallID: "c-1",
		HTML:       "<div>ok</div>",
		ResultJSON: json.RawMessage(`{"rows":1}`),
		Domains:    []string{"cdn.example.com"},
	}))

	var sawNotice bool
	var sawPage bool
	for _, ev := range notifier.snapshot() {
		switch ev := ev.(type) {
		case agentruntime.PluginNotice:
			if ev.PluginSyncID == "plg-gh" && ev.Reason == "缺少令牌" {
				sawNotice = true
			}
		case agentruntime.PluginPage:
			if ev.PluginSyncID == "plg-db" && ev.HTML == "<div>ok</div>" {
				sawPage = true
			}
		}
	}
	assert.True(t, sawNotice)
	assert.True(t, sawPage)
}

func TestCardAnswer_AgentredUserSourceAndSteerSource(t *testing.T) {
	pbAns := &agentrewire.CardAnswer{
		Digest: "sha256:d1", Index: 3, Action: "go", ButtonText: "提交", ValuesJson: []byte(`{"x":1}`),
	}
	src := userSourceFor(&agentrewire.RuntimeRunRequest{
		SourceDevice: "fp-web", SourceDeviceName: "Web", CardAnswer: pbAns,
	})
	require.NotNil(t, src.CardAnswer)
	assert.Equal(t, "sha256:d1", src.CardAnswer.Digest)
	assert.Equal(t, 3, src.CardAnswer.Index)
	assert.JSONEq(t, `{"x":1}`, string(src.CardAnswer.ValuesJSON))

	// SteerSource 只带 CardAnswer（Peer/Name 为空）时也能盖回 ConsumedSteer。
	store := &memSteerSource{m: map[string]SteerSourceEntry{}}
	store.Record("q-card", SteerSourceEntry{CardAnswer: protowire.CardAnswerFromProto(pbAns)})
	sc := stampSteerSources(store, agentruntime.SteerConsumed{
		Steers: []agentruntime.ConsumedSteer{{QueuedID: "q-card", Text: "提交"}},
	})
	require.Len(t, sc.Steers, 1)
	require.NotNil(t, sc.Steers[0].CardAnswer)
	assert.Equal(t, "sha256:d1", sc.Steers[0].CardAnswer.Digest)
}

type memSteerSource struct {
	m map[string]SteerSourceEntry
}

func (s *memSteerSource) Record(id string, e SteerSourceEntry) { s.m[id] = e }
func (s *memSteerSource) Consume(id string) (SteerSourceEntry, bool) {
	e, ok := s.m[id]
	delete(s.m, id)
	return e, ok
}
func (s *memSteerSource) Forget(id string) { delete(s.m, id) }

// Given agentred 上有一张挂起的审批卡，远端对端（设备名 box-b）通过 TOOL_APPROVAL_ANSWER 线协议作答，
// When  请求带 answered_by、留空、超长含控制字符、或仅空白控制字符，
// Then  非空时清洗后作为卡片 AnsweredBy（覆盖对端设备名），空或清洗后为空时沿用对端设备名 box-b。
func TestCtlSessions_AnswerToolApproval_AnsweredByRoundTrip(t *testing.T) {
	cases := []struct {
		name           string
		answeredBy     string
		wantAnsweredBy string
	}{
		{
			name:           "插件跨设备作答携带署名",
			answeredBy:     "Telegram · Alice",
			wantAnsweredBy: "Telegram · Alice",
		},
		{
			name:           "人类作答留空时退回对端设备名",
			answeredBy:     "",
			wantAnsweredBy: "box-b",
		},
		{
			name:           "裁剪空白、剔除控制字符并按 200 rune 截断",
			answeredBy:     "  \x00" + strings.Repeat("甲", 195) + "\r\n\t" + strings.Repeat("乙", 20) + "\x7f  ",
			wantAnsweredBy: strings.Repeat("甲", 195) + strings.Repeat("乙", 5),
		},
		{
			name:           "仅空白与控制字符视为留空退回对端设备名",
			answeredBy:     " \t\r\n\x00\x1f ",
			wantAnsweredBy: "box-b",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctl, _, _, notifier := setupPluginTurn(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			reg := protorpc.NewRegistry()
			protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER),
				func() *agentrewire.ToolApprovalAnswerRequest { return &agentrewire.ToolApprovalAnswerRequest{} },
				ctl.AnswerToolApproval,
			)
			cEnd, sEnd := relaypeer.Pipe()
			client := protorpc.NewConn(protorpc.NewPayloadFrameConn(cEnd), protorpc.NewRegistry())
			server := protorpc.NewConn(protorpc.NewPayloadFrameConn(sEnd), reg)
			server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "sha256:box-b", DeviceName: "box-b"})
			go client.Serve(ctx)
			go server.Serve(ctx)
			t.Cleanup(func() {
				_ = client.Close()
				_ = server.Close()
			})

			resCh := make(chan agenttool.Decision, 1)
			go func() {
				dec, err := ctl.RequestPluginApproval(ctx, ctlTestConversation, agenttool.PluginApprovalRequest{
					RequestID:    "p-ans",
					PluginSyncID: "plg-gh",
					PluginName:   "GitHub",
					ToolName:     "create_pr",
				})
				if err == nil {
					resCh <- dec
				}
			}()
			require.Eventually(t, func() bool {
				return len(ctl.PendingApprovals(ctlTestConversation)) == 1
			}, time.Second, 5*time.Millisecond)

			err := protorpc.CallMessage(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER),
				&agentrewire.ToolApprovalAnswerRequest{
					ConversationId: ctlTestConversation,
					RequestId:      "p-ans",
					Allow:          true,
					AnsweredBy:     tc.answeredBy,
				}, &agentrewire.ToolApprovalAnswerResponse{})
			require.NoError(t, err)

			dec := <-resCh
			assert.Equal(t, tc.wantAnsweredBy, dec.AnsweredBy)

			var sawRes *agentruntime.ToolApprovalResolved
			for _, ev := range notifier.snapshot() {
				if r, ok := ev.(agentruntime.ToolApprovalResolved); ok {
					cp := r
					sawRes = &cp
				}
			}
			require.NotNil(t, sawRes)
			assert.Equal(t, tc.wantAnsweredBy, sawRes.AnsweredBy)
		})
	}
}
