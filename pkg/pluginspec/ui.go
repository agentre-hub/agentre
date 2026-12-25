package pluginspec

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const uiField = "extensions.com.agentrehub.ui"

var (
	uiTagNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// 语言名只取 ASCII：两端都要按小写比对，非 ASCII 的大小写规则在 Go 与浏览器里不同。
	uiFenceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+#._-]{0,31}$`)

	uiActions = []string{
		syncwire.PluginUIActionMessage,
		syncwire.PluginUIActionOpenLink,
		syncwire.PluginUIActionCall,
		syncwire.PluginUIActionExpand,
		syncwire.PluginUIActionDraft,
		syncwire.PluginUIActionRemoteImages,
	}

	// htmlElements 是标准网页标签（含已废弃、浏览器仍按原义处理的）。
	htmlElements = strings.Fields(`
		a abbr acronym address applet area article aside audio b base basefont bdi bdo bgsound big blink
		blockquote body br button canvas caption center cite code col colgroup command content data datalist dd
		del details dfn dialog dir div dl dt element em embed fencedframe fieldset figcaption figure font footer
		form frame frameset geolocation h1 h2 h3 h4 h5 h6 head header hgroup hr html i iframe image img input ins
		isindex kbd keygen label legend li link listing main map mark marquee math menu menuitem meta meter
		multicol nav nextid nobr noembed noframes noscript object ol optgroup option output p param picture
		plaintext portal pre progress q rb rbc rp rt rtc ruby s samp script search section select
		selectedcontent shadow slot small source spacer span strike strong style sub summary sup svg table tbody
		td template textarea tfoot th thead time title tr track tt u ul var video wbr xmp`)
)

type rawUI struct {
	API     *int              `json:"api"`
	Entry   string            `json:"entry"`
	Assets  []string          `json:"assets"`
	Claims  []json.RawMessage `json:"claims"`
	Actions []string          `json:"actions"`
	Domains []string          `json:"domains"`
}

// parseUI 解析并校验清单的界面部分，同时在 skills 里记下各自教的是哪几项内容；没有这一节时返回 nil。
func parseUI(rootReal string, raw json.RawMessage, hasServer bool, skills []SkillRef) (*syncwire.PluginManifestUI, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var doc rawUI
	if err := decodeUI(trimmed, &doc, uiField); err != nil {
		return nil, err
	}
	if doc.API == nil {
		return nil, newUIError(ErrMissingField, "api", "", nil)
	}
	if *doc.API < 1 {
		return nil, newUIError(ErrInvalidField, "api", strconv.Itoa(*doc.API), nil)
	}
	ui := &syncwire.PluginManifestUI{API: *doc.API}

	var err error
	if ui.Entry, ui.Assets, err = parseUIFiles(rootReal, doc.Entry, doc.Assets); err != nil {
		return nil, err
	}
	if ui.Claims, ui.UnsupportedPlacements, err = parseUIClaims(doc.Claims, skills); err != nil {
		return nil, err
	}
	for i, action := range doc.Actions {
		// 接口版本更高的界面不会在这里运行，它声明的新动作只是读不懂，不是写错。
		if ui.APISupported() && !slices.Contains(uiActions, action) {
			return nil, newUIError(ErrInvalidField, fmt.Sprintf("actions[%d]", i), action, nil)
		}
	}
	ui.Actions = sortedUnique(doc.Actions)
	if !hasServer && slices.Contains(ui.Actions, syncwire.PluginUIActionCall) {
		return nil, newUIError(ErrInvalidCapability, "actions",
			syncwire.PluginUIActionCall+" requires the plugin to declare an MCP server", nil)
	}
	origins := make([]string, 0, len(doc.Domains))
	for i, domain := range doc.Domains {
		if err := validateDomain(domain, fmt.Sprintf("%s.domains[%d]", uiField, i)); err != nil {
			return nil, err
		}
		origins = append(origins, canonicalOrigin(domain))
	}
	ui.Domains = sortedUnique(origins)

	return ui, nil
}

// decodeUI 解出 ui 一节；类型写错时指出是其中哪个字段。
func decodeUI(raw []byte, out any, field string) error {
	err := json.Unmarshal(raw, out)
	if err == nil {
		return nil
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field != "" {
			field += "." + typeErr.Field
		}
		return newSpecError(ErrInvalidField, "plugin.json", field, "unexpected "+typeErr.Value, err)
	}
	return newSpecError(ErrInvalidField, "plugin.json", field, "", err)
}

func newUIError(sentinel error, field, detail string, cause error) error {
	return newSpecError(sentinel, "plugin.json", uiField+"."+field, detail, cause)
}

// parseUIFiles 核对入口与附带文件，得出各自的哈希与大小；附带文件按路径排序，使同一版本
// 每次得出的清单都逐字相同。
func parseUIFiles(rootReal, entryPath string, assetPaths []string) (syncwire.PluginUIFile, []syncwire.PluginUIFile, error) {
	fail := func(err error) (syncwire.PluginUIFile, []syncwire.PluginUIFile, error) {
		return syncwire.PluginUIFile{}, nil, err
	}
	entry, err := describeUIFile(rootReal, entryPath, "entry", MaxUIEntryBytes)
	if err != nil {
		return fail(err)
	}
	if ext := strings.ToLower(filepath.Ext(entry.Path)); ext != ".html" && ext != ".htm" {
		return fail(newUIError(ErrInvalidField, "entry", "entry must be an .html file: "+entryPath, nil))
	}

	seen := map[string]struct{}{entry.Path: {}}
	var assets []syncwire.PluginUIFile
	var total int64
	for i, path := range assetPaths {
		field := fmt.Sprintf("assets[%d]", i)
		asset, err := describeUIFile(rootReal, path, field, MaxUIAssetBytes)
		if err != nil {
			return fail(err)
		}
		if _, dup := seen[asset.Path]; dup {
			return fail(newUIError(ErrDuplicateKey, field, asset.Path, nil))
		}
		seen[asset.Path] = struct{}{}
		if total += asset.Size; total > MaxUIAssetsTotalBytes {
			return fail(newUIError(ErrTooLarge, "assets", fmt.Sprintf("assets exceed %d bytes in total", MaxUIAssetsTotalBytes), nil))
		}
		assets = append(assets, asset)
	}
	slices.SortFunc(assets, func(a, b syncwire.PluginUIFile) int { return strings.Compare(a.Path, b.Path) })
	return entry, assets, nil
}

func describeUIFile(rootReal, rel, field string, maxBytes int64) (syncwire.PluginUIFile, error) {
	if rel == "" {
		return syncwire.PluginUIFile{}, newUIError(ErrMissingField, field, "", nil)
	}
	if err := checkExistingFileWithin(rootReal, rel, "plugin.json", uiField+"."+field, maxBytes); err != nil {
		var specErr *SpecError
		if !errors.As(err, &specErr) {
			err = newUIError(ErrInvalidField, field, rel, err)
		}
		return syncwire.PluginUIFile{}, err
	}
	cleaned, err := validateRelativePath(rel, "plugin.json", uiField+"."+field)
	if err != nil {
		return syncwire.PluginUIFile{}, err
	}
	f, err := os.Open(filepath.Join(rootReal, cleaned)) //nolint:gosec // G304: 路径已经过目录边界与符号链接校验
	if err != nil {
		return syncwire.PluginUIFile{}, newUIError(ErrInvalidField, field, rel, err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	size, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return syncwire.PluginUIFile{}, newUIError(ErrInvalidField, field, rel, err)
	}
	if size > maxBytes {
		return syncwire.PluginUIFile{}, newUIError(ErrTooLarge, field, rel, nil)
	}
	return syncwire.PluginUIFile{
		Path:   filepath.ToSlash(cleaned),
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Size:   size,
	}, nil
}

// parseUIClaims 校验接管声明，并把每一项写着的技能记到 skills 上；不认识的位置只记下名称，它的其余
// 字段可能是当前版本读不懂的，读得懂的技能照记，这样教那种内容的技能不会提供给 agent。
func parseUIClaims(raws []json.RawMessage, skills []SkillRef) (claims []syncwire.PluginUIClaim, unsupported []string, err error) {
	if len(raws) == 0 {
		return nil, nil, newUIError(ErrMissingField, "claims", "", nil)
	}
	for i, raw := range raws {
		field := fmt.Sprintf("claims[%d]", i)
		var head struct {
			Placement string `json:"placement"`
		}
		if err := decodeUI(raw, &head, uiField+"."+field); err != nil {
			return nil, nil, err
		}
		switch head.Placement {
		case "":
			return nil, nil, newUIError(ErrMissingField, field+".placement", "", nil)
		case syncwire.PluginUIPlacementTag, syncwire.PluginUIPlacementFence:
		default:
			unsupported = append(unsupported, head.Placement)
			var later rawClaimSkills
			if json.Unmarshal(raw, &later) == nil {
				_ = requireClaim(skills, syncwire.PluginUIClaim{Placement: head.Placement}, later.RequiredBySkills, field)
			}
			continue
		}

		var claim syncwire.PluginUIClaim
		if err := decodeUI(raw, &claim, uiField+"."+field); err != nil {
			return nil, nil, err
		}
		declared := claim.Name
		if declared == "" {
			return nil, nil, newUIError(ErrMissingField, field+".name", "", nil)
		}
		if claim.Placement == syncwire.PluginUIPlacementTag {
			if !uiTagNamePattern.MatchString(declared) {
				return nil, nil, newUIError(ErrInvalidField, field+".name", declared, nil)
			}
			if slices.Contains(htmlElements, declared) {
				return nil, nil, newUIError(ErrInvalidField, field+".name", declared+" is a standard HTML element", nil)
			}
		} else {
			if !uiFenceNamePattern.MatchString(declared) {
				return nil, nil, newUIError(ErrInvalidField, field+".name", declared, nil)
			}
			claim.Name = strings.ToLower(declared)
		}
		if slices.Contains(claims, claim) {
			return nil, nil, newUIError(ErrDuplicateKey, field+".name", declared, nil)
		}
		var taught rawClaimSkills
		if err := decodeUI(raw, &taught, uiField+"."+field); err != nil {
			return nil, nil, err
		}
		if err := requireClaim(skills, claim, taught.RequiredBySkills, field); err != nil {
			return nil, nil, err
		}
		claims = append(claims, claim)
	}
	slices.SortFunc(claims, func(a, b syncwire.PluginUIClaim) int {
		return strings.Compare(claimLabel(a), claimLabel(b))
	})
	return claims, sortedUnique(unsupported), nil
}

type rawClaimSkills struct {
	RequiredBySkills []string `json:"requiredBySkills"`
}

// requireClaim 记下 names 这几个技能教的是 claim；有不存在的技能时报错，其余照记。
func requireClaim(skills []SkillRef, claim syncwire.PluginUIClaim, names []string, field string) (err error) {
	for i, name := range names {
		idx := slices.IndexFunc(skills, func(sk SkillRef) bool { return sk.Name == name })
		if idx < 0 {
			err = cmp.Or(err, newUIError(ErrInvalidField, fmt.Sprintf("%s.requiredBySkills[%d]", field, i), "no such skill: "+name, nil))
			continue
		}
		skills[idx].RequiresClaims = append(skills[idx].RequiresClaims, claim)
	}
	return err
}

// claimLabel 是一项接管在差异里的写法：「位置:名称」。
func claimLabel(c syncwire.PluginUIClaim) string {
	return c.Placement + ":" + c.Name
}

// canonicalOrigin 把校验过的域名写成隔离框内容策略要的裸 origin：小写、省略默认端口。
func canonicalOrigin(domain string) string {
	host, port, _ := strings.Cut(strings.TrimPrefix(domain, "https://"), ":")
	origin := "https://" + strings.ToLower(host)
	if n, err := strconv.Atoi(port); err == nil && n != 443 {
		origin += ":" + strconv.Itoa(n)
	}
	return origin
}

// ReadUIFile 从插件目录读出清单登记过的一个界面文件；内容与登记的哈希或大小不符时返回
// ErrContentMismatch。
func ReadUIFile(dir string, file syncwire.PluginUIFile) ([]byte, error) {
	rootReal, err := resolveRootDir(dir)
	if err != nil {
		return nil, err
	}
	cleaned, err := validateRelativePath(file.Path, dir, "path")
	if err != nil {
		return nil, err
	}
	full := filepath.Join(rootReal, cleaned)
	if err := checkSymlinkWithin(rootReal, full, dir, "path"); err != nil {
		return nil, err
	}
	f, err := os.Open(full) //nolint:gosec // G304: 路径已经过目录边界与符号链接校验
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, file.Size+1))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != file.Size || hex.EncodeToString(sum[:]) != file.SHA256 {
		return nil, newSpecError(ErrContentMismatch, file.Path, "", "", nil)
	}
	return data, nil
}
