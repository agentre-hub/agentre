package claudecode

import (
	"testing"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/backgroundworktest"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

type bookHandle struct {
	*fakeCCHandle
	book *bgwork.Book
}

func (h bookHandle) ObserveBackgroundWork(fn func([]bgwork.Item)) { h.book.Observe(fn) }
func (h bookHandle) HasBackgroundTasks() bool                     { return !h.book.Empty() }

func TestBackgroundWorkContract(t *testing.T) {
	backgroundworktest.Run(t, func(*testing.T) backgroundworktest.Fixture {
		pool := agentruntime.NewCLISessionPool(8)
		book := &bgwork.Book{}
		pool.Put(sessionKey(72), &claudeActive{
			handle: bookHandle{&fakeCCHandle{}, book}, pid: agentruntime.NewProcessID(),
		})
		pool.MarkIdle(sessionKey(72))
		return backgroundworktest.Fixture{Source: &Runtime{cache: pool}, Pool: pool, SessionID: 72, Book: book}
	})
}
