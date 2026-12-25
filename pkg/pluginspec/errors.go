package pluginspec

import (
	"errors"
	"fmt"
	"strings"
)

// 各类文件的体积与遍历上限。
const (
	// MaxManifestBytes 是单个清单文件（plugin.json / mcp.json / app.json / index.json）的体积上限。
	MaxManifestBytes = 256 << 10
	// MaxWebAppHTMLBytes 是单文件网页应用 HTML 的体积上限（1 MiB）。
	MaxWebAppHTMLBytes = 1 << 20
	// MaxIconBytes 是插件与应用图标的体积上限（64 KiB）。
	MaxIconBytes = 64 << 10
	// MaxSkillFrontmatterBytes 是 SKILL.md 顶部 frontmatter 读取上限（64 KiB）。
	MaxSkillFrontmatterBytes = 64 << 10
	// MaxUIEntryBytes / MaxUIAssetBytes / MaxUIAssetsTotalBytes 是界面部分的入口网页、单个
	// 附带文件与全部附带文件合计的体积上限。
	MaxUIEntryBytes       = 1 << 20
	MaxUIAssetBytes       = 10 << 20
	MaxUIAssetsTotalBytes = 20 << 20
	// MaxWalkEntries 是目录符号链接遍历允许访问的条目总数上限。
	MaxWalkEntries = 20000
)

// 哨兵错误供调用方和前端通过 errors.Is 区分错误类别，再按各自文案展示。
var (
	ErrTooLarge          = errors.New("manifest exceeds size limit")
	ErrTooManyEntries    = errors.New("directory exceeds maximum entry limit")
	ErrInvalidJSON       = errors.New("invalid json")
	ErrMissingField      = errors.New("missing required field")
	ErrInvalidField      = errors.New("invalid field value")
	ErrDuplicateKey      = errors.New("duplicate key")
	ErrReservedKey       = errors.New("reserved config key")
	ErrPathEscape        = errors.New("path escapes root directory")
	ErrSymlinkEscape     = errors.New("symlink resolves outside root directory")
	ErrUnsupportedVar    = errors.New("unsupported variable expansion")
	ErrInvalidCapability = errors.New("invalid capability combination")
	ErrContentMismatch   = errors.New("file content differs from the manifest")
)

// SpecError 携带哨兵错误与出错字段/路径，让上层 UI 可以按错误类型组织提示文案。
type SpecError struct {
	Sentinel error
	Field    string
	Path     string
	Detail   string
	Err      error
}

func (e *SpecError) Error() string {
	var parts []string
	if e.Path != "" {
		parts = append(parts, e.Path)
	}
	if e.Field != "" {
		parts = append(parts, e.Field)
	}
	msg := ""
	if e.Sentinel != nil {
		msg = e.Sentinel.Error()
	}
	if e.Detail != "" {
		if msg != "" {
			msg += ": " + e.Detail
		} else {
			msg = e.Detail
		}
	}
	if len(parts) == 0 {
		return msg
	}
	if msg == "" {
		return strings.Join(parts, ": ")
	}
	return fmt.Sprintf("%s: %s", strings.Join(parts, ": "), msg)
}

// Unwrap 暴露哨兵错误与底层错误，使 errors.Is 同时匹配两者。
func (e *SpecError) Unwrap() []error {
	if e.Err == nil {
		return []error{e.Sentinel}
	}
	return []error{e.Sentinel, e.Err}
}

func newSpecError(sentinel error, path, field, detail string, cause error) error {
	return &SpecError{
		Sentinel: sentinel,
		Path:     path,
		Field:    field,
		Detail:   detail,
		Err:      cause,
	}
}

// Warning 表示不阻断解析的提示（例如 plugin.json 中不认识的顶层字段）。
type Warning struct {
	Field   string `json:"field"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// EntryError 表示索引解析中单个损坏条目的错误，不影响其余条目。
type EntryError struct {
	Section string `json:"section"`
	Index   int    `json:"index"`
	ID      string `json:"id,omitempty"`
	Err     error  `json:"-"`
}
