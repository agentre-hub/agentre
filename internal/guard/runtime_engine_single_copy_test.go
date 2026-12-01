package guard

// 本守卫钉住「运行时只收一份引擎配置 + 设备 + CLI 路径」（spec 2026-11-30「内部整理」、
// 决策 13）：引擎配置的设置只有一份（EngineProfile 的列），执行视图 Backend 只是
// 把它按值嵌进来，再加上「在哪台设备上」和「那台设备上的 CLI 在哪」。从前那份
// EngineProfile.AsBackend 是一个字段一个字段抄过去，抄漏一格不会有人报错 —— 运行时就
// 按默认值跑，而默认值在 codex 上意味着更宽的权限。所以：
//
//  1. 没有 AsBackend 这样的转换（名字也算契约：它就是那次逐字段复制）。
//  2. Backend 的字段恰好是三格：按值嵌入的 EngineProfile、DeviceFingerprint、
//     CLIPath；三格都不带 gorm tag（视图不是表的一行，表是 EngineProfile）。
//  3. 没有任何函数在两份视图之间逐字段搬设置。
//
// 第 3 条的精确规则（只读 AST，不做全仓类型检查）：
//
//   - 只认本仓 entity 包里那两个类型：不带包名的 `EngineProfile` / `Backend` 只在
//     entity 包内算数，带包名的必须解析到 engine_profile_entity 这个 import path。
//     protobuf 与 pkg/syncwire 里同名的 EngineProfile 是另一回事（线上载荷），它们与
//     实体之间的显式字段转换是允许的。
//   - 两个「根标识符」的类型由本函数签名（接收者 / 参数 / 命名返回值）、复合字面量的
//     类型、以及同一条函数里 `x := &T{...}` / `x := *p` / `x := &p.EngineProfile` 这几条
//     能静态看出形状的赋值推出；推不出的类型一律不算（保守，不误报）。
//   - 只数 EngineProfile 自己声明的设置字段，同名搬一次算一处：形如 `a.F = b.F` 的
//     赋值对，或 `Type: p.Type` 这种复合字面量元素。
//   - 一个函数里两侧分别是 EngineProfile 与 Backend 的搬动达到 2 处即判红。
//     合法的一次性投影（同步载荷 / 导入导出 / 测试草稿）两侧至少有一边不是这两个类型，
//     因此不会被算进来。
//
// 只看生产文件：测试里为了造夹具写 `Backend{...}` 不是第二份定义。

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
	entityImportPath = "github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	entitySourceDir  = "internal/model/entity/engine_profile_entity"
)

type boundaryFile struct {
	rel         string
	ast         *ast.File
	entity      bool              // 本文件属于 entity 包
	imports     map[string]string // 本地包名 → import path
	dotImported map[string]bool   // 以 . 导入的 import path
}

type engineProfileBoundary struct {
	files []*boundaryFile

	backendDecls []*ast.StructType
	backendAt    []string
	profileDecls []*ast.StructType
	profileAt    []string

	// profileSettings 是 EngineProfile 自己声明的字段名（不含内嵌 SyncMeta）。
	profileSettings map[string]struct{}
	// profileColumnTags 记录带 gorm 标签的字段数，用来证明设置仍落在这张表上。
	profileColumnTags int
	profileHasTable   bool
	backendHasTable   bool

	asBackend    []string
	crossCopies  []string
	scannedFuncs int
}

func scanEngineProfileBoundary(t *testing.T) *engineProfileBoundary {
	t.Helper()

	root := repositoryRoot(t)
	fset := token.NewFileSet()
	out := &engineProfileBoundary{profileSettings: map[string]struct{}{}}
	err := walkRepositoryGoFiles(root, func(rel string, content []byte) error {
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, rel, content, 0)
		if err != nil {
			return err
		}
		context := &boundaryFile{rel: rel, ast: file, imports: map[string]string{}, dotImported: map[string]bool{}}
		context.entity = path.Dir(rel) == entitySourceDir
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			if spec.Name != nil {
				if spec.Name.Name == "." {
					context.dotImported[importPath] = true
					continue
				}
				context.imports[spec.Name.Name] = importPath
				continue
			}
			context.imports[path.Base(importPath)] = importPath
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.TypeSpec:
				st, ok := node.Type.(*ast.StructType)
				if !ok {
					return true
				}
				switch node.Name.Name {
				case "Backend":
					if !context.entity {
						return true
					}
					out.backendDecls = append(out.backendDecls, st)
					out.backendAt = append(out.backendAt, rel)
				case "EngineProfile":
					if !context.entity {
						return true
					}
					out.profileDecls = append(out.profileDecls, st)
					out.profileAt = append(out.profileAt, rel)
				}
			case *ast.FuncDecl:
				switch node.Name.Name {
				case "AsBackend":
					out.asBackend = append(out.asBackend, rel+":"+strconv.Itoa(fset.Position(node.Pos()).Line))
				case "TableName":
					switch receiverName(node) {
					case "EngineProfile":
						out.profileHasTable = true
					case "Backend":
						if context.entity {
							out.backendHasTable = true
						}
					}
				}
			}
			return true
		})
		out.files = append(out.files, context)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.files) == 0 {
		t.Fatalf("walked %s but parsed no production Go sources; the guard would pass vacuously", root)
	}

	for _, decl := range out.profileDecls {
		for _, field := range decl.Fields.List {
			if len(field.Names) == 0 {
				continue // 内嵌的 SyncMeta
			}
			for _, name := range field.Names {
				out.profileSettings[name.Name] = struct{}{}
			}
			if field.Tag != nil && strings.Contains(field.Tag.Value, "gorm:") {
				out.profileColumnTags++
			}
		}
	}

	// 第三条约依赖设置清单，等类型声明都收齐再遍历函数。
	for _, file := range out.files {
		for _, decl := range file.ast.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			out.scannedFuncs++
			if copies, total := crossTypeSettingCopies(file, fn, out.profileSettings); total >= 2 {
				line := fset.Position(fn.Pos()).Line
				out.crossCopies = append(out.crossCopies, file.rel+":"+strconv.Itoa(line)+": "+functionName(fn)+" 逐字段搬了 "+strconv.Itoa(total)+" 处设置（"+strings.Join(copies, "、")+"）")
			}
		}
	}
	sort.Strings(out.crossCopies)
	return out
}

// TestBackendHasExactlyOneEngineProfileAndItsDevice 钉住视图的形状：设置按值嵌入，
// 外面只剩设备与 CLI 路径；视图没有 gorm tag、没有 TableName。
func TestBackendHasExactlyOneEngineProfileAndItsDevice(t *testing.T) {
	t.Parallel()

	boundary := scanEngineProfileBoundary(t)
	if len(boundary.backendDecls) != 1 {
		t.Fatalf("Backend 的声明有 %d 份（%s），必须恰好一份", len(boundary.backendDecls), strings.Join(boundary.backendAt, "、"))
	}
	if len(boundary.profileDecls) != 1 {
		t.Fatalf("entity 包里 EngineProfile 的声明有 %d 份（%s），必须恰好一份", len(boundary.profileDecls), strings.Join(boundary.profileAt, "、"))
	}

	fields := boundary.backendDecls[0].Fields.List
	want := []string{"(embedded EngineProfile)", "DeviceFingerprint", "CLIPath"}
	got := make([]string, 0, len(fields))
	for _, field := range fields {
		if field.Tag != nil {
			t.Errorf("Backend 不是表的一行，字段却带 tag：%s", field.Tag.Value)
		}
		if len(field.Names) == 0 {
			got = append(got, "(embedded "+typeName(field.Type)+")")
			continue
		}
		got = append(got, field.Names[0].Name)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Backend 的字段是 %v，应当是 %v（设置只留一份，按值嵌入）", got, want)
	}
	if first := fields[0]; len(first.Names) != 0 {
		t.Fatalf("第一格必须是不带名字的嵌入 EngineProfile，实际是 %v", typeName(first.Type))
	} else if typeName(first.Type) != "EngineProfile" {
		t.Fatalf("第一格嵌入的是 %s，应当是 EngineProfile", typeName(first.Type))
	}
	if boundary.backendHasTable {
		t.Error("Backend 上有 TableName：视图不是表的一行")
	}

	// 设置仍落在这张表上：列在 EngineProfile 上、表名是 engine_profiles。
	if boundary.profileColumnTags < 10 {
		t.Errorf("EngineProfile 只有 %d 个 gorm 列标签，设置看起来被搬走了", boundary.profileColumnTags)
	}
	if !boundary.profileHasTable {
		t.Error("EngineProfile 上没有 TableName：引擎配置必须还是 engine_profiles 这张表")
	}
	for _, name := range []string{"ID", "Type", "Name", "LLMProviderKey", "LLMModelKey", "EnvJSON", "ReasoningEffort", "ConfigJSON", "Status", "IsAccountDefault"} {
		if _, ok := boundary.profileSettings[name]; !ok {
			t.Errorf("EngineProfile 上少了设置字段 %s", name)
		}
	}
}

// TestNoAsBackendConversion 钉住那次逐字段复制的入口不再存在。
func TestNoAsBackendConversion(t *testing.T) {
	t.Parallel()

	boundary := scanEngineProfileBoundary(t)
	for _, where := range boundary.asBackend {
		t.Errorf("%s: 还有 AsBackend；运行时直接收一份 EngineProfile（见 entity 包的类型说明）", where)
	}
}

// TestNoFunctionCopiesSettingsBetweenProfileAndView 钉住没有任何函数（重新）长出
// 逐字段复制；规则见文件头。
func TestNoFunctionCopiesSettingsBetweenProfileAndView(t *testing.T) {
	t.Parallel()

	boundary := scanEngineProfileBoundary(t)
	if boundary.scannedFuncs == 0 {
		t.Fatal("一个函数都没扫到；规则会静默全绿")
	}
	if len(boundary.profileSettings) == 0 {
		t.Fatal("没读到 EngineProfile 的设置字段；规则会静默全绿")
	}
	for _, violation := range boundary.crossCopies {
		t.Error(violation)
	}
}

// ── AST 细节 ────────────────────────────────────────────────────────────────

type valueTag int

const (
	tagNone valueTag = iota
	tagProfile
	tagBackend
)

// viewConstructors 说明哪些构造结果就是执行视图；两个类型的转换函数因此不再需要靠
// 「猜返回类型」才能被发现。新增一个 `func (*EngineProfile) ... *Backend` 会被
// 签名推出（见 signatureTags），不在这里也能抓到。
var viewConstructors = map[string]valueTag{
	"NewBackend":          tagBackend,
	"AsBackend":           tagBackend,
	"RunBackendFromProto": tagBackend,
}

func receiverName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	return typeName(fn.Recv.List[0].Type)
}

// typeName 取 *T / T / pkg.T 的 T。
func typeName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return typeName(x.X)
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.ParenExpr:
		return typeName(x.X)
	}
	return ""
}

// isEntityName 判断函数名一处的类型名是否指 entity 包里的那个类型。
func isEntityName(file *boundaryFile, name string, qualifier string) bool {
	switch name {
	case "EngineProfile", "Backend":
	default:
		return false
	}
	if qualifier == "" {
		return file.entity || file.dotImported[entityImportPath]
	}
	return file.imports[qualifier] == entityImportPath || file.dotImported[entityImportPath]
}

// typeTag 只认类型表达式本身就是那个类型（`T` / `pkg.T`）。
func typeTag(file *boundaryFile, expr ast.Expr) valueTag {
	switch x := expr.(type) {
	case *ast.Ident:
		if !isEntityName(file, x.Name, "") {
			return tagNone
		}
		if x.Name == "EngineProfile" {
			return tagProfile
		}
		return tagBackend
	case *ast.SelectorExpr:
		qualifier, ok := x.X.(*ast.Ident)
		if !ok || !isEntityName(file, x.Sel.Name, qualifier.Name) {
			return tagNone
		}
		if x.Sel.Name == "EngineProfile" {
			return tagProfile
		}
		return tagBackend
	}
	return tagNone
}

// mentionsType 用于签名里的书写形式：`*T`、`[]T`、`map[k]T` 都算提到了它。
func mentionsType(file *boundaryFile, expr ast.Expr) valueTag {
	var tag valueTag
	ast.Inspect(expr, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if t := typeTag(file, x); t != tagNone {
				tag = t
			}
		case *ast.SelectorExpr:
			if t := typeTag(file, x); t != tagNone {
				tag = t
			}
		}
		return true
	})
	return tag
}

func exprTag(file *boundaryFile, expr ast.Expr, locals map[string]valueTag) valueTag {
	switch x := expr.(type) {
	case *ast.Ident:
		return locals[x.Name]
	case *ast.StarExpr:
		return exprTag(file, x.X, locals)
	case *ast.ParenExpr:
		return exprTag(file, x.X, locals)
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return exprTag(file, x.X, locals)
		}
	case *ast.CompositeLit:
		return typeTag(file, x.Type)
	case *ast.SelectorExpr:
		// `&p.EngineProfile` 是那份配置本身（嵌入字段的提升只在 entity 包里出现）。
		if x.Sel.Name == "EngineProfile" {
			return tagProfile
		}
	case *ast.CallExpr:
		switch fn := x.Fun.(type) {
		case *ast.Ident:
			if fn.Name == "NewBackend" && !file.entity && !file.dotImported[entityImportPath] {
				return tagNone
			}
			return viewConstructors[fn.Name]
		case *ast.SelectorExpr:
			if fn.Sel.Name == "NewBackend" {
				qualifier, ok := fn.X.(*ast.Ident)
				if !ok || file.imports[qualifier.Name] != entityImportPath {
					return tagNone
				}
			}
			return viewConstructors[fn.Sel.Name]
		}
	case *ast.TypeAssertExpr:
		return typeTag(file, x.Type)
	}
	return tagNone
}

// signatureTags 记下接收者、参数与命名结果里静态可见的类型。
func signatureTags(file *boundaryFile, fn *ast.FuncDecl) map[string]valueTag {
	locals := map[string]valueTag{}
	record := func(fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, field := range fields.List {
			tag := mentionsType(file, field.Type)
			if tag == tagNone {
				continue
			}
			for _, name := range field.Names {
				locals[name.Name] = tag
			}
		}
	}
	record(fn.Recv)
	record(fn.Type.Params)
	record(fn.Type.Results)
	return locals
}

// localTags 在签名之外，把 `x := &T{...}`、`x := *p`、`x := NewBackend(p)` 这类一眼能看出
// 形状的赋值补进来；反复几轮以覆盖链式赋值。
func localTags(file *boundaryFile, fn *ast.FuncDecl, locals map[string]valueTag) {
	for pass := 0; pass < 4; pass++ {
		changed := false
		assign := func(name string, tag valueTag) {
			if tag == tagNone || locals[name] != tagNone {
				return
			}
			locals[name] = tag
			changed = true
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if len(x.Lhs) != len(x.Rhs) {
					return true
				}
				for i := range x.Lhs {
					id, ok := x.Lhs[i].(*ast.Ident)
					if !ok {
						continue
					}
					assign(id.Name, exprTag(file, x.Rhs[i], locals))
				}
			case *ast.RangeStmt:
				tag := exprTag(file, x.X, locals)
				if id, ok := x.Key.(*ast.Ident); ok {
					assign(id.Name, tag)
				}
				if id, ok := x.Value.(*ast.Ident); ok {
					assign(id.Name, tag)
				}
			case *ast.ValueSpec:
				if x.Type != nil {
					tag := mentionsType(file, x.Type)
					for _, name := range x.Names {
						assign(name.Name, tag)
					}
					return true
				}
				if len(x.Names) == len(x.Values) {
					for i := range x.Names {
						assign(x.Names[i].Name, exprTag(file, x.Values[i], locals))
					}
				}
			}
			return true
		})
		if !changed {
			return
		}
	}
}

// rootField 拆出 `ident.Field`；更深的链不算（它们的类型本守卫不解析）。
func rootField(expr ast.Expr) (root, field string, ok bool) {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	id, ok := selector.X.(*ast.Ident)
	if !ok {
		return "", "", false
	}
	return id.Name, selector.Sel.Name, true
}

// crossTypeSettingCopies 数出函数里 EngineProfile 与 Backend 之间的同名设置搬动。
func crossTypeSettingCopies(file *boundaryFile, fn *ast.FuncDecl, settings map[string]struct{}) ([]string, int) {
	locals := signatureTags(file, fn)
	localTags(file, fn, locals)

	isSetting := func(name string) bool {
		_, ok := settings[name]
		return ok
	}
	crosses := func(dest, src valueTag) bool {
		return dest != tagNone && src != tagNone && dest != src
	}

	var copies []string
	total := 0
	add := func(field string) {
		if len(copies) < 8 && !containsString(copies, field) {
			copies = append(copies, field)
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) != len(x.Rhs) {
				return true
			}
			for i := range x.Lhs {
				destRoot, destField, ok := rootField(x.Lhs[i])
				if !ok || !isSetting(destField) {
					continue
				}
				srcRoot, srcField, ok := rootField(x.Rhs[i])
				if !ok || srcField != destField || srcRoot == destRoot {
					continue
				}
				if crosses(locals[destRoot], locals[srcRoot]) {
					total++
					add(destField)
				}
			}
		case *ast.CompositeLit:
			dest := typeTag(file, x.Type)
			if dest == tagNone {
				return true
			}
			// `Backend{EngineProfile: EngineProfile{Type: p.Type, ...}}`：内层的设置
			// 落点其实是后端视图，嵌入写法因此不能绕过这条规则。
			if dest == tagBackend {
				for _, element := range x.Elts {
					kv, ok := element.(*ast.KeyValueExpr)
					if !ok || keyName(kv.Key) != "EngineProfile" {
						continue
					}
					inner, ok := kv.Value.(*ast.CompositeLit)
					if !ok {
						continue
					}
					total += countSettingCopies(inner, tagBackend, settings, locals, add)
				}
			}
			total += countSettingCopies(x, dest, settings, locals, add)
		}
		return true
	})
	if total < 2 {
		return nil, total
	}
	return append(copies, "…"), total
}

// countSettingCopies 数一个字面量里从另一份视图搬来的设置。
func countSettingCopies(lit *ast.CompositeLit, dest valueTag, settings map[string]struct{}, locals map[string]valueTag, add func(string)) int {
	total := 0
	for _, element := range lit.Elts {
		kv, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		if _, ok := settings[key.Name]; !ok {
			continue
		}
		srcRoot, srcField, ok := rootField(kv.Value)
		if !ok || srcField != key.Name || srcRoot == "" {
			continue
		}
		src := locals[srcRoot]
		if src == tagNone || src == dest {
			continue
		}
		total++
		add(key.Name)
	}
	return total
}

func keyName(expr ast.Expr) string {
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func functionName(fn *ast.FuncDecl) string {
	if receiver := receiverName(fn); receiver != "" {
		return receiver + "." + fn.Name.Name
	}
	return fn.Name.Name
}
