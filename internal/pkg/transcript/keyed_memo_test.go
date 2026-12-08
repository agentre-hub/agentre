package transcript_test

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
)

// memoHarness 让同一串正文改动同时走两条路:记忆版(FramePublisher.Project)与无缓存的参照
// (ProjectKeyedMessage),各自配一本发布台账,每一步都按宿主的做法「投影 → 挑帧 → 记账」。
type memoHarness struct {
	t      *testing.T
	memo   *transcript.FramePublisher
	ref    *transcript.FramePublisher
	convID string
}

func newMemoHarness(t *testing.T) *memoHarness {
	return &memoHarness{t: t, memo: transcript.NewFramePublisher(), ref: transcript.NewFramePublisher(), convID: "conv-memo"}
}

// publish 断言记忆版投影出的帧(位置、块类型、帧内容、指纹、时刻)与参照逐格相同,两个
// 口径(轮内 / 收口)挑出的待发帧也相同,然后按 final 记账。
func (h *memoHarness) publish(step string, msg *transcript_entity.Message, final bool) {
	h.t.Helper()
	got, gotErr := h.memo.Project(h.convID, msg)
	want, wantErr := transcript.ProjectKeyedMessage(h.convID, msg)
	if wantErr != nil {
		require.Errorf(h.t, gotErr, "%s: reference failed with %v", step, wantErr)
		assert.Equalf(h.t, wantErr.Error(), gotErr.Error(), "%s: error", step)
		return
	}
	require.NoErrorf(h.t, gotErr, "%s", step)
	require.Equalf(h.t, want, got, "%s: keyed frames", step)
	for _, settled := range []bool{false, true} {
		require.Equalf(h.t, h.ref.Pending(want, settled), h.memo.Pending(got, settled), "%s: pending(final=%v)", step, settled)
	}
	h.ref.Commit(h.ref.Pending(want, final))
	h.memo.Commit(h.memo.Pending(got, final))
}

// Given 一整轮的正文改动(追加思考 / 正文 / 调用 / 结果,在调用旁落目录记录、结果到达时原地补
// 结果目录,给更早的调用补落记录,一张审批卡从 pending 原地改成 approved),When 每个结果之后
// 都经记忆版投影并发布,Then 每一步与无缓存的参照逐格相同,收口那一发也相同。
func TestFramePublisherProject_GivenAWholeTurn_ThenEveryCheckpointMatchesTheReference(t *testing.T) {
	t.Parallel()

	h := newMemoHarness(t)
	m := &turnMessage{}
	for i, step := range syntheticTurn(30) {
		m.apply(step)
		if step.publish {
			h.publish(fmt.Sprintf("step %d", i), m.message(), false)
		}
	}
	final := m.message()
	final.Model, final.DurationMs, final.PromptTokens, final.CompletionTokens = "claude", 1200, 10, 20
	h.publish("final", final, true)
}

// Given 记忆版已经投影过一条消息,When 消息实体上除正文以外的任意一格变了(用量、错误、
// 模型、时刻、会话、设备……逐格用反射枚举,将来新增的列也自动覆盖),Then 投影仍与参照
// 相同 —— 任何一格只要会影响单块投影却没进缓存的键,这里就会判红。
func TestFramePublisherProject_GivenAnyMessageFieldChanges_ThenMatchesTheReference(t *testing.T) {
	t.Parallel()

	base := syntheticMessage(6)
	fields := reflect.TypeOf(*base)
	for i := range fields.NumField() {
		field := fields.Field(i)
		if field.Name == "BlocksJSON" {
			continue
		}
		// 未导出字段不是列、也不是投影的输入:实体上附带的解码只在 BlocksJSON 仍是它
		// 对应的那个串时作数,投影读的是 BlocksJSON 本身。
		if !field.IsExported() {
			continue
		}
		t.Run(field.Name, func(t *testing.T) {
			t.Parallel()
			h := newMemoHarness(t)
			h.publish("prime", base, false)
			changed := *base
			value := reflect.ValueOf(&changed).Elem().Field(i)
			switch value.Kind() {
			case reflect.Int, reflect.Int64:
				value.SetInt(value.Int() + 7)
			case reflect.Float64:
				value.SetFloat(value.Float() + 1.5)
			case reflect.String:
				value.SetString(value.String() + "-changed")
			default:
				t.Fatalf("field %s has kind %s; teach this test how to change it", field.Name, value.Kind())
			}
			h.publish("changed "+field.Name, &changed, false)
			h.publish("changed "+field.Name+" final", &changed, true)
		})
	}
}

// Given 记忆版刚投影过一条正文,When 依次:改掉一条更早的目录记录、把一块目录记录原地换成
// 别的块、同一个调用落第二条记录、截短正文、正文坏掉再恢复、换一条消息再换回来、换对话,
// Then 每一步与参照相同(坏正文时连错误都相同)。
func TestFramePublisherProject_GivenEdgeEdits_ThenMatchesTheReference(t *testing.T) {
	t.Parallel()

	h := newMemoHarness(t)
	blocks := []string{
		storedBlockJSON("tool_use", map[string]any{"id": "t1", "name": "Bash", "input": map[string]any{"command": "ls"}}),
		storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": "t1", "cwd": "/repo"}),
		storedBlockJSON("tool_result", map[string]any{"tool_use_id": "t1", "content": []any{map[string]any{"type": "text", "data": map[string]any{"text": "ok"}}}}),
		storedBlockJSON("text", map[string]any{"text": "done"}),
		storedBlockJSON("tool_use", map[string]any{"id": "t2", "name": "Read"}),
		storedBlockJSON("tool_result", map[string]any{"tool_use_id": "t2", "content": []any{}}),
	}
	assistant := func(blocks []string) *transcript_entity.Message {
		return &transcript_entity.Message{ID: 9, SessionID: 7, Role: "assistant", Seq: 2, Createtime: 100,
			BlocksJSON: "[" + strings.Join(blocks, ",") + "]"}
	}
	h.publish("prime", assistant(blocks), false)

	blocks[1] = storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": "t1", "cwd": "/repo/moved", "result_cwd": "/repo/wt"})
	h.publish("earlier cwd record changed", assistant(blocks), false)

	blocks = append(blocks, storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": "t2", "cwd": "/late"}))
	h.publish("late record for an earlier call", assistant(blocks), false)

	blocks = append(blocks, storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": "t1", "cwd": "/second"}))
	h.publish("second record for the same call wins", assistant(blocks), false)

	blocks[1] = storedBlockJSON("text", map[string]any{"text": "the record became text"})
	h.publish("record replaced in place", assistant(blocks), false)

	blocks = blocks[:3]
	h.publish("truncated", assistant(blocks), false)

	h.publish("empty body", &transcript_entity.Message{ID: 9, SessionID: 7, Role: "assistant", Seq: 2, Createtime: 100}, false)

	broken := assistant(blocks)
	broken.BlocksJSON = broken.BlocksJSON[:len(broken.BlocksJSON)-5]
	h.publish("malformed body", broken, false)
	h.publish("malformed block payload", assistant(append(append([]string(nil), blocks...), `{"type":"tool_use","data":{"id":5}}`)), false)
	h.publish("restored", assistant(blocks), false)

	user := &transcript_entity.Message{ID: 10, SessionID: 7, Role: "user", Seq: 3, Createtime: 200,
		BlocksJSON: `[{"type":"text","data":{"text":"look"}},{"type":"image","data":{"media_type":"image/png","source":{"inline":"AQID"}}},{"type":"tool_cwd","data":{"tool_call_id":"t1","cwd":"/user"}}]`}
	h.publish("another message", user, true)
	h.publish("back to the assistant message", assistant(blocks), false)

	sameID := assistant(blocks)
	sameID.Role = "user"
	h.publish("same id, other role", sameID, false)

	h.convID = "conv-other"
	h.publish("another conversation", assistant(blocks), true)
}

// Given 一串伪随机的正文改动(追加各种块、原地改写更早的块、截短、改消息级字段、偶尔换一条
// 消息),When 每一步都经记忆版投影并发布,Then 每一步与参照相同。种子固定,红了可复现。
func TestFramePublisherProject_GivenRandomEdits_ThenMatchesTheReference(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewSource(20261208))
	h := newMemoHarness(t)
	toolID := func() string { return fmt.Sprintf("t%d", rng.Intn(12)) }
	generators := []func() string{
		func() string {
			return storedBlockJSON("text", map[string]any{"text": filler(rng.Intn(1000), 40+rng.Intn(80))})
		},
		func() string { return storedBlockJSON("thinking", map[string]any{"text": filler(rng.Intn(1000), 40)}) },
		func() string { return storedBlockJSON("tool_use", map[string]any{"id": toolID(), "name": "Bash"}) },
		func() string {
			return storedBlockJSON("tool_result", map[string]any{"tool_use_id": toolID(), "content": []any{map[string]any{"type": "text", "data": map[string]any{"text": "r"}}}})
		},
		func() string {
			return storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": toolID(), "cwd": fmt.Sprintf("/d%d", rng.Intn(4)), "result_cwd": fmt.Sprintf("/r%d", rng.Intn(4))})
		},
		func() string {
			return storedBlockJSON("tool_approval", map[string]any{"tool_key": "ctl", "request_id": "r1", "tool_name": "x", "status": []string{"pending", "approved", "denied"}[rng.Intn(3)]})
		},
		func() string {
			return storedBlockJSON("nested_tool_use", map[string]any{"id": "n1", "name": "Read", "parent_tool_call_id": toolID(), "cwd": "/n"})
		},
	}
	msg := &transcript_entity.Message{ID: 1, SessionID: 7, Role: "assistant", Seq: 1, Createtime: 10}
	var blocks []string
	for step := range 400 {
		switch op := rng.Intn(10); {
		case op < 5 || len(blocks) == 0:
			blocks = append(blocks, generators[rng.Intn(len(generators))]())
		case op < 8:
			blocks[rng.Intn(len(blocks))] = generators[rng.Intn(len(generators))]()
		case op == 8:
			blocks = blocks[:rng.Intn(len(blocks))]
		default:
			if rng.Intn(4) == 0 {
				msg.ID++
			}
			msg.ErrorText, msg.PromptTokens = fmt.Sprintf("e%d", rng.Intn(3)), rng.Intn(3)
		}
		msg.BlocksJSON = "[" + strings.Join(blocks, ",") + "]"
		h.publish(fmt.Sprintf("step %d", step), msg, rng.Intn(5) == 0)
	}
}
