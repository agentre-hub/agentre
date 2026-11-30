package guard_test

import (
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 「AI 当时所在目录」只作为现有 ToolCall / ToolResult 消息上的一个新字段过线
// (spec 2026-11-24-chat-right-toolwindows 决策 18):不新增事件类型。
// 字段号 7 是两条消息当前最大字段号之后的第一个空号。

// cwdField 取出消息上的 cwd 字段描述;缺失或形状不对当场判红。
func cwdField(t *testing.T, message proto.Message) protoreflect.FieldDescriptor {
	t.Helper()
	descriptor := message.ProtoReflect().Descriptor()
	field := descriptor.Fields().ByName("cwd")
	if field == nil {
		t.Fatalf("%s has no cwd field", descriptor.FullName())
	}
	if field.Number() != 7 || field.Kind() != protoreflect.StringKind || field.Cardinality() == protoreflect.Repeated {
		t.Fatalf("%s.cwd = #%d %s %s, want #7 singular string", descriptor.FullName(), field.Number(), field.Cardinality(), field.Kind())
	}
	return field
}

// Given 一条带 cwd 的工具调用 / 工具结果;When 编码再解码;Then cwd 原样到达,
// 其余字段不受影响。
func TestToolEventCwd_GivenAValue_WhenRoundTripped_ThenItArrivesVerbatim(t *testing.T) {
	t.Parallel()

	for _, message := range []proto.Message{
		&agentrewire.ToolCall{Id: "t1", Name: "Bash", ParentToolCallId: "p1"},
		&agentrewire.ToolResult{ToolCallId: "t1", Content: "ok", IsError: true},
	} {
		field := cwdField(t, message)
		message.ProtoReflect().Set(field, protoreflect.ValueOfString("/repo/.claude/worktrees/feat"))

		encoded, err := proto.Marshal(message)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		decoded := message.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(encoded, decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !proto.Equal(message, decoded) {
			t.Fatalf("round trip lost data:\n sent %v\n got  %v", message, decoded)
		}
		if got := decoded.ProtoReflect().Get(field).String(); got != "/repo/.claude/worktrees/feat" {
			t.Fatalf("%T cwd = %q", decoded, got)
		}
	}
}

// Given 一段没有 cwd 这一格的字节(发送方没有填它);When 用当前 schema 解码;
// Then cwd 为空(消费方据此回落到会话工作目录),其余字段全部照常读出。
//
// 字节在这里逐字段手编,而不是用当前生成类型编一条「没填 cwd」的消息 —— 后者在 cwd
// 被误写成非空默认值或字段号挪动时照样绿。
func TestToolEventCwd_GivenBytesWithoutTheField_WhenDecoded_ThenCwdIsEmpty(t *testing.T) {
	t.Parallel()

	var callBytes []byte
	callBytes = protowire.AppendTag(callBytes, 1, protowire.BytesType)
	callBytes = protowire.AppendString(callBytes, "t1")
	callBytes = protowire.AppendTag(callBytes, 2, protowire.BytesType)
	callBytes = protowire.AppendString(callBytes, "Bash")
	callBytes = protowire.AppendTag(callBytes, 6, protowire.BytesType)
	callBytes = protowire.AppendString(callBytes, "run-1")

	call := &agentrewire.ToolCall{}
	if err := proto.Unmarshal(callBytes, call); err != nil {
		t.Fatalf("unmarshal ToolCall bytes: %v", err)
	}
	if got := call.ProtoReflect().Get(cwdField(t, call)).String(); got != "" {
		t.Fatalf("ToolCall bytes decoded cwd = %q, want empty", got)
	}
	if call.GetId() != "t1" || call.GetName() != "Bash" || call.GetSubagentRunId() != "run-1" {
		t.Fatalf("ToolCall fields lost: %v", call)
	}

	var resultBytes []byte
	resultBytes = protowire.AppendTag(resultBytes, 1, protowire.BytesType)
	resultBytes = protowire.AppendString(resultBytes, "t1")
	resultBytes = protowire.AppendTag(resultBytes, 2, protowire.BytesType)
	resultBytes = protowire.AppendString(resultBytes, "ok")
	resultBytes = protowire.AppendTag(resultBytes, 3, protowire.VarintType)
	resultBytes = protowire.AppendVarint(resultBytes, 1)
	resultBytes = protowire.AppendTag(resultBytes, 6, protowire.BytesType)
	resultBytes = protowire.AppendBytes(resultBytes, []byte(`{"m":1}`))

	result := &agentrewire.ToolResult{}
	if err := proto.Unmarshal(resultBytes, result); err != nil {
		t.Fatalf("unmarshal ToolResult bytes: %v", err)
	}
	if got := result.ProtoReflect().Get(cwdField(t, result)).String(); got != "" {
		t.Fatalf("ToolResult bytes decoded cwd = %q, want empty", got)
	}
	if result.GetToolCallId() != "t1" || result.GetContent() != "ok" || !result.GetIsError() || string(result.GetMeta()) != `{"m":1}` {
		t.Fatalf("ToolResult fields lost: %v", result)
	}
}
