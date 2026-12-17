package ctlcmd

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func appDoc(a *agentrewire.CtlApp) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: a}}
}

func TestAppCommands_ListGetCreateUpdateDelete(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.items[agentrewire.CtlKind_CTL_KIND_APP] = []*agentrewire.CtlResource{
		appDoc(&agentrewire.CtlApp{
			Id:          "status-panel",
			Name:        "状态面板",
			Description: "监控面板",
			Kind:        "program",
			State:       "running",
			Dir:         "/apps/status-panel",
		}),
	}
	f.writeResp = func(req *agentrewire.CtlWriteRequest) *agentrewire.CtlWriteResponse {
		switch req.GetOp() {
		case agentrewire.CtlOp_CTL_OP_CREATE:
			return &agentrewire.CtlWriteResponse{
				Name: "Demo App",
				Resource: appDoc(&agentrewire.CtlApp{
					Id:    "demo-app",
					Name:  "Demo App",
					Kind:  "program",
					State: "running",
					Dir:   req.GetResource().GetApp().GetDir(),
				}),
			}
		case agentrewire.CtlOp_CTL_OP_UPDATE:
			return &agentrewire.CtlWriteResponse{
				Name:     "状态面板",
				Resource: f.items[agentrewire.CtlKind_CTL_KIND_APP][0],
			}
		default:
			return &agentrewire.CtlWriteResponse{Name: "状态面板"}
		}
	}

	t.Run("list apps table and json", func(t *testing.T) {
		r := runWith([]string{"list", "apps"}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		rows := tableRows(r.stdout)
		require.GreaterOrEqual(t, len(rows), 2)
		assert.Equal(t, []string{"ID", "NAME", "KIND", "STATE", "DIR"}, rows[0])
		assert.Equal(t, []string{"status-panel", "状态面板", "program", "running", "/apps/status-panel"}, rows[1])

		rj := runWith([]string{"list", "apps", "-o", "json"}, envFor(srv, tok), term{})
		wantCode(t, rj, 0)
		var arr []map[string]any
		require.NoError(t, json.Unmarshal([]byte(rj.stdout), &arr))
		require.Len(t, arr, 1)
		assert.Equal(t, "status-panel", arr[0]["id"])
		assert.Equal(t, "running", arr[0]["state"])
	})

	t.Run("get app by id or name prints JSON", func(t *testing.T) {
		r := runWith([]string{"get", "app", "status-panel"}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &got))
		assert.Equal(t, "status-panel", got["id"])
		assert.Equal(t, "状态面板", got["name"])

		r2 := runWith([]string{"get", "app", "状态面板"}, envFor(srv, tok), term{})
		wantCode(t, r2, 0)
		assert.Contains(t, r2.stdout, `"status-panel"`)
	})

	t.Run("create app --dir resolves path and sends CTL_KIND_APP create", func(t *testing.T) {
		f.writes = nil
		dir := t.TempDir()
		r := runWith([]string{"create", "app", "--dir", dir}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		assert.Contains(t, r.stdout, "app Demo App created (id demo-app)")

		w := f.onlyWrite(t)
		assert.Equal(t, agentrewire.CtlOp_CTL_OP_CREATE, w.GetOp())
		assert.Equal(t, agentrewire.CtlKind_CTL_KIND_APP, w.GetKind())
		abs, err := filepath.Abs(dir)
		require.NoError(t, err)
		assert.Equal(t, abs, w.GetResource().GetApp().GetDir())
		assert.Equal(t, []string{"dir"}, w.GetFields())
	})

	t.Run("update app supports autostart and start/stop/restart", func(t *testing.T) {
		f.writes = nil
		r := runWith([]string{"update", "app", "status-panel", "--autostart=false", "--restart"}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		assert.Contains(t, r.stdout, "app 状态面板 updated")

		w := f.onlyWrite(t)
		assert.Equal(t, agentrewire.CtlOp_CTL_OP_UPDATE, w.GetOp())
		assert.Equal(t, agentrewire.CtlKind_CTL_KIND_APP, w.GetKind())
		assert.Equal(t, "status-panel", w.GetResource().GetApp().GetId())
		assert.Equal(t, "restart", w.GetResource().GetApp().GetState())
		assert.True(t, slices.Contains(w.GetFields(), "autostart=false"))
		assert.True(t, slices.Contains(w.GetFields(), "action"))

		// Mutually exclusive actions -> usage error (exit 2).
		rBad := runWith([]string{"update", "app", "status-panel", "--start", "--stop"}, envFor(srv, tok), term{})
		wantCode(t, rBad, 2)

		// Missing all flags -> usage error (exit 2).
		rEmpty := runWith([]string{"update", "app", "status-panel"}, envFor(srv, tok), term{})
		wantCode(t, rEmpty, 2)
	})

	t.Run("delete app sends CTL_KIND_APP delete", func(t *testing.T) {
		f.writes = nil
		r := runWith([]string{"delete", "app", "status-panel"}, envFor(srv, tok), term{})
		wantCode(t, r, 0)
		assert.Contains(t, r.stdout, "app 状态面板 deleted")

		w := f.onlyWrite(t)
		assert.Equal(t, agentrewire.CtlOp_CTL_OP_DELETE, w.GetOp())
		assert.Equal(t, agentrewire.CtlKind_CTL_KIND_APP, w.GetKind())
		assert.Equal(t, "status-panel", w.GetResource().GetApp().GetId())
	})
}

func TestHelp_CreateAnswerBindAndApp(t *testing.T) {
	rCreate := runWith([]string{"help", "create"}, noEnv, term{})
	wantCode(t, rCreate, 0)
	assert.Contains(t, rCreate.stdout, "create app --dir")

	rApp := runWith([]string{"help", "app"}, noEnv, term{})
	wantCode(t, rApp, 0)
	assert.Contains(t, rApp.stdout, "--dir")
	assert.Contains(t, rApp.stdout, "--autostart")
	assert.Contains(t, rApp.stdout, "--restart")

	rBind := runWith([]string{"help", "bind"}, noEnv, term{})
	wantCode(t, rBind, 0)
	assert.Contains(t, rBind.stdout, "--code")
	assert.Contains(t, rBind.stdout, "--as")
	assert.Contains(t, rBind.stdout, "--name")

	rAnswer := runWith([]string{"help", "answer"}, noEnv, term{})
	wantCode(t, rAnswer, 0)
	assert.Contains(t, rAnswer.stdout, "--as")
	assert.True(t, strings.Contains(strings.ToLower(rAnswer.stdout), "once"))
}
