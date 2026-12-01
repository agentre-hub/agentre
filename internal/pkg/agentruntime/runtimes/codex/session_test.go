package codex

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/codex"
)

// TestGatewayDeps 锁住 codex 网关门控的唯一口径(spec 2026-08-10 决策 6):是否装配
// gateway CLIDeps 看本轮有没有 effective provider(req.EffectiveProviderKey()),不再
// 看 backend 是否绑定(req.Backend.LLMProviderKey)——CLI 登录态后端上会话选了 agentre
// 供应商时(backend 未绑定但 req.Effective 非空)也要装配,否则 shouldSignChatGateway
// 签的 token 永远传不到 BuildCodexConfig。
func TestGatewayDeps(t *testing.T) {
	Convey("Given backend 未绑定 provider(LLMProviderKey==\"\")", t, func() {
		backend := &agent_backend_entity.AgentBackend{
			EngineProfile: agent_backend_entity.EngineProfile{
				Type: string(agent_backend_entity.TypeCodex),
			},
		}

		Convey("When 会话没有 effective provider(req.Effective==nil), Then deps 为空(CLI 登录态不装配)", func() {
			deps := gatewayDeps(agentruntime.RunRequest{
				Backend: backend, GatewayToken: "tok", GatewayURL: "http://127.0.0.1:60080",
			})
			So(deps, ShouldResemble, agentruntime.CLIDeps{})
		})

		Convey("When 会话选了 agentre 供应商(req.Effective 非空), Then deps 装配 token/url(登录态可被接管)", func() {
			deps := gatewayDeps(agentruntime.RunRequest{
				Backend: backend, GatewayToken: "tok", GatewayURL: "http://127.0.0.1:60080",
				Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "session-picked", ModelID: "gpt-5.5"},
			})
			So(deps.Token, ShouldEqual, "tok")
			So(deps.GatewayURL, ShouldEqual, "http://127.0.0.1:60080")
		})
	})

	Convey("Given backend nil, Then deps 为空", t, func() {
		deps := gatewayDeps(agentruntime.RunRequest{GatewayToken: "tok", GatewayURL: "http://127.0.0.1:60080"})
		So(deps, ShouldResemble, agentruntime.CLIDeps{})
	})
}

// TestGatewayDeps_CarriesSessionCtlCredentials 钉死会话级 agrctl 凭证与网关门控无关：
// CLI 登录态（没有 effective provider）的 codex 子进程同样要带 AGENTRE_CTL_*。
func TestGatewayDeps_CarriesSessionCtlCredentials(t *testing.T) {
	ctl := agentruntime.CtlCredentials{Endpoint: "http://127.0.0.1:60080", Token: "sess-tok"}
	agentruntime.RegisterCtlCredentialSource(func(int64, int64) agentruntime.CtlCredentials { return ctl })
	t.Cleanup(func() { agentruntime.RegisterCtlCredentialSource(nil) })
	backend := &agent_backend_entity.AgentBackend{
		EngineProfile: agent_backend_entity.EngineProfile{
			Type: string(agent_backend_entity.TypeCodex),
		},
	}

	Convey("Given 一个有 agent 与会话身份的轮次", t, func() {
		Convey("When 没有 effective provider, Then 仍带会话凭证", func() {
			deps := gatewayDeps(agentruntime.RunRequest{Backend: backend, AgentID: 7, SessionID: 42})
			So(deps.Ctl, ShouldResemble, ctl)
			So(deps.Token, ShouldBeEmpty)
		})
		Convey("When 有 effective provider, Then 网关与会话凭证都在", func() {
			deps := gatewayDeps(agentruntime.RunRequest{
				Backend: backend, AgentID: 7, SessionID: 42, GatewayToken: "tok", GatewayURL: "http://127.0.0.1:60080",
				Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "p", ModelID: "gpt-5.5"},
			})
			So(deps.Ctl, ShouldResemble, ctl)
			So(deps.Token, ShouldEqual, "tok")
		})
	})
}

func TestBuildLaunchSpec_MCPServers(t *testing.T) {
	Convey("Given RunRequest 带一个 http MCP server", t, func() {
		spec := buildLaunchSpec(agentruntime.RunRequest{
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:    string(agent_backend_entity.TypeCodex),
					EnvJSON: "{}",
				},
			},
			MCPServers: []agentruntime.MCPServerSpec{{
				Name: "group",
				URL:  "http://127.0.0.1:9000/mcp/group/",
				Headers: map[string]string{
					"Authorization": "Bearer tok-123",
					"X-Group":       "group-1",
				},
				Tools: []string{"group_send", "group_invite"},
			}},
		}, nil, "/tmp/work")

		Convey("Then Codex --config 注入 mcp_servers 配置并自动放行声明的 tool", func() {
			So(spec.config, ShouldContain, `mcp_servers.group.url="http://127.0.0.1:9000/mcp/group/"`)
			So(spec.config, ShouldContain, `mcp_servers.group.http_headers.Authorization="Bearer tok-123"`)
			So(spec.config, ShouldContain, `mcp_servers.group.http_headers.X-Group="group-1"`)
			So(spec.config, ShouldContain, `mcp_servers.group.enabled_tools=["group_send","group_invite"]`)
			So(spec.config, ShouldContain, `mcp_servers.group.default_tools_approval_mode="approve"`)
		})

		Convey("Then the MCP tool call is not cut off by Codex's default per-call timeout (approvals wait indefinitely)", func() {
			So(spec.config, ShouldContain, `mcp_servers.group.tool_timeout_sec=999999`)
		})
	})

	Convey("Given RunRequest 不带 MCPServers(回归)", t, func() {
		spec := buildLaunchSpec(agentruntime.RunRequest{
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:    string(agent_backend_entity.TypeCodex),
					EnvJSON: "{}",
				},
			},
		}, nil, "/tmp/work")

		Convey("Then 不下发任何 mcp_servers 覆盖项", func() {
			for _, cfg := range spec.config {
				So(cfg, ShouldNotStartWith, "mcp_servers.")
			}
		})
	})
}

func TestBuildLaunchSpec_ProviderModel(t *testing.T) {
	Convey("Given RunRequest 绑 provider", t, func() {
		Convey("Then spec.model = 解析出的 ModelID(#26 override 已移除)", func() {
			spec := buildLaunchSpec(agentruntime.RunRequest{
				Backend: &agent_backend_entity.AgentBackend{
					EngineProfile: agent_backend_entity.EngineProfile{
						Type:    string(agent_backend_entity.TypeCodex),
						EnvJSON: "{}",
					},
				},
				Effective: &agentruntime.EffectiveLLMConfig{ModelID: "gpt-5.4"},
			}, nil, "/tmp/work")
			So(spec.model, ShouldEqual, "gpt-5.4")
		})

		Convey("Then effective = nil 时 spec.model 为空(CLI 登录态且没设后端默认模型,不下发 model)", func() {
			spec := buildLaunchSpec(agentruntime.RunRequest{
				Backend: &agent_backend_entity.AgentBackend{
					EngineProfile: agent_backend_entity.EngineProfile{
						Type:    string(agent_backend_entity.TypeCodex),
						EnvJSON: "{}",
					},
				},
			}, nil, "/tmp/work")
			So(spec.model, ShouldEqual, "")
		})
	})
}

// TestBuildLaunchSpec_BackendDefaultModel 锁住 codex 后端默认模型（spec 2026-10-26 决策 7）：
// CLI 登录态下后端设的 defaultModel 就是 thread/start|resume 携带的模型；绑了供应商时它被
// 忽略（执行侧解析结果说了算）；两者都没有时帧与今天逐字相同（不下发 model）。
func TestBuildLaunchSpec_BackendDefaultModel(t *testing.T) {
	Convey("Given CLI 登录态的后端设了 defaultModel", t, func() {
		backend := &agent_backend_entity.AgentBackend{
			EngineProfile: agent_backend_entity.EngineProfile{
				Type:         string(agent_backend_entity.TypeCodex),
				EnvJSON:      "{}",
				DefaultModel: " gpt-6-luna ",
			},
		}

		Convey("Then spec.model 取它(trim 后下发 thread/start|resume)", func() {
			So(buildLaunchSpec(agentruntime.RunRequest{Backend: backend}, nil, "/tmp/work").model, ShouldEqual, "gpt-6-luna")
		})

		Convey("When 同时绑了供应商, Then 解析出的 ModelID 优先, defaultModel 被忽略", func() {
			spec := buildLaunchSpec(agentruntime.RunRequest{
				Backend:   backend,
				Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "p", ModelID: "glm-4.6"},
			}, nil, "/tmp/work")
			So(spec.model, ShouldEqual, "glm-4.6")
		})

		Convey("When 绑了供应商但解析结果没给出 ModelID, Then defaultModel 仍然被忽略(不下发)", func() {
			spec := buildLaunchSpec(agentruntime.RunRequest{
				Backend:   backend,
				Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "p"},
			}, nil, "/tmp/work")
			So(spec.model, ShouldBeEmpty)
		})
	})
}

func TestBuildLaunchSpec_EnabledPlugins(t *testing.T) {
	Convey("Given RunRequest 带 Codex plugin 显式覆盖", t, func() {
		spec := buildLaunchSpec(agentruntime.RunRequest{
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:    string(agent_backend_entity.TypeCodex),
					EnvJSON: "{}",
				},
			},
			EnabledPlugins: map[string]bool{
				"browser@openai-bundled":     true,
				"superpowers@openai-curated": false,
			},
		}, nil, "/tmp/work")

		Convey("Then Codex --config 注入 plugins.<id>.enabled 覆盖", func() {
			So(spec.config, ShouldContain, `plugins."browser@openai-bundled".enabled=true`)
			So(spec.config, ShouldContain, `plugins."superpowers@openai-curated".enabled=false`)
		})
	})

	Convey("Given RunRequest 不带 EnabledPlugins(回归)", t, func() {
		spec := buildLaunchSpec(agentruntime.RunRequest{
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:    string(agent_backend_entity.TypeCodex),
					EnvJSON: "{}",
				},
			},
		}, nil, "/tmp/work")

		Convey("Then 不下发任何 plugins 覆盖项", func() {
			for _, cfg := range spec.config {
				So(cfg, ShouldNotStartWith, "plugins.")
			}
		})
	})
}

// TestBuildLaunchSpec_ReasoningEffort 锁住 spec 2026-09-01「三后端下发档位的收敛」:
// max 原样下发,不再被本地兼容折叠成 high;非法值仍不下发。
func TestBuildLaunchSpec_ReasoningEffort(t *testing.T) {
	Convey("Given 会话有效力度为 max", t, func() {
		spec := buildLaunchSpec(agentruntime.RunRequest{
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:            string(agent_backend_entity.TypeCodex),
					EnvJSON:         "{}",
					ReasoningEffort: "max",
				},
			},
		}, nil, "/tmp/work")

		Convey("Then Codex --config 下发 model_reasoning_effort=\"max\"", func() {
			So(spec.config, ShouldContain, `model_reasoning_effort="max"`)
		})
	})

	Convey("Given 会话有效力度是非法值", t, func() {
		spec := buildLaunchSpec(agentruntime.RunRequest{
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:            string(agent_backend_entity.TypeCodex),
					EnvJSON:         "{}",
					ReasoningEffort: "bogus",
				},
			},
		}, nil, "/tmp/work")

		Convey("Then 不下发 model_reasoning_effort,走 CLI 自身默认", func() {
			for _, cfg := range spec.config {
				So(cfg, ShouldNotStartWith, "model_reasoning_effort")
			}
		})
	})
}

// 决策 21：带 agrctl 会话凭证且有效沙箱是 workspace-write 时，app-server 进程要带
// sandbox_workspace_write.network_access=true，沙箱内的 agrctl 才连得回本机网关。
func TestBuildLaunchSpec_WorkspaceWriteNetworkForAgrctl(t *testing.T) {
	const netCfg = "sandbox_workspace_write.network_access=true"
	ctl := agentruntime.CtlCredentials{Endpoint: "http://127.0.0.1:60080", Token: "sess-tok"}
	build := func(sandbox string, withCtl bool) codexLaunchSpec {
		if withCtl {
			agentruntime.RegisterCtlCredentialSource(func(int64, int64) agentruntime.CtlCredentials { return ctl })
		} else {
			agentruntime.RegisterCtlCredentialSource(nil)
		}
		t.Cleanup(func() { agentruntime.RegisterCtlCredentialSource(nil) })
		return buildLaunchSpec(agentruntime.RunRequest{
			SessionID: 42,
			Backend: &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:    string(agent_backend_entity.TypeCodex),
					Sandbox: sandbox,
				},
			},
		}, nil, "/tmp/work")
	}

	Convey("Given 会话带 agrctl 凭证", t, func() {
		Convey("后端沙箱为空(Codex 默认 workspace-write) -> 放开网络", func() {
			So(build("", true).config, ShouldContain, netCfg)
		})
		Convey("后端沙箱 workspace-write -> 放开网络", func() {
			So(build("workspace-write", true).config, ShouldContain, netCfg)
		})
		Convey("后端沙箱 read-only -> 不放开", func() {
			So(build("read-only", true).config, ShouldNotContain, netCfg)
		})
		Convey("后端沙箱 danger-full-access -> 不变", func() {
			spec := build("danger-full-access", true)
			So(spec.config, ShouldNotContain, netCfg)
			So(spec.sandbox, ShouldEqual, codex.SandboxDangerFullAccess)
		})
	})
	Convey("Given 会话没有凭证", t, func() {
		Convey("沙箱为空或 workspace-write -> 不放开", func() {
			So(build("", false).config, ShouldNotContain, netCfg)
			So(build("workspace-write", false).config, ShouldNotContain, netCfg)
		})
	})
}
