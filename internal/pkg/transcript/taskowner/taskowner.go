// Package taskowner 记「一个任务此刻归哪个本机 agent 进程」,并让每次按归属判断的卡片写入
// 与那次判断原子地发生。桌面端(chat_svc)与 agentred 共用一份规则。
//
// 归属的来由:进程开始或重新叫起一个任务时认领它(Claim)。同一会话上新进程可能在旧进程
// 收尾时就起来,甚至重新叫起了同一个任务;此后旧进程迟到的帧、旧进程退出时的收尾都不能
// 再改这张卡。判断用 agentruntime.ProcessID 的先后:后起的进程身份更大。
//
// 三种写入:
//   - Claim:进程开始 / 重新叫起任务。没有更新的进程认领过它时,写入并成为它的主人。
//   - WriteIfOwned:只有这个进程仍是任务的主人时才写(如它退出时收尾自己的任务)。
//   - WriteIfUnclaimed:只有这次运行里还没有任何进程认领过它时才写(如启动时清理更早留下的卡)。
//
// 判断与写入在同一把按任务的锁里完成:写入进行中另一个进程的认领要等它写完,判断过后
// 归属不会在写入前被换掉。写入函数在锁内运行,不得回调本表。
//
// 本包只依赖 agentruntime,不引用任何宿主(service / daemon)代码;进程身份只在宿主内流转,
// 不进 wire 事件。
package taskowner

import (
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// Key 是一条会话里的一个任务。
type Key struct {
	sessionID int64
	task      string
}

// KeyFor 给一张任务卡取键。有 CLI task_id 时按它认任务:重新叫起(SendMessage)沿用同一个
// task_id、换新的 tool call,两次是同一个任务。没有 task_id 的卡(Pi 子代理)按发起它的
// tool call 认。两者都没有时,没有进程能认领它。
func KeyFor(sessionID int64, taskID, toolCallID string) Key {
	switch {
	case taskID != "":
		return Key{sessionID: sessionID, task: "task:" + taskID}
	case toolCallID != "":
		return Key{sessionID: sessionID, task: "call:" + toolCallID}
	default:
		return Key{sessionID: sessionID}
	}
}

func (k Key) valid() bool { return k.task != "" }

// Registry 是宿主的任务归属表,零值可用,可并发使用。
type Registry struct {
	mu    sync.Mutex
	tasks map[Key]*task
}

type task struct {
	mu    sync.Mutex
	owner agentruntime.ProcessID // 0 = 还没有进程认领
}

// Claim 让 pid 认领 key 并写卡:没有比 pid 更新的进程认领过它时,运行 write,写成功后 pid
// 成为主人;写失败时归属不变,错误原样交回。被拒时不运行 write,交回 (false, nil)。
//
// 同一个进程再次认领(它又叫起了这个任务)照常写入。pid 为 0(不知道是哪个进程)只在
// 任务无主时写入,也不因此成为主人。key 认不出任务时写入照常运行,但不记归属。
func (r *Registry) Claim(key Key, pid agentruntime.ProcessID, write func() error) (bool, error) {
	if !key.valid() {
		return true, write()
	}
	t := r.lock(key)
	defer t.mu.Unlock()
	if t.owner > pid {
		return false, nil
	}
	if err := write(); err != nil {
		return false, err
	}
	t.owner = pid
	return true, nil
}

// WriteIfOwned 只在 pid 仍是 key 的主人时运行 write。无主、主人是别的进程、pid 为 0 或
// key 认不出任务时都不写,交回 (false, nil)。写失败时交回错误,归属不变。
func (r *Registry) WriteIfOwned(key Key, pid agentruntime.ProcessID, write func() error) (bool, error) {
	if !key.valid() || pid == 0 {
		return false, nil
	}
	t := r.lock(key)
	defer t.mu.Unlock()
	if t.owner != pid {
		return false, nil
	}
	if err := write(); err != nil {
		return false, err
	}
	return true, nil
}

// WriteIfUnclaimed 只在这次运行里还没有进程认领过 key 时运行 write;已被认领时交回
// (false, nil)。写入不会让任何进程成为主人。
func (r *Registry) WriteIfUnclaimed(key Key, write func() error) (bool, error) {
	if !key.valid() {
		return true, write()
	}
	t := r.lock(key)
	defer t.mu.Unlock()
	if t.owner != 0 {
		return false, nil
	}
	if err := write(); err != nil {
		return false, err
	}
	return true, nil
}

// lock 取出 key 的条目并锁住它,调用方负责解锁。
func (r *Registry) lock(key Key) *task {
	r.mu.Lock()
	if r.tasks == nil {
		r.tasks = map[Key]*task{}
	}
	t, ok := r.tasks[key]
	if !ok {
		t = &task{}
		r.tasks[key] = t
	}
	r.mu.Unlock()
	t.mu.Lock()
	return t
}
