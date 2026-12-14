package blocks

import (
	"encoding/json"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"
)

func TestPluginPageBlock_TypeAudienceAndRoundTrip(t *testing.T) {
	Convey("PluginPageBlock 类型、Audience 与编解码往返", t, func() {
		So((PluginPageBlock{}).Type(), ShouldEqual, "plugin_page")
		So((PluginPageBlock{}).Audience(), ShouldEqual, cagoblocks.ToUI)

		orig := &PluginPageBlock{
			PluginSyncID: "plg-db",
			PluginName:   "数据库查询",
			Tool:         "run_query",
			CallID:       "call-9",
			HTML:         "<div>结果表</div>",
			ResultJSON:   json.RawMessage(`{"rows":3}`),
			Domains:      []string{"api.example.com"},
		}
		sb, err := cagoblocks.Encode(orig)
		So(err, ShouldBeNil)
		So(sb.Type, ShouldEqual, "plugin_page")

		decoded, err := cagoblocks.Decode(sb)
		So(err, ShouldBeNil)
		got, ok := decoded.(PluginPageBlock)
		So(ok, ShouldBeTrue)
		So(got.PluginSyncID, ShouldEqual, orig.PluginSyncID)
		So(got.PluginName, ShouldEqual, orig.PluginName)
		So(got.Tool, ShouldEqual, orig.Tool)
		So(got.CallID, ShouldEqual, orig.CallID)
		So(got.HTML, ShouldEqual, orig.HTML)
		So(string(got.ResultJSON), ShouldEqual, `{"rows":3}`)
		So(got.Domains, ShouldResemble, []string{"api.example.com"})
	})
}

func TestPluginNoticeBlock_TypeAudienceAndRoundTrip(t *testing.T) {
	Convey("PluginNoticeBlock 类型、Audience 与编解码往返", t, func() {
		So((PluginNoticeBlock{}).Type(), ShouldEqual, "plugin_notice")
		So((PluginNoticeBlock{}).Audience(), ShouldEqual, cagoblocks.ToUI)

		orig := &PluginNoticeBlock{
			PluginSyncID: "plg-gh",
			PluginName:   "GitHub",
			State:        "needs_config",
			Reason:       "缺少访问令牌",
		}
		sb, err := cagoblocks.Encode(orig)
		So(err, ShouldBeNil)
		So(sb.Type, ShouldEqual, "plugin_notice")

		decoded, err := cagoblocks.Decode(sb)
		So(err, ShouldBeNil)
		got, ok := decoded.(PluginNoticeBlock)
		So(ok, ShouldBeTrue)
		So(got, ShouldResemble, *orig)
	})
}
