package engine_profile_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/mock_agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func TestListEngineProfileCLIModels(t *testing.T) {
	profile := &engine_profile_entity.EngineProfile{ID: 31, Type: "claudecode", Status: consts.ACTIVE, EnvJSON: "{}"}
	setup := func(t *testing.T) (context.Context, *engineDeviceSvc, *mock_engine_profile_repo.MockEngineProfileRepo, *mock_device_pref_repo.MockCLIPathRepo, *mock_agentruntime.MockCLIModelQuerier) {
		ctx, _, _, svc := setupSvcTest(t)
		ctrl := gomock.NewController(t)
		profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
		paths := mock_device_pref_repo.NewMockCLIPathRepo(ctrl)
		prevProfiles, prevPaths := engine_profile_repo.EngineProfile(), device_pref_repo.CLIPath()
		engine_profile_repo.RegisterEngineProfile(profiles)
		device_pref_repo.RegisterCLIPath(paths)
		t.Cleanup(func() {
			engine_profile_repo.RegisterEngineProfile(prevProfiles)
			device_pref_repo.RegisterCLIPath(prevPaths)
		})
		querier := mock_agentruntime.NewMockCLIModelQuerier(ctrl)
		svc.cliModelQuerier = querier
		return ctx, svc, profiles, paths, querier
	}
	Convey("Given an engine profile pinned on this machine, When listing CLI models, Then the catalog is queried with the profile's settings and this device's CLI path", t, func() {
		ctx, svc, profiles, paths, querier := setup(t)
		profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(profile, nil)
		paths.EXPECT().Find(ctx, "claudecode", devicefp.Carrier("sha256:self")).Return(&device_pref_entity.CLIPathOverride{CLIPath: "/dev/claude"}, nil)
		querier.EXPECT().QueryCLIModels(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req agentruntime.CLIModelQueryRequest) (agentruntime.CLIModelCatalog, error) {
			require.Equal(t, "/dev/claude", req.Backend.CLIPath)
			require.Equal(t, "claudecode", req.Backend.Type)
			require.Equal(t, int64(31), req.Backend.ID, "the cache key and the logs use the profile id")
			return agentruntime.CLIModelCatalog{Models: []agentruntime.CLIModel{{Value: "sonnet"}}, EffectiveValue: "sonnet"}, nil
		})
		withSelfDevice(t)
		got, err := svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 31})
		require.NoError(t, err)
		So(got.Error, ShouldBeEmpty)
		So(got.Models, ShouldHaveLength, 1)
		So(got.EffectiveValue, ShouldEqual, "sonnet")
	})
	// 查询结果按「设备 × 配置」缓存：交出去的是副本，刷新或配置指纹变化时重查，失败不缓存。
	Convey("Given an engine profile on this machine, When querying repeatedly, Then the cache is not poisoned by callers and is invalidated on refresh or config change", t, func() {
		ctx, svc, profiles, paths, querier := setup(t)
		withSelfDevice(t)
		current := *profile
		profiles.EXPECT().FindAnyStatus(ctx, int64(31)).DoAndReturn(func(context.Context, int64) (*engine_profile_entity.EngineProfile, error) {
			p := current
			return &p, nil
		}).AnyTimes()
		paths.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		querier.EXPECT().QueryCLIModels(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, req agentruntime.CLIModelQueryRequest) (agentruntime.CLIModelCatalog, error) {
			require.NotNil(t, req.Backend)
			_, hasDeadline := ctx.Deadline()
			require.True(t, hasDeadline)
			return agentruntime.CLIModelCatalog{Models: []agentruntime.CLIModel{{Value: "sonnet", ModelID: "sonnet-id"}}, EffectiveValue: "sonnet", EffectiveModelID: "sonnet-id"}, nil
		}).Times(3)
		req := &ListEngineProfileCLIModelsRequest{EngineProfileID: 31}
		first, err := svc.ListEngineProfileCLIModels(ctx, req)
		require.NoError(t, err)
		first.Models[0].Value = "must-not-poison-cache"
		cached, err := svc.ListEngineProfileCLIModels(ctx, req)
		require.NoError(t, err)
		So(cached.Models[0].Value, ShouldEqual, "sonnet")
		_, err = svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 31, Refresh: true})
		require.NoError(t, err)
		current.EnvJSON = `{"ANTHROPIC_MODEL":"opus"}`
		changed, err := svc.ListEngineProfileCLIModels(ctx, req)
		require.NoError(t, err)
		So(changed.EffectiveModelID, ShouldEqual, "sonnet-id")
	})
	Convey("Given a failed query, When retrying, Then the original error is returned and not cached", t, func() {
		ctx, svc, profiles, paths, querier := setup(t)
		withSelfDevice(t)
		profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(profile, nil).Times(2)
		paths.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		querier.EXPECT().QueryCLIModels(gomock.Any(), gomock.Any()).Return(agentruntime.CLIModelCatalog{}, errors.New("unsupported initialize")).Times(2)
		for range 2 {
			got, err := svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 31})
			require.NoError(t, err)
			So(got.Error, ShouldContainSubstring, "unsupported initialize")
			So(got.Models, ShouldBeEmpty)
		}
	})
	Convey("Given a profile pinned on another machine, When listing, Then the remote querier runs with that device's path and no local CLI is touched", t, func() {
		ctx, svc, profiles, paths, _ := setup(t)
		remote := mock_agentruntime.NewMockCLIModelQuerier(gomock.NewController(t))
		svc.remoteCLIModelQuerier = remote
		fp := devicefp.Carrier("sha256:remote")
		profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(profile, nil)
		paths.EXPECT().Find(ctx, "claudecode", fp).Return(&device_pref_entity.CLIPathOverride{CLIPath: "/remote/claude"}, nil)
		remote.EXPECT().QueryCLIModels(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req agentruntime.CLIModelQueryRequest) (agentruntime.CLIModelCatalog, error) {
			require.Equal(t, fp, req.Backend.DeviceFingerprint)
			require.Equal(t, "/remote/claude", req.Backend.CLIPath)
			return agentruntime.CLIModelCatalog{Models: []agentruntime.CLIModel{{Value: "remote-only"}}}, nil
		})
		got, err := svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 31, Device: fp})
		require.NoError(t, err)
		So(got.Models[0].Value, ShouldEqual, "remote-only")
	})
	Convey("Given a deleted profile a session is still pinned to, When listing, Then it still answers; an unknown id is rejected", t, func() {
		ctx, svc, profiles, paths, querier := setup(t)
		deleted := *profile
		deleted.Status = consts.DELETE
		profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(&deleted, nil)
		profiles.EXPECT().FindAnyStatus(ctx, int64(99)).Return(nil, nil)
		paths.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		querier.EXPECT().QueryCLIModels(gomock.Any(), gomock.Any()).Return(agentruntime.CLIModelCatalog{}, nil)
		_, err := svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 31})
		require.NoError(t, err)
		_, err = svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 99})
		So(err, ShouldNotBeNil)
		_, err = svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{})
		So(err, ShouldNotBeNil)
	})
}

// withSelfDevice 让本机指纹解析成 sha256:self（本机的 CLI 路径按它查）。
func withSelfDevice(t *testing.T) {
	t.Helper()
	prev := remote_device_svc.Default()
	rd := mock_remote_device_svc.NewMockRemoteDeviceSvc(gomock.NewController(t))
	rd.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	remote_device_svc.SetDefault(rd)
	t.Cleanup(func() { remote_device_svc.SetDefault(prev) })
}

// TestListEngineProfileCLIModels_CacheFingerprint 钉住 CLI 目录缓存的指纹口径：同一份配置
// 命中；改任何一格设置、换设备、换那台设备上的 CLI 路径都会重查；账号默认这类不影响查询的
// 标记不会让它多查一次。
func TestListEngineProfileCLIModels_CacheFingerprint(t *testing.T) {
	profile := &engine_profile_entity.EngineProfile{ID: 31, Type: "claudecode", Status: consts.ACTIVE, EnvJSON: "{}", Name: "Claude Code"}
	ctx, _, _, svc := setupSvcTest(t)
	ctrl := gomock.NewController(t)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	paths := mock_device_pref_repo.NewMockCLIPathRepo(ctrl)
	prevProfiles, prevPaths := engine_profile_repo.EngineProfile(), device_pref_repo.CLIPath()
	engine_profile_repo.RegisterEngineProfile(profiles)
	device_pref_repo.RegisterCLIPath(paths)
	t.Cleanup(func() {
		engine_profile_repo.RegisterEngineProfile(prevProfiles)
		device_pref_repo.RegisterCLIPath(prevPaths)
	})
	withSelfDevice(t)

	current := *profile
	profiles.EXPECT().FindAnyStatus(ctx, int64(31)).DoAndReturn(func(context.Context, int64) (*engine_profile_entity.EngineProfile, error) {
		p := current
		return &p, nil
	}).AnyTimes()
	cliPath := ""
	paths.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string, devicefp.Carrier) (*device_pref_entity.CLIPathOverride, error) {
		if cliPath == "" {
			return nil, nil
		}
		return &device_pref_entity.CLIPathOverride{CLIPath: cliPath}, nil
	}).AnyTimes()

	calls := 0
	querier := mock_agentruntime.NewMockCLIModelQuerier(ctrl)
	querier.EXPECT().QueryCLIModels(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, agentruntime.CLIModelQueryRequest) (agentruntime.CLIModelCatalog, error) {
		calls++
		return agentruntime.CLIModelCatalog{Models: []agentruntime.CLIModel{{Value: "sonnet"}}}, nil
	}).AnyTimes()
	svc.cliModelQuerier = querier
	svc.remoteCLIModelQuerier = querier

	query := func(device devicefp.Carrier) {
		t.Helper()
		_, err := svc.ListEngineProfileCLIModels(ctx, &ListEngineProfileCLIModelsRequest{EngineProfileID: 31, Device: device})
		require.NoError(t, err)
	}

	query("")
	require.Equal(t, 1, calls, "the first query of a profile reaches the CLI")
	query("")
	require.Equal(t, 1, calls, "the same profile hits the cache")

	current.IsAccountDefault = true
	query("")
	require.Equal(t, 1, calls, "the account-default flag is not part of the query, so it must not miss")

	current.EnvJSON = `{"K":"V"}`
	query("")
	require.Equal(t, 2, calls, "a changed setting must miss")

	cliPath = "/other/claude"
	query("")
	require.Equal(t, 3, calls, "a changed CLI path must miss")

	query("sha256:self")
	require.Equal(t, 4, calls, "another device must miss")

	query("sha256:self")
	require.Equal(t, 4, calls, "the same device and settings hit again")
}
