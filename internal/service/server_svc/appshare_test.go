package server_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

func TestAppShareClient(t *testing.T) {
	Convey("未登录时不发任何请求，统一交回 ErrNotLoggedIn", t, func() {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		client, ok := svc.(server_svc.AppShareClient)
		So(ok, ShouldBeTrue)
		mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).Times(6)

		_, err := client.ListAppShares(context.Background())
		So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		_, err = client.GetAppShareByRef(context.Background(), "web", "wa-1", "")
		So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		_, err = client.OpenAppShare(context.Background(), server_svc.AppShareOpenRequest{Kind: "web", Ref: "wa-1", HTML: "<p>hi</p>"})
		So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		_, err = client.UpdateAppShare(context.Background(), 1, server_svc.AppShareUpdateRequest{})
		So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		_, err = client.UpdateAppShareContent(context.Background(), 1, "<p>v2</p>")
		So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		err = client.DeleteAppShare(context.Background(), 1)
		So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		So(called, ShouldBeFalse)
	})

	Convey("已登录：完成分享 CRUD（列举 / 按引用查 / 开启 / 更新 / 更新网页内容 / 删除）", t, func() {
		var seen []string
		var lastBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.RequestURI())
			raw, _ := io.ReadAll(r.Body)
			if len(raw) > 0 {
				lastBody = map[string]any{}
				_ = json.Unmarshal(raw, &lastBody)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/app-shares":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"shares":[{"id":11,"kind":"web","ref":"wa-1","prefix":"s-abc","url":"https://s-abc.apps.test","status":"on","has_password":false,"expires_at":0,"open_count":3,"title":"Calc"}]}}`))
			case "GET /v1/app-shares/by-ref":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"share":{"id":11,"kind":"program","ref":"app-1","device_fingerprint":"sha256:dev1","mapping_id":7,"prefix":"s-prog","url":"https://s-prog.apps.test","status":"on","has_password":true,"expires_at":1700000000000,"open_count":5,"visitor_aware":true,"uses_agents":true,"agent_ack":true,"title":"Board"}}}`))
			case "POST /v1/app-shares":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"share":{"id":12,"kind":"web","ref":"wa-2","prefix":"s-new","url":"https://s-new.apps.test","status":"on","has_password":true,"expires_at":0,"open_count":0,"title":"New"}}}`))
			case "PATCH /v1/app-shares/12":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"share":{"id":12,"kind":"web","ref":"wa-2","prefix":"s-rot","url":"https://s-rot.apps.test","status":"off","has_password":false,"expires_at":0,"open_count":1,"title":"New"}}}`))
			case "PUT /v1/app-shares/12/content":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"share":{"id":12,"kind":"web","ref":"wa-2","prefix":"s-rot","url":"https://s-rot.apps.test","status":"on","has_password":false,"expires_at":0,"open_count":1,"title":"New"}}}`))
			case "DELETE /v1/app-shares/12":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		client := svc.(server_svc.AppShareClient)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).Times(6)

		list, err := client.ListAppShares(context.Background())
		So(err, ShouldBeNil)
		So(list, ShouldHaveLength, 1)
		So(list[0].URL, ShouldEqual, "https://s-abc.apps.test")

		got, err := client.GetAppShareByRef(context.Background(), "program", "app-1", "sha256:dev1")
		So(err, ShouldBeNil)
		So(got.MappingID, ShouldEqual, 7)
		So(got.HasPassword, ShouldBeTrue)

		opened, err := client.OpenAppShare(context.Background(), server_svc.AppShareOpenRequest{
			Kind: "web", Ref: "wa-2", Title: "New", Password: "secret-password", Expiry: "forever", HTML: "<h1>hi</h1>",
		})
		So(err, ShouldBeNil)
		So(opened.ID, ShouldEqual, 12)
		So(lastBody["expiry"], ShouldEqual, "forever")

		off := "off"
		updated, err := client.UpdateAppShare(context.Background(), 12, server_svc.AppShareUpdateRequest{
			Status: &off, RotatePrefix: true,
		})
		So(err, ShouldBeNil)
		So(updated.Status, ShouldEqual, "off")
		So(updated.Prefix, ShouldEqual, "s-rot")

		refreshed, err := client.UpdateAppShareContent(context.Background(), 12, "<h1>v2</h1>")
		So(err, ShouldBeNil)
		So(refreshed.ID, ShouldEqual, 12)
		So(lastBody["html"], ShouldEqual, "<h1>v2</h1>")

		err = client.DeleteAppShare(context.Background(), 12)
		So(err, ShouldBeNil)

		So(seen, ShouldContain, "GET /v1/app-shares/by-ref?device_fingerprint=sha256%3Adev1&kind=program&ref=app-1")
	})

	Convey("服务端业务错误码映射为类型化哨兵错误（未配置域名、未找到、密码过短等）", t, func() {
		cases := []struct {
			name   string
			status int
			code   int
			want   error
		}{
			{"domain not configured", http.StatusServiceUnavailable, 31500, server_svc.ErrAppShareDomainNotConfigured},
			{"not found", http.StatusNotFound, 31501, server_svc.ErrAppShareNotFound},
			{"agent ack required", http.StatusBadRequest, 31502, server_svc.ErrAppShareAgentAckRequired},
			{"password too short", http.StatusBadRequest, 31503, server_svc.ErrAppSharePasswordTooShort},
			{"content too large", http.StatusRequestEntityTooLarge, 31504, server_svc.ErrAppShareContentTooLarge},
			{"content required", http.StatusBadRequest, 31505, server_svc.ErrAppShareContentRequired},
			{"invalid expiry", http.StatusBadRequest, 31506, server_svc.ErrAppShareInvalidExpiry},
			{"password too long", http.StatusBadRequest, 31507, server_svc.ErrAppSharePasswordTooLong},
			{"not allowed", http.StatusBadRequest, 31508, server_svc.ErrAppShareNotAllowed},
		}
		for _, tc := range cases {
			Convey(tc.name, func() {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": tc.code, "msg": tc.name})
				}))
				defer srv.Close()

				svc, mRepo, _ := setupServerSvc(t, srv.URL)
				client := svc.(server_svc.AppShareClient)
				mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

				_, err := client.OpenAppShare(context.Background(), server_svc.AppShareOpenRequest{
					Kind: "web", Ref: "wa-1", HTML: "<p>hi</p>",
				})
				So(errors.Is(err, tc.want), ShouldBeTrue)
			})
		}
	})
}
