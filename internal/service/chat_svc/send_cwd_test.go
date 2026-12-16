package chat_svc

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func TestSend_NewSession_LocalExecDeviceWithCwd(t *testing.T) {
	env := setupSessionPinEnv(t)
	installPairedDevice(t, env.ctrl, 7)
	selfFP := devicefp.Carrier("sha256:self")
	env.dispatch.plan = chosenOn(selfFP, true)

	_, err := env.svc.Send(env.ctx, &SendRequest{
		AgentID:    401,
		Text:       "modify local app",
		Cwd:        "  /Users/me/apps/budget-tool  ",
		ExecDevice: selfFP,
	})
	require.NoError(t, err)
	env.wait()

	require.Len(t, env.dispatch.reqs, 1)
	assert.Equal(t, dispatch_svc.PlanRequest{
		AgentID:         401,
		EngineProfileID: 31,
		ManualDevice:    selfFP,
	}, env.dispatch.reqs[0])
	require.Len(t, env.created, 1)
	assert.Equal(t, "/Users/me/apps/budget-tool", env.created[0].Cwd)
	assert.Empty(t, env.created[0].ExecDeviceFingerprint, "本机指纹经 ExternalDeviceID 归一化为空")

	env.mu.Lock()
	defer env.mu.Unlock()
	require.NotEmpty(t, env.rt.calls)
	assert.Equal(t, "/Users/me/apps/budget-tool", env.rt.calls[0].req.Cwd)
}

func TestSend_NewSession_RemoteAgentredWithCwd(t *testing.T) {
	env := setupSessionPinEnv(t)
	client := newRecordingDaemonClient()
	var gotRunCwd string
	client.expect(wire.MethodRun, func(params, _ any) error {
		switch rp := params.(type) {
		case wire.RunParams:
			gotRunCwd = rp.Cwd
		case *wire.RunParams:
			gotRunCwd = rp.Cwd
		}
		return errors.New("stop after capture")
	})
	fp := env.daemon(client)

	_, err := env.svc.Send(env.ctx, &SendRequest{
		AgentID:    401,
		ProjectID:  0,
		Text:       "modify remote agentred app",
		Cwd:        "/srv/apps/status-panel",
		ExecDevice: fp,
	})
	require.NoError(t, err)
	env.wait()

	require.Len(t, env.dispatch.reqs, 1)
	assert.Equal(t, dispatch_svc.PlanRequest{
		AgentID:         401,
		ProjectID:       0,
		EngineProfileID: 31,
		ManualDevice:    fp,
	}, env.dispatch.reqs[0])
	require.Len(t, env.created, 1)
	assert.Equal(t, "/srv/apps/status-panel", env.created[0].Cwd)
	assert.Equal(t, fp, env.created[0].ExecDeviceFingerprint)
	assert.Equal(t, "/srv/apps/status-panel", gotRunCwd, "agentred 远端 runtime.run 必须收到应用的目录作为 cwd")
}
