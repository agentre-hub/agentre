package cliprober

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// 清单里每种有 CLI 的运行时都要能探测；没有 CLI 的不该有探测实现。
func TestProbers_CoverExactlyTheRuntimesWithACLI(t *testing.T) {
	for _, r := range engineruntime.All() {
		_, ok := probers[r.ID]
		assert.Equal(t, r.HasCLI(), ok, r.ID)
		_, _, err := ResolveCLIPath(r.ID)
		assert.Equal(t, r.HasCLI(), err == nil, r.ID)
	}
	assert.Len(t, probers, len(engineruntime.WithCLI()))
}
