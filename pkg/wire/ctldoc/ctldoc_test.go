package ctldoc_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// fakeRefName 是宿主的名字查找替身：供应商 1 = anthropic，模型 22 = claude-sonnet-5，其余写 #id。
func fakeRefName(kind agentrewire.CtlKind, id int64) string {
	switch {
	case kind == agentrewire.CtlKind_CTL_KIND_PROVIDER && id == 1:
		return "anthropic"
	case kind == agentrewire.CtlKind_CTL_KIND_MODEL && id == 22:
		return "claude-sonnet-5"
	}
	return "#" + strconv.FormatInt(id, 10)
}

func TestModelOverrideLabel_GivenEachSourceThenWrittenLikeTheAgrctlFlag(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		o    *agentrewire.CtlModelOverride
		want string
	}{
		"供应商的某个模型":      {&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 22}, "anthropic/claude-sonnet-5"},
		"跟随供应商默认":       {&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1}, "anthropic/provider-default"},
		"CLI 的某个模型":     {&agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"}, "claudecode/opus"},
		"跟随 CLI 默认":     {&agentrewire.CtlModelOverride{Source: "cli", Runtime: "codex"}, "codex/cli-default"},
		"名字查不到的引用写 #id": {&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 7, ModelId: 9}, "#7/#9"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, ctldoc.ModelOverrideLabel(c.o, fakeRefName))
		})
	}
}

func TestModelOverrideLabel_GivenCLISourceThenNoNameIsLookedUp(t *testing.T) {
	t.Parallel()
	called := false
	got := ctldoc.ModelOverrideLabel(
		&agentrewire.CtlModelOverride{Source: ctldoc.ModelOverrideSourceCLI, Runtime: "codex", CliModel: "gpt-5.1"},
		func(agentrewire.CtlKind, int64) string { called = true; return "x" })
	assert.Equal(t, "codex/gpt-5.1", got)
	assert.False(t, called, "CLI 来源的覆盖不引用任何供应商 / 模型")
}

func TestMergeAgentOverride_GivenOverrideFieldsThenTheyAreSetFromTheRequest(t *testing.T) {
	t.Parallel()
	next := &agentrewire.CtlAgent{Name: "alice", ReasoningEffortOverride: "low"}
	req := &agentrewire.CtlAgent{
		Name:                    "ignored",
		ModelOverride:           &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 22},
		ReasoningEffortOverride: "high",
	}

	assert.True(t, ctldoc.MergeAgentOverride(next, req, "modelOverride"))
	assert.True(t, ctldoc.MergeAgentOverride(next, req, "reasoningEffortOverride"))

	assert.True(t, proto.Equal(&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 22}, next.GetModelOverride()))
	assert.Equal(t, "high", next.GetReasoningEffortOverride())
	assert.Equal(t, "alice", next.GetName(), "只动覆盖两项")

	req.ModelOverride.ModelId = 99
	assert.EqualValues(t, 22, next.GetModelOverride().GetModelId(), "合并结果不与请求共用同一个消息")
}

func TestMergeAgentOverride_GivenOverrideAbsentFromTheRequestThenItIsCleared(t *testing.T) {
	t.Parallel()
	cases := map[string]*agentrewire.CtlModelOverride{
		"供应商默认":  {Source: "provider", ProviderId: 1},
		"CLI 模型": {Source: "cli", Runtime: "claudecode", CliModel: "opus"},
		"CLI 默认": {Source: "cli", Runtime: "codex"},
	}
	for name, stored := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			next := &agentrewire.CtlAgent{ModelOverride: stored, ReasoningEffortOverride: "max"}
			req := &agentrewire.CtlAgent{}
			require.True(t, ctldoc.MergeAgentOverride(next, req, "modelOverride"))
			require.True(t, ctldoc.MergeAgentOverride(next, req, "reasoningEffortOverride"))
			assert.Nil(t, next.GetModelOverride(), "缺席 = 跟随引擎配置")
			assert.Empty(t, next.GetReasoningEffortOverride(), "空串 = 跟随引擎配置")
		})
	}
}

func TestMergeAgentOverride_GivenANonOverrideFieldThenItIsLeftToTheCaller(t *testing.T) {
	t.Parallel()
	o := &agentrewire.CtlModelOverride{Source: "cli", Runtime: "codex"}
	next := &agentrewire.CtlAgent{Name: "alice", ModelOverride: o, ReasoningEffortOverride: "low"}
	req := &agentrewire.CtlAgent{Name: "bob"}
	for _, f := range []string{"name", "pinned", "modelOverrideApplicable", "effectiveReasoningEffort", ""} {
		assert.False(t, ctldoc.MergeAgentOverride(next, req, f), "field %q", f)
	}
	assert.Equal(t, "alice", next.GetName())
	assert.Same(t, o, next.GetModelOverride())
	assert.Equal(t, "low", next.GetReasoningEffortOverride())
}

func TestMergeAgentOverride_GivenANilDocumentThenNothingIsHandled(t *testing.T) {
	t.Parallel()
	assert.False(t, ctldoc.MergeAgentOverride(nil, &agentrewire.CtlAgent{}, "modelOverride"))
}
