package cliprocess

import (
	"os"
	"os/exec"
)

// ApplyProcessGroup 让 cmd 的子进程自成进程组(Unix Setpgid / Windows
// CREATE_NEW_PROCESS_GROUP),收尾时可按整棵树投递信号。调用方自己起进程、只想借
// 这份进程树语义时用它(如 scriptexec)。
func ApplyProcessGroup(cmd *exec.Cmd) { applyProcessGroup(cmd) }

// SignalProcessTree 把 sig 按整棵进程树投递(Unix 按组 / Windows 单进程),pid 不领着
// 自己的组时退回单进程,免得打到调用方那一组。
func SignalProcessTree(process *os.Process, sig os.Signal) error {
	return signalProcessTree(process, sig)
}

// KillProcessTree 回收 process 领着的整棵进程树(Unix 按组 SIGKILL 并补投 /
// Windows taskkill /T /F),进程早已消失视为收尾成功。
func KillProcessTree(process *os.Process) error { return killProcessTree(process) }

// KillProcessGroup 按启动时记下的进程组 ID 强杀残留成员(例如组长已经退出并被回收,
// 但它派生的孙进程仍在组里活着)。Unix 下直接对 -pgid 投 SIGKILL(仅对通过
// ApplyProcessGroup 启出的进程组安全),Windows 下用 taskkill /T /F 兜底。
func KillProcessGroup(pgid int) error { return killProcessGroup(pgid) }
