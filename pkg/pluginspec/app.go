package pluginspec

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	AppKindProgram = "program"
	AppKindWeb     = "web"
)

// App 是解析并校验完成的 app.json 清单表示。
type App struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	Icon         string        `json:"icon,omitempty"`
	Version      string        `json:"version"`
	Kind         string        `json:"kind"`
	Run          []string      `json:"run,omitempty"`
	Entry        string        `json:"entry,omitempty"`
	HTML         string        `json:"html,omitempty"`
	Autostart    bool          `json:"autostart,omitempty"`
	Config       []ConfigField `json:"config,omitempty"`
	UsesAgents   bool          `json:"usesAgents,omitempty"`
	VisitorAware bool          `json:"visitorAware,omitempty"`
	// Panel 与 Shareable 在清单里没写时已填上默认值：syncwire.DefaultAppPanel()，可以分享。
	Panel     syncwire.AppPanel `json:"panel"`
	Shareable bool              `json:"shareable"`
}

// ParseApp 解析并校验应用目录中的 app.json 及目录内符号链接边界。
func ParseApp(dir string) (*App, error) {
	rootReal, err := resolveRootDir(dir)
	if err != nil {
		return nil, err
	}
	if err := verifyNoEscapingSymlinks(rootReal); err != nil {
		return nil, err
	}

	raw, err := readManifestFile(rootReal, "app.json")
	if err != nil {
		return nil, err
	}

	type rawAppDoc struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Description  string          `json:"description"`
		Icon         string          `json:"icon"`
		Version      string          `json:"version"`
		Kind         string          `json:"kind"`
		Run          []string        `json:"run"`
		Entry        string          `json:"entry"`
		HTML         string          `json:"html"`
		Autostart    bool            `json:"autostart"`
		Config       json.RawMessage `json:"config"`
		UsesAgents   bool            `json:"usesAgents"`
		VisitorAware bool            `json:"visitorAware"`
		Panel        json.RawMessage `json:"panel"`
		Shareable    json.RawMessage `json:"shareable"`
	}
	var doc rawAppDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, newSpecError(ErrInvalidJSON, "app.json", "", "", err)
	}

	if strings.TrimSpace(doc.ID) == "" {
		return nil, newSpecError(ErrMissingField, "app.json", "id", "", nil)
	}
	if !pluginKeyPattern.MatchString(doc.ID) {
		return nil, newSpecError(ErrInvalidField, "app.json", "id", doc.ID, nil)
	}
	if strings.TrimSpace(doc.Name) == "" {
		return nil, newSpecError(ErrMissingField, "app.json", "name", "", nil)
	}
	if strings.TrimSpace(doc.Version) == "" {
		return nil, newSpecError(ErrMissingField, "app.json", "version", "", nil)
	}
	if strings.TrimSpace(doc.Kind) == "" {
		return nil, newSpecError(ErrMissingField, "app.json", "kind", "", nil)
	}

	switch doc.Kind {
	case AppKindProgram:
		if len(doc.Run) == 0 || strings.TrimSpace(doc.Run[0]) == "" {
			return nil, newSpecError(ErrMissingField, "app.json", "run", "program app requires run command", nil)
		}
		if doc.Entry == "" {
			doc.Entry = "/"
		} else if !strings.HasPrefix(doc.Entry, "/") {
			return nil, newSpecError(ErrInvalidField, "app.json", "entry", "entry must start with /", nil)
		}
	case AppKindWeb:
		if strings.TrimSpace(doc.HTML) == "" {
			return nil, newSpecError(ErrMissingField, "app.json", "html", "web app requires html file", nil)
		}
		if err := checkExistingFileWithin(rootReal, doc.HTML, "app.json", "html", MaxWebAppHTMLBytes); err != nil {
			return nil, err
		}
	default:
		return nil, newSpecError(ErrInvalidField, "app.json", "kind", doc.Kind, nil)
	}

	if doc.Icon != "" {
		if err := checkIconFile(rootReal, doc.Icon, "app.json", "icon"); err != nil {
			return nil, err
		}
	}

	cfg, err := parseConfigList(doc.Config, "app.json", "config")
	if err != nil {
		return nil, err
	}
	panel, err := parseAppPanel(doc.Panel)
	if err != nil {
		return nil, err
	}
	shareable := true
	if err := json.Unmarshal(orNull(doc.Shareable), &shareable); err != nil {
		return nil, newSpecError(ErrInvalidField, "app.json", "shareable", "must be true or false", err)
	}

	return &App{
		ID:           doc.ID,
		Name:         doc.Name,
		Description:  doc.Description,
		Icon:         doc.Icon,
		Version:      doc.Version,
		Kind:         doc.Kind,
		Run:          doc.Run,
		Entry:        doc.Entry,
		HTML:         doc.HTML,
		Autostart:    doc.Autostart,
		Config:       cfg,
		UsesAgents:   doc.UsesAgents,
		VisitorAware: doc.VisitorAware,
		Panel:        panel,
		Shareable:    shareable,
	}, nil
}

// parseAppPanel 读清单的 panel，没写的项用默认值。位置与权限只收词表里的：清单不是可信来源，
// 权限最后会原样写进内嵌框的 allow。
func parseAppPanel(raw json.RawMessage) (syncwire.AppPanel, error) {
	out := syncwire.DefaultAppPanel()
	doc := struct {
		DefaultSlot *string  `json:"defaultSlot"`
		Follow      *bool    `json:"follow"`
		Permissions []string `json:"permissions"`
	}{DefaultSlot: &out.DefaultSlot, Follow: &out.Follow}
	if err := json.Unmarshal(orNull(raw), &doc); err != nil {
		field := "panel"
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			field += "." + typeErr.Field
		}
		return syncwire.AppPanel{}, newSpecError(ErrInvalidField, "app.json", field, "", err)
	}
	if !slices.Contains(syncwire.AppPanelSlots(), out.DefaultSlot) {
		return syncwire.AppPanel{}, newSpecError(ErrInvalidField, "app.json", "panel.defaultSlot", out.DefaultSlot, nil)
	}
	for _, p := range doc.Permissions {
		if !slices.Contains(syncwire.AppPanelPermissions(), p) {
			return syncwire.AppPanel{}, newSpecError(ErrInvalidField, "app.json", "panel.permissions", p, nil)
		}
		if !slices.Contains(out.Permissions, p) {
			out.Permissions = append(out.Permissions, p)
		}
	}
	return out, nil
}

// orNull 把没写的字段当成 null，解码时保留目标原有的默认值。
func orNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("null")
	}
	return raw
}
