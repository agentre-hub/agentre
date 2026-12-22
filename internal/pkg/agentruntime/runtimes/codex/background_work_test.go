package codex

import (
	"testing"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/backgroundworktest"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/pkg/codex"
)

type bookWorker struct{ *bgwork.Book }

func (w bookWorker) ObserveBackgroundWork(fn func([]bgwork.Item)) { w.Observe(fn) }
func (w bookWorker) HasBackgroundWork() bool                      { return !w.Empty() }

func TestBackgroundWorkContract(t *testing.T) {
	backgroundworktest.Run(t, func(*testing.T) backgroundworktest.Fixture {
		pool := agentruntime.NewCLISessionPool(8)
		book := &bgwork.Book{}
		pool.Put(sessionKey(72), &cxClientAdapter{
			client: codex.New(), work: bookWorker{book}, pid: agentruntime.NewProcessID(),
		})
		pool.MarkIdle(sessionKey(72))
		return backgroundworktest.Fixture{Source: NewWithPool(pool), Pool: pool, SessionID: 72, Book: book}
	})
}
