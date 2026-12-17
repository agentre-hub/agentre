//go:build !windows

package gitkit

import "os/exec"

func applyNoConsoleWindow(_ *exec.Cmd) {}
