package ctlcmd

import (
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// appView 是 list apps -o json 与 get app 的 JSON 输出形状。
type appView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	Dir         string `json:"dir,omitempty"`
}

func initAppFlags() {
	dirFlag := &flagDef{
		name:     "dir",
		value:    "<dir>",
		field:    "dir",
		notEmpty: true,
		usage:    "directory containing app.json (create only)",
		apply: func(w *writeCtx, v string) error {
			abs, err := filepath.Abs(strings.TrimSpace(v))
			if err != nil {
				return usageErrorf("--dir: %v", err)
			}
			w.doc.GetApp().Dir = abs
			return nil
		},
	}

	autostartFlag := &flagDef{
		name:  "autostart",
		usage: "start automatically with Agentre (--autostart=false to disable)",
		apply: func(w *writeCtx, v string) error {
			if v == "false" {
				w.req.Fields = append(w.req.Fields, "autostart=false")
			} else {
				w.req.Fields = append(w.req.Fields, "autostart=true")
			}
			return nil
		},
	}

	actionFlag := func(name, usage string) *flagDef {
		return &flagDef{
			name:  name,
			field: "action",
			usage: usage,
			apply: func(w *writeCtx, v string) error {
				if v != "true" {
					return usageErrorf("--%s takes no value", name)
				}
				w.doc.GetApp().State = name
				return nil
			},
		}
	}

	kindApp.createFlags = []*flagDef{dirFlag}
	kindApp.updateFlags = []*flagDef{
		autostartFlag,
		actionFlag("start", "start the app"),
		actionFlag("stop", "stop the app"),
		actionFlag("restart", "restart the app"),
	}
	kindApp.required = []string{"dir"}
	kindApp.notes = "Apps live on the running device (desktop or session host), not in the account.\n" +
		"Writes from an Agentre session wait for approval in that session; human terminal writes run directly."
	kindApp.examples = []string{
		"agrctl create app --dir ./my-app",
		"agrctl list apps",
		"agrctl get app status-panel",
		"agrctl update app status-panel --autostart=false --restart",
		"agrctl delete app status-panel",
	}
}

func appRow(a *agentrewire.CtlApp) []string {
	return []string{a.GetId(), a.GetName(), a.GetKind(), a.GetState(), a.GetDir()}
}

func appViewOf(a *agentrewire.CtlApp) appView {
	return appView{
		ID:          a.GetId(),
		Name:        a.GetName(),
		Description: a.GetDescription(),
		Kind:        a.GetKind(),
		State:       a.GetState(),
		Dir:         a.GetDir(),
	}
}
