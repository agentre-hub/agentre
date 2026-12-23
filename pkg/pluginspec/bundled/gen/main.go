// Command gen 从官方来源仓库的检出重新生成随产品附带的插件：
//
//	go run ./bundled/gen -from <检出目录> [插件目录…]
//
// 不给插件目录时重新生成现在附带的那些。检出里的这个插件没有未提交的改动、提交已经在 origin/main 上时
// 记下提交，别的设备才能取到同一个版本；否则留空。
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
)

func main() {
	from := flag.String("from", "", "checkout of the official extensions repository")
	out := flag.String("out", filepath.Join("bundled", "data"), "directory to write")
	flag.Parse()
	if err := run(*from, *out, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(from, out string, dirs []string) error {
	if from == "" {
		return fmt.Errorf("-from is required")
	}
	if len(dirs) == 0 {
		current, err := bundled.Load(os.DirFS(out))
		if err != nil {
			return err
		}
		for _, p := range current {
			dirs = append(dirs, p.Path)
		}
	}
	var plugins []bundled.Plugin
	for _, dir := range dirs {
		p, err := bundled.Pack(filepath.Join(from, filepath.FromSlash(dir)), dir, publishedCommit(from, dir))
		if err != nil {
			return err
		}
		fmt.Printf("%s %s: content %s, commit %q, %d bytes\n", p.Key, p.Version, p.ContentHash, p.Commit, len(p.Archive()))
		plugins = append(plugins, p)
	}
	return bundled.WriteData(out, plugins)
}

func publishedCommit(repo, dir string) string {
	git := func(args ...string) (string, bool) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...) //nolint:gosec // G204: 维护者在自己的检出上运行
		stdout, err := cmd.Output()
		return strings.TrimSpace(string(stdout)), err == nil
	}
	if dirty, ok := git("status", "--porcelain", "--", dir); !ok || dirty != "" {
		return ""
	}
	if _, ok := git("merge-base", "--is-ancestor", "HEAD", "origin/main"); !ok {
		return ""
	}
	commit, _ := git("rev-parse", "HEAD")
	return commit
}
