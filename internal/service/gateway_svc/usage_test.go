package gateway_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/service/gateway_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
)

type fakeMeter struct {
	sinks map[string]httpgateway.UsageSink
}

func (m *fakeMeter) MeterUsage(token string, sink httpgateway.UsageSink) bool {
	if token == "expired" {
		return false
	}
	m.sinks[token] = sink
	return true
}

type booked struct {
	by      usage_svc.Attribution
	entries []usage.Entry
}

type books struct {
	got []booked
	err error
}

func (b *books) book(_ context.Context, by usage_svc.Attribution, entries []usage.Entry) error {
	b.got = append(b.got, booked{by, entries})
	return b.err
}

func attribution(bt engine_profile_entity.BackendType) usage_svc.Attribution {
	return usage_svc.Attribution{
		ConversationID: "conv-1", AgentSyncID: "agent-s", ProjectSyncID: "project-s", ProjectID: 4,
		BackendType: string(bt), ProviderKey: "at-turn-start",
	}
}

var call = usage.Entry{DedupeID: "r1", Model: "gemini-bound", Tokens: usage.Tokens{Input: 1, Output: 2}}

func TestMeterTurn_GivenAProxiedBackend_ThenACallIsBookedOnTheConversationAndTheProviderItReached(t *testing.T) {
	for _, bt := range []engine_profile_entity.BackendType{
		engine_profile_entity.TypeAntigravity, engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent,
	} {
		t.Run(string(bt), func(t *testing.T) { bookedOnTheProviderItReached(t, bt) })
	}
}

func bookedOnTheProviderItReached(t *testing.T, bt engine_profile_entity.BackendType) {
	meter, b := &fakeMeter{sinks: map[string]httpgateway.UsageSink{}}, &books{}
	gateway_svc.MeterTurn(context.Background(), meter, "tok", attribution(bt), b.book)
	require.NotNil(t, meter.sinks["tok"])
	meter.sinks["tok"](context.Background(), "reached", call)

	read := call
	read.Source = usage.SourceProxy
	want := attribution(bt)
	want.ProviderKey = "reached"
	assert.Equal(t, []booked{{want, []usage.Entry{read}}}, b.got)
}

// 不经代理的后端自己报用量,用 CLI 自己登录的也是:一律不从代理记。会话换过来时,原来挂着的也要摘掉。
func TestMeterTurn_GivenCliLogin_ThenTheProxyIsNotMetered(t *testing.T) {
	meter, b := &fakeMeter{sinks: map[string]httpgateway.UsageSink{}}, &books{}
	turn := attribution(engine_profile_entity.TypeClaudeCode)
	gateway_svc.MeterTurn(context.Background(), meter, "tok", turn, b.book)
	require.NotNil(t, meter.sinks["tok"])
	turn.ProviderKey = ""
	gateway_svc.MeterTurn(context.Background(), meter, "tok", turn, b.book)
	assert.Nil(t, meter.sinks["tok"])
}

func TestMeterTurn_GivenAnyOtherBackend_ThenItsGatewayTrafficIsNotBooked(t *testing.T) {
	for _, bt := range []engine_profile_entity.BackendType{
		engine_profile_entity.TypeBuiltin, engine_profile_entity.TypeACP,
		engine_profile_entity.TypeHermes, engine_profile_entity.TypeOpenClaw,
	} {
		t.Run(string(bt), func(t *testing.T) {
			meter, b := &fakeMeter{sinks: map[string]httpgateway.UsageSink{}}, &books{}
			gateway_svc.MeterTurn(context.Background(), meter, "tok", attribution(engine_profile_entity.TypeAntigravity), b.book)
			require.NotNil(t, meter.sinks["tok"])
			gateway_svc.MeterTurn(context.Background(), meter, "tok", attribution(bt), b.book)
			assert.Nil(t, meter.sinks["tok"])
		})
	}
}

func TestMeterTurn_GivenNoConversationOrToken_ThenNothingIsMetered(t *testing.T) {
	meter, b := &fakeMeter{sinks: map[string]httpgateway.UsageSink{}}, &books{}
	probe := attribution(engine_profile_entity.TypeAntigravity)
	probe.ConversationID = ""
	gateway_svc.MeterTurn(context.Background(), meter, "tok", probe, b.book)
	gateway_svc.MeterTurn(context.Background(), meter, "", attribution(engine_profile_entity.TypeAntigravity), b.book)
	assert.Nil(t, meter.sinks["tok"])
	assert.NotContains(t, meter.sinks, "")
}

func TestMeterTurn_GivenAnExpiredTokenOrAFailedWrite_ThenTheTurnIsUnaffected(t *testing.T) {
	meter, b := &fakeMeter{sinks: map[string]httpgateway.UsageSink{}}, &books{err: errors.New("disk full")}
	assert.NotPanics(t, func() {
		gateway_svc.MeterTurn(context.Background(), meter, "expired", attribution(engine_profile_entity.TypeAntigravity), b.book)
		gateway_svc.MeterTurn(context.Background(), meter, "tok", attribution(engine_profile_entity.TypeAntigravity), b.book)
		require.NotNil(t, meter.sinks["tok"])
		meter.sinks["tok"](context.Background(), "p", call)
	})
	assert.Len(t, b.got, 1)
}
