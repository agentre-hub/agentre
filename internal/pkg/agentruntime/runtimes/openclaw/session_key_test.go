package openclaw

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
)

// runtimeTurnSessionKeys 吃掉开轮前的 exec.approval.list 与订阅,返回请求的原始
// key 和网关规范化后的 key,并给本轮一个正常终态。
func runtimeTurnSessionKeys(t *testing.T, conn *websocket.Conn) (raw, canonical string) {
	t.Helper()
	list := runtimeReadRequest(t, conn)
	require.Equal(t, "exec.approval.list", list.Method)
	runtimeWrite(t, conn, map[string]any{"type": "res", "id": list.ID, "ok": true, "payload": []any{}})
	subscribe := runtimeReadRequest(t, conn)
	require.Equal(t, "sessions.messages.subscribe", subscribe.Method)
	var params struct {
		Key string `json:"key"`
	}
	require.NoError(t, json.Unmarshal(subscribe.Params, &params))
	raw = params.Key
	canonical = runtimeCanonicalKey(t, subscribe.Params)
	runtimeWrite(t, conn, map[string]any{
		"type": "res", "id": subscribe.ID, "ok": true,
		"payload": map[string]any{"subscribed": true, "key": canonical},
	})
	send := runtimeReadRequest(t, conn)
	require.Equal(t, "chat.send", send.Method)
	var sendParams runtimeAgentParams
	require.NoError(t, json.Unmarshal(send.Params, &sendParams))
	require.Equal(t, canonical, sendParams.SessionKey)
	runtimeWrite(t, conn, map[string]any{
		"type": "res", "id": send.ID, "ok": true,
		"payload": map[string]any{"runId": sendParams.IdempotencyKey, "status": "accepted"},
	})
	runtimeWrite(t, conn, map[string]any{
		"type": "event", "event": "agent", "seq": 2,
		"payload": map[string]any{
			"runId": sendParams.IdempotencyKey, "sessionKey": canonical,
			"seq": 1, "stream": "lifecycle", "ts": 1,
			"data": map[string]any{"phase": "end"},
		},
	})
	return raw, canonical
}

// Given 两台桌面端的本地编号完全相同(引擎配置与会话 id 都一样),When 它们各自的
// 对话都没有保存网关 key 就起轮,Then 请求的 key 按全局对话标识推导、互不相同;
// When 同一台桌面端在第一轮保存 key 之前重试,Then 重试仍得到同一个 key。
func TestRuntimeDerivesSessionKeyFromConversationID(t *testing.T) {
	type result struct {
		connection int
		raw        string
		canonical  string
	}
	results := make(chan result, 3)
	gatewayURL := runtimeGateway(t, func(conn *websocket.Conn, connection int) {
		runtimeHandshake(t, conn, connection)
		raw, canonical := runtimeTurnSessionKeys(t, conn)
		results <- result{connection: connection, raw: raw, canonical: canonical}
	})
	runtime := New(runtimeResolver(t, gatewayURL))
	conversationA := "01900000-0000-7000-8000-00000000000a"
	conversationB := "01900000-0000-7000-8000-00000000000b"

	run := func(conversationID string) *agentruntime.RunResult {
		events, runResult, err := runtime.Run(context.Background(), agentruntime.RunRequest{
			Backend: runtimeBackend(), EngineProfileID: runtimeEngineProfileID,
			SessionID: 55, ConversationID: conversationID, UserText: "hello",
		})
		require.NoError(t, err)
		_ = collectRuntimeEvents(t, events)
		return runResult
	}

	first := run(conversationA)
	second := run(conversationB)
	retry := run(conversationA)

	// 网关那边在一轮结束之后才交出结果，先后不等于轮次的先后：按连接编号对上是哪一轮。
	got := make([]result, 3)
	for range got {
		r := <-results
		got[r.connection-1] = r
	}
	assert.Equal(t, "agentre:"+conversationA, got[0].raw)
	assert.Equal(t, "agentre:"+conversationB, got[1].raw)
	assert.Equal(t, "agentre:"+conversationA, got[2].raw, "a retry before the key is saved must reuse the same key")
	assert.NotEqual(t, got[0].canonical, got[1].canonical, "two desktops with the same local ids must not share a gateway session")
	assert.Equal(t, got[0].canonical, retry.ProviderSessionID)
	assert.Equal(t, got[0].canonical, first.ProviderSessionID)
	assert.Equal(t, got[1].canonical, second.ProviderSessionID)
}

// Given 已有保存的网关会话 key,When 下一轮起跑,Then 保存的值原样使用 —— 规范形式、
// 旧格式和任意格式都不转换。
func TestRuntimeReusesSavedSessionKeyAsIs(t *testing.T) {
	cases := []struct {
		name          string
		saved         string
		freshSession  bool
		wantRaw       string
		wantCanonical string
	}{
		{
			name:          "canonical key",
			saved:         "agent:main:agentre:legacy-canonical",
			wantRaw:       "agent:main:agentre:legacy-canonical",
			wantCanonical: "agent:main:agentre:legacy-canonical",
		},
		{
			name:          "older local-id format",
			saved:         "agentre:12:34",
			wantRaw:       "agentre:12:34",
			wantCanonical: "agent:main:agentre:12:34",
		},
		{
			name:          "opaque saved key",
			saved:         "openclaw:existing-session",
			wantRaw:       "openclaw:existing-session",
			wantCanonical: "agent:main:openclaw:existing-session",
		},
		{
			name:          "fresh-session flag keeps a saved key",
			saved:         "agent:main:agentre:legacy-canonical",
			freshSession:  true,
			wantRaw:       "agent:main:agentre:legacy-canonical",
			wantCanonical: "agent:main:agentre:legacy-canonical",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			type result struct{ raw, canonical string }
			got := make(chan result, 1)
			gatewayURL := runtimeGateway(t, func(conn *websocket.Conn, connection int) {
				runtimeHandshake(t, conn, connection)
				raw, canonical := runtimeTurnSessionKeys(t, conn)
				got <- result{raw: raw, canonical: canonical}
			})
			runtime := New(runtimeResolver(t, gatewayURL))
			events, runResult, err := runtime.Run(context.Background(), agentruntime.RunRequest{
				Backend: runtimeBackend(), EngineProfileID: runtimeEngineProfileID,
				SessionID: 56, ProviderSessionID: tc.saved, FreshSession: tc.freshSession, UserText: "next",
			})
			require.NoError(t, err)
			_ = collectRuntimeEvents(t, events)
			requested := <-got
			assert.Equal(t, tc.wantRaw, requested.raw)
			assert.Equal(t, tc.wantCanonical, requested.canonical)
			assert.Equal(t, tc.wantCanonical, runResult.ProviderSessionID)
		})
	}
}

// Given 这条对话还没有全局标识,When 起一轮新会话,Then 明确拒绝而不是退回本地编号
// 推导 key(那会让两台桌面端撞进同一个网关会话),也不会先拨网关。
func TestRuntimeRejectsNewSessionWithoutConversationID(t *testing.T) {
	runtime := New(ConfigResolverFunc(func(context.Context, *agent_backend_entity.AgentBackend) (openclawgateway.Config, error) {
		t.Error("a turn without a conversation identity must be refused before dialing the gateway")
		return openclawgateway.Config{}, nil
	}))
	_, _, err := runtime.Run(context.Background(), agentruntime.RunRequest{
		Backend: runtimeBackend(), EngineProfileID: runtimeEngineProfileID, SessionID: 57, UserText: "no identity",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conversation id")
}

// Given 另一条对话的规范 key 恰好以本轮 key 结尾,When 判断事件归属,Then 不认领;
// 本轮的规范 key 仍然照常认领并持久化。
func TestActiveTurnMatchesOnlyItsOwnConversationKey(t *testing.T) {
	conversationID := "01900000-0000-7000-8000-00000000000a"
	otherConversationID := "01900000-0000-7000-8000-00000000000b"
	turn := &activeTurn{
		sessionKey: "agentre:" + conversationID,
		agentID:    "main",
		result:     &agentruntime.RunResult{ProviderSessionID: "agentre:" + conversationID},
	}

	assert.True(t, turn.matchesSession("agent:main:agentre:"+conversationID))
	assert.False(t, turn.matchesSession("agent:main:agentre:"+otherConversationID))

	// 另一条对话的 key 把本轮 key 当作后缀:中间那段是另一个 agent id 的一部分,
	// 不是网关给本轮加的规范前缀,不能认成本会话。
	suffixKey := "agent:main:agentre:12:agentre:" + conversationID
	assert.False(t, turn.matchesSession(suffixKey))
	turn.adoptSessionKey(suffixKey)
	assert.False(t, turn.sessionKeyCanonical)
	assert.Equal(t, "agentre:"+conversationID, turn.sessionKey)
	assert.Equal(t, "agentre:"+conversationID, turn.result.ProviderSessionID)

	// 没有 agent: 前缀的不是规范形式。
	assert.False(t, turn.matchesSession("tenant:agentre:"+conversationID))

	turn.adoptSessionKey("agent:main:agentre:" + conversationID)
	assert.True(t, turn.sessionKeyCanonical)
	assert.Equal(t, "agent:main:agentre:"+conversationID, turn.sessionKey)
	// 认领之后只认完全相同的 key，再套一层前缀的是另一条会话。
	assert.True(t, turn.matchesSession("agent:main:agentre:"+conversationID))
	assert.False(t, turn.matchesSession("agent:main:agent:main:agentre:"+conversationID))
	assert.Equal(t, "agent:main:agentre:"+conversationID, turn.result.ProviderSessionID)
}

// Given 另一条对话的规范 key 只以本轮 key 结尾,When 网关送来审批与提问,Then 都不
// 属于本轮;换成本轮自己的规范 key 时才认领。
func TestActiveTurnIgnoresAnotherConversationsApprovalsAndQuestions(t *testing.T) {
	conversationID := "01900000-0000-7000-8000-00000000000a"
	turn := &activeTurn{
		ctx:        context.Background(),
		sessionKey: "agentre:" + conversationID,
		agentID:    "main",
		result:     &agentruntime.RunResult{ProviderSessionID: "agentre:" + conversationID},
		out:        make(chan agentruntime.Event, 1),
		questions:  map[string]*questionState{},
	}
	foreignKey := "agent:main:agentre:12:agentre:" + conversationID

	execRecord := gatewayExecApprovalRecord{ID: "exec-foreign", Request: gatewayExecApprovalRequest{
		Command: "ls", SessionKey: foreignKey, AllowedDecisions: []string{"allow-once", "deny"},
	}}
	_, ok := approvalRequestForSession(execRecord, turn.matchesSession)
	assert.False(t, ok, "another conversation's exec approval must be ignored")

	pluginRecord := gatewayPluginApprovalRecord{ID: "plugin-foreign", Request: gatewayPluginApprovalRequest{
		PluginID: "p", ToolName: "t", SessionKey: foreignKey, AllowedDecisions: []string{"allow-once", "deny"},
	}}
	_, ok = pluginApprovalRequestForSession(pluginRecord, turn.matchesSession)
	assert.False(t, ok, "another conversation's plugin approval must be ignored")

	systemRecord := gatewaySystemAgentApprovalRecord{ID: "system-foreign", Request: gatewaySystemAgentApprovalRequest{
		Description: "d", SessionKey: foreignKey, AllowedDecisions: []string{"allow-once", "deny"},
	}}
	_, ok = systemAgentApprovalRequestForSession(systemRecord, turn.matchesSession)
	assert.False(t, ok, "another conversation's system-agent approval must be ignored")

	question := gatewayQuestionRecord{
		ID: "question-foreign", SessionKey: foreignKey, Status: questionStatusPending,
		Questions: []gatewayQuestion{{QuestionID: "q", Question: "why?"}},
	}
	assert.False(t, turn.handleQuestionRecord(question), "another conversation's question must be ignored")

	ownKey := "agent:main:" + turn.sessionKey
	execRecord.Request.SessionKey = ownKey
	_, ok = approvalRequestForSession(execRecord, turn.matchesSession)
	assert.True(t, ok, "this turn's exec approval must still be claimed")
	question.SessionKey = ownKey
	assert.True(t, turn.handleQuestionRecord(question), "this turn's question must still be claimed")
}
