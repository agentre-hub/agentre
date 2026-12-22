package ctlcmd

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// agrctl 能建的引擎类型（帮助与 --type 校验都读 engineTypes）与 engineruntime 清单一致。
func TestEngineTypes_MatchTheRuntimeCatalog(t *testing.T) {
	got, want := make([]string, 0, len(engineTypes)), make([]string, 0, len(engineTypes))
	for _, e := range engineTypes {
		got = append(got, e.name)
	}
	for _, r := range engineruntime.All() {
		want = append(want, r.ID)
	}
	assert.ElementsMatch(t, want, got)
}
