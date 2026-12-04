package cliprober

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// Given agent 收尾已经开始, When 探测 agy, Then 不再起 agy 进程,如实报出收尾拒绝。
func TestProbeAntigravity_GivenAgentShutdownBegun_ThenProbeIsRefusedWithoutStartingAgy(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	bin := writeExecutable(t, t.TempDir(), "agy", `: > "`+marker+`"; echo 1.5.16`)
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
	cliprocess.BeginShutdown()

	_, err := Probe(context.Background(), ProbeRequest{Type: "antigravity", CLIPath: bin})

	require.ErrorIs(t, err, cliprocess.ErrShuttingDown)
	time.Sleep(50 * time.Millisecond)
	assert.NoFileExists(t, marker)
}

// Given 一次 agy 探测正在跑, When agent 收尾, Then 它和其他 agent 进程一起收到 SIGTERM 并结束。
func TestProbeAntigravity_GivenProbeRunning_WhenAgentShutdown_ThenAgyIsTerminated(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	bin := writeExecutable(t, dir, "agy", `trap 'exit 0' TERM; : > "`+ready+`"; while :; do sleep 0.05; done`)
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
	probed := make(chan error, 1)
	go func() {
		_, err := Probe(context.Background(), ProbeRequest{Type: "antigravity", CLIPath: bin})
		probed <- err
	}()
	require.Eventually(t, func() bool { return fileExists(ready) }, 5*time.Second, 5*time.Millisecond)

	cliprocess.TerminateAll(context.Background())

	select {
	case err := <-probed:
		assert.Error(t, err, "被收尾打断的探测不算成功")
	case <-time.After(3 * time.Second):
		t.Fatal("收尾后 agy 探测仍在跑")
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
