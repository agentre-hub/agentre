package bgwork_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

func ids(items []bgwork.Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// recorder 记下每次收到的清单。
type recorder struct {
	mu   sync.Mutex
	seen [][]string
}

func (r *recorder) observe(items []bgwork.Item) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, ids(items))
}

func TestBook_ObserveDeliversCurrentThenEveryChange(t *testing.T) {
	var b bgwork.Book
	b.Add(bgwork.Item{ID: "a", Kind: bgwork.Agent})
	var r recorder
	b.Observe(r.observe)

	b.Replace([]bgwork.Item{{ID: "a", Kind: bgwork.Agent}, {ID: "c", Kind: bgwork.Command}})
	b.Remove("a")

	assert.Equal(t, [][]string{{"a"}, {"a", "c"}, {"c"}}, r.seen)
}

func TestBook_UnchangedListsAreNotReported(t *testing.T) {
	var b bgwork.Book
	var r recorder
	b.Observe(r.observe)

	b.Add(bgwork.Item{ID: "a"})
	b.Add(bgwork.Item{ID: "a"})
	b.Remove("missing")
	b.Replace([]bgwork.Item{{ID: "a"}})

	assert.Equal(t, [][]string{{}, {"a"}}, r.seen)
}

// 进程退出:清单清空,迟到的消息不能让它再变成「在跑」。
func TestBook_CloseEmptiesTheListForGood(t *testing.T) {
	var b bgwork.Book
	var r recorder
	b.Observe(r.observe)
	b.Add(bgwork.Item{ID: "a"})

	b.Close()
	b.Add(bgwork.Item{ID: "late"})
	b.Replace([]bgwork.Item{{ID: "late"}})

	assert.Equal(t, [][]string{{}, {"a"}, {}}, r.seen)
	assert.True(t, b.Empty())
}
