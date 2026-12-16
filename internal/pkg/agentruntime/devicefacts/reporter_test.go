package devicefacts_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// scriptedFacts 每次采集交出当前的 version(测试改它来模拟「本机探测结果变了」),
// 采集时刻逐次递增 —— 时刻变了而内容没变,不该被当成变化。
type scriptedFacts struct {
	mu       sync.Mutex
	version  string
	calls    int
	err      error
	uploads  []syncwire.DeviceFactsReport
	uploadOK bool
}

func (s *scriptedFacts) collect(context.Context) (syncwire.DeviceFactsReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return syncwire.DeviceFactsReport{}, s.err
	}
	return syncwire.DeviceFactsReport{
		CollectedAt: int64(1000 + s.calls),
		Runtimes:    []syncwire.RuntimeFact{{Runtime: "claudecode", Found: true, Version: s.version}},
	}, nil
}

func (s *scriptedFacts) upload(_ context.Context, report *syncwire.DeviceFactsReport) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploads = append(s.uploads, *report)
	if !s.uploadOK {
		return errors.New("404 page not found")
	}
	return nil
}

func TestReporter(t *testing.T) {
	Convey("Reporter 决定什么时候把设备情况交给 server", t, func() {
		ctx := context.Background()
		facts := &scriptedFacts{version: "2.1.0", uploadOK: true}
		r := devicefacts.NewReporter(facts.collect, facts.upload)

		Convey("Given 连上账号中继, When Connected, Then 重新探测并整份上报", func() {
			So(r.Connected(ctx), ShouldBeNil)
			So(facts.uploads, ShouldHaveLength, 1)
			Convey("When 再连一次而内容没变, Then 照样整份上报(连上就报一次全量)", func() {
				So(r.Connected(ctx), ShouldBeNil)
				So(facts.uploads, ShouldHaveLength, 2)
			})
		})

		Convey("Given 已经报过, When 检查变化而探测结果相同, Then 不发请求", func() {
			So(r.Connected(ctx), ShouldBeNil)
			So(r.CheckForChange(ctx), ShouldBeNil)
			So(facts.uploads, ShouldHaveLength, 1)
			So(facts.calls, ShouldEqual, 2)

			Convey("When 本机探测结果变了, Then 报一次", func() {
				facts.version = "2.2.0"
				So(r.CheckForChange(ctx), ShouldBeNil)
				So(facts.uploads, ShouldHaveLength, 2)
				So(facts.uploads[1].Runtimes[0].Version, ShouldEqual, "2.2.0")
			})
		})

		Convey("Given 用户点了刷新, When Refresh 而内容没变, Then 仍然立即重探并上报,并交回这份新情况", func() {
			So(r.Connected(ctx), ShouldBeNil)
			report, err := r.Refresh(ctx)
			So(err, ShouldBeNil)
			So(facts.uploads, ShouldHaveLength, 2)
			So(report.CollectedAt, ShouldEqual, facts.uploads[1].CollectedAt)
		})

		Convey("Given 上报失败, When Refresh, Then 刚探到的情况照样交回且不报错(界面要显示它)", func() {
			facts.uploadOK = false
			report, err := r.Refresh(ctx)
			So(err, ShouldBeNil)
			So(report.Runtimes[0].Version, ShouldEqual, "2.1.0")
			So(facts.uploads, ShouldHaveLength, 1)
		})

		Convey("Given 探测失败, When Refresh, Then 报错", func() {
			facts.err = errors.New("db down")
			_, err := r.Refresh(ctx)
			So(err, ShouldNotBeNil)
		})

		Convey("Given server 还没有这个端点(404)或够不着, When 上报失败, Then 返回错误、最新情况照样记下,下一次检查变化时重试", func() {
			facts.uploadOK = false
			So(r.Connected(ctx), ShouldNotBeNil)
			latest, ok := r.Latest()
			So(ok, ShouldBeTrue)
			So(latest.Runtimes[0].Version, ShouldEqual, "2.1.0")

			facts.uploadOK = true
			So(r.CheckForChange(ctx), ShouldBeNil)
			So(facts.uploads, ShouldHaveLength, 2)
			Convey("Then 成功之后同样的内容不再重发", func() {
				So(r.CheckForChange(ctx), ShouldBeNil)
				So(facts.uploads, ShouldHaveLength, 2)
			})
		})

		Convey("Given 探测失败, When 检查变化, Then 报错、不上报、保留上一份", func() {
			So(r.Connected(ctx), ShouldBeNil)
			facts.err = errors.New("db down")
			So(r.CheckForChange(ctx), ShouldNotBeNil)
			So(facts.uploads, ShouldHaveLength, 1)
			latest, ok := r.Latest()
			So(ok, ShouldBeTrue)
			So(latest.Runtimes[0].Version, ShouldEqual, "2.1.0")
		})

		Convey("Given 此刻报不了(未登录账号), When 周期检查变化, Then 不探测也不上报 —— 没人收的探测是白起一批子进程", func() {
			loggedIn := false
			gated := devicefacts.NewReporter(facts.collect, facts.upload, devicefacts.WithUploadGate(func() bool { return loggedIn }))
			So(gated.CheckForChange(ctx), ShouldBeNil)
			So(facts.calls, ShouldEqual, 0)
			So(facts.uploads, ShouldBeEmpty)
			Convey("When 登录之后再检查, Then 照常探测并上报", func() {
				loggedIn = true
				So(gated.CheckForChange(ctx), ShouldBeNil)
				So(facts.uploads, ShouldHaveLength, 1)
			})
			Convey("When 用户点刷新, Then 门关着也照样重探(界面要看),只是不上报", func() {
				report, err := gated.Refresh(ctx)
				So(err, ShouldBeNil)
				So(report.Runtimes, ShouldHaveLength, 1)
				So(facts.uploads, ShouldBeEmpty)
			})
		})

		Convey("Given 宿主没有上报口(未接 server), When 刷新, Then 只探测不上报", func() {
			local := devicefacts.NewReporter(facts.collect, nil)
			report, err := local.Refresh(ctx)
			So(err, ShouldBeNil)
			So(report.Runtimes[0].Version, ShouldEqual, "2.1.0")
			So(facts.uploads, ShouldBeEmpty)
		})

		Convey("Given 从没探测过, When Current, Then 当场探测一次;之后交回记下的那份", func() {
			_, ok := r.Latest()
			So(ok, ShouldBeFalse)
			first, err := r.Current(ctx)
			So(err, ShouldBeNil)
			second, err := r.Current(ctx)
			So(err, ShouldBeNil)
			So(second, ShouldResemble, first)
			So(facts.calls, ShouldEqual, 1)
			So(facts.uploads, ShouldBeEmpty)
		})
	})
}

func TestReporter_NotifyFastChange_DebouncesRebuildsOnlyPluginsAppsAndSkipsWhenEmptyOrUnchanged(t *testing.T) {
	ctx := context.Background()

	var collectCalls atomic.Int32
	var mu sync.Mutex
	var uploads []syncwire.DeviceFactsReport
	curApps := []syncwire.DeviceApp{{ID: "app-1", State: syncwire.AppStateStopped}}
	curPlugins := []syncwire.DevicePlugin{{SyncID: "plg-1", State: syncwire.PluginStateReady}}

	r := devicefacts.NewReporter(
		func(context.Context) (syncwire.DeviceFactsReport, error) {
			collectCalls.Add(1)
			mu.Lock()
			apps := append([]syncwire.DeviceApp(nil), curApps...)
			plugins := append([]syncwire.DevicePlugin(nil), curPlugins...)
			mu.Unlock()
			return syncwire.DeviceFactsReport{
				Runtimes: []syncwire.RuntimeFact{{Runtime: "claude", Version: "2.1.0"}},
				Plugins:  plugins,
				Apps:     apps,
			}, nil
		},
		func(_ context.Context, rep *syncwire.DeviceFactsReport) error {
			mu.Lock()
			uploads = append(uploads, *rep)
			mu.Unlock()
			return nil
		},
		devicefacts.WithFastSections(
			func(context.Context) []syncwire.DevicePlugin {
				mu.Lock()
				defer mu.Unlock()
				return append([]syncwire.DevicePlugin(nil), curPlugins...)
			},
			func(context.Context) []syncwire.DeviceApp {
				mu.Lock()
				defer mu.Unlock()
				return append([]syncwire.DeviceApp(nil), curApps...)
			},
		),
		devicefacts.WithFastDebounce(25*time.Millisecond),
	)

	// 1. No report yet -> NotifyFastChange must do nothing (no collect, no upload).
	r.NotifyFastChange()
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, int32(0), collectCalls.Load())
	mu.Lock()
	assert.Empty(t, uploads)
	mu.Unlock()

	// 2. Establish initial report via Connected.
	require.NoError(t, r.Connected(ctx))
	assert.Equal(t, int32(1), collectCalls.Load())
	mu.Lock()
	require.Len(t, uploads, 1)
	mu.Unlock()

	// 3. Mutate app state (including pending agent access) and fire 3 rapid notifications -> debounced to 1 upload, no collect.
	mu.Lock()
	curApps = []syncwire.DeviceApp{{
		ID:          "app-1",
		State:       syncwire.AppStateRunning,
		AgentAccess: &syncwire.DeviceAppAgentAccess{Pending: true},
	}}
	mu.Unlock()

	r.NotifyFastChange()
	r.NotifyFastChange()
	r.NotifyFastChange()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(uploads) == 2
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, int32(1), collectCalls.Load(), "fast update must not re-run full CLI collect")

	mu.Lock()
	last := uploads[len(uploads)-1]
	mu.Unlock()
	require.Len(t, last.Apps, 1)
	assert.Equal(t, syncwire.AppStateRunning, last.Apps[0].State)
	require.NotNil(t, last.Apps[0].AgentAccess)
	assert.True(t, last.Apps[0].AgentAccess.Pending)
	assert.Equal(t, "2.1.0", last.Runtimes[0].Version, "runtimes from latest report must be preserved")

	// 4. Notify again with no content change -> must not upload.
	r.NotifyFastChange()
	time.Sleep(70 * time.Millisecond)
	mu.Lock()
	assert.Len(t, uploads, 2, "unchanged plugins/apps must not trigger another upload")
	mu.Unlock()
}

// Given 轻量上报采集返回的插件原因或应用图标超出 server 接收上限，When NotifyFastChange 触发上报，
// Then fastUpdateAndUpload 与 Collect 一样先做 Sanitize 截断/省略，避免整份报告被 server 拒收或指纹漂移。
func TestReporter_NotifyFastChange_SanitizesOversizedPluginsAndApps(t *testing.T) {
	ctx := context.Background()

	var mu sync.Mutex
	var uploads []syncwire.DeviceFactsReport
	oversizedReason := strings.Repeat("x", devicefacts.MaxFactReasonBytes+200)
	oversizedIcon := "data:image/png;base64," + strings.Repeat("A", devicefacts.MaxFactAppIconBytes+100)

	rawPlugins := []syncwire.DevicePlugin{{
		SyncID: "plg-1",
		State:  syncwire.PluginStateFailed,
		Reason: oversizedReason,
	}}
	rawApps := []syncwire.DeviceApp{{
		ID:    "app-1",
		State: syncwire.AppStateRunning,
		Icon:  oversizedIcon,
	}}

	r := devicefacts.NewReporter(
		func(context.Context) (syncwire.DeviceFactsReport, error) {
			return syncwire.DeviceFactsReport{
				Plugins: devicefacts.SanitizeDevicePlugins([]syncwire.DevicePlugin{{SyncID: "plg-1", State: syncwire.PluginStateReady}}),
				Apps:    devicefacts.SanitizeDeviceApps(rawApps),
			}, nil
		},
		func(_ context.Context, rep *syncwire.DeviceFactsReport) error {
			mu.Lock()
			uploads = append(uploads, *rep)
			mu.Unlock()
			return nil
		},
		devicefacts.WithFastSections(
			func(context.Context) []syncwire.DevicePlugin { return rawPlugins },
			func(context.Context) []syncwire.DeviceApp { return rawApps },
		),
		devicefacts.WithFastDebounce(20*time.Millisecond),
	)

	require.NoError(t, r.Connected(ctx))
	r.NotifyFastChange()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(uploads) == 2
	}, time.Second, 10*time.Millisecond)

	mu.Lock()
	last := uploads[1]
	mu.Unlock()
	require.Len(t, last.Plugins, 1)
	assert.LessOrEqual(t, len(last.Plugins[0].Reason), devicefacts.MaxFactReasonBytes, "fast report must truncate oversized plugin reason")
	require.Len(t, last.Apps, 1)
	assert.Empty(t, last.Apps[0].Icon, "fast report must omit oversized app icon")
}
