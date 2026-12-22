package clienv

import "os/exec"

// detachShell is never reached on Windows: candidateShells finds no shell there.
func detachShell(*exec.Cmd) {}
