package device_facts_svc

import (
	"context"
	"errors"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func profile(syncID, typ string, mutate func(*engine_profile_entity.EngineProfile)) *engine_profile_entity.EngineProfile {
	p := &engine_profile_entity.EngineProfile{Type: typ, SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID}}
	if mutate != nil {
		mutate(p)
	}
	return p
}

func TestSelfEngines(t *testing.T) {
	Convey("本机情况核对的是账号下的活引擎配置", t, func() {
		ctx := context.Background()
		ctrl := gomock.NewController(t)
		repo := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
		engine_profile_repo.RegisterEngineProfile(repo)

		Convey("Given 各类引擎配置, Then 交出它们的同步标识、类型与本机核对要用的 ACP 命令 / Hermes 地址", func() {
			repo.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{
				profile("acp-1", "acp", func(p *engine_profile_entity.EngineProfile) { p.ACPCommand = "gemini" }),
				profile("hermes-1", "hermes", func(p *engine_profile_entity.EngineProfile) { p.HermesURL = "http://h:8642" }),
				profile("openclaw-1", "openclaw", func(p *engine_profile_entity.EngineProfile) { p.OpenClawGatewayURL = "wss://gw:18789" }),
				profile("claude-1", "claudecode", nil),
				profile("", "acp", nil), // 还没有同步标识的配置无从对应,不报
			}, nil)
			engines, err := selfEngines(ctx)
			So(err, ShouldBeNil)
			So(engines, ShouldResemble, []devicefacts.Engine{
				{SyncID: "acp-1", Runtime: "acp", ACPCommand: "gemini"},
				{SyncID: "hermes-1", Runtime: "hermes", HermesURL: "http://h:8642"},
				{SyncID: "openclaw-1", Runtime: "openclaw", OpenClawGatewayURL: "wss://gw:18789"},
				{SyncID: "claude-1", Runtime: "claudecode"},
			})
		})
		Convey("Given 读不出, Then 报错", func() {
			repo.EXPECT().List(gomock.Any()).Return(nil, errors.New("db down"))
			_, err := selfEngines(ctx)
			So(err, ShouldNotBeNil)
		})
	})
}

func TestSelfCLIOverrides(t *testing.T) {
	Convey("本机的运行时探测用这台设备上的 CLI 路径覆盖", t, func() {
		ctx := context.Background()
		ctrl := gomock.NewController(t)
		repo := mock_device_pref_repo.NewMockCLIPathRepo(ctrl)
		device_pref_repo.RegisterCLIPath(repo)
		const self devicefp.Carrier = "sha256:self"

		Convey("Then 只取本机那几行,按运行时类型", func() {
			repo.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.CLIPathOverride{
				{RuntimeType: "claudecode", DeviceFingerprint: self, CLIPath: "/opt/claude"},
				{RuntimeType: "codex", DeviceFingerprint: "sha256:other", CLIPath: "/other/codex"},
			}, nil)
			So(selfCLIOverrides(ctx, self), ShouldResemble, map[string]string{"claudecode": "/opt/claude"})
		})
		Convey("Given 读不出覆盖, Then 按没有覆盖走 PATH", func() {
			repo.EXPECT().List(gomock.Any()).Return(nil, errors.New("db down"))
			So(selfCLIOverrides(ctx, self), ShouldBeEmpty)
		})
	})
}

func TestAccountScopedUpload(t *testing.T) {
	Convey("上报给 server 的项目路径只取账号那一份,不论这一份情况里显示的是什么", t, func() {
		ctx := context.Background()
		var sent *syncwire.DeviceFactsReport
		upload := func(_ context.Context, r *syncwire.DeviceFactsReport) error { sent = r; return nil }
		shown := syncwire.DeviceFactsReport{LocalPaths: []syncwire.LocalPathItem{
			{ProjectSyncID: "mine", Path: "/Users/me/mine"},
			{ProjectSyncID: "earlier-account", Path: "/Users/me/earlier"},
		}}

		Convey("Given 账号那一份只有本账号的行, Then 只报它们,显示用的那份不被改动", func() {
			scoped := accountScopedUpload(upload, func(context.Context) ([]syncwire.LocalPathItem, error) {
				return []syncwire.LocalPathItem{{ProjectSyncID: "mine", Path: "/Users/me/mine"}}, nil
			})
			So(scoped(ctx, &shown), ShouldBeNil)
			So(sent.LocalPaths, ShouldResemble, []syncwire.LocalPathItem{{ProjectSyncID: "mine", Path: "/Users/me/mine"}})
			So(shown.LocalPaths, ShouldHaveLength, 2)
		})
		Convey("Given 没有账号那一份的来源, Then 一条路径都不报", func() {
			So(accountScopedUpload(upload, nil)(ctx, &shown), ShouldBeNil)
			So(sent.LocalPaths, ShouldBeEmpty)
			So(sent.LocalPaths, ShouldNotBeNil)
		})
		Convey("Given 读不出账号那一份, Then 不报并交回错误", func() {
			sent = nil
			err := accountScopedUpload(upload, func(context.Context) ([]syncwire.LocalPathItem, error) {
				return nil, errors.New("db down")
			})(ctx, &shown)
			So(err, ShouldNotBeNil)
			So(sent, ShouldBeNil)
		})
		Convey("Given 宿主不上报, Then 仍是不上报", func() {
			So(accountScopedUpload(nil, nil), ShouldBeNil)
		})
	})
}
