package syncwire_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
)

// 共用样例解进类型再编回去逐字节相同:键名、次序与 omitempty 都是线上契约,金额不走样。
func TestModelCatalog_GoldenRoundTripsByteForByte(t *testing.T) {
	assert.Equal(t, "/v1/model-catalog", syncwire.PathModelCatalog)
	assert.Equal(t, "revision", syncwire.ModelCatalogRevisionParam)

	for _, golden := range []string{syncwiretest.ModelCatalog, syncwiretest.ModelCatalogUnchanged} {
		var got syncwire.ModelCatalog
		dec := json.NewDecoder(strings.NewReader(golden))
		dec.DisallowUnknownFields()
		require.NoError(t, dec.Decode(&got))
		again, err := json.Marshal(got)
		require.NoError(t, err)
		assert.Equal(t, golden, string(again))
	}
}
