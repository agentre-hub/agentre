package agent_entity

import (
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

func TestAgent_MemberOverride(t *testing.T) {
	convey.Convey("成员的模型 / 力度覆盖列", t, func() {
		convey.Convey("Given 新成员列全空 When 读 Then 两项都没有覆盖", func() {
			assert.Equal(t, syncwire.MemberOverride{}, (&Agent{}).GetMemberOverride())
		})

		convey.Convey("Given 供应商来源的模型覆盖 When 设入 Then 列与载荷往返一致", func() {
			a := &Agent{}
			o := syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "high",
			}
			a.SetMemberOverride(o)
			assert.Equal(t, syncwire.ModelOverrideSourceProvider, a.ModelOverrideSource)
			assert.Equal(t, "p1", a.ModelOverrideProviderKey)
			assert.Equal(t, "m1", a.ModelOverrideModelKey)
			assert.Equal(t, "high", a.ReasoningEffortOverride)
			assert.Equal(t, o, a.GetMemberOverride())
		})

		convey.Convey("Given CLI 来源的模型覆盖 When 设入 Then 运行时与 CLI 模型往返", func() {
			a := &Agent{}
			o := syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus"},
			}
			a.SetMemberOverride(o)
			assert.Equal(t, "claudecode", a.ModelOverrideRuntime)
			assert.Equal(t, "opus", a.ModelOverrideCLIModel)
			assert.Equal(t, o, a.GetMemberOverride())
		})

		convey.Convey("Given 两项都在 When 设成空覆盖 Then 六列一起清空", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "high",
			})
			a.SetMemberOverride(syncwire.MemberOverride{})
			assert.Empty(t, a.ModelOverrideSource)
			assert.Empty(t, a.ModelOverrideProviderKey)
			assert.Empty(t, a.ModelOverrideModelKey)
			assert.Empty(t, a.ModelOverrideRuntime)
			assert.Empty(t, a.ModelOverrideCLIModel)
			assert.Empty(t, a.ReasoningEffortOverride)
			assert.Equal(t, syncwire.MemberOverride{}, a.GetMemberOverride())
		})

		convey.Convey("Given 来源列是坏值 When 读 Then 视为没有模型覆盖，力度照读", func() {
			a := &Agent{ModelOverrideSource: "carrier-pigeon", ModelOverrideProviderKey: "p1", ReasoningEffortOverride: "low"}
			got := a.GetMemberOverride()
			assert.Nil(t, got.Model)
			assert.Equal(t, "low", got.ReasoningEffort)
		})
	})
}

func TestAgent_MemberModelFor(t *testing.T) {
	// 一份绑供应商 p1 的 Claude Code 配置：主模型 m-base、档位 low。
	providerBound := dispatch.OverrideProfile{Runtime: "claudecode", ProviderKey: "p1", ModelKey: "m-base", ReasoningEffort: "low"}
	// 一份走 CLI 自身登录的 Claude Code 配置：--model claude-base、档位 medium。
	cliBound := dispatch.OverrideProfile{Runtime: "claudecode", CLIDefaultModel: "claude-base", ReasoningEffort: "medium"}

	convey.Convey("成员的覆盖落到一份引擎配置上", t, func() {
		convey.Convey("Given 成员选了供应商 p1 的 m1 When 引擎配置也绑 p1 Then 这一轮跑 m1", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1",
			}})
			got := a.MemberModelFor(providerBound)
			assert.True(t, got.ModelOverridden)
			assert.Equal(t, "p1", got.ProviderKey)
			assert.Equal(t, "m1", got.ModelKey)
			assert.Equal(t, "low", got.ReasoningEffort, "没设力度覆盖时就是引擎配置的档位")
		})

		convey.Convey("Given 供应商覆盖 When 引擎配置改绑另一家 Then 不适用，按引擎配置的模型跑", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1",
			}})
			got := a.MemberModelFor(dispatch.OverrideProfile{Runtime: "claudecode", ProviderKey: "p2", ModelKey: "m-other"})
			assert.False(t, got.ModelOverridden)
			assert.Equal(t, "p2", got.ProviderKey)
			assert.Equal(t, "m-other", got.ModelKey)
		})

		convey.Convey("Given 供应商覆盖 When 引擎配置改走 CLI 登录 Then 不适用", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1",
			}})
			got := a.MemberModelFor(cliBound)
			assert.False(t, got.ModelOverridden)
			assert.Equal(t, "claude-base", got.CLIModel)
		})

		convey.Convey("Given CLI 覆盖 When 引擎配置走同一 CLI 登录 Then 用覆盖的 CLI 模型", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus",
			}})
			got := a.MemberModelFor(cliBound)
			assert.True(t, got.ModelOverridden)
			assert.Equal(t, "opus", got.CLIModel)
		})

		convey.Convey("Given CLI 覆盖 When 引擎配置换成另一种 CLI Then 不适用（模型目录互不通用）", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus",
			}})
			got := a.MemberModelFor(dispatch.OverrideProfile{Runtime: "codex", CLIDefaultModel: "gpt-5"})
			assert.False(t, got.ModelOverridden)
			assert.Equal(t, "gpt-5", got.CLIModel)
		})

		convey.Convey("Given CLI 覆盖 When 引擎配置绑了供应商 Then 不适用（跑的是供应商链路）", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus",
			}})
			got := a.MemberModelFor(providerBound)
			assert.False(t, got.ModelOverridden)
			assert.Equal(t, "m-base", got.ModelKey)
		})

		convey.Convey("Given 力度覆盖 When 运行时下发思考力度 Then 用覆盖的档位", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{ReasoningEffort: "max"})
			got := a.MemberModelFor(cliBound)
			assert.True(t, got.EffortOverridden)
			assert.Equal(t, "max", got.ReasoningEffort)
		})

		convey.Convey("Given 力度覆盖 When 运行时不下发力度（antigravity）Then 不适用，力度是引擎配置的值", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{ReasoningEffort: "max"})
			got := a.MemberModelFor(dispatch.OverrideProfile{Runtime: "antigravity", ProviderKey: "p1", ReasoningEffort: "high"})
			assert.False(t, got.EffortOverridden)
			assert.Equal(t, "high", got.ReasoningEffort)
		})

		convey.Convey("Given 两项都设 When 运行时完全不支持成员覆盖（openclaw）Then 两项都不适用", func() {
			a := &Agent{}
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "max",
			})
			got := a.MemberModelFor(dispatch.OverrideProfile{Runtime: "openclaw", ProviderKey: "p1", ReasoningEffort: "low"})
			assert.False(t, got.ModelOverridden)
			assert.False(t, got.EffortOverridden)
			assert.Equal(t, "p1", got.ProviderKey, "不适用时生效值仍是引擎配置的值")
		})

		convey.Convey("Given 没有覆盖 When 引擎配置走 CLI 登录 Then 生效值就是引擎配置的值", func() {
			got := (&Agent{}).MemberModelFor(cliBound)
			assert.False(t, got.ModelOverridden)
			assert.False(t, got.EffortOverridden)
			assert.Equal(t, "claude-base", got.CLIModel)
			assert.Equal(t, "medium", got.ReasoningEffort)
		})
	})
}
