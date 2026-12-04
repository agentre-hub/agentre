package agentruntime

import "sync"

// ProcessStream 是一个本机 agent 进程交给宿主的一类流。宿主只等它自己消费的那几类。
type ProcessStream string

const (
	// ProcessStreamTurns 是 Run 交出的用户轮事件流。
	ProcessStreamTurns ProcessStream = "turns"
	// ProcessStreamAutonomousTurns 是 AutonomousTurnSource 交出的自主续轮(含每轮的事件流)。
	ProcessStreamAutonomousTurns ProcessStream = "autonomous_turns"
	// ProcessStreamSubagentActivity 是 SubagentActivitySource 交出的后台子代理活动(含每段的事件流)。
	ProcessStreamSubagentActivity ProcessStream = "subagent_activity"
)

// ProcessExitSource 报一个本机 agent 进程的终局:进程何时退出(被回收),以及它的每一类流
// 何时交完(进程已退出,且这一类流里已交出的每一条都已关闭)。宿主据此在「这个进程已经发来的
// 轮次与通知都处理完」之后,才收尾它仍然拥有的任务(规格 2026-12-01「什么时候处理」)。
//
// 为什么不看流关没关:流可能在进程退出之前就被关掉(Claude 的读循环、Codex / Pi 的收尾
// 都会先停读),流关了不等于进程不在;进程退出了,还在交付的流也可能还有帧没交出来。
//
// 产出方(runtime):进程起来时 NewProcessExitSource,进程被回收时 MarkExited;每交出一条流
// (一轮的事件流、一路自主续轮 / 活动桥接)之前 Open,那条流关闭之后调 Open 交回的函数。
// 消费方(宿主,桌面端与 agentred 共用):Done(它消费的那几类) 关闭之后,再等它自己对这些流
// 的处理收尾,就可以按归属收尾这个进程的任务。
//
// 进程身份见 ProcessID;同一个进程的 ProcessExitSource 只有一个,随 RunResult.ProcessExit 交给
// 宿主。可并发使用。
type ProcessExitSource struct {
	pid    ProcessID
	exited chan struct{}

	mu      sync.Mutex
	gone    bool // 已 MarkExited
	streams map[ProcessStream]*processStreamState
}

type processStreamState struct {
	open    int
	drained chan struct{}
	closed  bool // drained 已关闭(一经交完不再重开)
}

// NewProcessExitSource 给身份为 pid 的进程建一份终局记录。
func NewProcessExitSource(pid ProcessID) *ProcessExitSource {
	return &ProcessExitSource{pid: pid, exited: make(chan struct{}), streams: map[ProcessStream]*processStreamState{}}
}

// ProcessID 是这个进程的身份。
func (p *ProcessExitSource) ProcessID() ProcessID { return p.pid }

// Exited 在进程退出(被回收)后关闭。
func (p *ProcessExitSource) Exited() <-chan struct{} { return p.exited }

// MarkExited 由 runtime 在进程被回收后调用;重复调用无副作用。
func (p *ProcessExitSource) MarkExited() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gone {
		return
	}
	p.gone = true
	close(p.exited)
	for _, st := range p.streams {
		p.drainIfDoneLocked(st)
	}
}

// Open 登记一条即将交出的 stream 类的流,交回「这条流已关闭」时要调的函数(可重复调用,只算
// 一次)。必须在流交给消费方之前登记,否则进程退出时它可能被当成已经交完。已经交完的那一类
// (进程已退出、此前登记的都已关闭)不再重开:进程不在了,迟到的流不会再有帧。nil 记录
// (runner 不报进程)上什么都不登记。
func (p *ProcessExitSource) Open(stream ProcessStream) func() {
	if p == nil {
		return func() {}
	}
	p.mu.Lock()
	st := p.stateLocked(stream)
	if st.closed {
		p.mu.Unlock()
		return func() {}
	}
	st.open++
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			st.open--
			p.drainIfDoneLocked(st)
		})
	}
}

// Drained 在进程已退出、且 stream 类里登记过的流都已关闭后关闭。从没登记过的那一类在进程
// 退出时即算交完。
func (p *ProcessExitSource) Drained(stream ProcessStream) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked(stream)
	p.drainIfDoneLocked(st)
	return st.drained
}

// Done 在进程已退出、且给出的每一类流都已交完后关闭;不给出任何一类时等同 Exited。
func (p *ProcessExitSource) Done(streams ...ProcessStream) <-chan struct{} {
	if len(streams) == 0 {
		return p.exited
	}
	waits := make([]<-chan struct{}, 0, len(streams))
	for _, s := range streams {
		waits = append(waits, p.Drained(s))
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, w := range waits {
			<-w
		}
	}()
	return done
}

func (p *ProcessExitSource) stateLocked(stream ProcessStream) *processStreamState {
	st, ok := p.streams[stream]
	if !ok {
		st = &processStreamState{drained: make(chan struct{})}
		p.streams[stream] = st
	}
	return st
}

func (p *ProcessExitSource) drainIfDoneLocked(st *processStreamState) {
	if p.gone && st.open == 0 && !st.closed {
		st.closed = true
		close(st.drained)
	}
}
