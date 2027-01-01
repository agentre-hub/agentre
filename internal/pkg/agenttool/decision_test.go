package agenttool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
)

func TestParseDecision(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    DecisionKind
		wantErr bool
	}{
		{name: "四选 once", raw: "once", want: DecisionOnce},
		{name: "四选 session", raw: "session", want: DecisionSession},
		{name: "四选 always", raw: "always", want: DecisionAlways},
		{name: "四选 deny", raw: "deny", want: DecisionDeny},
		{name: "非法值拒绝", raw: "forever", wantErr: true},
		{name: "空值拒绝", raw: "", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDecision(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestClampDecision(t *testing.T) {
	allOffers := PluginApprovalOffers()
	assert.Equal(t, []string{"once", "session", "always", "deny"}, allOffers)

	cases := []struct {
		name   string
		kind   DecisionKind
		offers []string
		want   DecisionKind
	}{
		{name: "开放四项时保留 session", kind: DecisionSession, offers: allOffers, want: DecisionSession},
		{name: "开放四项时保留 always", kind: DecisionAlways, offers: allOffers, want: DecisionAlways},
		{name: "未开放 session 时降级为 once", kind: DecisionSession, offers: []string{"once", "deny"}, want: DecisionOnce},
		{name: "未开放 always 时降级为 once", kind: DecisionAlways, offers: nil, want: DecisionOnce},
		{name: "deny 始终保持 deny", kind: DecisionDeny, offers: nil, want: DecisionDeny},
		{name: "once 始终保持 once", kind: DecisionOnce, offers: nil, want: DecisionOnce},
		{name: "零值安全收敛为 deny", kind: "", offers: allOffers, want: DecisionDeny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClampDecision(tc.kind, tc.offers))
		})
	}
}

func TestDecisionAllowed(t *testing.T) {
	assert.True(t, Decision{Kind: DecisionOnce}.Allowed())
	assert.True(t, Decision{Kind: DecisionSession}.Allowed())
	assert.True(t, Decision{Kind: DecisionAlways}.Allowed())
	assert.False(t, Decision{Kind: DecisionDeny}.Allowed())
	assert.False(t, Decision{}.Allowed())
}

func TestSanitizeAnsweredBy(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "正常展示名保留", raw: "Telegram · Alice", want: "Telegram · Alice"},
		{name: "裁剪首尾空白", raw: "  Telegram · Alice \t\n ", want: "Telegram · Alice"},
		{name: "剔除控制字符", raw: "Tele\x00gram\r\n · \x07Alice\x7f", want: "Telegram · Alice"},
		{name: "超长按 rune 截断到 200", raw: strings.Repeat("测", 220), want: strings.Repeat("测", 200)},
		{name: "恰好 200 rune 不截断", raw: strings.Repeat("a", 200), want: strings.Repeat("a", 200)},
		{name: "仅空白与控制字符归为空串", raw: " \t\r\n\x00\x1f\x7f ", want: ""},
		{name: "空串保持空串", raw: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SanitizeAnsweredBy(tc.raw))
		})
	}
}

// Given 内置写工具收到 session/always 回答（或带回答者），
// When  WriteGate 完成审批并回写终态，
// Then  内置工具把非 deny 决议收敛为 once，并原样保留回答者写入 Finish。
func TestWriteGate_ClampsNonDenyDecisionToOnceAndRecordsAnsweredBy(t *testing.T) {
	var gotStatus, gotResult string
	var gotDecision Decision
	ch := make(chan Decision, 1)
	ch <- Decision{Kind: DecisionAlways, AnsweredBy: "Telegram · Alice"}

	srv := NewServer(ServerConfig{
		ToolKey:    KeyOrg,
		ServerName: "agentre-org",
		Ready:      func() bool { return true },
		LookupAgent: func(context.Context, int64) (*agent_entity.Agent, error) {
			return agentWithTool(1, KeyOrg, true), nil
		},
		Write: &WriteGate{
			Begin: func(context.Context, int64, string, string, map[string]any) (<-chan Decision, error) {
				return ch, nil
			},
			Finish: func(_ context.Context, _ int64, _, status, result string, dec Decision) error {
				gotStatus, gotResult, gotDecision = status, result, dec
				return nil
			},
			Exec: func(context.Context, Ref, string, json.RawMessage) (string, error) {
				return "done", nil
			},
		},
	})

	tok := srv.MintToken(1, 10)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"org_create_department","arguments":{"name":"eng"}}}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "approved", gotStatus)
	assert.Equal(t, "done", gotResult)
	assert.Equal(t, Decision{Kind: DecisionOnce, AnsweredBy: "Telegram · Alice"}, gotDecision)
}
