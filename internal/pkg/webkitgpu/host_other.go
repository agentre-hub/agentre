//go:build !darwin || !cgo

package webkitgpu

// newHost 返回 nil：只有 macOS 的窗口用系统 WebKit。
func newHost() (host, error) { return nil, nil }
