package guard_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// Given 所有界面看同一份排队消息的约定，
// When  读取 wire.proto 的 descriptor，
// Then  完整快照、来源、领取、没送到的条数、执行端进程号都有位置；快照是实时状态，没有 seq。
func TestSchema_GivenTheSharedMessageQueue_ThenEveryFactHasAField(t *testing.T) {
	t.Parallel()

	messages := agentrewire.File_agentre_wire_wire_proto.Messages()
	for message, fields := range map[protoreflect.Name][]protoreflect.Name{
		"RpcNotification":            {"message_queue"},
		"MessageQueueNotification":   {"conversation_id", "host_run_id", "revision", "queued", "undelivered"},
		"QueuedMessage":              {"queued_id", "text_truncated", "source_device", "source_device_name", "origin", "surface_replies"},
		"RuntimeSteerRequest":        {"source_device", "source_device_name", "origin"},
		"RuntimeCancelSteerRequest":  {"queued_ids", "claim_id", "scope", "discard"},
		"RuntimeCancelSteerResponse": {"contents", "more"},
		"ClaimedMessage":             {"queued_id", "text", "user_blocks"},
		"RuntimeAbortResponse":       {"undelivered"},
		"SessionSummary":             {"queued_messages"},
		"AuthAccountResponse":        {"host_run_id"},
		"AuthPairResponse":           {"host_run_id"},
		"AuthConnectResponse":        {"host_run_id"},
		"AuthDirectResponse":         {"host_run_id"},
	} {
		descriptor := messages.ByName(message)
		require.NotNil(t, descriptor, "%s 不在 schema 里", message)
		for _, field := range fields {
			require.NotNil(t, descriptor.Fields().ByName(field), "%s 缺 %s", message, field)
		}
	}
	require.Nil(t, messages.ByName("MessageQueueNotification").Fields().ByName("seq"))
}
