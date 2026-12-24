package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// startingRunner 的一轮还在起步：第一条插话要等引擎接下这一轮才有去处。
type startingRunner struct {
	*pacedRunner
	began chan struct{}
	taken chan string
}

func (r *startingRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	if req.Text == "BANANA" {
		<-r.began
	}
	r.taken <- req.Text
	return agentruntime.SteerReceipt{}, nil
}

// Given agentred 上的一轮还在起步，对端的第一条插话正等着引擎接下它，When 后面又到了两条，
// Then 引擎按到达 agentred 的先后收到它们。
func TestIntegration_SteersReachTheEngineInTheOrderTheyArrived(t *testing.T) {
	rig := bootRemoteRig(t, nil)
	rt := &startingRunner{pacedRunner: newPacedRunner(), began: make(chan struct{}), taken: make(chan string, 3)}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
	events, _ := rig.startRun(t, 812)

	accepted := make(chan error, 3)
	for _, text := range []string{"BANANA", "CHERRY", "DATE"} {
		go func() {
			accepted <- steerErr(rig.runner.Steer(t.Context(), 812, agentruntime.SteerRequest{QueuedID: text, Text: text}))
		}()
		time.Sleep(50 * time.Millisecond)
	}
	close(rt.began)
	for range 3 {
		require.NoError(t, <-accepted)
	}
	assert.Equal(t, []string{"BANANA", "CHERRY", "DATE"}, []string{<-rt.taken, <-rt.taken, <-rt.taken})
	close(rt.events)
	drainRuntimeEvents(t, events, 5*time.Second)
}
