package usagetest_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/acp"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/builtin"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/codex"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/openclaw"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
)

// 每个注册的 runtime 的每条线,要么已经接入,要么明确声明不上报;还没接入的一律失败。
func TestEveryRegisteredRuntimeDeclaresUsageReporting(t *testing.T) {
	runtimes := agentruntime.RegisteredRuntimes()
	for _, bt := range []engine_profile_entity.BackendType{
		engine_profile_entity.TypeBuiltin, engine_profile_entity.TypeClaudeCode,
		engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent,
		engine_profile_entity.TypeOpenClaw, engine_profile_entity.TypeHermes,
		engine_profile_entity.TypeACP, engine_profile_entity.TypeAntigravity,
	} {
		require.Containsf(t, runtimes, bt, "契约没有覆盖到 %s", bt)
	}

	types := make([]string, 0, len(runtimes))
	for bt := range runtimes {
		types = append(types, string(bt))
	}
	sort.Strings(types)
	for _, bt := range types {
		rt := runtimes[engine_profile_entity.BackendType(bt)]
		t.Run(bt, func(t *testing.T) {
			reporter, ok := rt.(agentruntime.UsageReporter)
			require.Truef(t, ok, "%T 没有声明用量上报:实现 agentruntime.UsageReporter,给不出用量就声明 UsageLaneNotReported 并写明原因", rt)
			declared := reporter.UsageReporting()
			lanes := []struct {
				name string
				lane agentruntime.UsageLane
			}{{"主线", declared.Main}, {"子代理", declared.Subagent}}
			for _, l := range lanes {
				t.Run(l.name, func(t *testing.T) {
					switch l.lane.State {
					case agentruntime.UsageLaneReported:
						assert.Truef(t, callsContract(t, rt), "%T 声明已上报,但它的包里没有测试调用 usagetest.Run", rt)
					case agentruntime.UsageLaneNotReported:
						assert.NotEmpty(t, l.lane.Reason, "明确不上报要写明原因")
					default:
						t.Fatalf("声明的状态无效: %q", l.lane.State)
					}
				})
			}
		})
	}
}

// callsContract 报告 rt 所在包的测试里有没有调用 usagetest.Run。
func callsContract(t *testing.T, rt agentruntime.Runtime) bool {
	t.Helper()
	pkg := reflect.TypeOf(rt).Elem().PkgPath()
	files, err := filepath.Glob(filepath.Join("..", pkg[strings.LastIndex(pkg, "/")+1:], "*_test.go"))
	require.NoError(t, err)
	found := false
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		ast.Inspect(parsed, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "usagetest" && sel.Sel.Name == "Run" {
					found = true
				}
			}
			return !found
		})
	}
	return found
}
