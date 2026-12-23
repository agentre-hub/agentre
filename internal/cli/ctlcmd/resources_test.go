package ctlcmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentre-hub/agentre/internal/pkg/ctlendpoint"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

const tok = "tok"

// noEnv 是一个什么环境变量都没有的 lookupEnv。
func noEnv(string) (string, bool) { return "", false }

// handshakeEnv 让 agrctl 只能从握手文件拿到端点与 token（不是会话调用）。
func handshakeEnv(t *testing.T, srv *httptest.Server) func(string) (string, bool) {
	t.Helper()
	dir := t.TempDir()
	if err := ctlendpoint.Write(dir, ctlendpoint.Endpoint{URL: srv.URL, Token: tok}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", dir)
	return noEnv
}

// handshakeEnvWithMarker 像 handshakeEnv，但额外让 lookupEnv 报告一个已知 agent CLI 的
// 环境标记（见 agentEnvMarkers），用来测试「stdin 是 TTY 但带着标记」这一支。
func handshakeEnvWithMarker(t *testing.T, srv *httptest.Server, marker string) func(string) (string, bool) {
	t.Helper()
	dir := t.TempDir()
	if err := ctlendpoint.Write(dir, ctlendpoint.Endpoint{URL: srv.URL, Token: tok}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", dir)
	return func(k string) (string, bool) {
		if k == marker {
			return "1", true
		}
		return "", false
	}
}

// tableRows 把表格输出拆成「行 → 按空白切开的列」。
func tableRows(out string) [][]string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	rows := make([][]string, 0, len(lines))
	for _, line := range lines {
		rows = append(rows, strings.Fields(line))
	}
	return rows
}

func wantCode(t *testing.T, r cliResult, code int) {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", r.code, code, r.stdout, r.stderr)
	}
}

// ─── list ───────────────────────────────────────────────────────────────

func TestList_GivenAgentsWhenListedThenTableStartsWithIDAndShowsNamesNotIDs(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "agents"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	rows := tableRows(r.stdout)
	if got := rows[0]; !slices.Equal(got, []string{"ID", "NAME", "DEPARTMENT", "ENGINE", "PINNED"}) {
		t.Fatalf("header = %v", got)
	}
	if got := rows[1]; !slices.Equal(got, []string{"3", "architect", "研发部", "claude-main", "yes"}) {
		t.Fatalf("first row = %v", got)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want header + 3 agents", len(rows))
	}
}

func TestList_GivenDepartmentFilterWhenListedThenOnlyThatDepartmentsAgents(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "agents", "--department", "质量部"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	rows := tableRows(r.stdout)
	if len(rows) != 2 || rows[1][1] != "tester" {
		t.Fatalf("rows = %v, want only tester", rows)
	}
}

func TestList_GivenModelsOfProviderWhenListedThenDefaultMarked(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "models", "--provider", "openrouter"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	rows := tableRows(r.stdout)
	if len(rows) != 3 {
		t.Fatalf("rows = %v, want header + 2 openrouter models", rows)
	}
	if rows[0][0] != "ID" || rows[1][1] != "openai/gpt-5.1" || rows[1][len(rows[1])-1] != "*" {
		t.Fatalf("rows = %v, want ID first and openai/gpt-5.1 marked default", rows)
	}
	if strings.Contains(r.stdout, "claude-opus-5") || strings.Contains(r.stdout, "0b6c-") {
		t.Fatalf("stdout = %q, must not include other providers' models", r.stdout)
	}
}

func TestList_GivenJSONOutputWhenListedThenArrayWithAPIKeySetOnly(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "providers", "-o", "json"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	var got []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout is not a JSON array: %v (%q)", err, r.stdout)
	}
	if len(got) != 2 || got[1]["name"] != "openrouter" || got[1]["apiKeySet"] != true {
		t.Fatalf("json = %v", got)
	}
	if _, ok := got[1]["apiKey"]; ok {
		t.Fatalf("apiKey 字段不得出现在输出里：%v", got[1])
	}
	assertNoKeyCharacters(t, r.stdout)
}

func TestList_GivenProvidersTableThenNoKeyOrMaskPrinted(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "providers"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	assertNoKeyCharacters(t, r.stdout)
}

// assertNoKeyCharacters 钉死「agrctl 输出里不出现 API key 的任何字符，连掩码也不」。
// fake 执行者故意回了掩码形状的值（sk-o••••3f9a），输出里不得出现它的任何片段。
func assertNoKeyCharacters(t *testing.T, out string) {
	t.Helper()
	for _, leak := range []string{"sk-o", "sk-a", "3f9a", "1111", "•"} {
		if strings.Contains(out, leak) {
			t.Fatalf("输出泄露了密钥片段 %q：%q", leak, out)
		}
	}
}

func TestList_GivenUnknownFormatOrResourceThenUsageError(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"list", "providers", "-o", "yaml"},
		{"list", "widgets"},
		{"list"},
		{"list", "agents", "--bogus"},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
		if !strings.HasPrefix(r.stderr, "Error:") {
			t.Fatalf("%v: stderr = %q, want Error: prefix", args, r.stderr)
		}
	}
}

// ─── get and locating ──────────────────────────────────────────────────

func TestGet_GivenParentChildPathWhenGotThenThatProjectAsJSON(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "project", "agentre/docs"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	var got map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, r.stdout)
	}
	if got["id"] != float64(8) || got["parent"] != "agentre" {
		t.Fatalf("json = %v, want project 8 under agentre", got)
	}
}

func TestGet_GivenNumericIDWhenGotThenThatResource(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "project", "15"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, `"parent": "agentre-hub"`) {
		t.Fatalf("stdout = %q, want project 15", r.stdout)
	}
}

func TestGet_GivenAmbiguousNameWhenGotThenListsCandidatesAndExampleExit2(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "project", "docs"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	for _, want := range []string{
		`Error: project "docs" is ambiguous — 2 matches:`,
		"8", "agentre/docs",
		"15", "agentre-hub/docs",
		"e.g. agrctl get project agentre/docs",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr = %q, want %q", r.stderr, want)
		}
	}
	if r.stdout != "" {
		t.Fatalf("stdout = %q, want empty", r.stdout)
	}
}

func TestGet_GivenUnknownNameThenNotFoundExit1(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"delete", "agent", "nobody"}, envFor(srv, tok), term{})
	wantCode(t, r, 1)
	if strings.TrimSpace(r.stderr) != `Error: agent "nobody" not found` {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestGet_GivenProviderSlashModelIDWhenGotThenSplitOnFirstSlash(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "model", "openrouter/openai/gpt-5.1"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	var got map[string]any
	_ = json.Unmarshal([]byte(r.stdout), &got)
	if got["id"] != float64(21) || got["provider"] != "openrouter" || got["modelId"] != "openai/gpt-5.1" || got["key"] != "0b6c-21" {
		t.Fatalf("json = %v, want model 21 with its ModelKey shown", got)
	}
}

func TestGet_GivenModelKeyInsteadOfModelIDThenNotFound(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "model", "openrouter/0b6c-21"}, envFor(srv, tok), term{})
	wantCode(t, r, 1)
	if !strings.Contains(r.stderr, `model "openrouter/0b6c-21" not found`) {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestGet_GivenRepeatedModelIDUnderOneProviderThenAmbiguousWithIDExample(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "model", "anthropic/claude/dup"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	for _, want := range []string{
		`Error: model "anthropic/claude/dup" is ambiguous — 2 matches:`,
		"24", "25",
		"e.g. agrctl get model 24",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr = %q, want %q", r.stderr, want)
		}
	}
	// 数字 id 仍然可用。
	r = runWith([]string{"get", "model", "25"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
}

func TestGet_GivenProviderThenMaskedKeyModelsAndReferences(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "provider", "openrouter"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	var got struct {
		APIKeySet    bool   `json:"apiKeySet"`
		DefaultModel string `json:"defaultModel"`
		Models       []struct {
			Key string `json:"key"`
		} `json:"models"`
		References struct {
			EngineProfiles int `json:"engineProfiles"`
		} `json:"references"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatal(err)
	}
	if !got.APIKeySet || got.DefaultModel != "openai/gpt-5.1" || len(got.Models) != 2 || got.References.EngineProfiles != 2 {
		t.Fatalf("json = %+v", got)
	}
	assertNoKeyCharacters(t, r.stdout)
}

func TestGet_GivenMissingLocatorThenUsageError(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "project"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
}

// ─── create / update / delete ──────────────────────────────────────────

func TestUpdate_GivenOneFlagWhenUpdatedThenOnlyThatFieldSentByID(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "agent", "reviewer", "--department", "质量部"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetOp() != agentrewire.CtlOp_CTL_OP_UPDATE || w.GetKind() != agentrewire.CtlKind_CTL_KIND_AGENT || w.GetId() != 12 {
		t.Fatalf("write = %v", w)
	}
	if !slices.Equal(w.GetFields(), []string{"departmentId"}) || w.GetResource().GetAgent().GetDepartmentId() != 6 {
		t.Fatalf("write fields = %v resource = %v", w.GetFields(), w.GetResource())
	}
	if strings.TrimSpace(r.stdout) != "agent reviewer updated" {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

func TestUpdate_GivenNoFieldFlagsThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "agent", "reviewer"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

func TestCreate_GivenDepartmentWithReferencesWhenCreatedThenResolvedIDsAndCreatedLine(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "department", "--name", "研发二部", "--parent", "总部", "--lead", "architect"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	d := w.GetResource().GetDepartment()
	if w.GetOp() != agentrewire.CtlOp_CTL_OP_CREATE || d.GetName() != "研发二部" || d.GetParentId() != 1 || d.GetLeadAgentId() != 3 {
		t.Fatalf("write = %v", w)
	}
	for _, f := range []string{"name", "parentId", "leadAgentId"} {
		if !slices.Contains(w.GetFields(), f) {
			t.Fatalf("fields = %v, want %s", w.GetFields(), f)
		}
	}
	if strings.TrimSpace(r.stdout) != "department 研发二部 created (id 99)" {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

// 执行目标随旧执行模型取消（spec 2026-11-25 决策 15）：agent 不再有 --backend，给了是用法错误。
func TestCreate_GivenTheRemovedBackendFlagThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "agent", "--name", "helper", "--backend", "codex-main"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// Given reviewer 自己没指定引擎配置（继承部门的 claude-main），architect 自己指定了 claude-main
// When get agent Then engine 写生效的那份引擎配置的名字，engineFollows 说它是不是继承来的。
func TestGet_GivenAgentsThenEngineIsTheEffectiveProfileAndWhetherItIsInherited(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	for name, follows := range map[string]bool{"reviewer": true, "architect": false} {
		r := runWith([]string{"get", "agent", name}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		var got struct {
			Engine        string `json:"engine"`
			EngineFollows bool   `json:"engineFollows"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("stdout = %q: %v", r.stdout, err)
		}
		if got.Engine != "claude-main" || got.EngineFollows != follows {
			t.Fatalf("%s: engine = %q follows = %v, want claude-main %v", name, got.Engine, got.EngineFollows, follows)
		}
	}
}

func TestCreate_GivenAmbiguousFlagReferenceThenExit2AndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "project", "--name", "guide", "--parent", "docs"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, `project "docs" is ambiguous`) || !strings.Contains(r.stderr, "--parent agentre/docs") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

func TestUpdate_GivenProjectMemberFlagsThenAddRemoveIDs(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "project", "agentre", "--add-member", "reviewer", "--remove-member", "architect", "--color", "green"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if !slices.Equal(w.GetAddMemberAgentIds(), []int64{12}) || !slices.Equal(w.GetRemoveMemberAgentIds(), []int64{3}) {
		t.Fatalf("write = %v", w)
	}
	if !slices.Equal(w.GetFields(), []string{"color"}) || w.GetResource().GetProject().GetColor() != "green" {
		t.Fatalf("fields = %v", w.GetFields())
	}
}

func TestModel_GivenCreateWithoutKeyThenCreatedAsProviderSlashModelID(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "model", "--provider", "openrouter", "--model-id", "qwen/qwen3-coder"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	m := w.GetResource().GetModel()
	if m.GetProviderId() != 4 || m.GetModelId() != "qwen/qwen3-coder" || m.GetKey() != "" || slices.Contains(w.GetFields(), "key") {
		t.Fatalf("write = %v", w)
	}
	if strings.TrimSpace(r.stdout) != "model openrouter/qwen/qwen3-coder created (id 99)" {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

func TestModel_GivenKeyFlagThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"create", "model", "--provider", "openrouter", "--key", "qwen3", "--model-id", "qwen/qwen3-coder"},
		{"update", "model", "openrouter/openai/gpt-5.1", "--key", "x"},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// 新建的供应商还没有模型，启用不可能成功：带 --enable 在审批前以参数错误退出，什么都不写。
func TestProvider_GivenCreateWithEnableThenUsageErrorBeforeApprovalAndHint(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	const secret = "sk-MUST-NOT-LEAK" //nolint:gosec // 测试用假密钥，断言它不会出现在错误里。
	for _, args := range [][]string{
		{"create", "provider", "--type", "openai-chat", "--name", "my provider", "--enable", "--api-key=" + secret},
		{"create", "provider", "--type", "openai-chat", "--name", "my provider", "--enable=true", "--api-key=" + secret},
		{"create", "provider", "--type", "openai-chat", "--name", "my provider", "--enable=false", "--api-key=" + secret},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
		if !strings.Contains(strings.ToLower(r.stderr), "create a model first") {
			t.Fatalf("%v: stderr = %q, want the create-a-model-first hint", args, r.stderr)
		}
		if !strings.Contains(r.stderr, "agrctl update provider 'my provider' --enable") {
			t.Fatalf("%v: stderr = %q, want a copyable update-provider command with the quoted name", args, r.stderr)
		}
		if strings.Contains(r.stdout+r.stderr, secret) {
			t.Fatalf("%v: the API key was echoed: %q", args, r.stderr)
		}
	}
	noName := runWith([]string{"create", "provider", "--type", "openai-chat", "--enable"}, envFor(srv, tok), term{})
	wantCode(t, noName, 2)
	if !strings.Contains(noName.stderr, "agrctl update provider <name> --enable") {
		t.Fatalf("stderr = %q, want a placeholder when --name was not given", noName.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// 会话、桌面与账号 server 三个执行者都在 agrctl 侧被同一道检查拦下：连请求都不发。
func TestProvider_GivenCreateWithEnableThenNoExecutorIsContacted(t *testing.T) {
	t.Run("session and desktop", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)
		args := []string{"create", "provider", "--type", "openai-chat", "--name", "p", "--enable"}

		session := runWith(args, envMap("AGENTRE_CTL_ENDPOINT", srv.URL, "AGENTRE_CTL_TOKEN", tok), term{})
		wantCode(t, session, 2)

		desktop := runWith(args, handshakeEnv(t, srv), term{})
		wantCode(t, desktop, 2)

		if hits.Load() != 0 {
			t.Fatalf("executor received %d requests; the usage error must be decided before connecting", hits.Load())
		}
	})
	t.Run("account", func(t *testing.T) {
		dir := accountDirs(t)
		f := newFakeServer(t)
		f.saveLogin(t, dir)
		r := runWith([]string{"create", "provider", "--type", "openai-chat", "--name", "p", "--enable"}, envMap(), human)
		wantCode(t, r, 2)
		if f.serverHits() != 0 || f.exec.writeCount() != 0 {
			t.Fatalf("account server hits = %d, writes = %d; nothing may be sent", f.serverHits(), f.exec.writeCount())
		}
	})
}

// update 仍然可以启用：先建模型，再用这条命令。
func TestProvider_GivenUpdateWithEnableThenSendsEnabled(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "openrouter", "--enable"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if !slices.Contains(w.GetFields(), "enabled") || !w.GetResource().GetProvider().GetEnabled() {
		t.Fatalf("write = %v, want enabled=true", w)
	}
}

// --disable 在 create 上继续可用（新供应商本来就是停用的），脚本照旧不被打断。
func TestProvider_GivenCreateWithDisableThenCreatesDisabled(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "provider", "--type", "openai-chat", "--name", "p2", "--api-key=sk-x", "--disable"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetResource().GetProvider().GetEnabled() {
		t.Fatalf("provider enabled = true, want the new provider disabled: %v", w)
	}
}

func TestProvider_GivenDefaultModelByModelIDThenSendsThatModelsKey(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "openrouter", "--default-model", "openai/gpt-5.1-mini"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetResource().GetProvider().GetDefaultModelKey(); got != "0b6c-22" {
		t.Fatalf("defaultModelKey = %q, want the ModelKey of openai/gpt-5.1-mini", got)
	}
}

func TestModel_GivenDefaultFlagThenIsDefaultField(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "model", "openrouter/openai/gpt-5.1-mini", "--default"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetId() != 22 || !slices.Equal(w.GetFields(), []string{"isDefault"}) || !w.GetResource().GetModel().GetIsDefault() {
		t.Fatalf("write = %v", w)
	}
}

func TestModel_GivenTextOnlyWhenUpdatedThenTextOnlyField(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "model", "openrouter/openai/gpt-5.1-mini", "--text-only"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if !slices.Equal(w.GetFields(), []string{"textOnly"}) || !w.GetResource().GetModel().GetTextOnly() {
		t.Fatalf("write = %v", w)
	}
}

func TestModel_GivenImageInputWhenCreatedThenSupportsImages(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "model", "--provider", "openrouter", "--model-id", "qwen/qwen3-vl", "--image-input"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if !slices.Contains(w.GetFields(), "textOnly") || w.GetResource().GetModel().GetTextOnly() {
		t.Fatalf("fields = %v textOnly = %v", w.GetFields(), w.GetResource().GetModel().GetTextOnly())
	}
}

// 创建时不给图片相关的参数就是「支持图片」：不查内置目录，也不发这个字段。
func TestModel_GivenCreateWithoutImageFlagsThenSupportsImagesByDefault(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "model", "--provider", "openrouter", "--model-id", "qwen/qwen3-coder"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if slices.Contains(w.GetFields(), "textOnly") || w.GetResource().GetModel().GetTextOnly() {
		t.Fatalf("fields = %v", w.GetFields())
	}
}

func TestModel_GivenImageInputAndTextOnlyTogetherThenUsageError(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"create", "model", "--provider", "openrouter", "--model-id", "qwen/qwen3-coder", "--image-input", "--text-only"},
		{"update", "model", "openrouter/openai/gpt-5.1", "--image-input", "--text-only"},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// get model 的 JSON 恒带 imageInput：支持图片为 true，仅文本为 false。
func TestGet_GivenModelThenImageInputAlwaysPresent(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.items[agentrewire.CtlKind_CTL_KIND_MODEL][1] = modelDoc(&agentrewire.CtlModel{
		Id: 22, ProviderId: 4, Key: "0b6c-22", ModelId: "openai/gpt-5.1-mini", ContextWindow: 400000, Enabled: true, TextOnly: true,
	})
	for ref, want := range map[string]bool{
		"openrouter/openai/gpt-5.1":      true,
		"openrouter/openai/gpt-5.1-mini": false,
	} {
		r := runWith([]string{"get", "model", ref}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		var got struct {
			ImageInput *bool `json:"imageInput"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatal(err)
		}
		if got.ImageInput == nil || *got.ImageInput != want {
			t.Fatalf("%s: json = %s", ref, r.stdout)
		}
	}
}

// 上下文窗口留空的模型显示此刻实际会用的数字;执行端没报这个数字时显示填的那个。
func TestModel_GivenAnEmptyContextWindowThenTheEffectiveOneIsShown(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.items[agentrewire.CtlKind_CTL_KIND_MODEL][1] = modelDoc(&agentrewire.CtlModel{
		Id: 22, ProviderId: 4, Key: "0b6c-22", ModelId: "openai/gpt-5.1-mini", EffectiveContextWindow: 272000, Enabled: true,
	})
	for args, want := range map[string]string{
		"get model openrouter/openai/gpt-5.1-mini": `"contextWindow": 272000`,
		"get model openrouter/openai/gpt-5.1":      `"contextWindow": 400000`,
		"get provider openrouter":                  `"contextWindow": 272000`,
		"list model":                               " 272000 ",
	} {
		r := runWith(strings.Fields(args), envFor(srv, tok), term{})
		wantCode(t, r, 0)
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("%s: want %s in\n%s", args, want, r.stdout)
		}
	}
}

func TestModel_GivenEnableAndDisableTogetherThenUsageError(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "model", "openrouter/openai/gpt-5.1", "--enable", "--disable"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
}

func TestDelete_GivenCascadeAndForceThenCarriedOnRequest(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"delete", "department", "临时小组", "--cascade"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetOp() != agentrewire.CtlOp_CTL_OP_DELETE || w.GetId() != 7 || !w.GetCascade() || w.GetForce() {
		t.Fatalf("write = %v", w)
	}
	if strings.TrimSpace(r.stdout) != "department 临时小组 deleted" {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

// --cascade=false / --force=false 是显式关掉，不能因为 flag 出现过就当成打开——那会把
// 整棵子树连同 Agent 删掉，或强删仍被引用的提供方。
func TestDelete_GivenCascadeOrForceFalseThenOff(t *testing.T) {
	for _, args := range [][]string{
		{"delete", "department", "临时小组", "--cascade=false"},
		{"delete", "provider", "openrouter", "--force=false"},
	} {
		f, srv := newFakeExecutor(t, tok)
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		if w := f.onlyWrite(t); w.GetCascade() || w.GetForce() {
			t.Fatalf("%v: write = %v", args, w)
		}
	}
}

func TestDelete_GivenCascadeOnNonDepartmentThenUsageError(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"delete", "agent", "reviewer", "--cascade"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
}

func TestWrite_GivenExecutorRejectsThenMessagePassedThroughExit1(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.writeErr = "provider openrouter is referenced by 2 backends; pass --force to delete anyway"
	r := runWith([]string{"delete", "provider", "openrouter"}, envFor(srv, tok), term{})
	wantCode(t, r, 1)
	if strings.TrimSpace(r.stderr) != "waiting for approval in session #42 …\nError: "+f.writeErr {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// ─── engines and --config ─────────────────────────────────────────────

func TestEngine_GivenConfigOfItsTypeThenSentAsConfigJSON(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "engine", "--type", "codex", "--name", "codex-2", "--provider", "openrouter", "--model", "openai/gpt-5.1",
		"--env", "A=1", "--config", `{"sandbox":"workspace-write","approval":"on-request"}`}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	b := f.onlyWrite(t).GetResource().GetEngine()
	if b.GetType() != "codex" || b.GetProviderId() != 4 || b.GetModelId() != 21 || b.GetEnv()["A"] != "1" {
		t.Fatalf("backend = %v", b)
	}
	var cfg map[string]string
	if err := json.Unmarshal([]byte(b.GetConfigJson()), &cfg); err != nil || cfg["sandbox"] != "workspace-write" {
		t.Fatalf("configJson = %q", b.GetConfigJson())
	}
}

// 规格「用户能新建一个 Antigravity 后端」：agrctl 认得 antigravity 这个类型，create 与
// list --type 都不报未知类型。
func TestEngine_GivenAntigravityTypeThenCreatedAndFilterable(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "engine", "--type", "antigravity", "--name", "agy", "--provider", "openrouter"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if b := f.onlyWrite(t).GetResource().GetEngine(); b.GetType() != "antigravity" || b.GetProviderId() != 4 {
		t.Fatalf("backend = %v", b)
	}
	r = runWith([]string{"list", "engines", "--type", "antigravity"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
}

func TestEngine_GivenConfigFileThenReadFromFile(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	path := filepath.Join(t.TempDir(), "cfg.json")
	if err := os.WriteFile(path, []byte(`{"approval":"never"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runWith([]string{"update", "engine", "codex-main", "--config-file", path}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if !slices.Equal(w.GetFields(), []string{"configJson"}) || !strings.Contains(w.GetResource().GetEngine().GetConfigJson(), "never") {
		t.Fatalf("write = %v", w)
	}
}

func TestEngine_GivenConfigKeyOfAnotherTypeThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"update", "engine", "codex-main", "--config", `{"hermesUrl":"http://x"}`},
		{"create", "engine", "--type", "codex", "--name", "x", "--config", `not json`},
		{"create", "engine", "--type", "nope", "--name", "x"},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// ─── secrets ───────────────────────────────────────────────────────────

func TestSecret_GivenBareAPIKeyOnTTYThenReadWithoutEchoAndNeverEchoed(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "openrouter", "--api-key"}, handshakeEnv(t, srv), term{tty: true, secrets: []string{"sk-secret-value"}})
	wantCode(t, r, 0)
	if len(r.prompts) != 1 || !strings.Contains(r.prompts[0], "API key") {
		t.Fatalf("prompts = %v, want one API key prompt", r.prompts)
	}
	w := f.onlyWrite(t)
	if w.GetResource().GetProvider().GetApiKey() != "sk-secret-value" || !slices.Equal(w.GetFields(), []string{"apiKey"}) {
		t.Fatalf("write = %v", w)
	}
	if strings.Contains(w.GetCommand(), "sk-secret") || strings.Contains(r.stdout+r.stderr, "sk-secret") {
		t.Fatalf("secret leaked: command=%q stdout=%q stderr=%q", w.GetCommand(), r.stdout, r.stderr)
	}
}

func TestSecret_GivenBareAPIKeyWithoutTTYThenNeedsTTYExit3AndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "openrouter", "--api-key"}, envFor(srv, tok), term{tty: false})
	wantCode(t, r, 3)
	if !strings.HasPrefix(r.stderr, "NEEDS TTY: --api-key") || !strings.Contains(r.stderr, "own terminal") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if f.writeCount() != 0 || len(r.prompts) != 0 {
		t.Fatal("no prompt and no write expected")
	}
}

func TestSecret_GivenInlineAPIKeyWithoutTTYThenWrittenAndRedactedInCommand(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "openrouter", "--api-key=sk-inline"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetResource().GetProvider().GetApiKey() != "sk-inline" {
		t.Fatalf("write = %v", w)
	}
	if strings.Contains(w.GetCommand(), "sk-inline") || !strings.Contains(w.GetCommand(), "--api-key=…") {
		t.Fatalf("command = %q, want redacted", w.GetCommand())
	}
}

func TestSecret_GivenExplicitEmptyAPIKeyThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"update", "provider", "openrouter", "--api-key="},
		{"create", "provider", "--name", "p2", "--type", "openai-chat", "--api-key="},
	} {
		r := runWith(args, envFor(srv, tok), term{tty: true})
		wantCode(t, r, 2)
		if !strings.Contains(r.stderr, "API key cannot be empty") {
			t.Fatalf("%v: stderr = %q", args, r.stderr)
		}
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

func TestSecret_GivenSpaceSeparatedAPIKeyThenUsageError(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "openrouter", "--api-key", "sk-x"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// ─── 引擎配置不带设备，也不带任何凭据 ────────────────────────────────────────

func TestEngine_GivenListThenNoDeviceOrTokenColumnAndNoSecretField(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "engines"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	rows := tableRows(r.stdout)
	if got := rows[0]; !slices.Equal(got, []string{"ID", "NAME", "TYPE", "PROVIDER", "MODEL"}) {
		t.Fatalf("header = %v", got)
	}
	r = runWith([]string{"get", "engine", "claw"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	for _, banned := range []string{`"token"`, `"device"`, `"cliPath"`, "apiKey"} {
		if strings.Contains(r.stdout, banned) {
			t.Fatalf("engine output must not carry %s: %q", banned, r.stdout)
		}
	}
}

func TestEngine_GivenTokenOrDeviceFlagThenUnknownFlagAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"update", "engine", "claw", "--token=abc"},
		{"create", "engine", "--type", "codex", "--name", "x", "--device", "build-box"},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
		if !strings.Contains(r.stderr, "unknown flag") {
			t.Fatalf("%v: stderr = %q", args, r.stderr)
		}
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

func TestBackend_GivenTheOldResourceNameThenUnknownResource(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "backends"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, "engine") {
		t.Fatalf("stderr = %q, want the resource list to name engine", r.stderr)
	}
}

// ─── caller classification ─────────────────────────────────────────────

func TestCaller_GivenSessionTokenInEnvThenSessionCallerAndWaitingLine(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, envFor(srv, tok), term{tty: true})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetCaller(); got != agentrewire.CtlCaller_CTL_CALLER_SESSION {
		t.Fatalf("caller = %v", got)
	}
	if !strings.Contains(r.stderr, "waiting for approval in session #42 …") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestCaller_GivenHandshakeTokenWithoutTTYThenExternalCaller(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, handshakeEnv(t, srv), term{tty: false})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetCaller() != agentrewire.CtlCaller_CTL_CALLER_EXTERNAL {
		t.Fatalf("caller = %v", w.GetCaller())
	}
	if w.GetCommand() != "agrctl update agent reviewer --description x" {
		t.Fatalf("command = %q", w.GetCommand())
	}
	if !strings.Contains(r.stderr, "waiting for approval in the Agentre desktop …") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestApproval_GivenRejectedOrTimedOutThenExecutorMessageExit1(t *testing.T) {
	for _, msg := range []string{"rejected in session #42", "approval timed out"} {
		f, srv := newFakeExecutor(t, tok)
		f.writeErr = msg
		r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, envFor(srv, tok), term{})
		wantCode(t, r, 1)
		if r.stderr != "waiting for approval in session #42 …\nError: "+msg+"\n" {
			t.Fatalf("stderr = %q", r.stderr)
		}
	}
}

func TestApproval_GivenExternalRejectedThenExit1(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.writeErr = "rejected in the Agentre desktop"
	r := runWith([]string{"delete", "agent", "reviewer"}, handshakeEnv(t, srv), term{tty: false})
	wantCode(t, r, 1)
	if r.stderr != "waiting for approval in the Agentre desktop …\nError: rejected in the Agentre desktop\n" {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// TestApproval_GivenExecutorFailsBeforeApprovalThenNoWaitingLine：waiting 行只在执行者真的
// 挂起等审批时才出现，请求本身就不成立时不说「在等审批」。
func TestApproval_GivenExecutorFailsBeforeApprovalThenNoWaitingLine(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.failBeforeApproval = "agent id 12 not found"
	r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, envFor(srv, tok), term{})
	wantCode(t, r, 1)
	if r.stderr != "Error: agent id 12 not found\n" {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestCaller_GivenExternalCallerThenReportsParentPidAndCwd(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, handshakeEnv(t, srv), term{tty: false})
	wantCode(t, r, 0)
	info := f.onlyWrite(t).GetCallerInfo()
	wd, _ := os.Getwd()
	if info == nil || info.GetPid() != int64(os.Getppid()) || info.GetCwd() != wd {
		t.Fatalf("callerInfo = %v, want pid %d cwd %q", info, os.Getppid(), wd)
	}
}

func TestCaller_GivenHumanOrSessionCallerThenNoCallerInfo(t *testing.T) {
	for name, tc := range map[string]struct {
		session bool
		tty     bool
	}{"human": {tty: true}, "session": {session: true}} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFakeExecutor(t, tok)
			env := handshakeEnv(t, srv)
			if tc.session {
				env = envFor(srv, tok)
			}
			r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, env, term{tty: tc.tty})
			wantCode(t, r, 0)
			if info := f.onlyWrite(t).GetCallerInfo(); info != nil {
				t.Fatalf("callerInfo = %v, want none for a %s caller", info, name)
			}
		})
	}
}

func TestCaller_GivenHandshakeTokenOnTTYThenHumanCallerWithoutWaiting(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, handshakeEnv(t, srv), term{tty: true})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetCaller(); got != agentrewire.CtlCaller_CTL_CALLER_HUMAN {
		t.Fatalf("caller = %v", got)
	}
	if strings.Contains(r.stderr, "waiting") {
		t.Fatalf("stderr = %q, a human caller does not wait for approval", r.stderr)
	}
}

// TestCaller_GivenHandshakeTokenOnTTYWithAgentMarkerThenExternalCaller：stdin 是 TTY，但
// 环境里带着已知 agent CLI 的标记（agentEnvMarkers）——调用方很可能是跑在终端里的 agent
// CLI 自己起的子进程，不是人在敲键盘，因此仍判 EXTERNAL，走桌面弹窗审批。
func TestCaller_GivenHandshakeTokenOnTTYWithAgentMarkerThenExternalCaller(t *testing.T) {
	for _, marker := range []string{"AI_AGENT", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "GEMINI_CLI", "OPENCODE", "CODEX_SANDBOX"} {
		t.Run(marker, func(t *testing.T) {
			f, srv := newFakeExecutor(t, tok)
			r := runWith([]string{"update", "agent", "reviewer", "--description", "x"}, handshakeEnvWithMarker(t, srv, marker), term{tty: true})
			wantCode(t, r, 0)
			if got := f.onlyWrite(t).GetCaller(); got != agentrewire.CtlCaller_CTL_CALLER_EXTERNAL {
				t.Fatalf("caller = %v, want EXTERNAL when %s is set", got, marker)
			}
			if !strings.Contains(r.stderr, "waiting for approval in the Agentre desktop …") {
				t.Fatalf("stderr = %q", r.stderr)
			}
		})
	}
}

func TestCaller_GivenHumanDeleteWhenNotConfirmedThenNoWriteExit1(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"delete", "agent", "reviewer"}, handshakeEnv(t, srv), term{tty: true, stdin: "n\n"})
	wantCode(t, r, 1)
	if f.writeCount() != 0 {
		t.Fatal("declined delete must not be sent")
	}
	if !strings.Contains(r.stderr, "[y/N]") {
		t.Fatalf("stderr = %q, want a y/N question", r.stderr)
	}
}

func TestCaller_GivenHumanDeleteWhenConfirmedThenDeleted(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"delete", "agent", "reviewer"}, handshakeEnv(t, srv), term{tty: true, stdin: "y\n"})
	wantCode(t, r, 0)
	if f.onlyWrite(t).GetId() != 12 {
		t.Fatal("confirmed delete must be sent")
	}
}

// ─── connection ────────────────────────────────────────────────────────

func TestConnection_GivenUnreachableExecutorThenExit1(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	env := envFor(srv, tok)
	srv.Close()
	r := runWith([]string{"list", "agents"}, env, term{})
	wantCode(t, r, 1)
	if !strings.HasPrefix(r.stderr, "Error:") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// ─── help ──────────────────────────────────────────────────────────────

func TestHelp_GivenProviderThenEnableIsUpdateOnly(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"help", "provider"}, noEnv, term{})
	wantCode(t, r, 0)
	for _, line := range strings.Split(r.stdout, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--enable") {
			if !strings.Contains(line, "update only") {
				t.Fatalf("--enable line = %q, want (update only)", line)
			}
			return
		}
	}
	t.Fatalf("stdout has no --enable line:\n%s", r.stdout)
}

func TestHelp_GivenResourceThenFlagsAndSecretsWithoutConnecting(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"help", "provider"}, noEnv, term{})
	wantCode(t, r, 0)
	for _, want := range []string{"--name", "--base-url", "--api-key", "shell history", "Example"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("stdout = %q, want %q", r.stdout, want)
		}
	}
}

func TestHelp_GivenEngineTypeThenItsConfigFieldsOnly(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"help", "engine", "codex"}, noEnv, term{})
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, "sandbox") || !strings.Contains(r.stdout, "approval") {
		t.Fatalf("stdout = %q", r.stdout)
	}
	if strings.Contains(r.stdout, "hermesUrl") {
		t.Fatalf("stdout = %q, must not list other types' config", r.stdout)
	}
}

// openclaw 的帮助不再有 token：引擎配置不带凭据，凭据属于设备。
func TestHelp_GivenOpenClawThenNoTokenFlagButTheDeviceOwnsCredentials(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"help", "engine", "openclaw"}, noEnv, term{})
	wantCode(t, r, 0)
	if strings.Contains(r.stdout, "--token") || !strings.Contains(r.stdout, "a device keeps its own") {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

// 每个类型帮助里的示例都要能照抄运行：需要提供方 / 模型的类型，示例里就要带上。
func TestHelp_GivenTypeNeedingProviderThenExampleCarriesIt(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	for typ, wants := range map[string][]string{
		"builtin": {"--provider "},
		"piagent": {"--provider ", "--model "},
		// antigravity 必须绑定 gemini 供应商（规格「建后端：必须绑定一个 gemini 供应商」）。
		"antigravity": {"--provider "},
	} {
		r := runWith([]string{"help", "engine", typ}, noEnv, term{})
		wantCode(t, r, 0)
		_, example, _ := strings.Cut(r.stdout, "Example:")
		for _, want := range wants {
			if !strings.Contains(example, want) {
				t.Fatalf("%s example = %q, want %q", typ, example, want)
			}
		}
	}
}

func TestHelp_GivenUnknownResourceOrTypeThenUsageError(t *testing.T) {
	for _, args := range [][]string{{"help", "widget"}, {"help", "engine", "nope"}, {"help", "backend"}} {
		r := runWith(args, noEnv, term{})
		wantCode(t, r, 2)
	}
}

// pinnedThemeColors 钉住 internal/model/entity/department_entity/department.go 与
// internal/model/entity/project_entity/project.go 里各自未导出的 allowedColors（两者是同一份
// agent-1…agent-16 / neutral 集合）（F2 修正：agrctl help department/project 的示例曾给出
// --color blue / --color green，被服务层的「主题色不合法」拒绝）。这两个 entity 包都没有导出
// 访问器，且都在 internal/cli/ctlcmd/ 的范围之外，所以这里按文档值另外钉一份，而不是引用它们。
var pinnedThemeColors = map[string]bool{
	"agent-1": true, "agent-2": true, "agent-3": true, "agent-4": true, "agent-5": true,
	"agent-6": true, "agent-7": true, "agent-8": true, "agent-9": true, "agent-10": true,
	"agent-11": true, "agent-12": true, "agent-13": true, "agent-14": true, "agent-15": true,
	"agent-16": true, "neutral": true,
}

// help department / project 的示例必须只用服务层实际接受的颜色，--color 的说明要写出合法取值
// （运行期验证 F2：agrctl update department/project … --color blue/green 被拒绝）。
func TestHelp_GivenDepartmentOrProjectThenColorExamplesAndFlagDescriptionAreValid(t *testing.T) {
	for _, resource := range []string{"department", "project"} {
		t.Run(resource, func(t *testing.T) {
			t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
			r := runWith([]string{"help", resource}, noEnv, term{})
			wantCode(t, r, 0)

			flagsSection, examplesSection, ok := strings.Cut(r.stdout, "Examples:")
			if !ok {
				t.Fatalf("stdout = %q, missing Examples section", r.stdout)
			}
			for line := range strings.SplitSeq(examplesSection, "\n") {
				fields := strings.Fields(line)
				for i, f := range fields {
					if f == "--color" && i+1 < len(fields) {
						v := fields[i+1]
						if !pinnedThemeColors[v] {
							t.Fatalf("%s help example uses --color %q, which is not an accepted color (agent-1…agent-16, neutral): %q", resource, v, strings.TrimSpace(line))
						}
					}
				}
			}

			colorLine := ""
			for line := range strings.SplitSeq(flagsSection, "\n") {
				if strings.Contains(line, "--color") {
					colorLine = line
				}
			}
			if colorLine == "" {
				t.Fatalf("stdout = %q, missing --color flag line", r.stdout)
			}
			for _, want := range []string{"agent-1", "neutral"} {
				if !strings.Contains(colorLine, want) {
					t.Fatalf("%s --color flag description = %q, want it to name accepted values (contains %q)", resource, colorLine, want)
				}
			}
		})
	}
}

// ─── spec-axis regressions ─────────────────────────────────────────────

// 歧义提示里的示例命令必须能直接改用：候选的完整路径本身仍有歧义时换一个候选，都不行才用 id。
func TestGet_GivenTopLevelNameAlsoNestedThenExampleUsesUniqueLocator(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	kp := agentrewire.CtlKind_CTL_KIND_PROJECT
	f.items[kp] = append([]*agentrewire.CtlResource{projectDoc(&agentrewire.CtlProject{Id: 30, Name: "docs"})}, f.items[kp]...)
	r := runWith([]string{"get", "project", "docs"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	// 顶层的 docs 的完整路径还是 docs（仍有歧义），示例改用下一个能唯一定位的候选。
	if !strings.HasSuffix(r.stderr, "e.g. agrctl get project agentre/docs\n") {
		t.Fatalf("stderr = %q, want an example that locates exactly one project", r.stderr)
	}
}

// 示例命令只替换引起歧义的那一处，而不是命令行里第一处同名的值。
func TestCreate_GivenAmbiguousParentEqualToNameThenExampleReplacesParentOnly(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "project", "--name", "docs", "--parent", "docs"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, "e.g. agrctl create project --name docs --parent agentre/docs") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// 纯数字的名字也能按名字定位：id 没命中时回落到名字。
func TestGet_GivenAllFullPathsAmbiguousThenExampleUsesID(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	kp := agentrewire.CtlKind_CTL_KIND_PROJECT
	f.items[kp] = append(f.items[kp], projectDoc(&agentrewire.CtlProject{Id: 30, Name: "agentre"}), projectDoc(&agentrewire.CtlProject{Id: 32, Name: "docs", ParentId: 30}))
	r := runWith([]string{"update", "project", "--color=red", "agentre/docs"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.HasSuffix(r.stderr, "e.g. agrctl update project --color=red 8\n") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestGet_GivenDigitOnlyNameThenLocatedByName(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	kp := agentrewire.CtlKind_CTL_KIND_PROJECT
	f.items[kp] = append(f.items[kp], projectDoc(&agentrewire.CtlProject{Id: 31, Name: "2024"}))
	r := runWith([]string{"get", "project", "2024"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, `"id": 31`) {
		t.Fatalf("stdout = %q, want project 31", r.stdout)
	}
}

// 可重复的引用 flag 给空值是用法错误，不能悄悄写进 id 0。
func TestWrite_GivenEmptyRepeatableReferenceThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"update", "project", "agentre", "--add-member="},
		{"update", "project", "agentre", "--remove-member="},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// 用空格跟在密钥 flag 后面的值不能出现在错误输出里。
func TestSecret_GivenSpaceSeparatedAPIKeyOnCreateThenValueNotEchoed(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "provider", "--name", "p", "--type", "openai-chat", "--api-key", "sk-SECRET123"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if strings.Contains(r.stdout+r.stderr, "sk-SECRET123") {
		t.Fatalf("secret echoed: stderr = %q", r.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// 没有终端却裸写密钥 flag：不管能不能连上执行者，都是退出码 3。
func TestSecret_GivenBareAPIKeyWithoutTTYAndNoDesktopThenExit3(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"create", "provider", "--type", "openai-chat", "--name", "p", "--api-key"}, noEnv, term{})
	wantCode(t, r, 3)
	if !strings.HasPrefix(r.stderr, "NEEDS TTY: --api-key") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// get 的字段名与 flag 对应：--base-url ↔ baseUrl。
func TestGet_GivenProviderThenBaseURLFieldNamedLikeItsFlag(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "provider", "openrouter"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, `"baseUrl": "https://openrouter.ai/api/v1"`) {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

// CLI 路径覆盖不在本 spec 范围内：没有 --cli-path。
func TestEngine_GivenCLIPathFlagThenUnknownFlag(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	for _, args := range [][]string{
		{"create", "engine", "--name", "b", "--type", "codex", "--cli-path", "/usr/bin/codex"},
		{"update", "engine", "codex-main", "--cli-path", "/usr/bin/codex"},
	} {
		r := runWith(args, envFor(srv, tok), term{})
		wantCode(t, r, 2)
		if !strings.Contains(r.stderr, "unknown flag --cli-path") {
			t.Fatalf("%v: stderr = %q", args, r.stderr)
		}
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// --default-model 的歧义示例改用数字 id，这个 id 必须能直接用。
func TestProvider_GivenAmbiguousDefaultModelThenIDExampleWorks(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "anthropic", "--default-model", "claude/dup"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.HasSuffix(r.stderr, "e.g. agrctl update provider anthropic --default-model 24\n") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	r = runWith([]string{"update", "provider", "anthropic", "--default-model", "24"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetResource().GetProvider().GetDefaultModelKey(); got != "0b6c-24" {
		t.Fatalf("defaultModelKey = %q", got)
	}
}

// 歧义提示里的示例命令要能直接改用：密钥 flag 写成裸 flag（终端里会无回显地问），不能是
// 审批卡上那个脱敏后的 --api-key=…——照抄就会把「…」存成新密钥。
func TestProvider_GivenAmbiguityWithInlineSecretThenExampleAsksForSecretAgain(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "provider", "anthropic", "--api-key=sk-live-123", "--default-model", "claude/dup"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.HasSuffix(r.stderr, "e.g. agrctl update provider anthropic --api-key --default-model 24\n") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if strings.Contains(r.stderr, "sk-live-123") || strings.Contains(r.stderr, "…") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// 显式空的 --api-key= 是用法错误（退出码 2），连不上执行者也一样。
func TestSecret_GivenExplicitEmptyAPIKeyAndNoDesktopThenExit2(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"update", "provider", "openrouter", "--api-key="}, noEnv, term{tty: true})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, "API key cannot be empty") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}
