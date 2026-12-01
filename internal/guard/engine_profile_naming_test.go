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
