package engine_profile_svc

import (
	"context"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
)

// hermes 的 Server URL 存在 entity 的 config_json 上，只有 service 层显式读写才会
// 进出 DTO。漏了就静默：请求 JSON 里的未知键会被丢掉、item 也不回传，前端表现为
// 「保存后重开是空的」。
// hermes 的 gated 展示字段与 Server URL 一样：只有 service 层显式读写才会进出
// DTO，漏一格就表现为「登录成功、保存后重开又是未登录」。
func TestEngineProfile_GivenHermesAuthDisplayFields_ThenTheyRoundTripThroughDTO(t *testing.T) {
	convey.Convey("Given a hermes engine profile carrying auth display fields", t, func() {
		ctx, m, svc := setupEngineProfileTest(t)

		convey.Convey("创建时写进 entity，并随 item 回到前端", func() {
			m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)
			m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
					assert.Equal(t, "basic", p.HermesAuthProvider)
					assert.Equal(t, "user-7", p.HermesUserID)
					p.ID = 81
					return nil
				})

			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type:               string(engine_profile_entity.TypeHermes),
				Name:               "h-auth",
				HermesURL:          "http://10.0.0.8:9119",
				HermesAuthProvider: "basic",
				HermesUserID:       "user-7",
			})
			require.NoError(t, err)
			assert.Equal(t, "basic", resp.Item.HermesAuthProvider)
			assert.Equal(t, "user-7", resp.Item.HermesUserID)
		})

		convey.Convey("更新时同样落库并回传", func() {
			existing := activeProfile(82, string(engine_profile_entity.TypeHermes), false)
			existing.HermesURL, existing.HermesAuthProvider, existing.HermesUserID = "http://10.0.0.8:9119", "basic", "user-7"
			m.profiles.EXPECT().Find(gomock.Any(), int64(82)).Return(existing, nil)
			m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
					assert.Equal(t, "basic", p.HermesAuthProvider)
					assert.Equal(t, "user-8", p.HermesUserID)
					return nil
				})

			resp, err := svc.Update(ctx, &UpdateEngineProfileRequest{
				ID: 82, Name: "h-auth",
				HermesURL:          "http://10.0.0.8:9119",
				HermesAuthProvider: "basic",
				HermesUserID:       "user-8",
			})
			require.NoError(t, err)
			assert.Equal(t, "basic", resp.Item.HermesAuthProvider)
			assert.Equal(t, "user-8", resp.Item.HermesUserID)
		})
	})
}

func TestEngineProfile_GivenHermesURL_ThenItRoundTripsThroughDTO(t *testing.T) {
	convey.Convey("Given a hermes engine profile carrying a Server URL", t, func() {
		ctx, m, svc := setupEngineProfileTest(t)

		convey.Convey("创建时写进 entity，并随 item 回到前端", func() {
			m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)
			m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
					assert.Equal(t, string(engine_profile_entity.TypeHermes), p.Type)
					assert.Equal(t, "http://127.0.0.1:9119", p.HermesURL)
					p.ID = 77
					return nil
				})

			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type:      string(engine_profile_entity.TypeHermes),
				Name:      "h1",
				HermesURL: "http://127.0.0.1:9119",
			})
			require.NoError(t, err)
			assert.Equal(t, "http://127.0.0.1:9119", resp.Item.HermesURL)
		})

		convey.Convey("ws:// 会在落库前归一成 http://", func() {
			m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)
			m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
					assert.Equal(t, "http://127.0.0.1:9119", p.HermesURL)
					p.ID = 78
					return nil
				})

			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type:      string(engine_profile_entity.TypeHermes),
				Name:      "h1",
				HermesURL: "ws://127.0.0.1:9119",
			})
			require.NoError(t, err)
			assert.Equal(t, "http://127.0.0.1:9119", resp.Item.HermesURL)
		})

		convey.Convey("更新时同样落库", func() {
			m.profiles.EXPECT().Find(gomock.Any(), int64(79)).Return(activeProfile(79, string(engine_profile_entity.TypeHermes), false), nil)
			m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
					assert.Equal(t, "https://hermes.example.com:443", p.HermesURL)
					return nil
				})

			_, err := svc.Update(ctx, &UpdateEngineProfileRequest{
				ID: 79, Name: "h2", HermesURL: "https://hermes.example.com:443",
			})
			require.NoError(t, err)
		})
	})
}
