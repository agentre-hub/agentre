package fakes

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	fakert "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/fake"
)

func TestSteerableFake_QueuesAndCancelsDuringActiveTurn(t *testing.T) {
	rt := newSteerableFake(fakert.New())
	ctx := context.Background()

	// 无活跃轮时透传 ErrNoActiveTurn，保持自主续轮分支语义不变。
	if err := steerErr(rt.Steer(ctx, 42, agentruntime.SteerRequest{QueuedID: "q-0", Text: "idle"})); err != agentruntime.ErrNoActiveTurn {
		t.Fatalf("Steer without active turn = %v, want ErrNoActiveTurn", err)
	}

	// 启动一轮慢速 fake 轮次，保证有活跃轮，再排队与撤回。
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, _, err := rt.Run(runCtx, agentruntime.RunRequest{
		SessionID: 42,
		UserText:  "e2e-tool-permission:Bash",
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	<-events // 等待 ToolPermissionRequest 阻塞

	if err := steerErr(rt.Steer(ctx, 42, agentruntime.SteerRequest{QueuedID: "q-1", Text: "queued comment"})); err != nil {
		t.Fatalf("Steer during active turn = %v, want nil", err)
	}
	removed, err := rt.CancelSteer(ctx, 42, "q-1")
	if err != nil {
		t.Fatalf("CancelSteer = %v, want nil", err)
	}
	if len(removed) != 1 || removed[0] != "q-1" {
		t.Fatalf("CancelSteer removed = %v, want [q-1]", removed)
	}
	if _, err := rt.CancelSteer(ctx, 42, "q-1"); err != agentruntime.ErrSteerNotFound {
		t.Fatalf("second CancelSteer = %v, want ErrSteerNotFound", err)
	}
}

func steerErr(_ agentruntime.SteerReceipt, err error) error { return err }
