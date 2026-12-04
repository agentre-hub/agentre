package agentruntime

import (
	"sync"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

func TestNewProcessID(t *testing.T) {
	Convey("Given agent processes started one after another, When each gets its identity, Then a later process has a larger, never-zero id", t, func() {
		first := NewProcessID()
		second := NewProcessID()
		So(first, ShouldNotEqual, ProcessID(0))
		So(second, ShouldBeGreaterThan, first)
	})

	Convey("Given processes started concurrently, When each gets its identity, Then no two share one", t, func() {
		const n = 64
		ids := make(chan ProcessID, n)
		var wg sync.WaitGroup
		for range n {
			wg.Go(func() { ids <- NewProcessID() })
		}
		wg.Wait()
		close(ids)
		seen := map[ProcessID]bool{}
		for id := range ids {
			So(seen[id], ShouldBeFalse)
			seen[id] = true
		}
		So(seen, ShouldHaveLength, n)
	})
}
