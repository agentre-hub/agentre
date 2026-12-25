package queuetest_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 持有 turnhandover.Table 的就是一个执行端:它自己或上一级目录的测试必须跑这套公共测试。
func TestEveryHostOfTheQueueRunsTheContract(t *testing.T) {
	root := filepath.Join("..", "..", "..") // internal/
	var hosts []string
	runs := map[string]bool{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		src, err := os.ReadFile(path) //nolint:gosec // 只读仓库里的源码
		if err != nil {
			return err
		}
		switch dir := filepath.Dir(path); {
		case strings.HasSuffix(path, "_test.go"):
			if strings.Contains(string(src), "queuetest.Run(") {
				runs[dir] = true
			}
		case strings.Contains(string(src), "turnhandover.Table["):
			hosts = append(hosts, dir)
		}
		return nil
	}))
	require.NotEmpty(t, hosts, "扫描根或标记写错了")
	for _, host := range hosts {
		assert.True(t, runs[host] || runs[filepath.Dir(host)],
			"%s 持有 turnhandover.Table,却没有测试调 queuetest.Run", host)
	}
}
