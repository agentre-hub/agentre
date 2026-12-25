package chat_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// Given 一轮在跑的会话收到插件审批请求，
// When  用户分别以 once / session / always / deny 回答，且第二次回答同一请求，
// Then  首次回答生效并落块（含 plugin 元数据、offers、decision、answeredBy），二次回答失败。
func TestRequestPluginApproval_FourChoicesAndFirstWins(t *testing.T) {
	for _, tc := range []struct {
		name       string
		offers     []string
		answer     agenttool.Decision
		wantKind   agenttool.DecisionKind
		wantStatus string
	}{
		{
			name:       "允许一次",
			answer:     agenttool.Decision{Kind: agenttool.DecisionOnce, AnsweredBy: "桌面端"},
			wantKind:   agenttool.DecisionOnce,
			wantStatus: "approved",
		},
		{
			name:       "本会话都允许",
			answer:     agenttool.Decision{Kind: agenttool.DecisionSession, AnsweredBy: "Telegram · Alice"},
			wantKind:   agenttool.DecisionSession,
			wantStatus: "approved",
		},
		{
			name:       "以后都允许",
			answer:     agenttool.Decision{Kind: agenttool.DecisionAlways, AnsweredBy: "控制台"},
			wantKind:   agenttool.DecisionAlways,
			wantStatus: "approved",
		},
		{
			name:       "拒绝",
			answer:     agenttool.Decision{Kind: agenttool.DecisionDeny, AnsweredBy: "飞书 · Bob"},
			wantKind:   agenttool.DecisionDeny,
			wantStatus: "denied",
		},
		{
			name:       "未开放 session/always 时降级为 once",
			offers:     []string{"once", "deny"},
			answer:     agenttool.Decision{Kind: agenttool.DecisionAlways, AnsweredBy: "桌面端"},
			wantKind:   agenttool.DecisionOnce,
			wantStatus: "approved",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, em := newToolApprovalSvc(t)
			tr := registerActiveTurn(svc, 42)
			ctx := context.Background()

			doneCh := make(chan struct {
				dec agenttool.Decision
				err error
			}, 1)
			go func() {
				dec, err := svc.RequestPluginApproval(ctx, 42, agenttool.PluginApprovalRequest{
					RequestID:    "plg-req-1",
					PluginSyncID: "plg-gh",
					PluginName:   "GitHub",
					PluginIcon:   "gh.svg",
					ToolName:     "create_issue",
					ToolInput:    map[string]any{"title": "bug"},
					Offers:       tc.offers,
				})
				doneCh <- struct {
					dec agenttool.Decision
					err error
				}{dec, err}
			}()

			require.Eventually(t, func() bool {
				return svc.toolApprovalInSession(42, "plg-req-1")
			}, time.Second, 5*time.Millisecond)

			require.NoError(t, svc.AnswerToolApproval(ctx, 42, "plg-req-1", tc.answer))
			// 先到先得，第二次回答必须报错。
			require.Error(t, svc.AnswerToolApproval(ctx, 42, "plg-req-1", agenttool.Decision{Kind: agenttool.DecisionDeny}))

			res := <-doneCh
			require.NoError(t, res.err)
			assert.Equal(t, tc.wantKind, res.dec.Kind)
			assert.Equal(t, tc.answer.AnsweredBy, res.dec.AnsweredBy)

			// 校验落进本轮累加器的块与投影。
			bs := tr.acc.Finalize()
			require.Len(t, bs, 1)
			blk, ok := bs[0].(*blocks.ToolApprovalBlock)
			require.True(t, ok)
			assert.Equal(t, agenttool.KeyPlugin, blk.ToolKey)
			assert.Equal(t, "plg-gh", blk.PluginSyncID)
			assert.Equal(t, "GitHub", blk.PluginName)
			assert.Equal(t, "gh.svg", blk.PluginIcon)
			assert.Equal(t, tc.wantStatus, blk.Status)
			assert.Equal(t, string(tc.wantKind), blk.Decision)
			assert.Equal(t, tc.answer.AnsweredBy, blk.AnsweredBy)

			projected := ProjectBlocks(bs)
			require.Len(t, projected, 1)
			require.NotNil(t, projected[0].ToolApproval)
			assert.Equal(t, "GitHub", projected[0].ToolApproval.PluginName)
			assert.Equal(t, string(tc.wantKind), projected[0].ToolApproval.Decision)
			assert.Equal(t, tc.answer.AnsweredBy, projected[0].ToolApproval.AnsweredBy)

			// 校验等待与恢复运行流事件发出。
			evts := em.toolApprovalEvents()
			require.Len(t, evts, 2)
			assert.Equal(t, "pending", evts[0]["status"])
			assert.Equal(t, tc.wantStatus, evts[1]["status"])
			assert.Equal(t, string(tc.wantKind), evts[1]["decision"])
			assert.Equal(t, tc.answer.AnsweredBy, evts[1]["answeredBy"])
		})
	}
}

// Given 插件审批正在等待用户回答，
// When  调用方 ctx 取消或这一轮收口停止，
// Then  RequestPluginApproval 立即返回错误且卡片落为 expired。
func TestRequestPluginApproval_CtxCancelAndTurnCloseExpire(t *testing.T) {
	t.Run("ctx 取消置为 expired", func(t *testing.T) {
		svc, _ := newToolApprovalSvc(t)
		tr := registerActiveTurn(svc, 42)
		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)
		go func() {
			_, err := svc.RequestPluginApproval(ctx, 42, agenttool.PluginApprovalRequest{
				RequestID: "plg-cancel", PluginSyncID: "plg-1", PluginName: "P", ToolName: "t",
			})
			errCh <- err
		}()

		require.Eventually(t, func() bool {
			return svc.toolApprovalInSession(42, "plg-cancel")
		}, time.Second, 5*time.Millisecond)
		cancel()

		err := <-errCh
		require.ErrorIs(t, err, context.Canceled)
		bs := tr.acc.Finalize()
		require.Len(t, bs, 1)
		assert.Equal(t, "expired", bs[0].(*blocks.ToolApprovalBlock).Status)
	})

	t.Run("轮次收口置为 expired 并唤醒等待方", func(t *testing.T) {
		svc, _ := newToolApprovalSvc(t)
		tr := registerActiveTurn(svc, 42)

		errCh := make(chan error, 1)
		go func() {
			_, err := svc.RequestPluginApproval(context.Background(), 42, agenttool.PluginApprovalRequest{
				RequestID: "plg-close", PluginSyncID: "plg-1", PluginName: "P", ToolName: "t",
			})
			errCh <- err
		}()

		require.Eventually(t, func() bool {
			return svc.toolApprovalInSession(42, "plg-close")
		}, time.Second, 5*time.Millisecond)
		tr.closeApprovals(context.Background())

		err := <-errCh
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrToolApprovalExpired))
		bs := tr.acc.Finalize()
		require.Len(t, bs, 1)
		assert.Equal(t, "expired", bs[0].(*blocks.ToolApprovalBlock).Status)
	})
}

// Given 内置写工具审批（不开放 session/always），
// When  回答携带 session 或 always，
// Then  内置工具降级为 once，不放行长期权限。
func TestAnswerToolApproval_BuiltInClampsSessionAndAlwaysToOnce(t *testing.T) {
	svc, _ := newToolApprovalSvc(t)
	registerActiveTurn(svc, 42)
	ctx := context.Background()

	blk := &blocks.ToolApprovalBlock{ToolKey: agenttool.KeyOrg, RequestID: "org-1", ToolName: "org_create_department", Status: "pending"}
	ch, err := svc.BeginToolApproval(ctx, 42, blk)
	require.NoError(t, err)

	require.NoError(t, svc.AnswerToolApproval(ctx, 42, "org-1", agenttool.Decision{
		Kind:       agenttool.DecisionAlways,
		AnsweredBy: "控制台",
	}))
	got := <-ch
	assert.Equal(t, agenttool.DecisionOnce, got.Kind)
	assert.Equal(t, "控制台", got.AnsweredBy)
}

// Given 运行中的轮次追加 plugin_page 与 plugin_notice 块，
// When  页面 ≤ 1 MiB 或 > 1 MiB、随后读历史与纯文本导出，
// Then  合法块落转录、推流事件、进历史投影且纯文本导出不含 HTML；超限页面被拒且不落块。
func TestAppendPluginPageAndNotice(t *testing.T) {
	svc, em := newToolApprovalSvc(t)
	tr := registerActiveTurn(svc, 42)
	ctx := context.Background()

	// 超出 1 MiB 被拒绝，不落块也不发事件。
	err := svc.AppendPluginPage(ctx, 42, blocks.PluginPageBlock{
		PluginSyncID: "plg-db", PluginName: "数据库", Tool: "query", CallID: "c-big",
		HTML: strings.Repeat("a", blocks.MaxPluginPageHTMLBytes+1),
	})
	require.ErrorIs(t, err, blocks.ErrPluginPageTooLarge)
	assert.Empty(t, tr.acc.Snapshot())

	// 合法页面与提示落块。
	require.NoError(t, svc.AppendPluginNotice(ctx, 42, blocks.PluginNoticeBlock{
		PluginSyncID: "plg-gh", PluginName: "GitHub", State: "needs_config", Reason: "缺少令牌",
	}))
	require.NoError(t, svc.AppendPluginPage(ctx, 42, blocks.PluginPageBlock{
		PluginSyncID: "plg-db", PluginName: "数据库", PluginIcon: "data:image/svg+xml;base64,PHN2Zy8+", Tool: "query", CallID: "c-1",
		HTML:       "<table><tr><td>ok</td></tr></table>",
		ResultJSON: json.RawMessage(`{"rows":1}`),
		Domains:    []string{"cdn.example.com"},
	}))

	bs := tr.acc.Finalize()
	require.Len(t, bs, 2)

	// 历史投影。
	projected := ProjectBlocks(bs)
	require.Len(t, projected, 2)
	assert.Equal(t, ChatBlockTypePluginNotice, projected[0].Type)
	require.NotNil(t, projected[0].PluginNotice)
	assert.Equal(t, "GitHub", projected[0].PluginNotice.PluginName)
	assert.Equal(t, "缺少令牌", projected[0].PluginNotice.Reason)

	assert.Equal(t, ChatBlockTypePluginPage, projected[1].Type)
	require.NotNil(t, projected[1].PluginPage)
	assert.Equal(t, "数据库", projected[1].PluginPage.PluginName)
	assert.Equal(t, "data:image/svg+xml;base64,PHN2Zy8+", projected[1].PluginPage.PluginIcon)
	assert.Equal(t, "<table><tr><td>ok</td></tr></table>", projected[1].PluginPage.HTML)
	assert.Equal(t, []string{"cdn.example.com"}, projected[1].PluginPage.Domains)

	// 纯文本导出（messageText 与 ctlMessageOf）包含纯文本摘要，不含 HTML 标签。
	msg := &chat_entity.Message{Role: "assistant"}
	require.NoError(t, msg.SetBlocks(bs))
	txt, err := messageText(msg)
	require.NoError(t, err)
	assert.Contains(t, txt, "GitHub")
	assert.Contains(t, txt, "缺少令牌")
	assert.Contains(t, txt, "数据库")
	assert.Contains(t, txt, `{"rows":1}`)
	assert.NotContains(t, txt, "<table>")

	cm, err := ctlMessageOf(msg, true)
	require.NoError(t, err)
	assert.Contains(t, cm.Text, "GitHub")
	assert.Contains(t, cm.Text, `{"rows":1}`)
	assert.NotContains(t, cm.Text, "<table>")

	// 至少发出了 plugin_notice 与 plugin_page 两条流事件。
	var kinds []ChatStreamEventKind
	em.mu.Lock()
	for _, p := range em.payloads {
		if ce, ok := p.(ChatStreamEvent); ok {
			kinds = append(kinds, ce.Kind)
		}
	}
	em.mu.Unlock()
	assert.Contains(t, kinds, StreamPluginNotice)
	assert.Contains(t, kinds, StreamPluginPage)
}

// Given 用户消息回答了对话里由界面插件显示的内容（直接发送、几条排队的合并成一条），
// When  落库再经历史读路径读回，
// Then  回话一份不少。
func TestSurfaceReplies_PersistAndReadBack(t *testing.T) {
	tea := agentruntime.SurfaceReply{Surface: "tag:poll", Digest: "d1", Values: json.RawMessage(`{"cups":2}`), Text: "两杯茶"}
	plot := agentruntime.SurfaceReply{Message: 1, Surface: "fence:plot", Index: 2, Digest: "d2", Text: "画大些"}
	sess := &chat_entity.Session{ID: 7}

	sent, err := newUserMessage(sess, []cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: "两杯茶"}}, peerMessageSource{}, []agentruntime.SurfaceReply{tea}, nil)
	require.NoError(t, err)
	shown, err := toChatMessage(sent)
	require.NoError(t, err)
	assert.Equal(t, []agentruntime.SurfaceReply{tea}, shown.SurfaceReplies)

	merged, err := mergedSteerUserMessage(sess, &engine_profile_entity.Backend{}, []agentruntime.ConsumedSteer{
		{QueuedID: "q-1", Text: "两杯茶", SurfaceReplies: []agentruntime.SurfaceReply{tea}},
		{QueuedID: "q-2", Text: "顺便"},
		{QueuedID: "q-3", Text: "画大些", SurfaceReplies: []agentruntime.SurfaceReply{plot}},
	})
	require.NoError(t, err)
	assert.Equal(t, []agentruntime.SurfaceReply{tea, plot}, transcript.UserMessageSurfaceReplies(merged.BlocksJSON))
}

// Given 别的设备发来的回话没能开跑、什么都没保存，When 把那条消息通知给打开着这个会话的界面，
// Then 消息不带回话 —— 带上的话那一段会显示成已经定格，而它其实可以再发。
func TestAnnounceTurnRefused_GivenASurfaceReply_ThenTheShownMessageDoesNotSettleIt(t *testing.T) {
	emitter := &syncRecordEmitter{}
	svc := NewChat(emitter).(*chatSvc)
	svc.announceTurnRefused(context.Background(), &chat_entity.Session{ID: 67, AgentStatus: "idle"},
		[]cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: "两杯茶"}}, turnExtras{
			emitTurnStartedBypass: true,
			surfaceReplies:        []agentruntime.SurfaceReply{{Surface: "tag:poll", Digest: "d1", Text: "两杯茶"}},
		}, errors.New("no eligible device"))

	require.Len(t, emitter.payloads, 1)
	end, ok := emitter.payloads[0].(ChatTurnEnd)
	require.True(t, ok)
	require.Len(t, end.UserMessages, 1)
	assert.Empty(t, end.UserMessages[0].SurfaceReplies)
}
