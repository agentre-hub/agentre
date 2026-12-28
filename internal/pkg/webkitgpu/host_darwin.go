//go:build darwin && cgo

package webkitgpu

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit -framework WebKit
#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#include <dlfcn.h>
#include <libproc.h>

// WKWebView 的私有属性：WebKit 当前认的 GPU 进程，没有时为 0。
@interface WKWebView (AgentreGPUProcess)
- (pid_t)_gpuProcessIdentifier;
@end

static int agentreHasGPUProcessIdentifier(void) {
	return [WKWebView instancesRespondToSelector:@selector(_gpuProcessIdentifier)] ? 1 : 0;
}

static WKWebView *agentreFindWebView(NSView *view) {
	if ([view isKindOfClass:[WKWebView class]]) {
		return (WKWebView *)view;
	}
	for (NSView *child in [view subviews]) {
		WKWebView *found = agentreFindWebView(child);
		if (found != nil) {
			return found;
		}
	}
	return nil;
}

// 同一个应用的所有 WKWebView 共用一个 GPU 进程，问哪个都一样。返回 -1 表示没有 WKWebView，
// 或主线程在时限内没空（退出时主循环已停，不能一直等）。
static int agentreTrustedGPUProcess(int timeoutMs) {
	__block int pid = -1;
	dispatch_semaphore_t done = dispatch_semaphore_create(0);
	dispatch_async(dispatch_get_main_queue(), ^{
		@autoreleasepool {
			for (NSWindow *window in [NSApp windows]) {
				WKWebView *webView = agentreFindWebView([window contentView]);
				if (webView != nil) {
					pid = [webView _gpuProcessIdentifier];
					break;
				}
			}
		}
		dispatch_semaphore_signal(done);
	});
	long timedOut = dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)timeoutMs * NSEC_PER_MSEC));
	int result = timedOut != 0 ? -1 : pid;
	dispatch_release(done);
	return result;
}

// 系统记录的「由哪个应用负责」。XPC 服务的父进程都是 launchd，只能靠它认出归属。
// 私有函数，查不到时返回 -1。
static int agentreResponsiblePID(int pid) {
	static int (*responsible)(pid_t);
	static dispatch_once_t once;
	dispatch_once(&once, ^{
		responsible = (int (*)(pid_t))dlsym(RTLD_DEFAULT, "responsibility_get_pid_responsible_for_pid");
	});
	return responsible == NULL ? -1 : responsible(pid);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// 内核里的进程名截到 16 字节，先用它筛，再核对完整路径。
	gpuCommPrefix = "com.apple.WebKit"
	gpuPathSuffix = "/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU"

	processZombie     = 5 // <sys/proc.h> SZOMB：已被杀，只等 launchd 回收
	mainThreadWaitMs  = 2000
	maxProcessPathLen = 4096 // PROC_PIDPATHINFO_MAXSIZE
)

type darwinHost struct{ self int }

// newHost 在认不准 GPU 进程归属时返回错误：从终端启动的进程由终端应用「负责」，同一终端里
// 别的应用的 GPU 进程看起来和自己的一样，宁可不管也不能误杀。
func newHost() (host, error) {
	if C.agentreHasGPUProcessIdentifier() == 0 {
		return nil, errors.New("WKWebView no longer exposes its gpu process identifier")
	}
	self := os.Getpid()
	if owner := responsiblePID(self); owner != self {
		return nil, fmt.Errorf("process %d is not responsible for its own helpers (responsible: %d)", self, owner)
	}
	return &darwinHost{self: self}, nil
}

func (h *darwinHost) TrustedPID() (int, bool) {
	pid := int(C.agentreTrustedGPUProcess(mainThreadWaitMs))
	return pid, pid >= 0
}

func (h *darwinHost) LiveProcesses() ([]Process, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, err
	}
	var live []Process
	for i := range kps {
		proc := &kps[i].Proc
		pid := int(proc.P_pid)
		if proc.P_stat == processZombie || !strings.HasPrefix(unix.ByteSliceToString(proc.P_comm[:]), gpuCommPrefix) {
			continue
		}
		if !strings.HasSuffix(processPath(pid), gpuPathSuffix) || responsiblePID(pid) != h.self {
			continue
		}
		start := proc.P_starttime
		live = append(live, Process{PID: pid, StartMs: start.Sec*1000 + int64(start.Usec)/1000})
	}
	return live, nil
}

func (h *darwinHost) Kill(p Process) error {
	live, err := h.LiveProcesses()
	if err != nil {
		return err
	}
	if !slices.Contains(live, p) {
		return nil
	}
	if err := syscall.Kill(p.PID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

func responsiblePID(pid int) int { return int(C.agentreResponsiblePID(C.int(pid))) }

func processPath(pid int) string {
	buf := make([]byte, maxProcessPathLen)
	n := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}
