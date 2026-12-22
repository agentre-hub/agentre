package clienv

import (
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// isStoreStub reports whether p is the python.exe / python3.exe placeholder a
// fresh Windows puts on PATH: running it only offers Python in the Microsoft
// Store. Real Store apps are the same kind of link, so the link target decides.
func isStoreStub(p string) bool {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	handle, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	// uint16 elements keep the buffer aligned for the UTF-16 strings in it.
	buf := make([]uint16, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE/2)
	var n uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0,
		(*byte)(unsafe.Pointer(&buf[0])), //nolint:gosec // G103: the syscall takes a byte pointer; the size below is the same buffer's
		uint32(len(buf)*2), &n, nil); err != nil {
		return false // not a link at all
	}
	return strings.Contains(string(utf16.Decode(buf[:n/2])), "AppInstallerPythonRedirector")
}
