package blocks

import (
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"
)

func TestToolApprovalBlock_TypeAndAudience(t *testing.T) {
	Convey("ToolApprovalBlock 类型 + Audience", t, func() {
		b := ToolApprovalBlock{}
		So(b.Type(), ShouldEqual, "tool_approval")
		So(b.Audience(), ShouldEqual, cagoblocks.ToUI)
	})
}

func TestToolApprovalBlock_FactoryRoundTrip(t *testing.T) {
	Convey("ToolApprovalBlock Encode/Decode round-trip", t, func() {
		b := &ToolApprovalBlock{
			ToolKey:      "plugin",
			RequestID:    "plg-req-1",
			ToolName:     "create_issue",
			ToolInput:    map[string]any{"user_id": "u-42"},
			Status:       "approved",
			Result:       "created #7",
			PluginSyncID: "plg-gh",
			PluginName:   "GitHub",
			PluginIcon:   "icon.svg",
			Offers:       []string{"once", "session", "always", "deny"},
			Decision:     "session",
			AnsweredBy:   "Telegram · Alice",
		}
		sb, err := cagoblocks.Encode(b)
		So(err, ShouldBeNil)
		So(sb.Type, ShouldEqual, "tool_approval")

		decoded, err := cagoblocks.Decode(sb)
		So(err, ShouldBeNil)
		got, ok := decoded.(ToolApprovalBlock)
		So(ok, ShouldBeTrue)
		So(got.ToolKey, ShouldEqual, "plugin")
		So(got.RequestID, ShouldEqual, "plg-req-1")
		So(got.ToolName, ShouldEqual, "create_issue")
		So(got.ToolInput["user_id"], ShouldEqual, "u-42")
		So(got.Status, ShouldEqual, "approved")
		So(got.PluginSyncID, ShouldEqual, "plg-gh")
		So(got.PluginName, ShouldEqual, "GitHub")
		So(got.PluginIcon, ShouldEqual, "icon.svg")
		So(got.Offers, ShouldResemble, []string{"once", "session", "always", "deny"})
		So(got.Decision, ShouldEqual, "session")
		So(got.AnsweredBy, ShouldEqual, "Telegram · Alice")
	})

	Convey("旧版落库 JSON（无插件与四选字段）原样读回不报错", t, func() {
		sb := cagoblocks.StoredBlock{
			Type: "tool_approval",
			Data: []byte(`{"tool_key":"org","request_id":"old-1","tool_name":"org_create_department","tool_input":{"name":"研发"},"status":"approved","result":"ok"}`),
		}
		decoded, err := cagoblocks.Decode(sb)
		So(err, ShouldBeNil)
		got, ok := decoded.(ToolApprovalBlock)
		So(ok, ShouldBeTrue)
		So(got.ToolKey, ShouldEqual, "org")
		So(got.RequestID, ShouldEqual, "old-1")
		So(got.Offers, ShouldBeNil)
		So(got.Decision, ShouldEqual, "")
		So(got.AnsweredBy, ShouldEqual, "")
	})
}
