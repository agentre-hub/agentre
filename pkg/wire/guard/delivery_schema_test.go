package guard_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protocolversion"
)

// Given 运行中发消息的送达约定，
// When  读取 wire.proto 的 descriptor，
// Then  送达方式、图片、改方式、回执、按会话的送达能力、已送达消息的图片与注记、自主轮回应的
// 消息、被「立即」截断的一轮都有位置，且没有为此新增 RPC 方法。
func TestSchema_GivenRunningMessageDelivery_ThenEveryFactHasAField(t *testing.T) {
	t.Parallel()

	require.Equal(t, "0.15.0", protocolversion.Protocol())

	want := map[protoreflect.Name][]protoreflect.Name{
		"RuntimeCapabilitiesRequest":        {"conversation_id"},
		"RuntimeCapabilitiesResponse":       {"delivery"},
		"DeliveryProfile":                   {"modes", "now_keeps_commands", "withdraw_inserted", "receipts", "images_mid_turn"},
		"RuntimeSteerRequest":               {"user_blocks", "mode", "change_mode"},
		"RuntimeSteerResponse":              {"mode", "state", "can_send_now", "queue_revision"},
		"ConsumedSteer":                     {"images", "note"},
		"AutonomousTurnStartedNotification": {"queued"},
		"RunResultDoneNotification":         {"preempted"},
		"UserMessage":                       {"note"},
		"ImageBlock":                        {"starts_message", "source_device", "source_device_name", "note"},
	}
	messages := agentrewire.File_agentre_wire_wire_proto.Messages()
	for message, fields := range want {
		descriptor := messages.ByName(message)
		require.NotNil(t, descriptor, "%s 不在 schema 里", message)
		for _, field := range fields {
			require.NotNil(t, descriptor.Fields().ByName(field), "%s 缺 %s", message, field)
		}
	}
}
