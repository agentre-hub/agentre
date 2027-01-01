package claudecodehook

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// noopOutput 是 hook 唯一会写给 claude 的内容:什么都不改、什么都不补。
const noopOutput = `{"hookSpecificOutput":{"hookEventName":"PostToolUse"}}`

// gateway 记下每个请求的查询参数,并照 status(0 = 200)应答;正文里总带着一条排队消息。
func gateway(t *testing.T, status int) (string, *[]url.Values) {
	t.Helper()
	var seen []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hook/v1/location" || r.Header.Get("Authorization") != "Bearer tok-xyz" {
			t.Errorf("unexpected request %s auth=%q", r.URL, r.Header.Get("Authorization"))
		}
		seen = append(seen, r.URL.Query())
		if status != 0 {
			http.Error(w, "boom", status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string][]string{"messages": {"queued-msg"}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &seen
}

func postTool(base, payload string) string {
	var out bytes.Buffer
	RunPostTool(base, "tok-xyz", strings.NewReader(payload), &out)
	return strings.TrimSpace(out.String())
}

func TestRunPostTool_ReportsWhereTheToolLeftTheAI(t *testing.T) {
	for name, tc := range map[string]struct {
		payload string
		want    url.Values
	}{
		"main agent": {
			payload: `{"session_id":"sid-1","cwd":"/repo/sub","tool_use_id":"toolu_1","tool_name":"Bash"}`,
			want:    url.Values{"session_id": {"sid-1"}, "cwd": {"/repo/sub"}, "tool_use_id": {"toolu_1"}},
		},
		"subagent": {
			payload: `{"session_id":"sid-1","agent_id":"a1","agent_type":"general-purpose","cwd":"/repo/wt","tool_use_id":"toolu_2"}`,
			want:    url.Values{"session_id": {"sid-1"}, "cwd": {"/repo/wt"}, "tool_use_id": {"toolu_2"}, "agent_id": {"a1"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			base, seen := gateway(t, 0)
			if got := postTool(base, tc.payload); got != noopOutput {
				t.Fatalf("output = %s, want %s", got, noopOutput)
			}
			if len(*seen) != 1 || (*seen)[0].Encode() != tc.want.Encode() {
				t.Fatalf("requests = %v, want one with %v", *seen, tc.want)
			}
		})
	}
}

// 没有位置可报(老 CLI 不给 cwd,或输入残缺)就不发请求。
func TestRunPostTool_NothingToReport(t *testing.T) {
	for _, payload := range []string{
		`{"session_id":"sid-1"}`,
		`{"session_id":"sid-1","cwd":"/repo"}`,
		`{"session_id":"sid-1","tool_use_id":"toolu_1"}`,
		`{"cwd":"/repo","tool_use_id":"toolu_1"}`,
		`not json`,
	} {
		base, seen := gateway(t, 0)
		if got := postTool(base, payload); got != noopOutput {
			t.Errorf("%s: output = %s", payload, got)
		}
		if len(*seen) != 0 {
			t.Errorf("%s: requests = %v, want none", payload, *seen)
		}
	}
}

func TestRunPostTool_GatewayFailureDoesNotDisturbTheAgent(t *testing.T) {
	base, _ := gateway(t, http.StatusInternalServerError)
	if got := postTool(base, `{"session_id":"sid-1","cwd":"/r","tool_use_id":"t"}`); got != noopOutput {
		t.Fatalf("output = %s", got)
	}
}

func TestEmitNoop(t *testing.T) {
	for event, want := range map[string]string{"post-tool": noopOutput, "unknown-event": "{}"} {
		var out bytes.Buffer
		EmitNoop(event, &out)
		if got := strings.TrimSpace(out.String()); got != want {
			t.Errorf("%s: %s, want %s", event, got, want)
		}
	}
}
