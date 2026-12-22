package claudecode

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

// observeBackgroundWork 让一段 CLI 输出跑完整个读循环,交回观察者每次收到的清单
// (「类型:标题」)。最后一项是进程退出时的清单。
func observeBackgroundWork(lines ...string) [][]string {
	s := newReadLoopSession([]byte(strings.Join(lines, "\n") + "\n"))
	seen := [][]string{}
	s.ObserveBackgroundWork(func(items []bgwork.Item) {
		cur := []string{}
		for _, it := range items {
			cur = append(cur, string(it.Kind)+":"+it.Title)
		}
		seen = append(seen, cur)
	})
	s.readLoop()
	return seen
}

const (
	agentTask = `{"task_id":"a1","task_type":"local_agent","subagent_type":"general-purpose","description":"review","start_time":1797932905795}`
	bashTask  = `{"task_id":"b1","task_type":"local_bash","description":"dev server","start_time":1797932906277}`
)

func tasksChanged(tasks ...string) string {
	return `{"type":"system","subtype":"background_tasks_changed","tasks":[` + strings.Join(tasks, ",") + `]}`
}

func toolUse(parent, id, name, input string) string {
	p := "null"
	if parent != "" {
		p = `"` + parent + `"`
	}
	return `{"type":"assistant","parent_tool_use_id":` + p + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
}

// CLI 2.1.355 在 macOS 与 Windows 上的实测顺序:清单先于 task_started,子代理自己的前台
// 命令只有 task_started、不进清单。
func TestBackgroundWork_FollowsTheCLISnapshot(t *testing.T) {
	got := observeBackgroundWork(
		tasksChanged(agentTask),
		`{"type":"system","subtype":"task_started","task_id":"a1","tool_use_id":"t1","is_backgrounded":true,"task_type":"local_agent","description":"review"}`,
		tasksChanged(agentTask, bashTask),
		`{"type":"system","subtype":"task_started","task_id":"b9","tool_use_id":"t9","is_backgrounded":false,"owned_by_subagent":true,"task_type":"local_bash","description":"sub wait"}`,
		`{"type":"system","subtype":"task_notification","task_id":"b1","tool_use_id":"t2","status":"completed","output_file":"/o"}`,
		tasksChanged(agentTask),
		tasksChanged(),
	)
	assert.Equal(t, [][]string{{}, {"agent:review"}, {"agent:review", "command:dev server"}, {"agent:review"}, {}}, got)
}

// CLI 2.1.162(Windows 真机)没有完整清单,task_started 也不说是否后台:按工具入参判断,
// Agent 缺省后台、命令缺省前台。
func TestBackgroundWork_OlderCLIFallsBackToTaskFrames(t *testing.T) {
	started := func(task, tool, kind, title string) string {
		return `{"type":"system","subtype":"task_started","task_id":"` + task + `","tool_use_id":"` + tool + `","task_type":"` + kind + `","description":"` + title + `"}`
	}
	got := observeBackgroundWork(
		toolUse("", "t1", "Agent", `{"prompt":"p"}`), started("a1", "t1", "local_agent", "bg agent"),
		toolUse("", "t2", "Agent", `{"prompt":"p","run_in_background":false}`), started("a2", "t2", "local_agent", "sync agent"),
		toolUse("", "t3", "Bash", `{"command":"ls"}`), started("b1", "t3", "local_bash", "foreground"),
		toolUse("", "t4", "PowerShell", `{"command":"x","run_in_background":true}`), started("b2", "t4", "local_bash", "bg shell"),
		toolUse("t1", "t5", "Bash", `{"command":"x"}`), started("b3", "t5", "local_bash", "agent's own command"),
		`{"type":"system","subtype":"task_notification","task_id":"a1","tool_use_id":"t1","status":"completed"}`,
	)
	assert.Equal(t, [][]string{
		{}, {"agent:bg agent"}, {"agent:bg agent", "command:bg shell"}, {"command:bg shell"},
		{}, // 进程退出
	}, got)
}

func TestBackgroundWork_ProcessExitEmptiesTheList(t *testing.T) {
	got := observeBackgroundWork(tasksChanged(agentTask, bashTask))
	assert.Equal(t, [][]string{{}, {"agent:review", "command:dev server"}, {}}, got)
}
