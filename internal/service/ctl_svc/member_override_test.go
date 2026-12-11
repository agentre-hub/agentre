package ctl_svc

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 成员的模型与思考力度覆盖（spec 2026-12-10「agrctl」）：执行者接受 update 写这两项，变更
// 清单写成可读的值；生产写网关经成员服务的两个写口落库（校验在服务层，只有一份）；读网关
// 把成员服务的视图投影到 CtlAgent 上。

// ---- 写请求的合并与变更清单（handler） ----

func TestWrite_GivenMemberOverridesThenUpdateCarriesThemAndChangesReadAsValues(t *testing.T) {
	f := newWriteFixture()
	rec := postResources(t, f.h, testToken, writeBody(t, &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 12,
		Caller: agentrewire.CtlCaller_CTL_CALLER_HUMAN,
		Resource: agentDocRes(&agentrewire.CtlAgent{
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 22},
			ReasoningEffortOverride: "high",
		}),
		Fields: []string{"modelOverride", "reasoningEffortOverride"},
	}))
	resp := decodeWrite(t, rec.Code, rec.Body.Bytes())

	w := f.writer(agentrewire.CtlKind_CTL_KIND_AGENT).onlyWrite(t, "update")
	assert.True(t, proto.Equal(&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 22},
		w.Next.GetAgent().GetModelOverride()), "next = %v", w.Next.GetAgent())
	assert.Equal(t, "high", w.Next.GetAgent().GetReasoningEffortOverride())
	assert.True(t, w.Fields["modelOverride"] && w.Fields["reasoningEffortOverride"])

	fields := resp.GetChanges()[0].GetFields()
	require.Len(t, fields, 2)
	assert.True(t, proto.Equal(fieldChange("modelOverride", nil, str("anthropic/claude-sonnet-5")), fields[0]), "%v", fields[0])
	assert.True(t, proto.Equal(fieldChange("reasoningEffortOverride", nil, str("high")), fields[1]), "%v", fields[1])
}

func TestWrite_GivenModelOverrideFieldWithoutAnOverrideThenItIsCleared(t *testing.T) {
	cases := map[string]struct {
		stored *agentrewire.CtlModelOverride
		before string
	}{
		"provider default": {&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1}, "anthropic/provider-default"},
		"cli model":        {&agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"}, "claudecode/opus"},
		"cli default":      {&agentrewire.CtlModelOverride{Source: "cli", Runtime: "codex"}, "codex/cli-default"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newWriteFixture()
			f.data.agents[1].ModelOverride = c.stored
			rec := postResources(t, f.h, testToken, writeBody(t, &agentrewire.CtlWriteRequest{
				Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 12,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_HUMAN,
				Resource: agentDocRes(&agentrewire.CtlAgent{}),
				Fields:   []string{"modelOverride"},
			}))
			resp := decodeWrite(t, rec.Code, rec.Body.Bytes())
			w := f.writer(agentrewire.CtlKind_CTL_KIND_AGENT).onlyWrite(t, "update")
			assert.Nil(t, w.Next.GetAgent().GetModelOverride())
			require.Len(t, resp.GetChanges()[0].GetFields(), 1)
			assert.True(t, proto.Equal(fieldChange("modelOverride", str(c.before), nil), resp.GetChanges()[0].GetFields()[0]),
				"%v", resp.GetChanges()[0].GetFields()[0])
		})
	}
}

func TestWrite_GivenMemberOverrideOnCreateOrReadOnlyOverrideFieldsThenRejected(t *testing.T) {
	type attempt struct {
		op    agentrewire.CtlOp
		field string
	}
	attempts := make([]attempt, 0, 7)
	attempts = append(attempts,
		attempt{agentrewire.CtlOp_CTL_OP_CREATE, "modelOverride"},
		attempt{agentrewire.CtlOp_CTL_OP_CREATE, "reasoningEffortOverride"},
	)
	for _, field := range []string{
		"modelOverrideApplicable", "reasoningEffortOverrideApplicable",
		"effectiveModelId", "effectiveCliModel", "effectiveReasoningEffort",
	} {
		attempts = append(attempts, attempt{agentrewire.CtlOp_CTL_OP_UPDATE, field})
	}
	for _, a := range attempts {
		f := newWriteFixture()
		req := &agentrewire.CtlWriteRequest{
			Op: a.op, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Caller: agentrewire.CtlCaller_CTL_CALLER_HUMAN,
			Resource: agentDocRes(&agentrewire.CtlAgent{Name: "new"}),
			Fields:   []string{"name", a.field},
		}
		if a.op == agentrewire.CtlOp_CTL_OP_UPDATE {
			req.Id = 12
		}
		rec := postResources(t, f.h, testToken, writeBody(t, req))
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%s %s", a.op, a.field)
		assert.Zero(t, f.writer(agentrewire.CtlKind_CTL_KIND_AGENT).count(), "%s %s", a.op, a.field)
	}
}

// ---- 生产写网关 ----

func TestAgentWriter_GivenMemberOverridesThenWrittenThroughTheMemberServiceWithKeys(t *testing.T) {
	item := &department_svc.AgentItem{ID: 12, Name: "reviewer", DepartmentID: 2}
	org := &department_svc.LoadOrgResponse{Agents: []*department_svc.AgentItem{item}}
	update := func(t *testing.T, m *mockPorts, cur, next *agentrewire.CtlAgent) error {
		t.Helper()
		m.depts.EXPECT().Load(gomock.Any(), gomock.Any()).Return(org, nil)
		return agentWriter{m.ports}.Update(ctx, Write{Cur: agentRes(cur), Next: agentRes(next)})
	}
	doc := func(o *agentrewire.CtlModelOverride, effort string) *agentrewire.CtlAgent {
		d := agentDocFrom(item)
		d.ModelOverride, d.ReasoningEffortOverride = o, effort
		return d
	}

	models := map[string]struct {
		next *agentrewire.CtlModelOverride
		want *agent_svc.MemberModelOverrideDTO
	}{
		"provider model → provider and model keys": {
			&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 21},
			&agent_svc.MemberModelOverrideDTO{Source: "provider", ProviderKey: "pk-1", ModelKey: "mk-1"},
		},
		"provider default → no model key": {
			&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1},
			&agent_svc.MemberModelOverrideDTO{Source: "provider", ProviderKey: "pk-1"},
		},
		"cli model → runtime and model as given": {
			&agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"},
			&agent_svc.MemberModelOverrideDTO{Source: "cli", Runtime: "claudecode", CLIModel: "opus"},
		},
	}
	for name, c := range models {
		t.Run(name, func(t *testing.T) {
			m := newMockPorts(t)
			m.expectKeyLookups()
			m.agents.EXPECT().SetMemberModelOverride(gomock.Any(), &agent_svc.SetMemberModelOverrideRequest{AgentID: 12, Model: c.want}).
				Return(&agent_svc.MemberEngineView{}, nil)
			require.NoError(t, update(t, m, doc(nil, ""), doc(c.next, "")))
		})
	}
	t.Run("override removed → cleared (Model nil)", func(t *testing.T) {
		m := newMockPorts(t)
		m.agents.EXPECT().SetMemberModelOverride(gomock.Any(), &agent_svc.SetMemberModelOverrideRequest{AgentID: 12}).
			Return(&agent_svc.MemberEngineView{}, nil)
		require.NoError(t, update(t, m, doc(&agentrewire.CtlModelOverride{Source: "cli", Runtime: "codex"}, ""), doc(nil, "")))
	})
	t.Run("effort set and cleared through the effort write", func(t *testing.T) {
		for cur, next := range map[string]string{"": "high", "max": ""} {
			m := newMockPorts(t)
			m.agents.EXPECT().SetMemberReasoningEffortOverride(gomock.Any(),
				&agent_svc.SetMemberReasoningEffortOverrideRequest{AgentID: 12, ReasoningEffort: next}).
				Return(&agent_svc.MemberEngineView{}, nil)
			require.NoError(t, update(t, m, doc(nil, cur), doc(nil, next)))
		}
	})
	t.Run("unchanged overrides → no member-service write", func(t *testing.T) {
		m := newMockPorts(t)
		o := &agentrewire.CtlModelOverride{Source: "cli", Runtime: "codex", CliModel: "gpt-5.1"}
		require.NoError(t, update(t, m, doc(o, "high"), doc(proto.Clone(o).(*agentrewire.CtlModelOverride), "high")))
	})
	t.Run("the member service refuses → its error is returned", func(t *testing.T) {
		m := newMockPorts(t)
		m.agents.EXPECT().SetMemberReasoningEffortOverride(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)
		assert.ErrorIs(t, update(t, m, doc(nil, ""), doc(nil, "high")), assert.AnError)
	})
}

// ---- 读网关的投影 ----

func TestMemberOverrideDoc_GivenTheMemberEngineViewThenOverridesApplicabilityAndEffectiveValuesUseCtlIDs(t *testing.T) {
	ids := keyIndex{providers: map[string]int64{"pk-1": 1}, models: map[string]int64{"mk-1": 21, "mk-2": 22}}

	t.Run("provider source", func(t *testing.T) {
		doc := &agentrewire.CtlAgent{Id: 12}
		applyMemberEngine(doc, &agent_svc.MemberModelState{
			ModelOverride:           &agent_svc.MemberModelOverrideDTO{Source: "provider", ProviderKey: "pk-1", ModelKey: "mk-2"},
			ModelOverrideApplicable: true,
			ReasoningEffortOverride: "max",
			// 力度覆盖不适用：生效的是引擎配置的 low。
			EffectiveModel:           agent_svc.MemberModelView{ProviderKey: "pk-1", ModelKey: "mk-2", CLIModel: "engine-default-model"},
			EffectiveReasoningEffort: "low",
		}, ids)
		want := &agentrewire.CtlAgent{Id: 12,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1, ModelId: 22},
			ModelOverrideApplicable: true, ReasoningEffortOverride: "max",
			// 绑提供方时 CLI 那一格不用于这一轮，不写出来。
			EffectiveModelId: 22, EffectiveReasoningEffort: "low",
		}
		assert.True(t, proto.Equal(want, doc), "doc = %v", doc)
	})
	t.Run("cli source", func(t *testing.T) {
		doc := &agentrewire.CtlAgent{Id: 12}
		applyMemberEngine(doc, &agent_svc.MemberModelState{
			ModelOverride:                     &agent_svc.MemberModelOverrideDTO{Source: "cli", Runtime: "claudecode", CLIModel: "opus"},
			ModelOverrideApplicable:           true,
			ReasoningEffortOverride:           "high",
			ReasoningEffortOverrideApplicable: true,
			EffectiveModel:                    agent_svc.MemberModelView{CLIModel: "opus"},
			EffectiveReasoningEffort:          "high",
		}, ids)
		want := &agentrewire.CtlAgent{Id: 12,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"},
			ModelOverrideApplicable: true, ReasoningEffortOverride: "high", ReasoningEffortOverrideApplicable: true,
			EffectiveCliModel: "opus", EffectiveReasoningEffort: "high",
		}
		assert.True(t, proto.Equal(want, doc), "doc = %v", doc)
	})
	t.Run("unavailable fixed target → flag carried, not applicable", func(t *testing.T) {
		doc := &agentrewire.CtlAgent{Id: 12}
		applyMemberEngine(doc, &agent_svc.MemberModelState{
			ModelOverride:            &agent_svc.MemberModelOverrideDTO{Source: "provider", ProviderKey: "pk-1", ModelKey: "gone"},
			ModelOverrideUnavailable: true,
			EffectiveModel:           agent_svc.MemberModelView{ProviderKey: "pk-1", ModelKey: "mk-1"},
		}, ids)
		want := &agentrewire.CtlAgent{Id: 12,
			ModelOverride:            &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 1},
			ModelOverrideUnavailable: true, EffectiveModelId: 21,
		}
		assert.True(t, proto.Equal(want, doc), "doc = %v", doc)
	})
	t.Run("no override, provider default → nothing stored, effective model 0", func(t *testing.T) {
		doc := &agentrewire.CtlAgent{Id: 12}
		applyMemberEngine(doc, &agent_svc.MemberModelState{EffectiveModel: agent_svc.MemberModelView{ProviderKey: "pk-1"}}, ids)
		assert.True(t, proto.Equal(&agentrewire.CtlAgent{Id: 12}, doc), "doc = %v", doc)
	})
}
