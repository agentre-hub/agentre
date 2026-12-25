package apphost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// heldClock 让崩溃后的退避停住，直到用例放行。
type heldClock struct {
	waiting chan struct{}
	release chan time.Time
}

func newHeldClock() *heldClock {
	return &heldClock{waiting: make(chan struct{}, 8), release: make(chan time.Time)}
}

func (c *heldClock) Now() time.Time { return time.Now() }
func (c *heldClock) After(time.Duration) <-chan time.Time {
	c.waiting <- struct{}{}
	return c.release
}

func installHelperApp(t *testing.T, mgr *Manager, id, mode string, extra map[string]any) (App, error) {
	t.Helper()
	config := map[string]any{helperModeEnv: map[string]any{"type": "string", "default": mode}}
	for k, v := range extra {
		config[k] = map[string]any{"type": "string", "default": v}
	}
	dir := t.TempDir()
	writeAppManifest(t, dir, map[string]any{
		"id": id, "name": id, "version": "1.0.0", "kind": "program", "run": httpHelperRun(), "config": config,
	})
	return mgr.Install(context.Background(), InstallRequest{Dir: dir})
}

func mustRunning(t *testing.T, mgr *Manager, id string) RunningApp {
	t.Helper()
	running, ok := mgr.Running(id)
	require.True(t, ok)
	return running
}

// Given 运行中的应用，When 查它此刻的进程，Then 凭据就是进程环境里的那一份，至少 256 位；人工
// 重启与崩溃后自动拉起都换一份，不同应用各有各的。
func TestManager_AccessKey_IsNewForEveryStart(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, nil)
	_, err := installHelperApp(t, mgr, "one", modeHTTPServer, nil)
	require.NoError(t, err)
	_, err = installHelperApp(t, mgr, "two", modeHTTPServer, nil)
	require.NoError(t, err)

	first := mustRunning(t, mgr, "one")
	probe := fetchProbe(t, first.Port, "/")
	assert.Equal(t, probe.Env["AGENTRE_APP_ACCESS_KEY"], first.Key.Reveal())
	raw, err := base64.RawURLEncoding.DecodeString(first.Key.Reveal())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(raw)*8, 256)
	assert.Equal(t, first, mustRunning(t, mgr, "one"), "同一个进程查两次是同一份")
	assert.NotEqual(t, first.Key.Reveal(), mustRunning(t, mgr, "two").Key.Reveal())

	_, err = mgr.Restart(context.Background(), "one")
	require.NoError(t, err)
	second := mustRunning(t, mgr, "one")
	assert.NotEqual(t, first, second)
	assert.NotEqual(t, first.Key.Reveal(), second.Key.Reveal())

	triggerCrash(t, second.Port)
	var third RunningApp
	require.Eventually(t, func() bool {
		var ok bool
		third, ok = mgr.Running("one")
		return ok && third != second
	}, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, second.Port, third.Port)
	require.Eventually(t, func() bool { return portInUse(third.Port) }, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, fetchProbe(t, third.Port, "/").Env["AGENTRE_APP_ACCESS_KEY"], third.Key.Reveal())

	_, err = mgr.Stop(context.Background(), "one")
	require.NoError(t, err)
	_, ok := mgr.Running("one")
	assert.False(t, ok)
	_, ok = mgr.Running("missing")
	assert.False(t, ok)
}

// Given 应用崩溃后正在退避，When 别的程序占住了它的端口，Then 退避期间与拉起之后都不认这个端口
// 是应用的；哪怕新进程活着、只是没监听。端口让出来并再次重启后恢复。
func TestManager_Running_NeverVouchesForAPortHeldByAnotherProgram(t *testing.T) {
	clock := newHeldClock()
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) { c.Clock = clock })
	marker := filepath.Join(t.TempDir(), "crashed")
	_, err := installHelperApp(t, mgr, "app", modeHTTPThenHang, map[string]any{helperCrashCountEnv: marker})
	require.NoError(t, err)
	before := mustRunning(t, mgr, "app")

	triggerCrash(t, before.Port)
	<-clock.waiting
	snap, err := mgr.Get("app")
	require.NoError(t, err)
	require.Equal(t, StateRunning, snap.State, "对外状态此时还没变，不能拿它当依据")
	_, ok := mgr.Running("app")
	assert.False(t, ok)

	impostor, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(before.Port)))
	require.NoError(t, err)
	clock.release <- time.Now()
	require.Eventually(t, func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		entry := mgr.apps["app"]
		return entry.state == StateRunning && entry.attempt.proc.Alive()
	}, 10*time.Second, 5*time.Millisecond, "新进程活着")
	_, ok = mgr.Running("app")
	assert.False(t, ok, "端口在启动前就被占着，这一次启动不能认")
	require.NoError(t, impostor.Close())
	_, ok = mgr.Running("app")
	assert.False(t, ok)
}

// Given 应用还没就绪，When 查它此刻的进程，Then 没有。
func TestManager_Running_IsFalseWhileStarting(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) { c.StartTimeout = 300 * time.Millisecond })
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = installHelperApp(t, mgr, "slow", modeHang, nil)
	}()
	for {
		_, ok := mgr.Running("slow")
		assert.False(t, ok)
		select {
		case <-done:
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// Given 取不到随机数，When 启动，Then 应用不会带着空凭据起来。
func TestManager_AccessKey_FailureKeepsTheAppFromStarting(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, nil)
	mgr.newAccessKey = func() (string, error) { return "", errors.New("no randomness") }
	app, err := installHelperApp(t, mgr, "app", modeHTTPServer, nil)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, app.State)
	log, err := mgr.Log("app")
	require.NoError(t, err)
	assert.NotContains(t, log, "ready on")
}

// Given 应用把凭据整串、折行、分两次写、在崩溃信息里打印出来，When 读日志与失败原因，Then 连能用的
// 一半也没有。
func TestManager_AccessKey_NeverReachesLogsOrState(t *testing.T) {
	var keys []string
	mgr, recs, _, _, _ := newTestManager(t, nil)
	mgr.newAccessKey = func() (string, error) {
		key, err := generateAccessKey()
		keys = append(keys, key)
		return key, err
	}
	app, err := installHelperApp(t, mgr, "app", modePrintKey, nil)
	require.NoError(t, err)
	require.Equal(t, StateFailed, app.State)
	require.Len(t, keys, 4)

	log, err := mgr.Log("app")
	require.NoError(t, err)
	require.Contains(t, log, "wrapped=")
	snap, err := json.Marshal(app)
	require.NoError(t, err)
	rec, _ := recs.get("app")
	stored, err := json.Marshal(rec)
	require.NoError(t, err)
	for _, out := range []string{log, string(snap), string(stored)} {
		for _, key := range keys {
			for i := 0; i+12 <= len(key); i++ {
				require.NotContains(t, out, key[i:i+12])
			}
		}
	}
}

// 打印、记日志、序列化带着凭据的结构，都带不出凭据。
func TestAccessKey_IsNotPrintable(t *testing.T) {
	const secret = "super-secret-access-key"
	value := secret
	running := RunningApp{Port: 1, Key: AccessKey{value: &value}}
	type wrapper struct{ inner RunningApp }
	out := make([]string, 0, 40)
	for _, v := range []any{running, &running, running.Key, wrapper{running}, []RunningApp{running}} {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		out = append(out, string(raw))
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			out = append(out, fmt.Sprintf(verb, v))
		}
		core, logs := observer.New(zapcore.DebugLevel)
		zap.New(core).Info("m", zap.Any("v", v))
		entry := logs.All()[0]
		encoded, err := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()).EncodeEntry(entry.Entry, entry.Context)
		require.NoError(t, err)
		out = append(out, encoded.String())
	}
	for _, s := range out {
		assert.NotContains(t, s, secret)
		assert.NotContains(t, s, fmt.Sprintf("%x", secret))
	}
	assert.Equal(t, secret, running.Key.Reveal())
	assert.Empty(t, AccessKey{}.Reveal())
}

func triggerCrash(t *testing.T, port int) {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/crash", port))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
}

// Given 运行中的应用，When 它的清单改了能不能分享而进程没换，Then 已经取到的那一份也答新的值，且
// 仍与新取的相等；清单读不出来按不能分享算。
func TestManager_Running_AnswersWhetherTheAppAllowsSharingRightNow(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, nil)
	installed, err := installHelperApp(t, mgr, "one", modeHTTPServer, nil)
	require.NoError(t, err)
	running := mustRunning(t, mgr, "one")
	assert.True(t, running.Shareable(), "清单没写就可以分享")

	manifest := filepath.Join(installed.Dir, "app.json")
	raw, err := os.ReadFile(manifest) //nolint:gosec // 用例自己写的清单
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	fields["shareable"] = false
	writeAppManifest(t, installed.Dir, fields)
	_, err = mgr.Update(context.Background(), "one", UpdateRequest{})
	require.NoError(t, err)
	assert.False(t, running.Shareable())
	assert.Equal(t, running, mustRunning(t, mgr, "one"))
	assert.True(t, running == mustRunning(t, mgr, "one"), "进程没换")

	fields["shareable"] = true
	writeAppManifest(t, installed.Dir, fields)
	_, err = mgr.Update(context.Background(), "one", UpdateRequest{})
	require.NoError(t, err)
	assert.True(t, running.Shareable())

	mgr.mu.Lock()
	mgr.apps["one"].manifest = nil
	mgr.mu.Unlock()
	assert.False(t, running.Shareable())
	require.NoError(t, mgr.Delete(context.Background(), "one"))
	assert.False(t, running.Shareable())
	assert.False(t, RunningApp{}.Shareable())
}
