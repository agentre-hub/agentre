package guard_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protocolversion"
)

// 协议仍有一份编号：没有退役号的空档。这三条守卫因此钉住的是「编号本身就是完整的」
// ——不再有 reserved，字段按当前顺序从 1 连续排到 N、枚举从 0 连续排到 N-1，
// 版本号是当前发布声明的那个（0.2.0：分叉把 fork_session 带上了线）。
//
// 某个版本若确有理由留空档（例如为了不改变已发布线路上的编号），可以在这里**明确地**
// 放宽：改的是这几条用例的意图，而不是顺手删掉断言。

// eachMessage 遍历文件里的每条消息,含 map 产生的嵌套入口消息与嵌套消息。
func eachMessage(t *testing.T, visit func(protoreflect.MessageDescriptor)) {
	t.Helper()
	var walk func(messages protoreflect.MessageDescriptors)
	walk = func(messages protoreflect.MessageDescriptors) {
		for i := range messages.Len() {
			message := messages.Get(i)
			visit(message)
			walk(message.Messages())
		}
	}
	walk(agentrewire.File_agentre_wire_wire_proto.Messages())
}

// eachEnum 遍历文件里的每个枚举,含嵌套枚举。
func eachEnum(t *testing.T, visit func(protoreflect.EnumDescriptor)) {
	t.Helper()
	var walkMessages func(messages protoreflect.MessageDescriptors)
	var walkEnums func(enums protoreflect.EnumDescriptors)
	walkEnums = func(enums protoreflect.EnumDescriptors) {
		for i := range enums.Len() {
			visit(enums.Get(i))
		}
	}
	walkMessages = func(messages protoreflect.MessageDescriptors) {
		for i := range messages.Len() {
			message := messages.Get(i)
			walkEnums(message.Enums())
			walkMessages(message.Messages())
		}
	}
	walkEnums(agentrewire.File_agentre_wire_wire_proto.Enums())
	walkMessages(agentrewire.File_agentre_wire_wire_proto.Messages())
}

// Given 首个版本的协议只有一份编号,
// When  读每条消息与每个枚举的 descriptor,
// Then  reserved 的号与名字都必须为空 —— 退役号在首个版本里不存在,留着它就是在描述历史。
func TestSchema_GivenTheFirstReleaseHasNoHistory_ThenNoMessageOrEnumReservesANumberOrAName(t *testing.T) {
	t.Parallel()

	eachMessage(t, func(message protoreflect.MessageDescriptor) {
		require.Zero(t, message.ReservedRanges().Len(), "%s 还留着 reserved 号", message.FullName())
		require.Zero(t, message.ReservedNames().Len(), "%s 还留着 reserved 名字", message.FullName())
	})
	eachEnum(t, func(enum protoreflect.EnumDescriptor) {
		require.Zero(t, enum.ReservedRanges().Len(), "%s 还留着 reserved 号", enum.FullName())
		require.Zero(t, enum.ReservedNames().Len(), "%s 还留着 reserved 名字", enum.FullName())
	})
}

// Given 每个消息的字段按当前数值顺序排成 1..N、每个枚举排成 0..N-1,
// When  把 descriptor 里的号排序后与连续序号比对,
// Then  两者必须完全一致 —— 有空档、重号或从别处起头都判红。
//
// oneof 里的字段属于它所在的消息:它们与普通字段共用一条序列。
func TestSchema_GivenTheFirstReleaseNumbersInOrder_ThenFieldNumbersAreConsecutiveFromOneAndEnumValuesFromZero(t *testing.T) {
	t.Parallel()

	eachMessage(t, func(message protoreflect.MessageDescriptor) {
		fields := message.Fields()
		numbers := make([]int, 0, fields.Len())
		seen := make(map[protoreflect.FieldNumber]string, fields.Len())
		for i := range fields.Len() {
			field := fields.Get(i)
			if other, ok := seen[field.Number()]; ok {
				t.Errorf("%s: 字段 %s 与 %s 用了同一个号 %d", message.FullName(), field.Name(), other, field.Number())
			}
			seen[field.Number()] = string(field.Name())
			numbers = append(numbers, int(field.Number()))
		}
		requireConsecutive(t, string(message.FullName()), numbers, 1)
	})
	eachEnum(t, func(enum protoreflect.EnumDescriptor) {
		values := enum.Values()
		numbers := make([]int, 0, values.Len())
		seen := make(map[protoreflect.EnumNumber]string, values.Len())
		for i := range values.Len() {
			value := values.Get(i)
			if other, ok := seen[value.Number()]; ok {
				t.Errorf("%s: 枚举值 %s 与 %s 用了同一个号 %d（别名）", enum.FullName(), value.Name(), other, value.Number())
			}
			seen[value.Number()] = string(value.Name())
			numbers = append(numbers, int(value.Number()))
		}
		requireConsecutive(t, string(enum.FullName()), numbers, 0)
	})
}

// requireConsecutive 断言 numbers 恰好是 first..first+len-1 的一个排列。
func requireConsecutive(t *testing.T, name string, numbers []int, first int) {
	t.Helper()
	seen := make(map[int]bool, len(numbers))
	for _, number := range numbers {
		if number < first || number >= first+len(numbers) {
			t.Errorf("%s: 号 %d 不在 %d..%d 之内,编号有空档或起了别的头", name, number, first, first+len(numbers)-1)
			return
		}
		if seen[number] {
			t.Errorf("%s: 号 %d 出现了不止一次", name, number)
			return
		}
		seen[number] = true
	}
	for number := first; number < first+len(numbers); number++ {
		if !seen[number] {
			t.Errorf("%s: 缺了号 %d", name, number)
		}
	}
}

// Given 当前协议已移除旧的兼容窗口字段，且只带着当前版本需要的字段,
// When  读 schema 上的版本号与几条已删除字段的 descriptor,
// Then  版本逐字是 0.15.0,而旧的「最低支持版本」字段、HealthPingResponse.capabilities
// 都已经不在了 —— 兼容判据是相等,没有支持窗口可填,能力位也没有读方了。
func TestSchema_GivenTheCurrentVersion_ThenTheRemovedFieldsAreGone(t *testing.T) {
	t.Parallel()

	require.Equal(t, "0.15.0", protocolversion.Protocol())

	const removed protoreflect.Name = "min_supported_protocol_version"
	eachMessage(t, func(message protoreflect.MessageDescriptor) {
		require.Nil(t, message.Fields().ByName(removed),
			"%s 还带着 %s", message.FullName(), removed)
	})

	health := agentrewire.File_agentre_wire_wire_proto.Messages().ByName("HealthPingResponse")
	require.NotNil(t, health, "HealthPingResponse descriptor is missing")
	require.Nil(t, health.Fields().ByName("capabilities"), "HealthPingResponse 还带着 capabilities")
}

// Given 编号按当前顺序连续排,
// When  读 RpcMethod 的 descriptor,
// Then  LLM_DELETE 紧接在 AUTH_REVOKE(39) 之后占 40 —— 这是编号规则在枚举上的具体后果,
// 不是另一次例外。
func TestSchema_GivenNumberingByCurrentOrder_ThenLLMDeleteFollowsAuthRevoke(t *testing.T) {
	t.Parallel()

	enum := agentrewire.File_agentre_wire_wire_proto.Enums().ByName("RpcMethod")
	require.NotNil(t, enum)

	require.Equal(t, protoreflect.EnumNumber(40),
		enum.Values().ByName("RPC_METHOD_LLM_DELETE").Number(),
		"LLM_DELETE 应当接在 AUTH_REVOKE(39) 之后,占 40")
}

// Given 协议版本写在握手请求体里,对端先按方法编号找到握手方法,才读得到版本,
// When  读四种握手方法的编号,
// Then  它们逐个固定。编号一变,另一版本的对端就会把握手当成别的方法,回一句
// 「未授权」,用户看不到「两端版本不一致」。整理其余编号时要绕开这四个。
func TestSchema_GivenTheVersionTravelsInsideTheHandshake_ThenHandshakeMethodNumbersNeverMove(t *testing.T) {
	t.Parallel()

	require.Equal(t, 1, int(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT))
	require.Equal(t, 37, int(agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR))
	require.Equal(t, 38, int(agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT))
	require.Equal(t, 67, int(agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT))
}
