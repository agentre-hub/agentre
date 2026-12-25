package pluginspec

import (
	"encoding/json"
	"strings"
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
	}, nil
}
