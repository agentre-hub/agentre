package ctlcmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// fakeExecutor 是 /ctl/v1/resources 的假执行者：只按 id 读写一份内存数据，记录收到的
// 写请求。它和真执行者一样不认识名字——名字解析是 agrctl 客户端的事。
type fakeExecutor struct {
	t     *testing.T
	token string

	mu     sync.Mutex
	items  map[agentrewire.CtlKind][]*agentrewire.CtlResource
	writes []*agentrewire.CtlWriteRequest
	// writeErr 非空时，写请求一律以 409（writeStatus 非 0 时用它）+ 这条消息失败（审批之后，
	// 如被拒、超时、服务层拒绝）。
	writeErr    string
	writeStatus int
	// failBeforeApproval 非空时，写请求在出审批之前就以 404 + 这条消息失败（如目标不存在）。
	failBeforeApproval string
	// nextID 是 create 返回的新 id。
	nextID int64
	// writeResp 非 nil 时由它给出写入的响应（记忆写入要带回所在的层、是否已存在、超预算）。
	writeResp func(*agentrewire.CtlWriteRequest) *agentrewire.CtlWriteResponse
	// probes 是桌面的 provider-test / provider-discover：记下收到的请求体，按 probeTest / probeModels 作答。
	probes     []string
	probeTest  string
	probeModel []string
	// runs 是 run automation 收到的请求体（普通 JSON，不是 protojson）；runReply / runStatus 是应答。
	runs      []string
	runReply  string
	runStatus int
}

func deptDoc(d *agentrewire.CtlDepartment) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: d}}
}

func projectDoc(p *agentrewire.CtlProject) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: p}}
}

func providerDoc(p *agentrewire.CtlProvider) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: p}}
}

func modelDoc(m *agentrewire.CtlModel) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: m}}
}

func engineDoc(e *agentrewire.CtlEngine) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: e}}
}

func automationDoc(a *agentrewire.CtlAutomation) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: a}}
}

// newFakeExecutor 起一个带固定数据集的假执行者。数据集里故意放了两个同名的 docs 项目
// （在不同父项目下），用来走歧义路径。
func newFakeExecutor(t *testing.T, token string) (*fakeExecutor, *httptest.Server) {
	t.Helper()
	f := &fakeExecutor{t: t, token: token, nextID: 99, items: map[agentrewire.CtlKind][]*agentrewire.CtlResource{
		agentrewire.CtlKind_CTL_KIND_DEPARTMENT: {
			deptDoc(&agentrewire.CtlDepartment{Id: 1, Name: "总部"}),
			deptDoc(&agentrewire.CtlDepartment{Id: 2, Name: "研发部", ParentId: 1, LeadAgentId: 3}),
			deptDoc(&agentrewire.CtlDepartment{Id: 6, Name: "质量部", ParentId: 1}),
			deptDoc(&agentrewire.CtlDepartment{Id: 7, Name: "临时小组", ParentId: 2}),
		},
		agentrewire.CtlKind_CTL_KIND_AGENT: {
			agentDoc(&agentrewire.CtlAgent{Id: 3, Name: "architect", DepartmentId: 2, EngineId: 5, Pinned: true}),
			// reviewer 自己没指定引擎配置，生效的那份继承自部门。
			agentDoc(&agentrewire.CtlAgent{Id: 12, Name: "reviewer", DepartmentId: 2, EngineId: 5, EngineFollows: true}),
			agentDoc(&agentrewire.CtlAgent{Id: 20, Name: "tester", DepartmentId: 6, EngineId: 9}),
		},
		agentrewire.CtlKind_CTL_KIND_PROJECT: {
			projectDoc(&agentrewire.CtlProject{Id: 1, Name: "agentre", Path: "/src/agentre", MemberAgentIds: []int64{3}}),
			projectDoc(&agentrewire.CtlProject{Id: 2, Name: "agentre-hub", Path: "/src/hub"}),
			projectDoc(&agentrewire.CtlProject{Id: 8, Name: "docs", ParentId: 1, Path: "/src/agentre/docs"}),
			projectDoc(&agentrewire.CtlProject{Id: 15, Name: "docs", ParentId: 2, Path: "/src/hub/docs"}),
		},
		agentrewire.CtlKind_CTL_KIND_PROVIDER: {
			providerDoc(&agentrewire.CtlProvider{Id: 1, Name: "anthropic", Type: "anthropic", Enabled: true, ApiKey: "sk-a••••••••1111", ApiKeySet: true, DefaultModelKey: "0b6c-23"}),                                                             //nolint:gosec // 掩码后的假数据，不是凭据。
			providerDoc(&agentrewire.CtlProvider{Id: 4, Name: "openrouter", Type: "openai-chat", BaseUrl: "https://openrouter.ai/api/v1", Enabled: true, ApiKey: "sk-o••••••••3f9a", ApiKeySet: true, DefaultModelKey: "0b6c-21", BackendRefs: 2}), //nolint:gosec // 掩码后的假数据，不是凭据。
		},
		agentrewire.CtlKind_CTL_KIND_MODEL: {
			// Key 是服务生成的 ModelKey（UUID）；用户看得到、用来定位的是 ModelId。
			modelDoc(&agentrewire.CtlModel{Id: 21, ProviderId: 4, Key: "0b6c-21", ModelId: "openai/gpt-5.1", ContextWindow: 400000, Enabled: true, IsDefault: true}),
			modelDoc(&agentrewire.CtlModel{Id: 22, ProviderId: 4, Key: "0b6c-22", ModelId: "openai/gpt-5.1-mini", ContextWindow: 400000, Enabled: true}),
			modelDoc(&agentrewire.CtlModel{Id: 23, ProviderId: 1, Key: "0b6c-23", ModelId: "claude-opus-5", Enabled: true, IsDefault: true}),
			// 同一提供方下 ModelId 重复：走歧义路径。
			modelDoc(&agentrewire.CtlModel{Id: 24, ProviderId: 1, Key: "0b6c-24", ModelId: "claude/dup", Enabled: true}),
			modelDoc(&agentrewire.CtlModel{Id: 25, ProviderId: 1, Key: "0b6c-25", ModelId: "claude/dup", Enabled: true}),
		},
		agentrewire.CtlKind_CTL_KIND_ENGINE: {
			engineDoc(&agentrewire.CtlEngine{Id: 5, Name: "claude-main", Type: "claudecode", ProviderId: 1}),
			engineDoc(&agentrewire.CtlEngine{Id: 9, Name: "codex-main", Type: "codex", ProviderId: 4, ModelId: 21}),
			engineDoc(&agentrewire.CtlEngine{Id: 10, Name: "claw", Type: "openclaw"}),
		},
		agentrewire.CtlKind_CTL_KIND_AUTOMATION: {
			automationDoc(&agentrewire.CtlAutomation{
				Id: 5, Name: "每早审查", Enabled: true,
				ExecutionDevice: "sha256:ab", ExecutionDeviceName: "build-box",
				ScheduleEnabled: true, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai",
				WebhookEnabled: true,
				SourceEnabled:  true, Interpreter: "bash", InterpreterPath: "", Script: "echo hi\necho there",
				Env: []*agentrewire.CtlAutomationEnv{
					{Key: "TOKEN", Value: "********", Secret: true},
					{Key: "BRANCH", Value: "main"},
				},
				ProjectId: 1, AgentId: 12, EngineId: 5,
				Device: "sha256:ab", DeviceName: "build-box",
				ProviderId: 4, ModelId: 21, PermissionMode: "plan", Prompt: "审一遍 {{items}}",
				LastRunStatus: "completed", LastRunAt: 1764900000000,
				RecentRuns: []*agentrewire.CtlAutomationRun{{
					Status: "completed", Trigger: "schedule", FiredAt: 1764900000000, DurationMs: 4200,
					ItemCount: 2, Reason: "2 new items", ConversationId: "c-1", SessionTitle: "每早审查 · 12-05",
				}},
			}),
			automationDoc(&agentrewire.CtlAutomation{
				Id: 6, Name: "盯 PR", ExecutionDevice: "", AgentId: 3, Prompt: "看看新 PR",
			}),
		},
	}}
	mux := http.NewServeMux()
	mux.HandleFunc("/ctl/v1/resources", f.serve)
	mux.HandleFunc("/ctl/v1/provider-test", f.serveProbe)
	mux.HandleFunc("/ctl/v1/provider-discover", f.serveProbe)
	mux.HandleFunc(automationRunPath, f.serveAutomationRun)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeExecutor) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid control token"}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var req agentrewire.CtlRequest
	if err := protojson.Unmarshal(raw, &req); err != nil {
		f.t.Errorf("fake executor: request is not a protojson CtlRequest: %v (%s)", err, raw)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var resp agentrewire.CtlResponse
	switch op := req.GetOp().(type) {
	case *agentrewire.CtlRequest_List:
		resp.Result = &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: f.items[op.List.GetKind()]}}
	case *agentrewire.CtlRequest_Get:
		doc := f.byID(op.Get.GetKind(), op.Get.GetId())
		if doc == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
			return
		}
		resp.Result = &agentrewire.CtlResponse_Get{Get: &agentrewire.CtlGetResponse{Resource: doc}}
	case *agentrewire.CtlRequest_Write:
		f.writes = append(f.writes, op.Write)
		if f.failBeforeApproval != "" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"`+f.failBeforeApproval+`"}`)
			return
		}
		// 和真执行者一样：要审批的调用方先收到 102，告诉它去哪里批准；会话里的记忆写入免审批。
		switch op.Write.GetCaller() {
		case agentrewire.CtlCaller_CTL_CALLER_SESSION:
			if op.Write.GetKind() == agentrewire.CtlKind_CTL_KIND_MEMORY {
				break
			}
			w.Header().Set(approvalPendingHeader, "session=42")
			w.WriteHeader(http.StatusProcessing)
		case agentrewire.CtlCaller_CTL_CALLER_EXTERNAL:
			w.Header().Set(approvalPendingHeader, "desktop")
			w.WriteHeader(http.StatusProcessing)
		}
		w.Header().Del(approvalPendingHeader)
		if f.writeErr != "" {
			status := f.writeStatus
			if status == 0 {
				status = http.StatusConflict
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":"`+f.writeErr+`"}`)
			return
		}
		id := op.Write.GetId()
		if op.Write.GetOp() == agentrewire.CtlOp_CTL_OP_CREATE {
			id = f.nextID
		}
		out := &agentrewire.CtlWriteResponse{Id: id}
		if f.writeResp != nil {
			out = f.writeResp(op.Write)
		}
		resp.Result = &agentrewire.CtlResponse_Write{Write: out}
	default:
		f.t.Errorf("fake executor: request without op: %s", raw)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out, err := protojson.Marshal(&resp)
	if err != nil {
		f.t.Fatalf("marshal: %v", err)
	}
	_, _ = w.Write(out)
}

func (f *fakeExecutor) serveProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid control token"}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.probes = append(f.probes, r.URL.Path+" "+string(raw))
	test, models := f.probeTest, f.probeModel
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "provider-test") {
		_, _ = io.WriteString(w, test)
		return
	}
	var out []string
	for _, m := range models {
		out = append(out, `{"modelId":"`+m+`","name":"`+m+`"}`)
	}
	_, _ = io.WriteString(w, `{"models":[`+strings.Join(out, ",")+`]}`)
}

// serveAutomationRun 是桌面的运行接口：记下请求体，按 runReply / runStatus 作答。
func (f *fakeExecutor) serveAutomationRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid control token"}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.runs = append(f.runs, string(raw))
	reply, status := f.runReply, f.runStatus
	f.mu.Unlock()
	if reply == "" {
		reply = `{"outcome":"started","runId":12,"status":"running"}`
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, reply)
}

// onlyRun 断言恰好收到一次运行请求并交出它的请求体。
func (f *fakeExecutor) onlyRun(t *testing.T) automationRunRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) != 1 {
		t.Fatalf("executor received %d run requests, want exactly 1", len(f.runs))
	}
	var req automationRunRequest
	if err := json.Unmarshal([]byte(f.runs[0]), &req); err != nil {
		t.Fatalf("run request is not JSON: %v (%s)", err, f.runs[0])
	}
	return req
}

func (f *fakeExecutor) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

func (f *fakeExecutor) probeLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.probes...)
}

func (f *fakeExecutor) byID(kind agentrewire.CtlKind, id int64) *agentrewire.CtlResource {
	for _, it := range f.items[kind] {
		if docID(it) == id {
			return it
		}
	}
	return nil
}

func docID(r *agentrewire.CtlResource) int64 {
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		return d.Agent.GetId()
	case *agentrewire.CtlResource_Department:
		return d.Department.GetId()
	case *agentrewire.CtlResource_Project:
		return d.Project.GetId()
	case *agentrewire.CtlResource_Provider:
		return d.Provider.GetId()
	case *agentrewire.CtlResource_Model:
		return d.Model.GetId()
	case *agentrewire.CtlResource_Engine:
		return d.Engine.GetId()
	case *agentrewire.CtlResource_Memory:
		return d.Memory.GetId()
	case *agentrewire.CtlResource_Automation:
		return d.Automation.GetId()
	}
	return 0
}

// onlyWrite 断言恰好收到一条写请求并返回它。
func (f *fakeExecutor) onlyWrite(t *testing.T) *agentrewire.CtlWriteRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) != 1 {
		t.Fatalf("executor received %d write requests, want exactly 1", len(f.writes))
	}
	return proto.Clone(f.writes[0]).(*agentrewire.CtlWriteRequest)
}

func (f *fakeExecutor) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

// term 描述一次调用的终端环境：stdin 是否为 TTY、无回显读到的密钥、stdin 的内容。
type term struct {
	tty     bool
	secrets []string
	stdin   string
}

// cliResult 是一次 agrctl 调用的可观察结果。
type cliResult struct {
	code           int
	stdout, stderr string
	// prompts 是无回显读取时给出的提示。
	prompts []string
}

func runWith(args []string, lookupEnv func(string) (string, bool), tm term) cliResult {
	var out, errb bytes.Buffer
	res := cliResult{}
	secrets := append([]string(nil), tm.secrets...)
	s := &sys{
		stdin:      strings.NewReader(tm.stdin),
		stdout:     &out,
		stderr:     &errb,
		lookupEnv:  lookupEnv,
		stdinIsTTY: tm.tty,
		readSecret: func(prompt string) (string, error) {
			res.prompts = append(res.prompts, prompt)
			if len(secrets) == 0 {
				return "", io.EOF
			}
			v := secrets[0]
			secrets = secrets[1:]
			return v, nil
		},
	}
	res.code = run(args, s)
	res.stdout, res.stderr = out.String(), errb.String()
	return res
}
