package agentruntime

import "testing"

// TestEventSealedMarker 编译期断言所有 Event 实现都走 isEvent() 标记接口。
// 不能 build = sealed marker 缺失 → CI 立即报错。
func TestEventSealedMarker(t *testing.T) {
	var _ Event = TextDelta{}
	var _ Event = ThinkingDelta{}
	var _ Event = ToolCall{}
	var _ Event = ToolResult{}
	var _ Event = SteerConsumed{}
	var _ Event = UserAskRequest{}
	var _ Event = UserAskResolved{}
	var _ Event = ToolPermissionRequest{}
	var _ Event = ToolPermissionResolved{}
	var _ Event = PermissionModeChanged{}
	var _ Event = SubagentStarted{}
	var _ Event = SubagentProgress{}
	var _ Event = SubagentDone{}
	var _ Event = Retry{}
	var _ Event = UsageUpdate{}
	var _ Event = ContextWindowUpdated{}
	var _ Event = Done{}
	var _ Event = ErrorEvent{}
}

func TestTurnOrigin_SuppressesUISkills(t *testing.T) {
	if ((*TurnOrigin)(nil)).SuppressesUISkills() {
		t.Fatal("nil TurnOrigin must not suppress UI skills")
	}
	if !(&TurnOrigin{Kind: "plugin"}).SuppressesUISkills() {
		t.Fatal("plugin TurnOrigin must suppress UI skills")
	}
	if !(&TurnOrigin{Kind: "app"}).SuppressesUISkills() {
		t.Fatal("app TurnOrigin must suppress UI skills")
	}
	if (&TurnOrigin{Kind: "desktop"}).SuppressesUISkills() {
		t.Fatal("desktop TurnOrigin must not suppress UI skills")
	}
	if !IsNonUIOriginKind("plugin") || !IsNonUIOriginKind("app") || IsNonUIOriginKind("") || IsNonUIOriginKind("console") {
		t.Fatal("IsNonUIOriginKind returned unexpected result")
	}
}

func TestAppendPromptSection(t *testing.T) {
	cases := []struct {
		base, section, want string
	}{
		{"", "", ""},
		{"base", "", "base"},
		{"", "skills", "skills"},
		{"base", "skills", "base\n\nskills"},
	}
	for _, tc := range cases {
		if got := AppendPromptSection(tc.base, tc.section); got != tc.want {
			t.Fatalf("AppendPromptSection(%q, %q) = %q, want %q", tc.base, tc.section, got, tc.want)
		}
	}
}
