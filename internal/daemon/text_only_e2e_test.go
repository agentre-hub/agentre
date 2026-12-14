package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type noopSessions struct{}

func (noopSessions) Start(context.Context, handlers.SessionRecord) error       { return nil }
func (noopSessions) Running(context.Context, devicefp.Initiator, string) error { return nil }
func (noopSessions) Finish(context.Context, devicefp.Initiator, string) error  { return nil }
func (noopSessions) Fail(context.Context, devicefp.Initiator, string) error    { return nil }

type capturingTextOnlyRT struct {
	mu   sync.Mutex
	reqs []agentruntime.RunRequest
}

func (c *capturingTextOnlyRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (c *capturingTextOnlyRT) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	c.mu.Lock()
	c.reqs = append(c.reqs, req)
	c.mu.Unlock()
	ch := make(chan agentruntime.Event)
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

func (c *capturingTextOnlyRT) lastEffective() *agentruntime.EffectiveLLMConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.reqs) == 0 {
		return nil
	}
	return c.reqs[len(c.reqs)-1].Effective
}

// Given 桌面端随租约附带了供应商元数据（含仅文本模型与默认支持图片的模型）,
// When  agentred 收到 RuntimeRunRequest 并解析执行配置发给运行时,
// Then  仅文本模型到达运行时 Effective.TextOnly = true，未标记的模型为 false。
func TestDaemon_TextOnlyEndToEnd_ViaAttachedLeaseMetadata(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	leaseMgr := leases.New(leases.Options{})
	rt := &capturingTextOnlyRT{}
	h := handlers.NewRuntimeHandlers(handlers.RuntimeDeps{
		Sessions:   noopSessions{},
		Lookup:     NewProviderLookup(st, leaseMgr),
		RunLeases:  leaseMgr,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})

	expires := time.Now().Add(time.Hour).UnixMilli()
	lease := &agentrewire.ProviderLease{
		ProviderKey:     "pk-direct",
		ApiKey:          "sk-direct",
		BaseUrl:         "https://api.example.com",
		ExpiresAt:       expires,
		Type:            "anthropic",
		Name:            "Direct Provider",
		DefaultModelKey: "m-img",
		Models: []*agentrewire.LLMModel{
			{ModelKey: "m-text", ModelId: "deepseek-r1", Name: "R1", Enabled: true, TextOnly: true},
			{ModelKey: "m-img", ModelId: "claude-sonnet", Name: "Sonnet", Enabled: true},
		},
	}

	_, err = h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile:  &agentrewire.EngineProfile{Type: string(engine_profile_entity.TypePiAgent), Name: "Pi"},
		ConversationId: "00000000-0000-7000-8000-000000000101",
		LlmProviderKey: "pk-direct",
		LlmModelKey:    "m-text",
		ProviderLeases: []*agentrewire.ProviderLease{lease},
	})
	require.NoError(t, err)
	require.NotNil(t, rt.lastEffective())
	assert.Equal(t, "deepseek-r1", rt.lastEffective().ModelID)
	assert.True(t, rt.lastEffective().TextOnly)

	_, err = h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile:  &agentrewire.EngineProfile{Type: string(engine_profile_entity.TypePiAgent), Name: "Pi"},
		ConversationId: "00000000-0000-7000-8000-000000000102",
		LlmProviderKey: "pk-direct",
		LlmModelKey:    "m-img",
		ProviderLeases: []*agentrewire.ProviderLease{lease},
	})
	require.NoError(t, err)
	require.NotNil(t, rt.lastEffective())
	assert.Equal(t, "claude-sonnet", rt.lastEffective().ModelID)
	assert.False(t, rt.lastEffective().TextOnly)
}

// Given agentred 从账号快照拉取供应商模型目录（一个模型带 text_only:true，另一个缺省该键）,
// When  执行该供应商下的两个模型,
// Then  仅文本模型到达运行时 Effective.TextOnly = true，缺省该键的模型为 false。
func TestDaemon_TextOnlyEndToEnd_ViaAccountSnapshot(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Login("account-1", state.AccountCredential{AccessToken: "tok"})
	require.NoError(t, st.Save())

	// 用原始 JSON 构造快照响应，明确覆盖「缺省 text_only 键 = 支持图片」。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case syncwire.PathEngineSnapshot:
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","data":{"providers":[{`+
				`"provider_key":"pk-snap","name":"Snap Provider","type":"anthropic","base_url":"https://snap.example","default_model_key":"m-img",`+
				`"models":[`+
				`{"model_key":"m-text","model_id":"deepseek-r1","name":"R1","enabled":true,"text_only":true},`+
				`{"model_key":"m-img","model_id":"claude-sonnet","name":"Sonnet","enabled":true}`+
				`]}]}}`)
		case syncwire.PathProviderLease:
			resp, _ := json.Marshal(map[string]any{
				"code": 0, "msg": "ok",
				"data": syncwire.LeaseResponse{
					ProviderKey: "pk-snap", APIKey: "sk-snap", BaseURL: "https://snap.example",
					ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				},
			})
			_, _ = w.Write(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	snapMgr := enginesnapshot.New(enginesnapshot.Options{
		State:       st,
		ServerURL:   func() string { return server.URL },
		AccessToken: func() string { return "tok" },
		HTTPClient:  server.Client(),
	})
	require.NoError(t, snapMgr.Pull(context.Background()))

	leaseMgr := leases.New(leases.Options{
		ServerURL:   func() string { return server.URL },
		AccessToken: func() string { return "tok" },
		HTTPClient:  server.Client(),
	})
	rt := &capturingTextOnlyRT{}
	h := handlers.NewRuntimeHandlers(handlers.RuntimeDeps{
		Sessions:   noopSessions{},
		Lookup:     NewProviderLookup(st, leaseMgr),
		RunLeases:  leaseMgr,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})

	_, err = h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile:  &agentrewire.EngineProfile{Type: string(engine_profile_entity.TypePiAgent), Name: "Pi"},
		ConversationId: "00000000-0000-7000-8000-000000000201",
		LlmProviderKey: "pk-snap",
		LlmModelKey:    "m-text",
	})
	require.NoError(t, err)
	require.NotNil(t, rt.lastEffective())
	assert.Equal(t, "deepseek-r1", rt.lastEffective().ModelID)
	assert.True(t, rt.lastEffective().TextOnly)

	_, err = h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile:  &agentrewire.EngineProfile{Type: string(engine_profile_entity.TypePiAgent), Name: "Pi"},
		ConversationId: "00000000-0000-7000-8000-000000000202",
		LlmProviderKey: "pk-snap",
		LlmModelKey:    "m-img",
	})
	require.NoError(t, err)
	require.NotNil(t, rt.lastEffective())
	assert.Equal(t, "claude-sonnet", rt.lastEffective().ModelID)
	assert.False(t, rt.lastEffective().TextOnly)
}
