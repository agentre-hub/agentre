package guard

// 本守卫钉住引擎配置的实体与仓储只用 engine_profile 包名（spec 2026-11-30「内部整理」、
// 决策 13）。运行时适配层仍叫 backend，所以只约束这两个包自己的名字，以及它们导出的
// 类型：不留下旧包名，也不靠 import 别名或类型别名把旧名字带回来。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	legacyEngineProfileEntityPath = "github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	legacyEngineProfileRepoPath   = "github.com/agentre-hub/agentre/internal/repository/agent_backend_repo"
	legacyEngineProfileMockPath   = "github.com/agentre-hub/agentre/internal/repository/agent_backend_repo/mock_agent_backend_repo"

	engineProfileEntityPath = "github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	engineProfileRepoPath   = "github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	engineProfileMockPath   = "github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"

	legacyEngineProfileEntityDir = "internal/model/entity/agent_backend_entity"
	legacyEngineProfileRepoDir   = "internal/repository/agent_backend_repo"
	legacyEngineProfileMockDir   = "internal/repository/agent_backend_repo/mock_agent_backend_repo"

	engineProfileEntityDir = "internal/model/entity/engine_profile_entity"
	engineProfileRepoDir   = "internal/repository/engine_profile_repo"
	engineProfileMockDir   = "internal/repository/engine_profile_repo/mock_engine_profile_repo"
)

var engineProfileNamingPackages = []struct {
	id       string
	paths    []string
	dirs     []string
	pkgNames []string
}{
	{
		id:       "entity",
		paths:    []string{legacyEngineProfileEntityPath, engineProfileEntityPath},
		dirs:     []string{legacyEngineProfileEntityDir, engineProfileEntityDir},
		pkgNames: []string{"agent_backend_entity", "engine_profile_entity"},
	},
	{
		id:       "repo",
		paths:    []string{legacyEngineProfileRepoPath, engineProfileRepoPath},
		dirs:     []string{legacyEngineProfileRepoDir, engineProfileRepoDir},
		pkgNames: []string{"agent_backend_repo", "engine_profile_repo"},
	},
	{
		id:       "mock",
		paths:    []string{legacyEngineProfileMockPath, engineProfileMockPath},
		dirs:     []string{legacyEngineProfileMockDir, engineProfileMockDir},
		pkgNames: []string{"mock_agent_backend_repo", "mock_engine_profile_repo"},
	},
}

var legacyEngineProfileNames = []string{"agent_backend_entity", "agent_backend_repo", "mock_agent_backend_repo"}

type engineProfileNamingScan struct {
	files        int
	sawNewEntity bool
	sawNewRepo   bool
	violations   []string
}

type engineProfileParsedFile struct {
	rel     string
	file    *ast.File
	imports map[string]string
	dots    map[string]bool
	pkgID   string
}

func scanEngineProfileNaming(t *testing.T) *engineProfileNamingScan {
	t.Helper()

	root := repositoryRoot(t)
	fset := token.NewFileSet()
	out := &engineProfileNamingScan{}

	// 先看每个文件属于哪个包、导入了谁。类型别名的目标要等全部类型名收齐后再判断。
	var parsed []*engineProfileParsedFile
	declaredTypes := map[string]map[string]bool{}
	for _, pkg := range engineProfileNamingPackages {
		declaredTypes[pkg.id] = map[string]bool{}
	}

	err := walkRepositoryGoFiles(root, func(rel string, content []byte) error {
		if strings.HasPrefix(rel, "frontend/wailsjs/") {
			return nil
		}
		file, err := parser.ParseFile(fset, rel, content, 0)
		if err != nil {
			return err
		}
		out.files++
		dir := path.Dir(rel)
		for _, legacyName := range legacyEngineProfileNames {
			if legacyNameInPath(dir, legacyName) {
				out.violations = append(out.violations, rel+": 目录仍含 "+legacyName)
			}
			if file.Name.Name == legacyName {
				out.violations = append(out.violations, rel+": package 子句仍叫 "+legacyName)
			}
		}
		for _, pkg := range engineProfileNamingPackages {
			if hasString(pkg.dirs, dir) {
				for _, decl := range file.Decls {
					gen, ok := decl.(*ast.GenDecl)
					if !ok || gen.Tok != token.TYPE {
						continue
					}
					for _, spec := range gen.Specs {
						if ts, ok := spec.(*ast.TypeSpec); ok {
							declaredTypes[pkg.id][ts.Name.Name] = true
						}
					}
				}
			}
		}

		context := &engineProfileParsedFile{
			rel:     rel,
			file:    file,
			imports: map[string]string{},
			dots:    map[string]bool{},
		}
		for _, pkg := range engineProfileNamingPackages {
			if hasString(pkg.dirs, dir) {
				context.pkgID = pkg.id
			}
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			for _, legacyName := range legacyEngineProfileNames {
				if legacyNameInPath(importPath, legacyName) {
					out.violations = append(out.violations, rel+": import 仍含 "+legacyName)
				}
			}
			for _, pkg := range engineProfileNamingPackages {
				if !hasString(pkg.paths, importPath) {
					continue
				}
				wantName := path.Base(importPath)
				if spec.Name != nil {
					switch spec.Name.Name {
					case ".":
						context.dots[importPath] = true
						out.violations = append(out.violations, rel+": "+wantName+" 被点导入")
					case "_":
						out.violations = append(out.violations, rel+": 空白导入 "+importPath)
					default:
						context.imports[spec.Name.Name] = importPath
						if spec.Name.Name != wantName {
							out.violations = append(out.violations, rel+": "+wantName+" 被导入为 "+spec.Name.Name)
						}
					}
				} else {
					context.imports[wantName] = importPath
				}
				if pkg.id == "entity" && importPath == engineProfileEntityPath {
					out.sawNewEntity = true
				}
				if pkg.id == "repo" && importPath == engineProfileRepoPath {
					out.sawNewRepo = true
				}
			}
		}
		parsed = append(parsed, context)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.files == 0 {
		t.Fatalf("walked %s but parsed no Go sources; the guard would pass vacuously", root)
	}

	for _, context := range parsed {
		ast.Inspect(context.file, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if context.pkgID == "entity" {
				if ts.Name.Name == "AgentBackend" {
					out.violations = append(out.violations, context.rel+": 实体包仍声明类型 AgentBackend")
				}
				if ts.Assign.IsValid() && (ts.Name.Name == "Backend" || ts.Name.Name == "EngineProfile") {
					out.violations = append(out.violations, context.rel+": 实体包用类型别名声明 "+ts.Name.Name)
				}
			}
			if ts.Assign.IsValid() {
				if pkgID, typeName, ok := engineProfileAliasTarget(context, ts.Type, declaredTypes); ok {
					out.violations = append(out.violations, context.rel+": 类型别名 "+ts.Name.Name+" 指向 "+pkgID+"."+typeName)
				}
			}
			return true
		})
	}

	if !out.sawNewEntity {
		out.violations = append(out.violations, "没有任何文件 import "+engineProfileEntityPath+"；守卫没有看到新包")
	}
	if !out.sawNewRepo {
		out.violations = append(out.violations, "没有任何文件 import "+engineProfileRepoPath+"；守卫没有看到新包")
	}
	sort.Strings(out.violations)
	return out
}

func engineProfileAliasTarget(context *engineProfileParsedFile, expr ast.Expr, declaredTypes map[string]map[string]bool) (string, string, bool) {
	var foundPkg, foundType string
	ast.Inspect(expr, func(n ast.Node) bool {
		if foundPkg != "" {
			return false
		}
		switch x := n.(type) {
		case *ast.SelectorExpr:
			qualifier, ok := x.X.(*ast.Ident)
			if !ok {
				return true
			}
			importPath := context.imports[qualifier.Name]
			for _, pkg := range engineProfileNamingPackages {
				if hasString(pkg.paths, importPath) && declaredTypes[pkg.id][x.Sel.Name] {
					foundPkg, foundType = pkg.id, x.Sel.Name
					return false
				}
			}
		case *ast.Ident:
			if context.pkgID != "" && declaredTypes[context.pkgID][x.Name] {
				foundPkg, foundType = context.pkgID, x.Name
				return false
			}
			for _, pkg := range engineProfileNamingPackages {
				for _, importPath := range pkg.paths {
					if context.dots[importPath] && declaredTypes[pkg.id][x.Name] {
						foundPkg, foundType = pkg.id, x.Name
						return false
					}
				}
			}
		}
		return true
	})
	return foundPkg, foundType, foundPkg != ""
}

func hasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func legacyNameInPath(value, legacy string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == legacy {
			return true
		}
	}
	return false
}

func TestEngineProfileEntityAndRepoUseOnlyEngineProfilePackageNames(t *testing.T) {
	t.Parallel()

	scan := scanEngineProfileNaming(t)
	for _, violation := range scan.violations {
		t.Error(violation)
	}
}

// 服务包、Wails 绑定、请求/响应类型与错误码也只用引擎配置的名字：一份引擎配置在
// 某台设备上干什么（测试、CLI 路径、CLI 模型、凭据）叫 EngineDevice，运行时类型与
// 一轮运行的后端仍叫 backend。
const (
	legacyEngineProfileSvcPath = "github.com/agentre-hub/agentre/internal/service/agent_backend_svc"
	legacyEngineProfileSvcDir  = "internal/service/agent_backend_svc"

	engineProfileSvcPath = "github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	engineProfileSvcDir  = "internal/service/engine_profile_svc"

	// 本守卫自己写着旧名字，不能扫自己。
	engineProfileNamingGuardFile = "internal/guard/engine_profile_naming_test.go"
)

// legacyEngineProfileIdentifiers 是改名后不该再出现的类型、服务单例、绑定与方法名。
var legacyEngineProfileIdentifiers = []string{
	"AgentBackendSvc",
	"AgentBackend",
	"agentBackendSvc",
	"defaultAgentBackend",
	"TestBackendRequest",
	"TestBackendResponse",
	"CancelTestBackendRequest",
	"CancelTestBackendResponse",
	"BackendCredentialStatus",
	"BackendCredentialStatusRequest",
	"BackendCredentialStatusResponse",
	"BackendItem",
	"TestAgentBackend",
	"CancelTestAgentBackend",
	"ResolveAgentBackendCLIPath",
	"GetBackendCredentialStatus",
	"LoginHermesBackend",
	"LogoutHermesBackend",
	"ResolveAgentBackend",
	"resolveAgentBackend",
	"AgentBackendHasCapability",
}

// legacyEngineProfileCodes 是错误码的旧名字。
var legacyEngineProfileCodes = []string{
	"AgentBackendNotFound",
	"AgentBackendInUse",
	"AgentBackendRequired",
	"AgentBackendInvalidType",
	"AgentBackendTypeUnsupported",
	"AgentBackendLLMProviderRequired",
	"AgentBackendCLIPathNotAllowed",
	"AgentBackendLLMProviderNotFound",
	"AgentBackendLLMProviderInactive",
	"AgentBackendProviderTypeMismatch",
	"AgentBackendUnknownAlias",
	"AgentBackendAliasProviderInvalid",
	"AgentBackendInvalidSandbox",
	"AgentBackendInvalidApproval",
	"AgentBackendInvalidEnvJSON",
	"AgentBackendReservedEnvKey",
	"AgentBackendGatewayUnavailable",
	"AgentBackendInvalidReasoningEffort",
	"AgentBackendInvalidDevice",
	"AgentBackendProviderModelRequired",
}

// legacyEngineProfileLogFields 是旧日志字段名：引擎配置的 id / 思考力度 / 引用计数，以及
// 运行时类型（统一叫 backendType）。
var legacyEngineProfileLogFields = []string{"agentBackend", "backend", "backendId", "backendReasoningEffort", "refBackends"}

type engineProfileSvcNamingScan struct {
	files      int
	sawNewSvc  bool
	violations []string
}

func scanEngineProfileSvcNaming(t *testing.T) *engineProfileSvcNamingScan {
	t.Helper()

	root := repositoryRoot(t)
	fset := token.NewFileSet()
	out := &engineProfileSvcNamingScan{}

	err := walkRepositoryGoFiles(root, func(rel string, content []byte) error {
		if rel == engineProfileNamingGuardFile {
			return nil
		}
		if strings.HasPrefix(rel, "frontend/wailsjs/") {
			return nil
		}
		file, err := parser.ParseFile(fset, rel, content, parser.ParseComments)
		if err != nil {
			return err
		}
		out.files++
		if path.Dir(rel) == legacyEngineProfileSvcDir || legacyNameInPath(path.Dir(rel), "agent_backend_svc") {
			out.violations = append(out.violations, rel+": 目录仍是 "+legacyEngineProfileSvcDir)
		}
		if file.Name.Name == path.Base(legacyEngineProfileSvcDir) {
			out.violations = append(out.violations, rel+": package 子句仍是 "+path.Base(legacyEngineProfileSvcDir))
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if importPath == legacyEngineProfileSvcPath || strings.HasSuffix(importPath, "/service/agent_backend_svc") {
				out.violations = append(out.violations, rel+": import 仍是 "+importPath)
			}
			if importPath == engineProfileSvcPath && spec.Name == nil {
				out.sawNewSvc = true
			}
			if importPath == engineProfileSvcPath && spec.Name != nil && spec.Name.Name != path.Base(importPath) {
				out.violations = append(out.violations, rel+": "+engineProfileSvcPath+" 被导入为 "+spec.Name.Name)
			}
		}
		if path.Dir(rel) == engineProfileSvcDir {
			out.sawNewSvc = true
		}
		// proto 生成包自己声明的 Backend* 名字属于协议，不改。
		if strings.HasPrefix(rel, "pkg/wire/agentrewire/") || strings.HasPrefix(rel, "pkg/wire/wirecall/") {
			return nil
		}

		// proto 里的 Backend* 名字属于协议，不改：只跳过这两个生成包的限定成员。
		skipIdents := map[*ast.Ident]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := x.X.(*ast.Ident); ok && (pkg.Name == "agentrewire" || pkg.Name == "wirecall") {
					skipIdents[x.Sel] = true
				}
			case *ast.Ident:
				if skipIdents[x] {
					return true
				}
				if hasString(legacyEngineProfileIdentifiers, x.Name) || hasString(legacyEngineProfileCodes, x.Name) {
					out.violations = append(out.violations, rel+": 仍用旧名字 "+x.Name)
				}
			case *ast.CallExpr:
				if name, ok := zapFieldName(x); ok && hasString(legacyEngineProfileLogFields, name) {
					out.violations = append(out.violations, rel+": 日志字段仍叫 "+name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.files == 0 {
		t.Fatalf("walked %s but parsed no Go sources; the guard would pass vacuously", root)
	}
	if !out.sawNewSvc {
		out.violations = append(out.violations, "没有任何文件 import "+engineProfileSvcPath+"；守卫没有看到新包")
	}
	sort.Strings(out.violations)
	return out
}

// zapFieldName 认出 zap.Xxx("字段名", ...) 的字段名，避免把普通 JSON 参数当成日志字段。
func zapFieldName(call *ast.CallExpr) (string, bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	if pkg, ok := selector.X.(*ast.Ident); !ok || pkg.Name != "zap" {
		return "", false
	}
	if len(call.Args) == 0 {
		return "", false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	name, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return name, true
}

func TestEngineProfileServiceBindingsAndCodesUseOnlyEngineProfileNames(t *testing.T) {
	t.Parallel()

	scan := scanEngineProfileSvcNaming(t)
	for _, violation := range scan.violations {
		t.Error(violation)
	}
}

// pkg/syncwire 的引擎配置契约只有一个名字：EngineProfileConfig。旧名 AgentBackendConfig
// 不许以任何形式留下，包括测试函数名与辅助变量名——名字本身就是对这份契约的理解。
// 桌面包、pkg/wire 与 pkg/syncwire 是三个独立的 Go module，三者都要读到。
const (
	legacyEngineProfileConfigName = "AgentBackendConfig"
	newEngineProfileConfigName    = "EngineProfileConfig"
)

type engineProfileConfigNamingScan struct {
	files      int
	sawNew     bool
	modules    map[string]bool
	violations []string
}

func scanEngineProfileConfigNaming(t *testing.T) *engineProfileConfigNamingScan {
	t.Helper()

	root := repositoryRoot(t)
	fset := token.NewFileSet()
	out := &engineProfileConfigNamingScan{modules: map[string]bool{}}

	err := walkRepositoryGoFiles(root, func(rel string, content []byte) error {
		if rel == engineProfileNamingGuardFile {
			return nil
		}
		file, err := parser.ParseFile(fset, rel, content, 0)
		if err != nil {
			return err
		}
		out.files++
		switch {
		case strings.HasPrefix(rel, "pkg/syncwire/"):
			out.modules["pkg/syncwire"] = true
		case strings.HasPrefix(rel, "pkg/wire/"):
			out.modules["pkg/wire"] = true
		default:
			out.modules["."] = true
		}
		ast.Inspect(file, func(n ast.Node) bool {
			ident, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			if strings.Contains(ident.Name, legacyEngineProfileConfigName) {
				out.violations = append(out.violations, rel+": 仍用旧名字 "+ident.Name)
			}
			if ident.Name == newEngineProfileConfigName {
				out.sawNew = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.files == 0 {
		t.Fatalf("walked %s but parsed no Go sources; the guard would pass vacuously", root)
	}
	for _, module := range []string{".", "pkg/wire", "pkg/syncwire"} {
		if !out.modules[module] {
			out.violations = append(out.violations, "没有读到 Go module "+module+" 的源码；守卫没有覆盖全部 module")
		}
	}
	if !out.sawNew {
		out.violations = append(out.violations, "没有任何 Go 文件声明或使用 "+newEngineProfileConfigName+"；守卫没有看到新名字")
	}
	sort.Strings(out.violations)
	return out
}

func TestEngineProfileConfigUsesOnlyTheEngineProfileNameInEveryGoModule(t *testing.T) {
	t.Parallel()

	scan := scanEngineProfileConfigNaming(t)
	for _, violation := range scan.violations {
		t.Error(violation)
	}
}
