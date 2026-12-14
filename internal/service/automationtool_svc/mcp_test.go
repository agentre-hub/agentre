package automationtool_svc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/mock/gomock"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automationtool_svc/mock_automationtool_svc"
)

// newTestSvc 构造一个全新的 automationtoolSvc(避免 Default() 单例跨测试串台),
// 只接 AgentLookup + AutomationService。
func newTestSvc(lookup AgentLookup, automations AutomationService) *automationtoolSvc {
	s := newAutomationtoolSvc()
	s.RegisterDeps(automations, lookup, nil)
	return s
}

// hookEnabledAgent / hookDisabledAgent 返回自动化工具(存储键 hook)开关 ON/OFF 的 agent。
func hookEnabledAgent(id int64) *agent_entity.Agent {
	a := &agent_entity.Agent{ID: id}
	a.SetTools([]agent_entity.AgentToolItem{{Key: "hook", Enabled: true}})
	return a
}

func hookDisabledAgent(id int64) *agent_entity.Agent {
	a := &agent_entity.Agent{ID: id}
	a.SetTools([]agent_entity.AgentToolItem{{Key: "hook", Enabled: false}})
	return a
}

// rpcCall 发一次 JSON-RPC POST(可选 bearer token),返回 recorder。
func rpcCall(h http.Handler, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/mcp/automation/", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// automationItem 造一条带脚本、密钥、提示词与最近运行的自动化:读工具的裁剪全靠它区分。
func automationItem() *automation_svc.AutomationItem {
	return &automation_svc.AutomationItem{
		ID:      3,
		SyncID:  "01SYNC3",
		Name:    "PR 巡检",
		Enabled: true,
		Schedule: automation_svc.AutomationSchedule{
			Enabled: true, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai",
		},
		WebhookEnabled: true,
		Source: automation_svc.AutomationSource{
			Enabled:     true,
			Interpreter: "bash",
			Script:      "curl https://secret-internal/health",
			Env:         []automation_svc.EnvVar{{Key: "GH_TOKEN", Value: "********", Secret: true}},
		},
		Action: automation_svc.AutomationAction{
			AgentID: 11, ProjectID: 4, Prompt: "审一遍待我审查的 PR",
		},
		NextRunAt:     1750000000000,
		LastCheckedAt: 1749999000000,
		LastRun:       &automation_svc.AutomationLastRun{Status: "completed", At: 1749998000000},
	}
}

func TestAutomationMCP_TokenRoundTrip(t *testing.T) {
	Convey("合法 token + automation_list → 200;篡改签名 / 格式非法 → 401 且不调依赖", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		automations := mock_automationtool_svc.NewMockAutomationService(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		automations.EXPECT().List(gomock.Any()).Return(nil, nil)

		s := newTestSvc(lookup, automations)
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_list"}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)

		badSvc := newTestSvc(mock_automationtool_svc.NewMockAgentLookup(ctrl), mock_automationtool_svc.NewMockAutomationService(ctrl))
		good := badSvc.Server().MintToken(7, 99)
		So(rpcCall(badSvc.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_list"}}`, good+"tampered").Code,
			ShouldEqual, http.StatusUnauthorized)
		So(rpcCall(badSvc.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_list"}}`, "").Code,
			ShouldEqual, http.StatusUnauthorized)
	})
}

func TestAutomationMCP_SwitchOffForbids(t *testing.T) {
	Convey("token 合法但自动化工具开关 OFF → 403,不查列表", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookDisabledAgent(7), nil)
		// 无 List EXPECT:一旦查了列表 ctrl.Finish 就报错。

		s := newTestSvc(lookup, mock_automationtool_svc.NewMockAutomationService(ctrl))
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_list"}}`, token)
		So(w.Code, ShouldEqual, http.StatusForbidden)
	})
}

func TestAutomationMCP_DepsNotRegistered(t *testing.T) {
	Convey("bootstrap 窗口期(RegisterDeps 未执行)tools/call → 503,不 panic", t, func() {
		s := newAutomationtoolSvc()
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_list"}}`, token)
		So(w.Code, ShouldEqual, http.StatusServiceUnavailable)
		So(w.Body.String(), ShouldContainSubstring, "service unavailable")
	})
}

func TestAutomationMCP_InitializeAndToolsList(t *testing.T) {
	Convey("initialize 回显 protocolVersion + serverInfo(agentre-automation)", t, func() {
		s := newTestSvc(nil, nil)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`, "")
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "2025-11-25")
		So(w.Body.String(), ShouldContainSubstring, "agentre-automation")
	})

	Convey("tools/list 暴露 6 个 automation_* 工具名 + 写工具与 run 注明需审批", t, func() {
		s := newTestSvc(nil, nil)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "")
		So(w.Code, ShouldEqual, http.StatusOK)
		body := w.Body.String()
		for _, name := range []string{
			"automation_list", "automation_get", "automation_create",
			"automation_update", "automation_delete", "automation_run",
		} {
			So(body, ShouldContainSubstring, name)
		}
		So(body, ShouldNotContainSubstring, "hook_")
		So(body, ShouldContainSubstring, "需要用户审批")
	})
}

func TestAutomationMCP_ListReturnsCompactRows(t *testing.T) {
	Convey("automation_list → 精简行:有名/触发/上次运行,不含脚本正文、env 与提示词", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		automations := mock_automationtool_svc.NewMockAutomationService(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		automations.EXPECT().List(gomock.Any()).Return([]*automation_svc.AutomationItem{automationItem()}, nil)

		s := newTestSvc(lookup, automations)
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_list"}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)
		body := w.Body.String()
		So(body, ShouldContainSubstring, "PR 巡检")
		So(body, ShouldContainSubstring, "0 9 * * 1-5")
		So(body, ShouldContainSubstring, `"type":"text"`)
		// 列表省 token:脚本正文、env、提示词都不该出现在行里。
		So(body, ShouldNotContainSubstring, "secret-internal")
		So(body, ShouldNotContainSubstring, "GH_TOKEN")
		So(body, ShouldNotContainSubstring, "审一遍待我审查的 PR")
	})
}

func TestAutomationMCP_GetReturnsDefinitionAndRecentRuns(t *testing.T) {
	Convey("automation_get → 完整定义(脚本 + 密钥占位 + Webhook 开关)+ 最近 5 条记录(无提示词)", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		automations := mock_automationtool_svc.NewMockAutomationService(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		automations.EXPECT().Get(gomock.Any(), int64(3)).Return(automationItem(), nil)
		automations.EXPECT().ListRuns(gomock.Any(), int64(3), 5).Return([]*automation_svc.AutomationRunItem{{
			ID: 9, Status: "completed", Trigger: "schedule", FiredAt: 1749998000000,
			ItemCount: 1, Items: []automation_svc.RunItem{{Title: "PR #42"}},
			Prompt: "这次真的发出去的提示词", Reason: "",
		}}, nil)

		s := newTestSvc(lookup, automations)
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_get","arguments":{"id":3}}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)
		body := w.Body.String()
		So(body, ShouldContainSubstring, "curl https://secret-internal/health") // 脚本正文要能读到
		So(body, ShouldContainSubstring, "********")                            // 密钥只给占位
		So(body, ShouldContainSubstring, "PR #42")
		So(body, ShouldContainSubstring, "审一遍待我审查的 PR")    // 定义里的提示词模板要能读到
		So(body, ShouldNotContainSubstring, "这次真的发出去的提示词") // 记录里发送的提示词不回传
	})

	Convey("automation_get 缺 id → -32602;不存在 → 可读错误(仍是 HTTP 200)", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		automations := mock_automationtool_svc.NewMockAutomationService(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil).Times(2)
		automations.EXPECT().Get(gomock.Any(), int64(404)).Return(nil, errors.New("自动化不存在"))

		s := newTestSvc(lookup, automations)
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_get","arguments":{}}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "-32602")
		So(w.Body.String(), ShouldContainSubstring, "缺少 id")

		w = rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_get","arguments":{"id":404}}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)
		// 读工具的业务失败是「可读的工具结果」,不是协议错误:agent 读得到原因。
		So(w.Body.String(), ShouldContainSubstring, "自动化不存在")
		So(w.Body.String(), ShouldContainSubstring, `"isError":true`)
		So(w.Body.String(), ShouldNotContainSubstring, "-32000")
	})
}

func TestAutomationMCP_UnknownTool(t *testing.T) {
	Convey("非本 server 的工具名 → -32601 unknown tool", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		s := newTestSvc(lookup, mock_automationtool_svc.NewMockAutomationService(ctrl))
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"hook_list","arguments":{}}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)
		So(w.Body.String(), ShouldContainSubstring, "unknown tool")
	})
}

func TestAutomationMCP_BuildTurnMCP(t *testing.T) {
	Convey("BuildTurnMCP", t, func() {
		s := newTestSvc(nil, nil)
		s.SetGatewayBaseURL("http://127.0.0.1:52401")

		Convey("开关 ON → 1 个 spec(Name=hook、URL=/mcp/automation/、6 个 Tools)", func() {
			specs := s.BuildTurnMCP(context.Background(), hookEnabledAgent(7), 99)
			So(len(specs), ShouldEqual, 1)
			So(specs[0].Name, ShouldEqual, "hook")
			So(specs[0].URL, ShouldEqual, "http://127.0.0.1:52401/mcp/automation/")
			So(specs[0].Headers["Authorization"], ShouldStartWith, "Bearer ")
			So(len(specs[0].Tools), ShouldEqual, 6)
			tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")
			ref, ok := s.Server().Lookup(tok)
			So(ok, ShouldBeTrue)
			So(ref, ShouldResemble, agenttool.Ref{AgentID: 7, SessionID: 99})
		})

		Convey("开关 OFF → nil;agent 为 nil → nil", func() {
			So(s.BuildTurnMCP(context.Background(), hookDisabledAgent(7), 99), ShouldBeNil)
			So(s.BuildTurnMCP(context.Background(), nil, 99), ShouldBeNil)
		})
	})
}

// TestAutomationMCP_GetKeepsTheDefinitionWhenRecentRunsCannotBeRead：最近运行记录读不到（由别的
// 设备执行、server 不可达）不能让整条 get 失败——定义本身仍然有用，记录折成空列表并带上原因。
func TestAutomationMCP_GetKeepsTheDefinitionWhenRecentRunsCannotBeRead(t *testing.T) {
	Convey("automation_get → 记录读失败时仍回完整定义 + 空 runs + 可读 runsError", t, func() {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		lookup := mock_automationtool_svc.NewMockAgentLookup(ctrl)
		automations := mock_automationtool_svc.NewMockAutomationService(ctrl)
		lookup.EXPECT().Find(gomock.Any(), int64(7)).Return(hookEnabledAgent(7), nil)
		automations.EXPECT().Get(gomock.Any(), int64(3)).Return(automationItem(), nil)
		automations.EXPECT().ListRuns(gomock.Any(), int64(3), 5).Return(nil, errors.New("server 不可达"))

		s := newTestSvc(lookup, automations)
		token := s.Server().MintToken(7, 99)
		w := rpcCall(s.MCPHandler(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"automation_get","arguments":{"id":3}}}`, token)
		So(w.Code, ShouldEqual, http.StatusOK)
		body := w.Body.String()
		So(body, ShouldContainSubstring, "PR 巡检")                               // 定义照常交回
		So(body, ShouldContainSubstring, "curl https://secret-internal/health") // 脚本正文也照常
		So(body, ShouldContainSubstring, `\"runs\":[]`)                         // 记录折成空列表
		So(body, ShouldContainSubstring, `\"runsError\":\"server 不可达\"`)        // 原因可读
		So(body, ShouldNotContainSubstring, `"isError":true`)                   // 不是整条失败
	})
}
