package ctl_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// pkg/wire 不依赖 pkg/syncwire（README 模块表），ctldoc 在本地定义 CLI 来源值；两份必须相同，
// 否则 ctl 变更清单会把同步契约里的 CLI 覆盖当成供应商覆盖去写。
func TestCtldocModelOverrideSourceCLIMatchesTheSyncContract(t *testing.T) {
	assert.Equal(t, syncwire.ModelOverrideSourceCLI, ctldoc.ModelOverrideSourceCLI)
}
