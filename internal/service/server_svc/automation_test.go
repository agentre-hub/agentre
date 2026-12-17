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
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// automationClient 取自动化的账号侧出入口:它不在宽接口 ServerSvc 上(与设备情况上报同一条
// 理由:别的包里有逐方法手写的测试替身)。
func automationClient(svc server_svc.ServerSvc) server_svc.AutomationClient {
	return svc.(server_svc.AutomationClient)
}

func TestAutomationInbox(t *testing.T) {
	Convey("ClaimAutomationInbox POST 认领到收件箱端点并解析事件", t, func() {
		var gotPath, gotMethod, gotVersion, gotAuth string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath, gotMethod = r.URL.Path, r.Method
			gotVersion = r.Header.Get(syncwire.HeaderContractVersion)
			gotAuth = r.Header.Get("Authorization")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"events":[` +
				`{"event_id":"e1","automation_sync_id":"01AUTO","source":"webhook","received_at":1700,` +
				`"headers":{"X-GitHub-Event":"issues"},"body":{"action":"opened"}}],"more":true}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		claim, err := automationClient(svc).ClaimAutomationInbox(context.Background(), syncwire.AutomationInboxClaimLimit)
		So(err, ShouldBeNil)
		So(gotMethod, ShouldEqual, http.MethodPost)
		So(gotPath, ShouldEqual, syncwire.PathAutomationInboxClaim)
		So(gotVersion, ShouldEqual, syncwire.ContractVersion)
		So(gotAuth, ShouldBeEmpty)
		So(gotBody["limit"], ShouldEqual, float64(syncwire.AutomationInboxClaimLimit))
		So(claim.More, ShouldBeTrue)
		So(claim.Events, ShouldHaveLength, 1)
		So(claim.Events[0].EventID, ShouldEqual, "e1")
		So(claim.Events[0].Headers["X-GitHub-Event"], ShouldEqual, "issues")
		So(string(claim.Events[0].Body), ShouldEqual, `{"action":"opened"}`)
	})

	Convey("ClaimAutomationInbox 未指定条数时按共享上限认领,不把 0 交给 server", t, func() {
		var gotLimit float64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			gotLimit, _ = body["limit"].(float64)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"events":[],"more":false}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		claim, err := automationClient(svc).ClaimAutomationInbox(context.Background(), 0)
		So(err, ShouldBeNil)
		So(claim.Events, ShouldBeEmpty)
		So(gotLimit, ShouldEqual, float64(syncwire.AutomationInboxClaimLimit))
	})

	Convey("AckAutomationInbox POST 已持久处理的事件", t, func() {
		var gotPath string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		So(automationClient(svc).AckAutomationInbox(context.Background(), []string{"e1", "e2"}), ShouldBeNil)
		So(gotPath, ShouldEqual, syncwire.PathAutomationInboxAck)
		So(gotBody["event_ids"], ShouldResemble, []any{"e1", "e2"})
	})

	Convey("未登录时收件箱调用一个网络请求都不发", t, func() {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).AnyTimes()

		_, err := automationClient(svc).ClaimAutomationInbox(context.Background(), 10)
		So(err, ShouldNotBeNil)
		So(automationClient(svc).AckAutomationInbox(context.Background(), []string{"e1"}), ShouldNotBeNil)
		So(called, ShouldBeFalse)
	})
}

func TestAutomationRuns(t *testing.T) {
	Convey("ReportAutomationRuns POST 一批记录并解析 accepted / gone", t, func() {
		var gotPath, gotMethod string
		var got syncwire.AutomationRunsRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath, gotMethod = r.URL.Path, r.Method
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &got)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"accepted":["01RUN"],"gone":["01GONE"]}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		report := syncwire.AutomationRunReport{
			RunUID: "01RUN", Revision: 2, AutomationSyncID: "01AUTO", Status: "completed",
			Trigger: "schedule", FiredAt: 1700, Prompt: "审查 {{items}}",
			Items: []syncwire.AutomationRunReportItem{{Title: "PR #1", DedupeKey: "k1"}},
		}
		res, err := automationClient(svc).ReportAutomationRuns(context.Background(), []syncwire.AutomationRunReport{report})
		So(err, ShouldBeNil)
		So(gotMethod, ShouldEqual, http.MethodPost)
		So(gotPath, ShouldEqual, syncwire.PathAutomationRuns)
		So(got.Runs, ShouldResemble, []syncwire.AutomationRunReport{report})
		So(res.Accepted, ShouldResemble, []string{"01RUN"})
		So(res.Gone, ShouldResemble, []string{"01GONE"})
	})

	Convey("ListAutomationRuns GET 一条自动化的记录,带上同步标识与条数", t, func() {
		var gotPath, gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"runs":[{"run_uid":"01RUN","status":"completed","fired_at":1700}]}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		runs, err := automationClient(svc).ListAutomationRuns(context.Background(), "01AUTO", 200)
		So(err, ShouldBeNil)
		So(gotPath, ShouldEqual, syncwire.PathAutomationRuns)
		So(gotQuery, ShouldEqual, "automation_sync_id=01AUTO&limit=200")
		So(runs, ShouldHaveLength, 1)
		So(runs[0].RunUID, ShouldEqual, "01RUN")
	})

	Convey("ListAutomationLastRuns GET 每条自动化最近一次运行", t, func() {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"runs":[{"automation_sync_id":"01AUTO","status":"waiting","fired_at":1700}]}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		runs, err := automationClient(svc).ListAutomationLastRuns(context.Background())
		So(err, ShouldBeNil)
		So(gotPath, ShouldEqual, syncwire.PathAutomationLastRuns)
		So(runs, ShouldResemble, []syncwire.AutomationLastRun{{AutomationSyncID: "01AUTO", Status: "waiting", FiredAt: 1700}})
	})
}

func TestAutomationRunNowAndWebhook(t *testing.T) {
	Convey("RequestAutomationRun POST 立即运行并交回事件与执行设备", t, func() {
		var gotPath string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"event_id":"e9","device":{"fingerprint":"sha256:box","name":"build-box","online":true}}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		res, err := automationClient(svc).RequestAutomationRun(context.Background(), "01AUTO")
		So(err, ShouldBeNil)
		So(gotPath, ShouldEqual, syncwire.PathAutomationRun)
		So(gotBody["automation_sync_id"], ShouldEqual, "01AUTO")
		So(res.EventID, ShouldEqual, "e9")
		So(res.Device.Name, ShouldEqual, "build-box")
		So(res.Device.Online, ShouldBeTrue)
	})

	Convey("Webhook 查看 / 重新生成 / 设置签名密钥各走自己的端点", t, func() {
		calls := []string{}
		bodies := []map[string]any{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.URL.Path)
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			bodies = append(bodies, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"url":"https://app.example/v1/automations/hook/tok","has_secret":true}}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).Times(3)

		hook, err := automationClient(svc).OpenAutomationWebhook(context.Background(), "01AUTO")
		So(err, ShouldBeNil)
		So(hook.URL, ShouldEqual, "https://app.example/v1/automations/hook/tok")
		So(hook.HasSecret, ShouldBeTrue)
		_, err = automationClient(svc).RotateAutomationWebhook(context.Background(), "01AUTO")
		So(err, ShouldBeNil)
		_, err = automationClient(svc).SetAutomationWebhookSecret(context.Background(), "01AUTO", "s3cret")
		So(err, ShouldBeNil)

		So(calls, ShouldResemble, []string{
			syncwire.PathAutomationWebhook,
			syncwire.PathAutomationWebhookRotate,
			syncwire.PathAutomationWebhookSecret,
		})
		So(bodies[0]["automation_sync_id"], ShouldEqual, "01AUTO")
		So(bodies[1]["automation_sync_id"], ShouldEqual, "01AUTO")
		So(bodies[2]["automation_sync_id"], ShouldEqual, "01AUTO")
		So(bodies[2]["secret"], ShouldEqual, "s3cret")
	})
}

// Given server 用 4xx 拒绝请求并带上自己的业务码与消息 When 调用账号侧接口 Then 交回的错误
// 暴露 HTTP 状态、业务码与 server 的原话（界面据此显示可读原因，上报据此分辨坏请求与可重试）。
func TestAutomationClient_GivenServerRejection_ThenCarriesStatusAndMessage(t *testing.T) {
	Convey("4xx 带着 msg 时保留状态、业务码与消息", t, func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":10004,"msg":"automation is broken","data":null}`))
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		_, err := automationClient(svc).RequestAutomationRun(context.Background(), "01AUTO")
		So(err, ShouldNotBeNil)
		var rejected interface {
			HTTPStatus() int
			ServerCode() int
			ServerMessage() string
		}
		So(errors.As(err, &rejected), ShouldBeTrue)
		So(rejected.HTTPStatus(), ShouldEqual, http.StatusBadRequest)
		So(rejected.ServerCode(), ShouldEqual, 10004)
		So(rejected.ServerMessage(), ShouldEqual, "automation is broken")
	})
}
