package remote_device_watcher_svc

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// recordSpy 记下 watcher 在一次成功心跳后交给 recorder 的东西。
//
// 用包内测试而不是 _test 包:心跳循环里那次 health.ping 需要一条活的传输才跑得起来,
// 而这一层要验的只是「应答里的哪些字段被记了下来」—— 把应答到缓存的翻译单独拿出来验,
// 比为它撑起一条真连接更贴近它自己的失败模式。
type recordSpy struct {
	mu       sync.Mutex
	version  string
	commit   string
	builds   int
	os       string
	oses     int
	provider []ProviderSummary
}

func (s *recordSpy) RecordDeviceProviders(_ int64, ps []ProviderSummary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.provider = ps
}

func (s *recordSpy) RecordDeviceBuild(_ int64, version, commit string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version, s.commit = version, commit
	s.builds++
}

func (s *recordSpy) RecordDeviceOS(_ int64, os string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.os = os
	s.oses++
}

// 设备行显示的版本必须是远端此刻真在跑的那一个,来源只有 health.ping 的自报字段
// （决策 4）。翻译丢掉其中任何一个,界面就只能退回「不知道」——而短 commit 一旦丢掉,
// 本地构建会被当成发布构建劝升(决策 5)。
func TestRecordHealth_GivenSelfReportedBuild_WhenRecording_ThenBothFieldsReachTheCache(t *testing.T) {
	Convey("health.ping 的自报构建标识落进缓存", t, func() {
		Convey("发布构建:版本号与短 commit 原样记下", func() {
			spy := &recordSpy{}

			recordHealth(spy, 7, &agentrewire.HealthPingResponse{
				DaemonVersion: "0.5.2",
				DaemonCommit:  "a1b2c3d",
			})

			So(spy.version, ShouldEqual, "0.5.2")
			So(spy.commit, ShouldEqual, "a1b2c3d")
		})

		Convey("非发布构建:短 commit 是空串,照样记 —— 它正是「开发构建」的判据", func() {
			spy := &recordSpy{}

			recordHealth(spy, 7, &agentrewire.HealthPingResponse{DaemonVersion: "1.0.0"})

			So(spy.builds, ShouldEqual, 1)
			So(spy.version, ShouldEqual, "1.0.0")
			So(spy.commit, ShouldEqual, "")
		})

		Convey("没报这两个字段:记成空,界面据此什么都不说", func() {
			spy := &recordSpy{}

			recordHealth(spy, 7, &agentrewire.HealthPingResponse{})

			So(spy.builds, ShouldEqual, 1)
			So(spy.version, ShouldEqual, "")
		})

		Convey("daemon 报了系统(GOOS/GOARCH):原样记下,未登录时设备行据此显示系统", func() {
			spy := &recordSpy{}

			recordHealth(spy, 7, &agentrewire.HealthPingResponse{Os: "linux/amd64"})

			So(spy.oses, ShouldEqual, 1)
			So(spy.os, ShouldEqual, "linux/amd64")
		})

		Convey("没报系统:记成空,而不是留着上一台的值", func() {
			spy := &recordSpy{os: "stale"}

			recordHealth(spy, 7, &agentrewire.HealthPingResponse{})

			So(spy.oses, ShouldEqual, 1)
			So(spy.os, ShouldEqual, "")
		})

		Convey("没有 recorder(单测里不关心缓存)不炸", func() {
			So(func() { recordHealth(nil, 7, &agentrewire.HealthPingResponse{}) }, ShouldNotPanic)
		})
	})
}

// otherProtocolInternal 与 protocol_error_test.go 的 otherProtocol 同理：从当前版本派生、
// 必然不等于它的对端版本。
var otherProtocolInternal = "1" + wireversion.Protocol

// 心跳与重连是设备行 lastError 的常驻写者:refresh.go 把握手被拒落成
// protocol_mismatch,下一次心跳若把它盖成 "dial_failed:…",设备面板上那条
// 「两端版本不一致」的强提示活不过几秒 —— 用户看到的是一句泛泛的连接失败,
// 被指去查网络与端口,而真正要做的是让两端使用同一版本。
func TestClassifyMessage_GivenAProtocolRejection_ThenKeepsItsOwnCode(t *testing.T) {
	Convey("协议层的拒绝不折进 dial_failed", t, func() {
		Convey("版本对不上:带上对端报来的版本", func() {
			So(classifyMessage(client.PeerProtocolVersionError(otherProtocolInternal)), ShouldEqual, "protocol_mismatch:"+otherProtocolInternal)
		})

		Convey("对端没报版本", func() {
			So(classifyMessage(client.PeerProtocolVersionError("")), ShouldEqual, "protocol_mismatch")
		})

		Convey("直连与中转都失败时,版本不一致那一条不被网络错误盖掉", func() {
			err := errors.Join(errors.New("connection refused"), client.PeerProtocolVersionError(otherProtocolInternal))

			So(classifyMessage(err), ShouldEqual, "protocol_mismatch:"+otherProtocolInternal)
		})

		Convey("压根不认识这套协议", func() {
			err := errors.New("remote agentred speaks no agentre protobuf protocol")

			So(classifyMessage(err), ShouldEqual, "protocol_unsupported")
		})

		Convey("包着一层上下文也认得出来", func() {
			err := fmt.Errorf("open ws://lab/rpc: %w", client.PeerProtocolVersionError(otherProtocolInternal))

			So(classifyMessage(err), ShouldEqual, "protocol_mismatch:"+otherProtocolInternal)
		})

		Convey("真的网络失败仍旧是 dial_failed", func() {
			So(classifyMessage(errors.New("connection refused")), ShouldEqual, "dial_failed:connection refused")
		})
	})
}
