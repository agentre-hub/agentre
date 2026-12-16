package automation_svc

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// recordingPublisher 记下界面刷新的通知。
type recordingPublisher struct {
	mu  sync.Mutex
	ids []int64
}

func (p *recordingPublisher) AutomationChanged(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ids = append(p.ids, id)
}

// Given 已装配的默认实例 When 接上界面刷新口 Then 变化推给它；没接时静默（不 panic）。
func TestSetPublisher_WiresTheDefaultInstance(t *testing.T) {
	prev := defaultSvc
	t.Cleanup(func() { SetDefault(prev) })
	svc := New().(*automationSvc)
	SetDefault(svc)

	pub := &recordingPublisher{}
	SetPublisher(pub)
	svc.publish(7)
	assert.Equal(t, []int64{7}, pub.ids)

	SetPublisher(nil)
	svc.publish(8)
	assert.Equal(t, []int64{7}, pub.ids, "没接界面时什么都不推")
}
