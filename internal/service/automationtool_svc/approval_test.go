package automationtool_svc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.uber.org/mock/gomock"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automationtool_svc/mock_automationtool_svc"
)

// writeDeps 接齐写工具审批所需依赖(lookup + automations + approval)。
type writeDeps struct {
	lookup      *mock_automationtool_svc.MockAgentLookup
	automations *mock_automationtool_svc.MockAutomationService
	apv         *mock_automationtool_svc.MockApprovalGateway
}

func newWriteSvc(ctrl *gomock.Controller) (*automationtoolSvc, *writeDeps) {
	d := &writeDeps{
		lookup:      mock_automationtool_svc.NewMockAgentLookup(ctrl),
		automations: mock_automationtool_svc.NewMockAutomationService(ctrl),
		apv:         mock_automationtool_svc.NewMockApprovalGateway(ctrl),
	}
	s := newAutomationtoolSvc()
	s.RegisterDeps(d.automations, d.lookup, d.apv)
	return s, d
}

// callWrite 在 goroutine 里发一次写工具 tools/call(handler 会同步挂起),返回 recorder + done。
func callWrite(s *automationtoolSvc, body, token string) (*httptest.ResponseRecorder, <-chan struct{}) {
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		req := httptest.NewRequest("POST", "/mcp/automation/", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		s.MCPHandler().ServeHTTP(w, req)
		close(done)
	}()
	return w, done
}

// approveWith 让审批卡返回 allow 并记下卡片内容。
func approveWith(d *writeDeps, allow bool, seen func(*blocks.ToolApprovalBlock)) chan agenttool.Decision {
	ch := make(chan agenttool.Decision, 1)
	d.apv.EXPECT().BeginToolApproval(gomock.Any(), int64(99), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error) {
			if seen != nil {
				seen(blk)
			}
			return ch, nil
		})
	if !allow {
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "denied", "", gomock.Any()).Return(nil)
	}
	return ch
}

func TestAutomationApproval_CreateApproved(t *testing.T) {
	Convey("automation_create 挂起 → allow=true → Create 用同一组字段执行,审批卡 ToolKey=hook", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)

		var mu sync.Mutex
		var gotKey, gotTool string
		ch := approveWith(d, true, func(blk *blocks.ToolApprovalBlock) {
			mu.Lock()
			gotKey, gotTool = blk.ToolKey, blk.ToolName
			mu.Unlock()
		})
		var got *automation_svc.SaveAutomationRequest
		d.automations.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				mu.Lock()
				got = req
				mu.Unlock()
				return &automation_svc.AutomationItem{ID: 5, Name: req.Name}, nil
			})
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_create","arguments":{
			"name":"日报",
			"schedule":{"enabled":true,"cron":"0 9 * * *","timezone":"Asia/Shanghai"},
			"source":{"enabled":true,"interpreter":"bash","script":"echo '{\"items\":[]}'"},
			"action":{"agentId":11,"projectId":4,"prompt":"汇总 {{date}}"}}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done

		mu.Lock()
		defer mu.Unlock()
		So(gotKey, ShouldEqual, "hook")
		So(gotTool, ShouldEqual, "automation_create")
		So(got, ShouldNotBeNil)
		So(got.Name, ShouldEqual, "日报")
		So(got.Enabled, ShouldBeTrue) // 省略 enabled 默认启用
		So(got.Schedule.Cron, ShouldEqual, "0 9 * * *")
		So(got.Source.Script, ShouldContainSubstring, `"items":[]`)
		So(got.Action.AgentID, ShouldEqual, 11)
		So(got.Action.ProjectID, ShouldEqual, 4)
		So(got.Action.Prompt, ShouldEqual, "汇总 {{date}}")
		So(w.Body.String(), ShouldContainSubstring, "已创建自动化「日报」")
		So(w.Body.String(), ShouldContainSubstring, "id=5")
	})
}

func TestAutomationApproval_CreateRedactsSecretOnCard(t *testing.T) {
	Convey("automation_create 的密钥 env:审批卡只见占位,执行时仍拿到明文", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)

		var mu sync.Mutex
		var cardEnv []any
		ch := approveWith(d, true, func(blk *blocks.ToolApprovalBlock) {
			source, _ := blk.ToolInput["source"].(map[string]any)
			mu.Lock()
			cardEnv, _ = source["env"].([]any)
			mu.Unlock()
		})
		var got *automation_svc.SaveAutomationRequest
		d.automations.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				mu.Lock()
				got = req
				mu.Unlock()
				return &automation_svc.AutomationItem{ID: 5, Name: req.Name}, nil
			})
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_create","arguments":{
			"name":"日报","action":{"agentId":11,"prompt":"x"},
			"source":{"enabled":true,"interpreter":"bash","script":"echo {}","env":[
				{"key":"GH_TOKEN","value":"s3cr3t","secret":true},
				{"key":"BASE_URL","value":"https://api.example","secret":false}]}}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)

		mu.Lock()
		defer mu.Unlock()
		So(cardEnv, ShouldHaveLength, 2)
		secret := cardEnv[0].(map[string]any)
		So(secret["value"], ShouldEqual, "********")
		plain := cardEnv[1].(map[string]any)
		So(plain["value"], ShouldEqual, "https://api.example") // 非密钥照常显示

		So(got, ShouldNotBeNil)
		So(got.Source.Env, ShouldHaveLength, 2)
		So(got.Source.Env[0].Value, ShouldEqual, "s3cr3t") // 执行拿到明文
	})
}

func TestAutomationApproval_Denied(t *testing.T) {
	Convey("allow=false → 不调 Create,回拒绝文案", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, false, nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_create","arguments":{"name":"x","action":{"agentId":11,"prompt":"p"}}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionDeny}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "拒绝")
	})
}

func TestAutomationApproval_CreateExecFails(t *testing.T) {
	Convey("allow=true 但 Create 业务错(如重名)→ approved 终态 + 可读错误进结果", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil, context.DeadlineExceeded)
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_create","arguments":{"name":"x","action":{"agentId":11,"prompt":"p"}}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "执行失败")
	})
}

func TestAutomationApproval_UpdateKeepsOmittedFields(t *testing.T) {
	Convey("automation_update 只传 name → 现值补齐其余字段(含占位密钥)、env 不动", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().Get(gomock.Any(), int64(3)).Return(automationItem(), nil)
		var mu sync.Mutex
		var got *automation_svc.SaveAutomationRequest
		d.automations.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				mu.Lock()
				got = req
				mu.Unlock()
				return &automation_svc.AutomationItem{ID: req.ID, Name: req.Name}, nil
			})
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_update","arguments":{"id":3,"name":"新名字"}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)

		mu.Lock()
		defer mu.Unlock()
		So(got, ShouldNotBeNil)
		So(got.ID, ShouldEqual, 3)
		So(got.Name, ShouldEqual, "新名字")
		So(got.Enabled, ShouldBeTrue)
		So(got.WebhookEnabled, ShouldBeTrue)
		So(got.Schedule.Enabled, ShouldBeTrue)
		So(got.Schedule.Cron, ShouldEqual, "0 9 * * 1-5")
		So(got.Schedule.Timezone, ShouldEqual, "Asia/Shanghai")
		So(got.Source.Script, ShouldContainSubstring, "secret-internal")
		So(got.Action.Prompt, ShouldEqual, "审一遍待我审查的 PR")
		So(got.Action.AgentID, ShouldEqual, 11)
		So(got.Source.Env, ShouldHaveLength, 1)
		So(got.Source.Env[0].Key, ShouldEqual, "GH_TOKEN")
		So(got.Source.Env[0].Value, ShouldEqual, "********") // 占位回传,由服务保留原密钥
		So(got.Source.Env[0].Secret, ShouldBeTrue)
		So(w.Body.String(), ShouldContainSubstring, "已更新自动化「新名字」")
	})
}

func TestAutomationApproval_UpdateMergesNestedFields(t *testing.T) {
	Convey("automation_update 只传 schedule.cron → 定时的开关与时区沿用现值", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().Get(gomock.Any(), int64(3)).Return(automationItem(), nil)
		var mu sync.Mutex
		var got *automation_svc.SaveAutomationRequest
		d.automations.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				mu.Lock()
				got = req
				mu.Unlock()
				return &automation_svc.AutomationItem{ID: req.ID, Name: req.Name}, nil
			})
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_update","arguments":{"id":3,"schedule":{"cron":"*/5 * * * *"}}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)

		mu.Lock()
		defer mu.Unlock()
		So(got.Schedule.Cron, ShouldEqual, "*/5 * * * *")
		So(got.Schedule.Enabled, ShouldBeTrue)
		So(got.Schedule.Timezone, ShouldEqual, "Asia/Shanghai")
		So(got.Source.Script, ShouldContainSubstring, "secret-internal") // 没给 source 就整块不动
		So(got.Action.Prompt, ShouldEqual, "审一遍待我审查的 PR")
	})
}

func TestAutomationApproval_UpdateSourcePartial(t *testing.T) {
	Convey("automation_update 只传 source.enabled=false → 脚本与解释器沿用现值", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().Get(gomock.Any(), int64(3)).Return(automationItem(), nil)
		var mu sync.Mutex
		var got *automation_svc.SaveAutomationRequest
		d.automations.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				mu.Lock()
				got = req
				mu.Unlock()
				return &automation_svc.AutomationItem{ID: req.ID, Name: req.Name}, nil
			})
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_update","arguments":{"id":3,"source":{"enabled":false}}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)

		mu.Lock()
		defer mu.Unlock()
		So(got.Source.Enabled, ShouldBeFalse)
		So(got.Source.Interpreter, ShouldEqual, "bash")
		So(got.Source.Script, ShouldContainSubstring, "secret-internal")
		So(got.Source.Env, ShouldHaveLength, 1)
	})
}

func TestAutomationApproval_RunDryRun(t *testing.T) {
	Convey("automation_run dryRun=true → DryRun 用已保存定义拼草稿,回试运行结果 JSON", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().Get(gomock.Any(), int64(3)).Return(automationItem(), nil)
		var mu sync.Mutex
		var got *automation_svc.DryRunRequest
		d.automations.EXPECT().DryRun(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.DryRunRequest) (*automation_svc.DryRunResult, error) {
				mu.Lock()
				got = req
				mu.Unlock()
				return &automation_svc.DryRunResult{ExitCode: 0, NewCount: 2, Prompt: "渲染后的提示词"}, nil
			})
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_run","arguments":{"id":3,"dryRun":true}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)

		mu.Lock()
		defer mu.Unlock()
		So(got, ShouldNotBeNil)
		So(got.AutomationID, ShouldEqual, 3)
		So(got.Draft, ShouldNotBeNil)
		So(got.Draft.ID, ShouldEqual, 3)
		So(got.Draft.Name, ShouldEqual, "PR 巡检")
		So(got.Draft.Schedule.Cron, ShouldEqual, "0 9 * * 1-5")
		So(got.Draft.Source.Script, ShouldContainSubstring, "secret-internal")
		So(got.Draft.Action.Prompt, ShouldEqual, "审一遍待我审查的 PR")
		So(w.Body.String(), ShouldContainSubstring, "newCount")
		So(w.Body.String(), ShouldContainSubstring, "渲染后的提示词")
	})
}

func TestAutomationApproval_RunReal(t *testing.T) {
	Convey("automation_run 不带 dryRun → 走 RunNow(本机触发或交收件箱),回结果状态", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().RunNow(gomock.Any(), int64(3)).
			Return(&automation_svc.TriggerResult{Outcome: "started", RunID: 200, Status: "running"}, nil)
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_run","arguments":{"id":3}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)
		body := w.Body.String()
		So(body, ShouldContainSubstring, "started")
		So(body, ShouldContainSubstring, "200")
		So(body, ShouldContainSubstring, "running")
	})

	Convey("automation_run 由别的设备执行 → 回「已发送给 <设备名>」", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().RunNow(gomock.Any(), int64(3)).
			Return(&automation_svc.TriggerResult{Outcome: "sent", Status: "sent", DeviceName: "Mac Studio"}, nil)
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_run","arguments":{"id":3}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "已发送给 Mac Studio")
	})
}

func TestAutomationApproval_DeleteApproved(t *testing.T) {
	Convey("automation_delete allow=true → Delete 执行", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		s, d := newWriteSvc(ctrl)
		d.lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		ch := approveWith(d, true, nil)
		d.automations.EXPECT().Delete(gomock.Any(), int64(3)).Return(nil)
		d.apv.EXPECT().FinishToolApproval(gomock.Any(), int64(99), gomock.Any(), "approved", gomock.Any(), gomock.Any()).Return(nil)

		token := s.Server().MintToken(7, 99)
		w, done := callWrite(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_delete","arguments":{"id":3}}}`, token)
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		<-done
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "已删除")
	})
}
