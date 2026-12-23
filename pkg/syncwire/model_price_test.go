package syncwire_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 自然键在两端各算一次、落在账号库里比较，所以取值本身就是契约：这里逐字钉住。
// 向量 = sha256(provider_key + 0x00 + 整理后的名字) 的十六进制。
func TestModelPriceKey_GivenAPrice_ThenTheKeyIsVerbatim(t *testing.T) {
	assert.Equal(t, "a66410682390b68a33199e92702d2d42a9012d596b2f420ee0c5f0c80459c94f",
		syncwire.ModelPriceKey("relay-main", "claude-opus*"))
}

// 「未绑定供应商」是独立的一个供应商；供应商与名字之间的分界不能被挪动。
func TestModelPriceKey_GivenDifferentPrices_ThenKeysDiffer(t *testing.T) {
	keys := map[string]string{}
	for _, c := range [][2]string{
		{"", "glm-5"}, {"relay", "glm-5"}, {"relay", "glm-5*"}, {"relayg", "lm-5"}, {"relayglm-5", ""},
	} {
		key := syncwire.ModelPriceKey(c[0], c[1])
		assert.LessOrEqual(t, len(key), 128, "放得进 scope_sync_id")
		assert.Empty(t, keys[key], "%v 与 %v 撞键", c, keys[key])
		keys[key] = c[0] + "|" + c[1]
	}
}
