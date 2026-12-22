package codex

import (
	"bytes"
	"encoding/json"
	"path"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

// backgroundWork 跟踪这个 app-server 进程里还在跑的子代理(规格 2026-12-22)。子代理是独立
// 线程,主轮结束后会继续跑,通知照样推来,所以在分发给某一轮的流**之前**就要看。只由 stdout
// 读循环改动。
type backgroundWork struct {
	book     bgwork.Book
	children map[string]*childAgent // 按子线程 id
}

type childAgent struct {
	title string
	// active 表示子线程报过 active、还没回到 idle。刚派出时它先报一次 idle 再 active,那次
	// idle 不是结束。
	active bool
}

// ObserveBackgroundWork 登记后台工作清单的观察者,语义见 bgwork.Book.Observe。进程退出时
// 观察者收到空清单。
func (s *Session) ObserveBackgroundWork(fn func([]bgwork.Item)) {
	if s != nil && s.app != nil {
		s.app.work.book.Observe(fn)
	}
}

// HasBackgroundWork 报告此刻是否还有子代理在跑。
func (s *Session) HasBackgroundWork() bool {
	return s != nil && s.app != nil && !s.app.work.book.Empty()
}

func (w *backgroundWork) observe(method string, params json.RawMessage) {
	switch method {
	case appMethodItemStarted, appMethodItemCompleted:
		if !bytes.Contains(params, []byte(appItemSubAgentActivity)) {
			return
		}
		var p struct {
			Item struct {
				Type          string `json:"type"`
				Kind          string `json:"kind"`
				AgentThreadID string `json:"agentThreadId"`
				AgentPath     string `json:"agentPath"`
			} `json:"item"`
		}
		if json.Unmarshal(params, &p) != nil || p.Item.Type != appItemSubAgentActivity || p.Item.AgentThreadID == "" {
			return
		}
		w.childActivity(p.Item.AgentThreadID, p.Item.AgentPath, p.Item.Kind)
	case appMethodThreadStatusChanged:
		var p struct {
			ThreadID string `json:"threadId"`
			Status   struct {
				Type string `json:"type"`
			} `json:"status"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		w.childStatus(p.ThreadID, p.Status.Type == "active")
	}
}

// childActivity 处理父线程上的子代理动态。interacted 只记下线程:发消息不一定叫起它,真跑
// 起来会有子线程的 active。
func (w *backgroundWork) childActivity(threadID, agentPath, kind string) {
	child := w.children[threadID]
	if child == nil {
		child = &childAgent{title: path.Base(agentPath)}
		if w.children == nil {
			w.children = map[string]*childAgent{}
		}
		w.children[threadID] = child
	}
	switch kind {
	case "started":
		w.add(threadID, child)
	case "completed", "interrupted":
		child.active = false
		w.book.Remove(threadID)
	}
}

func (w *backgroundWork) childStatus(threadID string, active bool) {
	child := w.children[threadID]
	if child == nil {
		return
	}
	switch {
	case active:
		child.active = true
		w.add(threadID, child)
	case child.active:
		child.active = false
		w.book.Remove(threadID)
	}
}

func (w *backgroundWork) add(threadID string, child *childAgent) {
	w.book.Add(bgwork.Item{ID: threadID, Kind: bgwork.Agent, Title: child.title, StartedAt: time.Now()})
}
