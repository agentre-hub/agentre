package ctlcmd

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 成员的模型与思考力度（spec 2026-12-10「agrctl」）：get agent 在引擎之后写实际跑的值与
// 来源；update agent 的 --model / --cli-model / --effort 设或清覆盖，规则与成员详情相同，
// 违反时是用法错误（退出码 2），不发写请求。

// newModelExecutor 在通用数据集上补几位成员与引擎配置：
//   - codex-main（9）绑 openrouter、固定 openai/gpt-5.1；claude-cli（30）走 CLI 自身登录；
//     claw（10）是 openclaw（不支持成员覆盖）；agy（31）是 antigravity（只支持模型覆盖）。
func newModelExecutor(t *testing.T) (*fakeExecutor, *httptest.Server) {
	t.Helper()
	f, srv := newFakeExecutor(t, tok)
	f.items[agentrewire.CtlKind_CTL_KIND_ENGINE] = append(f.items[agentrewire.CtlKind_CTL_KIND_ENGINE],
		engineDoc(&agentrewire.CtlEngine{Id: 30, Name: "claude-cli", Type: "claudecode"}),
		engineDoc(&agentrewire.CtlEngine{Id: 31, Name: "agy", Type: "antigravity", ProviderId: 1}),
	)
	f.items[agentrewire.CtlKind_CTL_KIND_AGENT] = append(f.items[agentrewire.CtlKind_CTL_KIND_AGENT],
		// 成员设了 openrouter 下的固定模型，力度跟随。
		agentDoc(&agentrewire.CtlAgent{Id: 40, Name: "coder", EngineId: 9, EngineFollows: true,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 4, ModelId: 22},
			ModelOverrideApplicable: true, EffectiveModelId: 22}),
		// CLI 登录：模型与力度都由成员设定。
		agentDoc(&agentrewire.CtlAgent{Id: 41, Name: "cli-dev", EngineId: 30,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"},
			ModelOverrideApplicable: true, EffectiveCliModel: "opus",
			ReasoningEffortOverride: "high", ReasoningEffortOverrideApplicable: true, EffectiveReasoningEffort: "high"}),
		// 覆盖是在 anthropic 上选的，部门后来换成了 openrouter 的引擎：不适用，按引擎配置跑。
		agentDoc(&agentrewire.CtlAgent{Id: 42, Name: "drifted", EngineId: 9, EngineFollows: true,
			ModelOverride:    &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 23},
			EffectiveModelId: 21}),
		// 成员选了「跟随提供方默认」。
		agentDoc(&agentrewire.CtlAgent{Id: 43, Name: "defaulter", EngineId: 9,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 4},
			ModelOverrideApplicable: true}),
		// CLI 登录、什么都没覆盖。
		agentDoc(&agentrewire.CtlAgent{Id: 44, Name: "plain-cli", EngineId: 30, EngineFollows: true}),
		// openclaw：成员覆盖不适用于它，get 不显示这两项。
		agentDoc(&agentrewire.CtlAgent{Id: 45, Name: "claw-agent", EngineId: 10}),
		agentDoc(&agentrewire.CtlAgent{Id: 46, Name: "agy-agent", EngineId: 31, EffectiveModelId: 23}),
		// antigravity 上存着力度覆盖（换引擎前设的）：不下发力度，显示存着的值标不适用 + 实际跑的力度。
		agentDoc(&agentrewire.CtlAgent{Id: 51, Name: "agy-stored-effort", EngineId: 31, EffectiveModelId: 23,
			ReasoningEffortOverride: "high"}),
		// 覆盖指向的固定模型已停用或删除：标目标失效，写出现在实际跑的模型（引擎配置的）。
		agentDoc(&agentrewire.CtlAgent{Id: 52, Name: "gone-target", EngineId: 9, EngineFollows: true,
			ModelOverride:    &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 4, ModelId: 23},
			EffectiveModelId: 21, ModelOverrideUnavailable: true}),
		// 哪一级都没有引擎配置。
		agentDoc(&agentrewire.CtlAgent{Id: 47, Name: "idle"}),
		// CLI 登录、跟随 CLI 默认：执行者解析出了实际型号 / 没解析出来并说了原因。
		agentDoc(&agentrewire.CtlAgent{Id: 48, Name: "cli-opus", EngineId: 30, EngineFollows: true, CliDefaultModel: "Opus"}),
		agentDoc(&agentrewire.CtlAgent{Id: 49, Name: "cli-broken", EngineId: 30, EngineFollows: true,
			CliDefaultUnresolved: "claude: command not found"}),
		// 成员自己选了 cli-default：同样写出实际型号，来源是成员。
		agentDoc(&agentrewire.CtlAgent{Id: 50, Name: "cli-chose-default", EngineId: 30,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode"},
			ModelOverrideApplicable: true, CliDefaultModel: "Opus"}),
	)
	return f, srv
}

type agentModelView struct {
	Engine          string       `json:"engine"`
	Model           *settingView `json:"model"`
	ReasoningEffort *settingView `json:"reasoningEffort"`
}

func getAgentModel(t *testing.T, srv *httptest.Server, name string) (agentModelView, string) {
	t.Helper()
	r := runWith([]string{"get", "agent", name}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	var got agentModelView
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout = %q: %v", r.stdout, err)
	}
	return got, r.stdout
}

func wantSetting(t *testing.T, what string, got *settingView, value, source string) {
	t.Helper()
	if got == nil || got.Value != value || got.Source != source {
		t.Fatalf("%s = %+v, want {value:%q source:%q}", what, got, value, source)
	}
}

func TestGetAgent_GivenMemberOverridesThenModelAndEffortShowTheRunningValueAndWhereItComesFrom(t *testing.T) {
	_, srv := newModelExecutor(t)
	cases := []struct {
		agent                string
		model, modelSource   string
		effort, effortSource string
	}{
		// 成员设定的固定模型；力度跟随引擎配置（引擎没设 = 默认档）。
		{"coder", "openrouter/openai/gpt-5.1-mini", "member", "default", "engine"},
		// CLI 来源：值是交给 CLI 的模型；力度成员设定。
		{"cli-dev", "opus", "member", "high", "member"},
		// 存着的覆盖不适用：标 not-applicable，写出现在实际跑的（引擎配置的固定模型）。
		{"drifted", "openrouter/openai/gpt-5.1", "not-applicable", "default", "engine"},
		// 成员选了提供方默认：写出那个默认模型。
		{"defaulter", "openrouter/openai/gpt-5.1 (provider default)", "member", "default", "engine"},
		// CLI 登录、跟随 CLI 默认：写出执行者解析出的实际型号（V33）。
		{"cli-opus", "Opus (CLI default)", "engine", "default", "engine"},
		{"cli-chose-default", "Opus (CLI default)", "member", "default", "engine"},
		// 解析不出：CLI default 加上执行者给的简短原因；执行者什么都没报（旧版本）时也照实说。
		{"cli-broken", "CLI default (model not resolved: claude: command not found)", "engine", "default", "engine"},
		// 目标失效：来源写 member (target unavailable)，值是现在实际跑的。
		{"gone-target", "openrouter/openai/gpt-5.1", "member (target unavailable)", "default", "engine"},
		{"plain-cli", "CLI default (model not resolved: the executor did not report it)", "engine", "default", "engine"},
	}
	for _, c := range cases {
		got, _ := getAgentModel(t, srv, c.agent)
		wantSetting(t, c.agent+" model", got.Model, c.model, c.modelSource)
		wantSetting(t, c.agent+" reasoningEffort", got.ReasoningEffort, c.effort, c.effortSource)
	}
}

func TestGetAgent_GivenModelAndEffortThenTheyFollowTheEngineInTheOutput(t *testing.T) {
	_, srv := newModelExecutor(t)
	_, out := getAgentModel(t, srv, "coder")
	engine, model, effort := strings.Index(out, `"engineFollows"`), strings.Index(out, `"model"`), strings.Index(out, `"reasoningEffort"`)
	if engine < 0 || model < engine || effort < model {
		t.Fatalf("want engine, then model, then reasoningEffort:\n%s", out)
	}
}

func TestGetAgent_GivenARuntimeWithoutMemberOverridesThenNoModelOrEffort(t *testing.T) {
	_, srv := newModelExecutor(t)
	for _, name := range []string{"claw-agent", "idle"} {
		got, out := getAgentModel(t, srv, name)
		if got.Model != nil || got.ReasoningEffort != nil {
			t.Fatalf("%s: want no model / reasoningEffort:\n%s", name, out)
		}
	}
	// antigravity：存着的力度覆盖显示为不适用，实际跑默认档。
	stored, _ := getAgentModel(t, srv, "agy-stored-effort")
	wantSetting(t, "agy stored effort", stored.ReasoningEffort, "default", "not-applicable")
	// antigravity：模型由 Agentre 决定，力度不下发。
	got, out := getAgentModel(t, srv, "agy-agent")
	wantSetting(t, "agy model", got.Model, "anthropic/claude-opus-5", "engine")
	if got.ReasoningEffort != nil {
		t.Fatalf("agy: want no reasoningEffort:\n%s", out)
	}
}

func TestListAgents_GivenMemberOverridesThenListIsUnchanged(t *testing.T) {
	_, srv := newModelExecutor(t)
	r := runWith([]string{"list", "agents", "-o", "json"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if strings.Contains(r.stdout, `"model"`) || strings.Contains(r.stdout, `"reasoningEffort"`) {
		t.Fatalf("list must not carry model / reasoningEffort:\n%s", r.stdout)
	}
	r = runWith([]string{"list", "agents"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if got := tableRows(r.stdout)[0]; !slices.Equal(got, []string{"ID", "NAME", "DEPARTMENT", "ENGINE", "PINNED"}) {
		t.Fatalf("header = %v", got)
	}
}

// updateAgent 跑一次 update agent 并要求成功，返回唯一的写请求。
func updateAgent(t *testing.T, args ...string) *agentrewire.CtlWriteRequest {
	t.Helper()
	f, srv := newModelExecutor(t)
	r := runWith(append([]string{"update", "agent"}, args...), envFor(srv, tok), term{})
	wantCode(t, r, 0)
	return f.onlyWrite(t)
}

func TestUpdateAgent_GivenModelFlagsThenTheOverrideIsSentInTheEnginesSource(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want *agentrewire.CtlModelOverride
	}{
		{"model id under the bound provider", []string{"coder", "--model", "openai/gpt-5.1"},
			&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 4, ModelId: 21}},
		{"numeric model id", []string{"coder", "--model", "22"},
			&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 4, ModelId: 22}},
		{"provider default", []string{"coder", "--model", "provider-default"},
			&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 4}},
		{"cli model", []string{"cli-dev", "--cli-model", "sonnet"},
			&agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "sonnet"}},
		{"cli default", []string{"plain-cli", "--cli-model", "cli-default"},
			&agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode"}},
		{"model follow clears", []string{"coder", "--model", "follow"}, nil},
		{"cli-model follow clears", []string{"cli-dev", "--cli-model", "follow"}, nil},
		// 清除不看来源与运行时：不适用的覆盖也能清掉。
		{"follow clears an override the runtime cannot use", []string{"claw-agent", "--model", "follow"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := updateAgent(t, c.args...)
			if !slices.Equal(w.GetFields(), []string{"modelOverride"}) {
				t.Fatalf("fields = %v, want [modelOverride]", w.GetFields())
			}
			if got := w.GetResource().GetAgent().GetModelOverride(); !proto.Equal(got, c.want) {
				t.Fatalf("modelOverride = %v, want %v", got, c.want)
			}
		})
	}
}

func TestUpdateAgent_GivenEffortFlagThenTheOverrideIsSentAndFollowClearsIt(t *testing.T) {
	for value, want := range map[string]string{"xhigh": "xhigh", "follow": ""} {
		w := updateAgent(t, "cli-dev", "--effort", value)
		if !slices.Equal(w.GetFields(), []string{"reasoningEffortOverride"}) {
			t.Fatalf("--effort %s: fields = %v", value, w.GetFields())
		}
		if got := w.GetResource().GetAgent().GetReasoningEffortOverride(); got != want {
			t.Fatalf("--effort %s: reasoningEffortOverride = %q, want %q", value, got, want)
		}
	}
}

func TestUpdateAgent_GivenAnOverrideTheRulesRejectThenUsageErrorExit2AndNoWrite(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"model and cli-model together", []string{"coder", "--model", "openai/gpt-5.1", "--cli-model", "opus"},
			"--model and --cli-model cannot be combined"},
		{"model on a CLI-login engine", []string{"cli-dev", "--model", "openai/gpt-5.1"},
			"--model: engine claude-cli uses the CLI's own login; use --cli-model"},
		{"cli-model on a provider engine", []string{"coder", "--cli-model", "opus"},
			"--cli-model: engine codex-main is bound to provider openrouter; use --model"},
		{"model not under the provider", []string{"coder", "--model", "claude-opus-5"},
			`--model: provider openrouter has no model "claude-opus-5"`},
		{"numeric id of another provider's model", []string{"coder", "--model", "23"},
			`--model: provider openrouter has no model "23"`},
		{"model on a runtime without member overrides", []string{"claw-agent", "--model", "provider-default"},
			"--model: engine claw (openclaw) does not support member overrides"},
		{"cli-model on a runtime without member overrides", []string{"claw-agent", "--cli-model", "x"},
			"--cli-model: engine claw (openclaw) does not support member overrides"},
		{"effort on a runtime without member overrides", []string{"claw-agent", "--effort", "high"},
			"--effort: engine claw (openclaw) does not support member overrides"},
		{"effort on a runtime that sends no effort", []string{"agy-agent", "--effort", "high"},
			"--effort: engine agy (antigravity) does not take a reasoning effort"},
		{"unknown effort level", []string{"coder", "--effort", "huge"},
			`--effort: unknown level "huge" (one of: low | medium | high | xhigh | max | follow)`},
		{"agent without an engine", []string{"idle", "--model", "provider-default"},
			"--model: agent idle has no engine configuration"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, srv := newModelExecutor(t)
			r := runWith(append([]string{"update", "agent"}, c.args...), envFor(srv, tok), term{})
			wantCode(t, r, 2)
			if !strings.Contains(r.stderr, c.want) {
				t.Fatalf("stderr = %q, want it to contain %q", r.stderr, c.want)
			}
			if n := f.writeCount(); n != 0 {
				t.Fatalf("writes = %d, want none", n)
			}
		})
	}
}

func TestCreateAgent_GivenAModelFlagThenUnknownFlag(t *testing.T) {
	f, srv := newModelExecutor(t)
	r := runWith([]string{"create", "agent", "--name", "x", "--model", "provider-default"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if f.writeCount() != 0 {
		t.Fatal("create must not write")
	}
}

func TestHelp_GivenAgentThenTheOverrideFlagsAreUpdateOnlyAndTheirRulesAreExplained(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"help", "agent"}, noEnv, term{})
	wantCode(t, r, 0)
	for _, flag := range []string{"--model", "--cli-model", "--effort"} {
		found := false
		for _, line := range strings.Split(r.stdout, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), flag+" ") {
				found = true
				if !strings.Contains(line, "update only") {
					t.Fatalf("%s line = %q, want (update only)", flag, line)
				}
			}
		}
		if !found {
			t.Fatalf("help agent has no %s line:\n%s", flag, r.stdout)
		}
	}
	for _, want := range []string{"provider-default", "cli-default", "follow", "not-applicable", "openclaw", "--cli-model opus"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("help agent lacks %q:\n%s", want, r.stdout)
		}
	}
}
