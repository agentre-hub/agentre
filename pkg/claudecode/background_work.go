package claudecode

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

// 后台工作清单的来源(规格 2026-12-22):
//
//   - CLI 2.1.205 起每次变化都用 system{background_tasks_changed} 报一份完整清单,以它为准;
//   - 更早的 CLI(如 2.1.162)没有这一帧,用 task_started / task_notification 拼。那时
//     task_started 也不说是否后台,只能看发起它的工具入参。
//
// 只由 readLoop 改动;清单本身(bgwork.Book)可从任意 goroutine 读。
type backgroundWork struct {
	book bgwork.Book
	// snapshots 为真表示这个 CLI 报过完整清单,此后不再看 task 帧。
	snapshots bool
	// explicit 记着入参里明写了 run_in_background 的工具调用。
	explicit map[string]bool
}

// ObserveBackgroundWork 登记后台工作清单的观察者,语义见 bgwork.Book.Observe。进程退出时
// 观察者收到空清单。
func (s *Session) ObserveBackgroundWork(fn func([]bgwork.Item)) { s.work.book.Observe(fn) }

// HasBackgroundTasks 报告此刻是否还有后台工作:主线空闲,但还挂着 run_in_background 的命令
// 或后台 subagent。此时子进程在等它们完成后自主续轮,不是闲着(sess-4629)。
func (s *Session) HasBackgroundTasks() bool { return !s.work.book.Empty() }

// observe 从一帧里更新清单。必须先于路由调用:收尾那一帧恰恰落在空闲态、不属于任何一轮。
func (w *backgroundWork) observe(f rawFrame, events []Event) {
	if f.Type == "system" && f.Subtype == "background_tasks_changed" {
		w.snapshots = true
		w.explicit = nil
		w.book.Replace(backgroundItems(f.Tasks))
		return
	}
	if w.snapshots {
		return
	}
	for _, ev := range events {
		if ev.Kind == EventPreToolUse && ev.Tool != nil {
			w.rememberExplicit(ev.Tool)
		}
	}
	if f.Type != "system" || f.TaskID == "" {
		return
	}
	switch f.Subtype {
	case "task_started":
		if kind := backgroundKind(f.TaskType); w.startedInBackground(f, kind) {
			w.book.Add(bgwork.Item{ID: f.TaskID, Kind: kind, Title: f.Description, StartedAt: time.Now()})
		}
	case "task_notification":
		w.book.Remove(f.TaskID)
	}
}

func (w *backgroundWork) rememberExplicit(tool *ToolEvent) {
	if !bytes.Contains(tool.Input, []byte("run_in_background")) {
		return
	}
	var in struct {
		RunInBackground *bool `json:"run_in_background"`
	}
	if json.Unmarshal(tool.Input, &in) != nil || in.RunInBackground == nil {
		return
	}
	if w.explicit == nil {
		w.explicit = map[string]bool{}
	}
	w.explicit[tool.ID] = *in.RunInBackground
}

// startedInBackground 判断这个任务是不是后台的:CLI 说了就听它的,否则看工具入参;入参没写
// 时子代理默认后台、命令默认前台。
func (w *backgroundWork) startedInBackground(f rawFrame, kind bgwork.Kind) bool {
	if f.IsBackgrounded != nil {
		return *f.IsBackgrounded
	}
	if background, ok := w.explicit[f.ToolUseID]; ok {
		return background
	}
	return kind == bgwork.Agent
}

// backgroundKind 把 CLI 的 task_type 归成两类。local_agent 是子代理;local_bash 是命令
// (Windows 上 PowerShell 工具的命令也是它)。认不出的按命令算,不让会话误显示成在跑。
func backgroundKind(taskType string) bgwork.Kind {
	if strings.Contains(taskType, "agent") {
		return bgwork.Agent
	}
	return bgwork.Command
}

func backgroundItems(tasks []json.RawMessage) []bgwork.Item {
	items := make([]bgwork.Item, 0, len(tasks))
	for _, raw := range tasks {
		// 逐条解码:认不出的一条仍占一件,不能因为它把整份清单当成空的。
		var t struct {
			TaskID      string `json:"task_id"`
			TaskType    string `json:"task_type"`
			Description string `json:"description"`
			StartTime   int64  `json:"start_time"`
		}
		_ = json.Unmarshal(raw, &t)
		item := bgwork.Item{ID: t.TaskID, Kind: backgroundKind(t.TaskType), Title: t.Description}
		if t.StartTime > 0 {
			item.StartedAt = time.UnixMilli(t.StartTime)
		}
		items = append(items, item)
	}
	return items
}
