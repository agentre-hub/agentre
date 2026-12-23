package llmcatalog_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

func catalogOf(name string, length int) usagekit.Catalog {
	return usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: name, ContextLength: length}}}
}

func TestCatalogSource_GivenNothingWasFetched_ThenTheBuiltinCatalogAnswers(t *testing.T) {
	assert.Equal(t, builtin.BuiltinCatalog(), llmcatalog.NewCatalogSource().Current())
}

func TestCatalogSource_WhenReplaced_ThenReadersSeeTheNewOneAndListenersHearOnce(t *testing.T) {
	src := llmcatalog.NewCatalogSource()
	var heard []int
	stop := src.OnChange(func() {
		m, _ := src.Current().Context("house-model")
		heard = append(heard, m.Length)
	})

	next := catalogOf("house-model", 700_000)
	src.Replace(next)
	src.Replace(catalogOf("house-model", 700_000)) // 每小时取一次,多半没变:不打扰界面。
	assert.Equal(t, []int{700_000}, heard, "通知到达时读到的已经是新的一份")

	next.Models[0].ContextLength = 1
	m, _ := src.Current().Context("house-model")
	assert.Equal(t, 700_000, m.Length, "调用方之后改自己那份不影响已经换上的")

	stop()
	src.Replace(catalogOf("house-model", 800_000))
	assert.Len(t, heard, 1)
}

func TestCatalogSource_WhenReadAndReplacedConcurrently_ThenEveryReadIsWholeCatalog(t *testing.T) {
	src := llmcatalog.NewCatalogSource()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 50 {
				src.Replace(catalogOf("m", 1000*(i+1)))
				assert.Len(t, src.Current().Models, 1)
			}
		})
	}
	wg.Wait()
}

func TestContextWindow_TheUsersNumberComesFirstThenTheCurrentCatalogThenUnknown(t *testing.T) {
	assert.Equal(t, 600_000, llmcatalog.ContextWindow(600_000, "glm-5.4"), "用户填的优先于资料")
	assert.Equal(t, 1_000_000, llmcatalog.ContextWindow(0, "glm-5.4"), "不再按前缀认成 glm-5")
	assert.Equal(t, 200_000, llmcatalog.ContextWindow(0, "anthropic/claude-haiku-4-5-20251001"))
	assert.Equal(t, 1_000_000, llmcatalog.ContextWindow(0, "some-relay-model[1m]"))
	assert.Equal(t, 300_000, llmcatalog.ContextWindow(300_000, "some-relay-model[1m]"), "[1m] 只在从资料取值时算数")
	assert.Zero(t, llmcatalog.ContextWindow(0, "glm-5.9"), "不知道就是不知道,不猜")
	assert.Zero(t, llmcatalog.ContextWindow(0, ""))

	src := llmcatalog.Default()
	was := src.Current()
	t.Cleanup(func() { src.Replace(was) })
	src.Replace(catalogOf("glm-*", 123_000))
	assert.Equal(t, 123_000, llmcatalog.ContextWindow(0, "glm-5.4"))
	assert.Equal(t, 600_000, llmcatalog.ContextWindow(600_000, "glm-5.4"))
}
