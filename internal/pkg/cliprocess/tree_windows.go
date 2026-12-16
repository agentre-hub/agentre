//go:build windows

package cliprocess

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// createNewProcessGroup = CREATE_NEW_PROCESS_GROUP。
const createNewProcessGroup = 0x00000200

// gracefulSignal:Windows 没有 SIGTERM,Signal 也投不出去,维持原有的 os.Interrupt +
// 关 stdin 收尾,限时到了强杀。
var gracefulSignal os.Signal = os.Interrupt

// GracefulCloseClosesStdin 见 tree_unix.go。
const GracefulCloseClosesStdin = true

// applyProcessGroup 让子进程另开一个进程组,和 Unix 侧的 Setpgid 同义:控制台信号
// 不再连坐到宿主进程,收尾时整棵树由 taskkill /T 回收。
func applyProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup
}

// signalProcessTree 在 Windows 上没有 POSIX 进程组的对应物,单进程投递即可。
func signalProcessTree(process *os.Process, sig os.Signal) error {
	if process == nil {
		return nil
	}
	return process.Signal(sig)
}

// killProcessTree 用 taskkill /T /F 回收整棵树,失败退回单进程。
func killProcessTree(process *os.Process) error {
	if process == nil {
		return nil
	}
	// #nosec G204 -- 可执行文件是固定的 taskkill,PID 由操作系统分配。
	if err := exec.Command("taskkill", "/PID", strconv.Itoa(process.Pid), "/T", "/F").Run(); err == nil {
		return nil
	}
	return ignoreProcessDone(process.Kill())
}

// killProcessGroup 在 Windows 上按启动时记下的根 PID 用 taskkill /T /F 回收残留子树;
// 进程树已不存在时 taskkill 返回非零,视为收尾成功。
func killProcessGroup(pgid int) error {
	if pgid <= 0 {
		return nil
	}
	// #nosec G204 -- 可执行文件是固定的 taskkill,PID 由操作系统分配。
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(pgid), "/T", "/F").Run()
	return nil
}

// ignoreProcessDone 把「进程早就没了」当成收尾成功:Kill 是幂等的收尾动作。
func ignoreProcessDone(err error) error {
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
