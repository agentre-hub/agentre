package engine_profile_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// 引擎类型的校验规则（BackendKind）与 engineruntime 清单必须一一对应。
func TestBackendKinds_MatchTheRuntimeCatalog(t *testing.T) {
	for _, r := range engineruntime.All() {
		kind := KindFor(BackendType(r.ID))
		if assert.NotNil(t, kind, r.ID) {
			assert.Equal(t, r.HasCLI(), kind.AllowsCLIPath(), r.ID)
		}
	}
	assert.Len(t, backendKinds, len(engineruntime.All()))
}
