package pluginspec

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// MaxIndexBytes 是市场索引文件 index.json 的体积上限（5 MiB），为内联摘要与图标留出空间。
const MaxIndexBytes = 5 << 20

var sha256HexPattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// IndexEntry 是 index.json 中单个插件或应用条目的来源声明。
type IndexEntry struct {
	ID      string `json:"id"`
	Path    string `json:"path,omitempty"`
	Archive string `json:"archive,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

// Index 是解析完成的市场索引。
type Index struct {
	Plugins []IndexEntry `json:"plugins,omitempty"`
	Apps    []IndexEntry `json:"apps,omitempty"`
}

// ParseIndex 解析市场索引 index.json。单条损坏的条目会被跳过并记录在 EntryError 列表中，不影响其余有效条目。
func ParseIndex(data []byte) (*Index, []EntryError, error) {
	if len(data) > MaxIndexBytes {
		return nil, nil, newSpecError(ErrTooLarge, "index.json", "", "exceeds 5 MiB", nil)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil, newSpecError(ErrInvalidJSON, "index.json", "", "expected object", nil)
	}
	type rawIndex struct {
		Plugins []json.RawMessage `json:"plugins"`
		Apps    []json.RawMessage `json:"apps"`
	}
	var doc rawIndex
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, nil, newSpecError(ErrInvalidJSON, "index.json", "", "", err)
	}

	idx := &Index{}
	var entryErrs []EntryError

	idx.Plugins, entryErrs = parseIndexSection("plugins", doc.Plugins, entryErrs)
	idx.Apps, entryErrs = parseIndexSection("apps", doc.Apps, entryErrs)

	return idx, entryErrs, nil
}

func parseIndexSection(section string, rawEntries []json.RawMessage, entryErrs []EntryError) ([]IndexEntry, []EntryError) {
	if len(rawEntries) == 0 {
		return nil, entryErrs
	}
	seen := make(map[string]struct{}, len(rawEntries))
	valid := make([]IndexEntry, 0, len(rawEntries))

	for i, raw := range rawEntries {
		var entry IndexEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			entryErrs = append(entryErrs, EntryError{
				Section: section,
				Index:   i,
				Err:     newSpecError(ErrInvalidJSON, "index.json", section, "", err),
			})
			continue
		}
		if err := validateIndexEntry(&entry, section, seen); err != nil {
			entryErrs = append(entryErrs, EntryError{
				Section: section,
				Index:   i,
				ID:      entry.ID,
				Err:     err,
			})
			continue
		}
		seen[entry.ID] = struct{}{}
		valid = append(valid, entry)
	}
	return valid, entryErrs
}

func validateIndexEntry(e *IndexEntry, section string, seen map[string]struct{}) error {
	if strings.TrimSpace(e.ID) == "" {
		return newSpecError(ErrMissingField, "index.json", section+".id", "", nil)
	}
	if !pluginKeyPattern.MatchString(e.ID) {
		return newSpecError(ErrInvalidField, "index.json", section+".id", e.ID, nil)
	}
	if _, dup := seen[e.ID]; dup {
		return newSpecError(ErrDuplicateKey, "index.json", section+".id", e.ID, nil)
	}

	hasPath := strings.TrimSpace(e.Path) != ""
	hasArchive := strings.TrimSpace(e.Archive) != ""
	if !hasPath && !hasArchive {
		return newSpecError(ErrMissingField, "index.json", section, "either path or archive is required", nil)
	}
	if hasPath && hasArchive {
		return newSpecError(ErrInvalidField, "index.json", section, "path and archive are mutually exclusive", nil)
	}

	if hasPath {
		if _, err := validateRelativePath(e.Path, "index.json", section+".path"); err != nil {
			return err
		}
	}

	if hasArchive {
		u, err := url.Parse(e.Archive)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return newSpecError(ErrInvalidField, "index.json", section+".archive", "archive must be an https URL", err)
		}
		if !sha256HexPattern.MatchString(e.SHA256) {
			return newSpecError(ErrInvalidField, "index.json", section+".sha256", "sha256 must be 64 hex characters", nil)
		}
		e.SHA256 = strings.ToLower(e.SHA256)
	}
	return nil
}
