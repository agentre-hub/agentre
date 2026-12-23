package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

type stubCallSvc struct {
	plugin_svc.PluginSvc
	openErr error
}

func (s *stubCallSvc) OpenPluginCall(in plugin_svc.OpenPluginCallInput, emit func(string, plugin_svc.PluginCallEvent)) (*plugin_svc.OpenPluginCallResult, error) {
	if s.openErr != nil {
		return nil, s.openErr
	}
	emit(plugin_svc.PluginCallEventPrefix+in.CallID, plugin_svc.PluginCallEvent{
		Seq: 1, End: &plugin_svc.PluginCallEnd{Reason: plugingate.CallResult, Result: json.RawMessage(`{"content":[]}`)},
	})
	return &plugin_svc.OpenPluginCallResult{HeldOpen: true}, nil
}

// 事件名、载荷与错误码是前端依赖的约定。
func TestApp_PluginCallEventAndErrorShape(t *testing.T) {
	prev := plugin_svc.Plugin()
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })
	stub := &stubCallSvc{}
	plugin_svc.RegisterPlugin(stub)

	var event string
	var payload []byte
	a := &App{ctx: context.Background(), emit: func(_ context.Context, name string, data ...any) {
		event = name
		payload, _ = json.Marshal(data[0])
	}}
	var in plugin_svc.OpenPluginCallInput
	require.NoError(t, json.Unmarshal([]byte(`{"callId":"c-1"}`), &in))
	res, err := a.OpenPluginCall(in)
	require.NoError(t, err)
	assert.True(t, res.HeldOpen)
	assert.Equal(t, "plugin:call:c-1", event)
	assert.JSONEq(t, `{"seq":1,"end":{"reason":"result","result":{"content":[]}}}`, string(payload))

	stub.openErr = &plugingate.CallError{Code: plugingate.CallNeedsUser, Message: "需要用户操作"}
	_, err = a.OpenPluginCall(in)
	require.EqualError(t, err, "agentre-plugin:user_activation_required 需要用户操作")
}
