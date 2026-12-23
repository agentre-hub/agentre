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
		if r.URL.Path != "/hook/v1/inbox" || r.Header.Get("Authorization") != "Bearer tok-xyz" {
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
			want:    url.Values{"session_id": {"location:sid-1"}, "cwd": {"/repo/sub"}, "tool_use_id": {"toolu_1"}},
		},
		"subagent": {
			payload: `{"session_id":"sid-1","agent_id":"a1","agent_type":"general-purpose","cwd":"/repo/wt","tool_use_id":"toolu_2"}`,
			want:    url.Values{"session_id": {"location:sid-1"}, "cwd": {"/repo/wt"}, "tool_use_id": {"toolu_2"}, "agent_id": {"a1"}},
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

// 还在跑的旧版应用把排队消息放在收件箱里,主 agent 的工具一来取就算送达;新的 hook 不再注入,取走
// 就是丢掉。它报位置时用的会话号对不上收件箱,消息因此留着,由旧版应用在这一轮结束时发出。
func TestRunPostTool_LeavesAnOlderAppsQueueAlone(t *testing.T) {
	inbox := map[string][]string{"sid-1": {"switch to plan B"}}
	located := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // 旧版的处理
		q := r.URL.Query()
		located[q.Get("tool_use_id")] = q.Get("cwd")
		msgs := []string{}
		if q.Get("agent_id") == "" {
			msgs = append(msgs, inbox[q.Get("session_id")]...)
			delete(inbox, q.Get("session_id"))
		}
		_ = json.NewEncoder(w).Encode(map[string][]string{"messages": msgs})
	}))
	defer srv.Close()

	postTool(srv.URL, `{"session_id":"sid-1","cwd":"/repo/sub","tool_use_id":"toolu_1"}`)
	if located["toolu_1"] != "/repo/sub" {
		t.Errorf("location = %v", located)
	}
	if len(inbox["sid-1"]) != 1 {
		t.Errorf("the hook took a message it cannot deliver")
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
