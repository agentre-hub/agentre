package ctlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func TestBindCommand_HappyAndErrorPaths(t *testing.T) {
	var lastBind *agentrewire.CtlBindRequest
	var bindErrCode, bindErrMsg string
	var bindErrStatus int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/ctl/v1/resources", r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		var req agentrewire.CtlRequest
		require.NoError(t, protojson.Unmarshal(raw, &req))
		lastBind = req.GetBind()
		if bindErrStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(bindErrStatus)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": bindErrCode, "error": bindErrMsg})
			return
		}
		respBytes, err := protojson.Marshal(&agentrewire.CtlResponse{
			Result: &agentrewire.CtlResponse_Bind{Bind: &agentrewire.CtlBindResponse{
				State:      "claimed",
				ExternalId: lastBind.GetExternalId(),
				Name:       lastBind.GetName(),
			}},
		})
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(respBytes)
	}))
	t.Cleanup(srv.Close)
	env := envFor(srv, "agx_plugin")

	t.Run("redeems code and prints JSON when requested", func(t *testing.T) {
		r := runWith([]string{"bind", "--code", "123456", "--as", "tg:42", "--name", "张三", "-o", "json"}, env, term{})
		wantCode(t, r, 0)
		require.NotNil(t, lastBind)
		assert.Equal(t, "123456", lastBind.GetCode())
		assert.Equal(t, "tg:42", lastBind.GetExternalId())
		assert.Equal(t, "张三", lastBind.GetName())
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
		assert.Equal(t, "claimed", out["state"])
		assert.Equal(t, "tg:42", out["externalId"])
		assert.Equal(t, "张三", out["name"])
	})

	t.Run("missing --code is usage error (exit 2); missing --as is exit 3", func(t *testing.T) {
		wantCode(t, runWith([]string{"bind", "--as", "tg:42", "--name", "张三"}, env, term{}), 2)
		r := runWith([]string{"bind", "--code", "123456", "--name", "张三"}, env, term{})
		wantCode(t, r, 3)
	})

	t.Run("server error preserves code and never prints the verification code", func(t *testing.T) {
		bindErrStatus, bindErrCode, bindErrMsg = http.StatusBadRequest, "code_invalid", "invalid binding code"
		defer func() { bindErrStatus = 0 }()
		r := runWith([]string{"bind", "--code", "999888", "--as", "tg:42", "--name", "张三", "-o", "json"}, env, term{})
		wantCode(t, r, 1)
		assert.NotContains(t, r.stderr, "999888")
		var errObj map[string]string
		require.NoError(t, json.Unmarshal([]byte(r.stderr), &errObj))
		assert.Equal(t, "code_invalid", errObj["code"])
	})
}

// TestOfficialPlugins_AcceptanceTable 覆盖官方插件仓库（lib/agrctl.mjs、lib/bridge.mjs、
// status-panel/agent.mjs）里每一种真实 agrctl 调用形式、JSON 字段与退出码。
func TestOfficialPlugins_AcceptanceTable(t *testing.T) {
	srv, env := newConvServer(t)
	srv.send = func(w http.ResponseWriter, body map[string]any) {
		reply(w, 200, `{"conversationId":"`+sessA+`","agent":"planner","status":"running","done":false}`)
	}
	srv.wait = func(w http.ResponseWriter, _ int, body map[string]any) {
		ms, _ := body["timeoutMs"].(float64)
		switch {
		case ms > 0 && ms <= 4000:
			reply(w, 200, `{"conversationId":"`+sessA+`","status":"waiting","pending":{"approvals":[{"requestId":"req-1"}]}}`)
		case ms > 4000 && ms <= 5000:
			reply(w, 200, `{"conversationId":"`+sessA+`","status":"running"}`)
		default:
			reply(w, 200, `{"conversationId":"`+sessA+`","status":"idle","text":"已定位 502"}`)
		}
	}
	srv.stop = func(w http.ResponseWriter, body map[string]any) {
		reply(w, 200, `{"stopped":true,"running":true,"droppedSteers":0}`)
	}
	srv.query = map[string]func(http.ResponseWriter, map[string]any){
		"messages": func(w http.ResponseWriter, body map[string]any) {
			reply(w, 200, `{"session":"`+sessA+`","hasMore":false,"messages":[{"role":"user","text":"排查"},{"role":"assistant","text":"已定位 502"}]}`)
		},
		"pending": func(w http.ResponseWriter, body map[string]any) {
			reply(w, 200, `{"items":[{"id":"req-1","session":"`+sessA+`","kind":"approval","title":"github"}]}`)
		},
		"answer": func(w http.ResponseWriter, body map[string]any) {
			reply(w, 200, `{"answered":true,"kind":"approval"}`)
		},
	}

	cases := []struct {
		name     string
		args     []string
		wantCode int
		check    func(t *testing.T, r cliResult)
	}{
		{
			name:     "plugin sendNew with --as and dash-prefixed message after --",
			args:     []string{"send", "--agent", "sync-planner", "--as", "tg:42", "-o", "json", "--", "-hello world"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/send")
				assert.Equal(t, "sync-planner", b["agent"])
				assert.Equal(t, "tg:42", b["as"])
				assert.Equal(t, "-hello world", b["text"])
				var out map[string]any
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				assert.Equal(t, sessA, out["conversationId"])
				assert.Equal(t, sessA, out["session"])
				assert.Equal(t, "running", out["status"])
			},
		},
		{
			name:     "plugin sendSession with --as and --steer",
			args:     []string{"send", "--session", sessA, "--as", "tg:42", "--steer", "-o", "json", "--", "继续"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/send")
				assert.Equal(t, sessA, b["conversationId"])
				assert.Equal(t, "tg:42", b["as"])
				assert.Equal(t, true, b["steer"])
				assert.Equal(t, "继续", b["text"])
			},
		},
		{
			name:     "plugin pending --session <id> --as <ext> -o json",
			args:     []string{"pending", "--session", sessA, "--as", "tg:42", "-o", "json"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/pending")
				assert.Equal(t, sessA, b["conversationId"])
				assert.Equal(t, "tg:42", b["as"])
				assert.Contains(t, r.stdout, `"req-1"`)
			},
		},
		{
			name:     "plugin answer --allow --as <ext>",
			args:     []string{"answer", sessA, "req-1", "--allow", "--as", "tg:42"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/answer")
				assert.Equal(t, sessA, b["conversationId"])
				assert.Equal(t, "req-1", b["requestId"])
				assert.Equal(t, "allow", b["decision"])
				assert.Equal(t, "tg:42", b["as"])
			},
		},
		{
			name:     "plugin answer --deny --as <ext>",
			args:     []string{"answer", sessA, "req-2", "--deny", "--as", "tg:42"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/answer")
				assert.Equal(t, "deny", b["decision"])
				assert.Equal(t, "tg:42", b["as"])
			},
		},
		{
			name:     "plugin answer --text <t> --as <ext>",
			args:     []string{"answer", sessA, "req-3", "--text", "选项A", "--as", "tg:42"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/answer")
				assert.Equal(t, "选项A", b["text"])
				assert.Equal(t, "tg:42", b["as"])
			},
		},
		{
			name:     "plugin stop <id> --as <ext> -o json",
			args:     []string{"stop", sessA, "--as", "tg:42", "-o", "json"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/stop")
				assert.Equal(t, sessA, b["conversationId"])
				assert.Equal(t, "tg:42", b["as"])
				var out map[string]any
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				assert.Equal(t, true, out["stopped"])
			},
		},
		{
			name:     "app send --agent <name> -o json -- <prompt> (no --as)",
			args:     []string{"send", "--agent", "ops-bot", "-o", "json", "--", "--flag-looking-prompt"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/send")
				assert.Equal(t, "ops-bot", b["agent"])
				assert.NotContains(t, b, "as")
				assert.Equal(t, "--flag-looking-prompt", b["text"])
				var out map[string]any
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				assert.Equal(t, sessA, out["session"])
				assert.Equal(t, sessA, out["conversationId"])
			},
		},
		{
			name:     "app send --session <id> -o json -- <text>",
			args:     []string{"send", "--session", sessA, "-o", "json", "--", "继续分析"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/send")
				assert.Equal(t, sessA, b["conversationId"])
				assert.NotContains(t, b, "as")
			},
		},
		{
			name:     "app wait idle (exit 0)",
			args:     []string{"wait", sessA, "--timeout", "30s", "-o", "json"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				var out map[string]any
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				assert.Equal(t, "idle", out["status"])
				assert.Equal(t, "已定位 502", out["text"])
			},
		},
		{
			name:     "app wait waiting (exit 4)",
			args:     []string{"wait", sessA, "--timeout", "4s", "-o", "json"},
			wantCode: 4,
			check: func(t *testing.T, r cliResult) {
				var out map[string]any
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				assert.Equal(t, "waiting", out["status"])
			},
		},
		{
			name:     "app wait still running (exit 5)",
			args:     []string{"wait", sessA, "--timeout", "5s", "-o", "json"},
			wantCode: 5,
			check: func(t *testing.T, r cliResult) {
				var out map[string]any
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				assert.Equal(t, "running", out["status"])
			},
		},
		{
			name:     "app messages --last 20 -o json",
			args:     []string{"messages", sessA, "--last", "20", "-o", "json"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				var out struct {
					Messages []struct {
						Role string `json:"role"`
						Text string `json:"text"`
					} `json:"messages"`
				}
				require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
				require.Len(t, out.Messages, 2)
				assert.Equal(t, "user", out.Messages[0].Role)
				assert.Equal(t, "assistant", out.Messages[1].Role)
				assert.Equal(t, "已定位 502", out.Messages[1].Text)
			},
		},
		{
			name:     "app stop <id> -o json",
			args:     []string{"stop", sessA, "-o", "json"},
			wantCode: 0,
			check: func(t *testing.T, r cliResult) {
				b := srv.body("/ctl/v1/stop")
				assert.NotContains(t, b, "as")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runWith(tc.args, env, term{})
			wantCode(t, r, tc.wantCode)
			tc.check(t, r)
		})
	}
}

func TestExtIdentity_ErrorExitCodesAndJSONCode(t *testing.T) {
	srv, env := newConvServer(t)

	cases := []struct {
		name     string
		status   int
		errCode  string
		errMsg   string
		wantExit int
	}{
		{"not_bound exits 3", http.StatusForbidden, "not_bound", "external account is not bound", 3},
		{"busy exits 1 with busy code", http.StatusTooManyRequests, "busy", "busy: too many concurrent sessions (max 3)", 1},
		{"not_granted exits 1 with not_granted code", http.StatusForbidden, "not_granted", "agent access is not granted for this app", 1},
		{"agent_not_allowed exits 1 with agent_not_allowed code", http.StatusForbidden, "agent_not_allowed", "agent is not allowed for this caller", 1},
		{"not_allowed exits 1 with not_allowed code", http.StatusForbidden, "not_allowed", "operation not allowed for this caller", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.send = func(w http.ResponseWriter, _ map[string]any) {
				b, _ := json.Marshal(map[string]string{"code": tc.errCode, "error": tc.errMsg})
				reply(w, tc.status, string(b))
			}
			// With -o json: stderr is JSON containing stable code and error.
			rj := runWith([]string{"send", "--agent", "planner", "-o", "json", "--", "hi"}, env, term{})
			wantCode(t, rj, tc.wantExit)
			var parsed map[string]string
			require.NoError(t, json.Unmarshal([]byte(rj.stderr), &parsed), "stderr=%q", rj.stderr)
			assert.Equal(t, tc.errCode, parsed["code"])
			assert.Equal(t, tc.errMsg, parsed["error"])

			// Without -o json: stderr prints plain human message (not NEEDS TTY for not_bound).
			rp := runWith([]string{"send", "--agent", "planner", "--", "hi"}, env, term{})
			wantCode(t, rp, tc.wantExit)
			assert.Contains(t, rp.stderr, tc.errMsg)
			assert.NotContains(t, rp.stderr, "NEEDS TTY")
		})
	}
}

func TestSend_CancelsInFlightRequestOnContextCancel(t *testing.T) {
	arrived := make(chan struct{})
	serverCanceled := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 像真实 handler 一样先读完请求体，HTTP/1.1 服务端才会启动后台断连探测。
		_, _ = io.Copy(io.Discard, r.Body)
		close(arrived)
		select {
		case <-r.Context().Done():
			close(serverCanceled)
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	var out, errb bytes.Buffer
	s := &sys{
		ctx:       ctx,
		stdin:     bytes.NewReader(nil),
		stdout:    &out,
		stderr:    &errb,
		lookupEnv: envFor(srv, "agx_app"),
	}
	done := make(chan int, 1)
	go func() {
		done <- run([]string{"send", "--agent", "planner", "-o", "json", "--", "wait"}, s)
	}()

	<-arrived
	cancel()

	select {
	case <-serverCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("server request context was not canceled after client ctx cancel")
	}
	assert.Equal(t, 1, <-done)
}
