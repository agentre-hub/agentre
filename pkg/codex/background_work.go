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
//
// Codex 有两套子代理工具,用哪套由模型决定:新的一套在父线程上报 subAgentActivity,旧的一套
// (multi_agent_v1)报 collabAgentToolCall。两套只在「哪个线程是子代理」上不同,跑没跑完都看
// 子线程自己的状态。
type backgroundWork struct {
	book    bgwork.Book
	threads map[string]*agentThread // 按线程 id;还没认出是子代理的线程也记状态
}

type agentThread struct {
	title string
	child bool // 已认出是子代理
	// active / ended 来自线程状态。刚派出时先报一次 idle 再 active,那次 idle 不是结束。
	active, ended bool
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
		if !bytes.Contains(params, []byte(appItemSubAgentActivity)) && !bytes.Contains(params, []byte(appItemCollabAgentTool)) {
			return
		}
		var p struct {
			Item struct {
				Type          string `json:"type"`
				Kind          string `json:"kind"`
				AgentThreadID string `json:"agentThreadId"`
				AgentPath     string `json:"agentPath"`

				Tool              string   `json:"tool"`
				Prompt            string   `json:"prompt"`
				ReceiverThreadIDs []string `json:"receiverThreadIds"`
			} `json:"item"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		switch p.Item.Type {
		case appItemSubAgentActivity:
			w.childActivity(p.Item.AgentThreadID, path.Base(p.Item.AgentPath), p.Item.Kind)
		case appItemCollabAgentTool:
			if method == appMethodItemCompleted {
				w.collabCall(p.Item.Tool, p.Item.ReceiverThreadIDs, p.Item.Prompt)
			}
		}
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
		w.threadStatus(p.ThreadID, p.Status.Type == "active")
	}
}

// childActivity 处理 subAgentActivity。interacted 只认出线程:发消息不一定叫起它,真跑起来
// 会有子线程的 active。
func (w *backgroundWork) childActivity(threadID, title, kind string) {
	switch kind {
	case "started":
		w.spawned(threadID, title)
	case "completed", "interrupted":
		w.finished(threadID, title)
	default:
		w.child(threadID, title)
	}
}

// collabCall 处理 multi_agent_v1 一次已完成的工具调用。
func (w *backgroundWork) collabCall(tool string, threadIDs []string, prompt string) {
	for _, id := range threadIDs {
		switch tool {
		case "spawnAgent":
			w.spawned(id, prompt)
		case "closeAgent":
			w.finished(id, prompt)
		default:
			w.child(id, prompt)
		}
	}
}

func (w *backgroundWork) threadStatus(threadID string, active bool) {
	t := w.thread(threadID)
	if t == nil {
		return
	}
	switch {
	case active:
		t.active, t.ended = true, false
		if t.child {
			w.add(threadID, t)
		}
	case t.active:
		t.active, t.ended = false, true
		w.book.Remove(threadID)
	}
}

// spawned 登记一个刚派出的子代理。子线程的状态可能先到:已经跑完的不再算成在跑。
func (w *backgroundWork) spawned(threadID, title string) {
	if t := w.child(threadID, title); t != nil && !t.ended {
		w.add(threadID, t)
	}
}

func (w *backgroundWork) finished(threadID, title string) {
	if t := w.child(threadID, title); t != nil {
		t.active, t.ended = false, true
		w.book.Remove(threadID)
	}
}

// child 把线程认作子代理;标题取第一次见到的。
func (w *backgroundWork) child(threadID, title string) *agentThread {
	t := w.thread(threadID)
	if t != nil && !t.child {
		t.child, t.title = true, title
	}
	return t
}

func (w *backgroundWork) thread(id string) *agentThread {
	if id == "" {
		return nil
	}
	t := w.threads[id]
	if t == nil {
		t = &agentThread{}
		if w.threads == nil {
			w.threads = map[string]*agentThread{}
		}
		w.threads[id] = t
	}
	return t
}

func (w *backgroundWork) add(threadID string, t *agentThread) {
	w.book.Add(bgwork.Item{ID: threadID, Kind: bgwork.Agent, Title: t.title, StartedAt: time.Now()})
}
