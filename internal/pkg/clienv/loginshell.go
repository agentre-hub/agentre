package clienv

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A GUI-launched app only inherits launchd's minimal PATH, so the user's real
// PATH is asked from their own shell.
const (
	// interactiveShellTimeout bounds an interactive start, which also runs
	// .zshrc / .bashrc (nvm, prompts, plugins).
	interactiveShellTimeout = 4 * time.Second
	loginShellTimeout       = 1500 * time.Millisecond
	// shellPipeGrace is how long to keep reading after the shell exits: a
	// background process started by an rc file may hold its stdout open.
	shellPipeGrace = 300 * time.Millisecond

	shellPathRetryInterval = 5 * time.Minute
	shellPathMaxRetries    = 3

	// The markers separate PATH from anything the rc files print.
	shellPathBegin = "__AGENTRE_PATH_BEGIN__"
	shellPathEnd   = "__AGENTRE_PATH_END__"
	printShellPath = `printf '` + shellPathBegin + `%s` + shellPathEnd + `' "$PATH"`
)

var loginShell = &shellPathCache{
	probe: func() (string, bool) { return probeShells(candidateShells()) },
	now:   time.Now,
}

// shellPathCache remembers the shell's PATH. Only the first get waits for a
// shell; an answer that is not final is refreshed in the background, so a slow
// first start neither sticks for the process lifetime nor blocks later spawns.
type shellPathCache struct {
	// probe returns the PATH and whether asking again is pointless.
	probe func() (path string, final bool)
	now   func() time.Time

	mu         sync.Mutex
	started    bool
	path       string
	final      bool
	refreshing bool
	retries    int
	retryAt    time.Time
}

func (c *shellPathCache) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		c.started = true
		c.path, c.final = c.probe()
		c.retryAt = c.now().Add(shellPathRetryInterval)
		return c.path
	}
	if !c.final && !c.refreshing && c.retries < shellPathMaxRetries && !c.now().Before(c.retryAt) {
		c.refreshing = true
		c.retries++
		go c.refresh()
	}
	return c.path
}

func (c *shellPathCache) refresh() {
	path, final := c.probe()
	c.mu.Lock()
	defer c.mu.Unlock()
	if path != "" {
		c.path = path
	}
	c.final = final
	c.refreshing = false
	c.retryAt = c.now().Add(shellPathRetryInterval)
}

func (c *shellPathCache) busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refreshing
}

// probeShells asks the user's shell (the first one) the way a terminal starts
// it: login + interactive, because PATH is often only set in .zshrc / .bashrc.
// Every other answer is a fallback and therefore not final.
func probeShells(shells []string) (path string, final bool) {
	if len(shells) == 0 {
		return "", true
	}
	if path := readShellPath(shells[0], true, interactiveShellTimeout); path != "" {
		return path, true
	}
	for _, shell := range shells {
		if path := readShellPath(shell, false, loginShellTimeout); path != "" {
			return path, false
		}
	}
	return "", false
}

func candidateShells() []string {
	candidates := []string{}
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		candidates = append(candidates, shell)
	}
	candidates = append(candidates, "/bin/zsh", "/bin/bash")

	seen := map[string]struct{}{}
	out := make([]string, 0, len(candidates))
	for _, shell := range candidates {
		if !filepath.IsAbs(shell) || !IsExecutableFile(shell) {
			continue
		}
		if _, ok := seen[shell]; ok {
			continue
		}
		seen[shell] = struct{}{}
		out = append(out, shell)
	}
	return out
}

func readShellPath(shell string, interactive bool, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args := []string{"-l"}
	if interactive {
		args = append(args, "-i")
	}
	// #nosec G204 -- shell is the user's login shell or a fixed system shell;
	// reading PATH from it is the intended desktop-app environment recovery.
	cmd := exec.CommandContext(ctx, shell, append(args, "-c", printShellPath)...)
	cmd.Env = os.Environ()
	cmd.WaitDelay = shellPipeGrace
	detachShell(cmd)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	// The error is not decisive: once the markers are complete the answer is
	// good, even if an rc file's background process kept the pipe open.
	_ = cmd.Run()
	_, rest, ok := strings.Cut(stdout.String(), shellPathBegin)
	if !ok {
		return ""
	}
	path, _, ok := strings.Cut(rest, shellPathEnd)
	if !ok {
		return ""
	}
	return strings.TrimSpace(path)
}
