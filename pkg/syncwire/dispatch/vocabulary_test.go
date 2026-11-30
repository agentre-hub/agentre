package dispatch_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// 派发原因码与登录状态只在 Go 里定义一次,TypeScript 那份由这里生成:
//
//   - TestDispatchVocabularyTSIsFresh 总是运行:从 Go 源码读出常量(没有手抄的清单),与已提交
//     的产物逐字节比对,TS 少一个、多一个都会失败;
//   - TestWriteDispatchVocabularyTS 重新生成,设了 DISPATCH_TS_WRITE=1 才写盘。
//
// agentre-ui 再用类型检查与它自己的测试保证每个值都有文案。
const (
	vocabularyTS       = "../../../frontend/packages/agentre-ui/src/engine/dispatch-vocabulary.gen.ts"
	vocabularyRegenCmd = "(cd pkg/syncwire && DISPATCH_TS_WRITE=1 go test ./dispatch -run TestWriteDispatchVocabularyTS)"
)

func TestDispatchVocabularyTSIsFresh(t *testing.T) {
	committed, err := os.ReadFile(filepath.FromSlash(vocabularyTS))
	require.NoError(t, err)
	assert.Equal(t, renderVocabularyTS(t), string(committed), "regenerate with: %s", vocabularyRegenCmd)
}

func TestReasonCodes_ListsEveryCode(t *testing.T) {
	got := make([]string, 0, len(dispatch.ReasonCodes()))
	for _, code := range dispatch.ReasonCodes() {
		got = append(got, string(code))
	}
	assert.ElementsMatch(t, reasonCodeConstants(t), got)
}

func TestWriteDispatchVocabularyTS(t *testing.T) {
	if os.Getenv("DISPATCH_TS_WRITE") != "1" {
		t.Skip("set DISPATCH_TS_WRITE=1 to write " + vocabularyTS)
	}
	require.NoError(t, os.WriteFile(filepath.FromSlash(vocabularyTS), []byte(renderVocabularyTS(t)), 0o600))
}

func renderVocabularyTS(t *testing.T) string {
	t.Helper()
	methods := stringConstants(t, "..", func(name, _ string) bool { return strings.HasPrefix(name, "NativeLoginMethod") })
	states := stringConstants(t, "..", func(name, _ string) bool {
		return strings.HasPrefix(name, "NativeLogin") && !strings.HasPrefix(name, "NativeLoginMethod")
	})

	var b strings.Builder
	b.WriteString(`/**
 * 派发原因码与原生登录状态的全部取值。
 *
 * 本文件由 Go 测试生成,**不要手改**。真理源:
 *
 *   pkg/syncwire/dispatch/dispatch.go 的 ReasonCode 常量
 *   pkg/syncwire/devicefacts.go 的 NativeLogin* 与 NativeLoginMethod* 常量
 *
 * 重新生成:
 *
 *   ` + vocabularyRegenCmd + `
 */
`)
	writeUnion(&b, "DISPATCH_REASON_CODES", "DispatchReasonCode", reasonCodeConstants(t))
	writeUnion(&b, "NATIVE_LOGIN_STATES", "NativeLoginState", states)
	writeUnion(&b, "NATIVE_LOGIN_METHODS", "NativeLoginMethod", methods)
	return b.String()
}

func reasonCodeConstants(t *testing.T) []string {
	t.Helper()
	return stringConstants(t, ".", func(name, typ string) bool {
		return (typ == "ReasonCode" || strings.HasPrefix(name, "Reason")) && name != "ReasonNone"
	})
}

// writeUnion 写出一张词表和它的联合类型,格式就是 Prettier(printWidth 80)的输出。
func writeUnion(b *strings.Builder, list, union string, values []string) {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, strconv.Quote(v))
	}
	line := "export const " + list + " = [" + strings.Join(quoted, ", ") + "] as const;"
	if len(line) > 80 {
		line = "export const " + list + " = [\n  " + strings.Join(quoted, ",\n  ") + ",\n] as const;"
	}
	b.WriteString("\n" + line + "\n\nexport type " + union + " = (typeof " + list + ")[number];\n")
}

// stringConstants 列出一个包(不含测试文件)里符合条件的字符串常量的值,按文件名与声明顺序;
// typ 是常量写明的类型,没写为空。一个都没有即报错:那说明守卫找错了地方。
func stringConstants(t *testing.T, dir string, keep func(name, typ string) bool) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	var out []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			typ := ""
			if id, ok := vs.Type.(*ast.Ident); ok {
				typ = id.Name
			}
			for i, name := range vs.Names {
				if !keep(name.Name, typ) {
					continue
				}
				require.Greater(t, len(vs.Values), i, "%s must have its own value", name.Name)
				lit, ok := vs.Values[i].(*ast.BasicLit)
				require.True(t, ok && lit.Kind == token.STRING, "%s must be a string literal", name.Name)
				value, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				out = append(out, value)
			}
			return false
		})
	}
	require.NotEmpty(t, out, dir)
	return out
}
