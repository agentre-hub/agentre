package transcript_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
)

// turnStep 是一轮里对 assistant 消息正文的一次改动:index == 当前块数时追加,否则原地
// 改写那一块;publish 表示这一步之后宿主 checkpoint 并发布一次(每个 ToolResult 一次)。
type turnStep struct {
	index   int
	block   string
	publish bool
}

func storedBlockJSON(blockType string, data any) string {
	body, err := json.Marshal(map[string]any{"type": blockType, "data": data})
	if err != nil {
		panic(err)
	}
	return string(body)
}

// filler 造 n 字节、按 seed 区分的正文,让每一块的字节都不同。
func filler(seed, n int) string {
	unit := fmt.Sprintf("line %d of the synthetic transcript; ", seed)
	return strings.Repeat(unit, n/len(unit)+1)[:n]
}

// syntheticTurn 造一轮接近实测形状的 assistant 正文改动序列(实测一条消息长到 1723 块 / 2 MB,
// 被 checkpoint 840 次)。每个循环:thinking、text、tool_use,每三次调用在调用旁落一块目录
// 记录(recordToolCwd 的做法)、结果到达时再原地补上结果目录;结果约 3.5 KB,每 20 个有一个
// 9 KB。第 2 个循环插一张 pending 审批卡,两成多进度时原地改成 approved;每 11 个循环给更早的
// 一个调用补落一块目录记录(记录落在结果之后的形状)。
func syntheticTurn(cycles int) []turnStep {
	var steps []turnStep
	n := 0
	appendBlock := func(block string, publish bool) int {
		steps = append(steps, turnStep{index: n, block: block, publish: publish})
		n++
		return n - 1
	}
	approval := func(status string) string {
		return storedBlockJSON("tool_approval", map[string]any{
			"tool_key": "ctl", "request_id": "ctl-1", "tool_name": "ctl_update_provider",
			"tool_input": map[string]any{"command": "agrctl update provider openrouter", "id": 4}, "status": status,
		})
	}
	approvalIdx := -1
	for i := range cycles {
		id := fmt.Sprintf("toolu_%05d", i)
		appendBlock(storedBlockJSON("thinking", map[string]any{"text": filler(i, 500)}), false)
		appendBlock(storedBlockJSON("text", map[string]any{"text": filler(i+1, 600)}), false)
		appendBlock(storedBlockJSON("tool_use", map[string]any{"id": id, "name": "Bash", "input": map[string]any{"command": filler(i+2, 400)}}), false)
		cwdIdx := -1
		if i%3 == 0 {
			cwdIdx = appendBlock(storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": id, "cwd": fmt.Sprintf("/repo/%d", i%7)}), false)
		}
		size := 3500
		if i%20 == 0 {
			size = 9000
		}
		appendBlock(storedBlockJSON("tool_result", map[string]any{"tool_use_id": id, "content": []any{map[string]any{"type": "text", "data": map[string]any{"text": filler(i+3, size)}}}}), cwdIdx < 0)
		if cwdIdx >= 0 {
			steps = append(steps, turnStep{index: cwdIdx, block: storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": id, "cwd": fmt.Sprintf("/repo/%d", i%7), "result_cwd": fmt.Sprintf("/repo/%d/wt", i%7)}), publish: true})
		}
		if i%11 == 5 {
			appendBlock(storedBlockJSON("tool_cwd", map[string]any{"tool_call_id": fmt.Sprintf("toolu_%05d", i-4), "cwd": "/late"}), false)
		}
		if i == 2 {
			approvalIdx = appendBlock(approval("pending"), true)
		}
		if i == cycles*2/5 && approvalIdx >= 0 {
			steps = append(steps, turnStep{index: approvalIdx, block: approval("approved"), publish: true})
		}
	}
	return steps
}

// turnMessage 按步骤推进的 assistant 消息:blocks 是当前正文的元素,message 交出那一刻的实体。
type turnMessage struct {
	blocks []string
}

func (m *turnMessage) apply(step turnStep) {
	if step.index == len(m.blocks) {
		m.blocks = append(m.blocks, step.block)
		return
	}
	m.blocks[step.index] = step.block
}

func (m *turnMessage) message() *transcript_entity.Message {
	return &transcript_entity.Message{
		ID: 42, SessionID: 7, Role: "assistant", Seq: 3, Createtime: 1_765_000_000,
		BlocksJSON: "[" + strings.Join(m.blocks, ",") + "]",
	}
}

// syntheticMessage 是整轮跑完之后的那条消息。
func syntheticMessage(cycles int) *transcript_entity.Message {
	m := &turnMessage{}
	for _, step := range syntheticTurn(cycles) {
		m.apply(step)
	}
	return m.message()
}

// benchCycles 让合成消息落在 ~1500 块 / ~2 MB(实测量级)。
const benchCycles = 345

// publishFunc 是一次「投影 → 挑帧 → 记账」:宿主每次 checkpoint 之后做的那件事。
type publishFunc func(b *testing.B, publisher *transcript.FramePublisher, msg *transcript_entity.Message, final bool) int

func publishReference(b *testing.B, publisher *transcript.FramePublisher, msg *transcript_entity.Message, final bool) int {
	keyed, err := transcript.ProjectKeyedMessage("conv-bench", msg)
	if err != nil {
		b.Fatal(err)
	}
	pending := publisher.Pending(keyed, final)
	publisher.Commit(pending)
	return len(pending)
}

// publishMemo 是宿主现在走的那条:经 publisher 的记忆投影。
func publishMemo(b *testing.B, publisher *transcript.FramePublisher, msg *transcript_entity.Message, final bool) int {
	keyed, err := publisher.Project("conv-bench", msg)
	if err != nil {
		b.Fatal(err)
	}
	pending := publisher.Pending(keyed, final)
	publisher.Commit(pending)
	return len(pending)
}

var publishVariants = []struct {
	name    string
	publish publishFunc
}{
	{name: "reference", publish: publishReference},
	{name: "memo", publish: publishMemo},
}

// BenchmarkProjectKeyedMessage_Large 量把一条 ~1500 块 / ~2 MB 的 assistant 消息整条摊成带
// 位置的持久帧一次的代价(无缓存的参照实现)。
func BenchmarkProjectKeyedMessage_Large(b *testing.B) {
	msg := syntheticMessage(benchCycles)
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(msg.BlocksJSON), &raw); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := transcript.ProjectKeyedMessage("conv-bench", msg); err != nil {
			b.Fatal(err)
		}
	}
	// ResetTimer 会清掉自报指标,所以放在循环之后报。
	b.ReportMetric(float64(len(raw)), "blocks")
	b.ReportMetric(float64(len(msg.BlocksJSON)), "body-B")
}

// BenchmarkPublish_LateCheckpoint 量一轮后段的一次 checkpoint 发布:消息已有 ~1500 块且都发过,
// 追加一个调用 + 结果后再发布一次。每 50 次迭代(计时外)重建起点,让消息大小不随 b.N 漂移。
func BenchmarkPublish_LateCheckpoint(b *testing.B) {
	base := syntheticTurn(benchCycles)
	for _, variant := range publishVariants {
		b.Run(variant.name, func(b *testing.B) {
			var m *turnMessage
			var publisher *transcript.FramePublisher
			reset := func() {
				m = &turnMessage{}
				for _, step := range base {
					m.apply(step)
				}
				publisher = transcript.NewFramePublisher()
				variant.publish(b, publisher, m.message(), false)
			}
			reset()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if i > 0 && i%50 == 0 {
					b.StopTimer()
					reset()
					b.StartTimer()
				}
				b.StopTimer()
				id := fmt.Sprintf("toolu_late_%d", i)
				m.apply(turnStep{index: len(m.blocks), block: storedBlockJSON("tool_use", map[string]any{"id": id, "name": "Read"})})
				m.apply(turnStep{index: len(m.blocks), block: storedBlockJSON("tool_result", map[string]any{"tool_use_id": id, "content": []any{map[string]any{"type": "text", "data": map[string]any{"text": filler(i, 3500)}}}})})
				msg := m.message()
				b.StartTimer()
				if variant.publish(b, publisher, msg, false) == 0 {
					b.Fatal("the appended tool frames were not published")
				}
			}
		})
	}
}

// BenchmarkPublish_Turn 量整整一轮:正文从空长到 ~1500 块,每个结果之后发布一次(轮内口径),
// 其间原地改写一张审批卡与若干目录记录,最后收口发布一次。一次迭代 = 一整轮。
func BenchmarkPublish_Turn(b *testing.B) {
	steps := syntheticTurn(benchCycles)
	for _, variant := range publishVariants {
		b.Run(variant.name, func(b *testing.B) {
			b.ReportAllocs()
			publishes := 0
			for i := 0; i < b.N; i++ {
				m := &turnMessage{}
				publisher := transcript.NewFramePublisher()
				for _, step := range steps {
					m.apply(step)
					if !step.publish {
						continue
					}
					b.StopTimer()
					msg := m.message()
					b.StartTimer()
					variant.publish(b, publisher, msg, false)
					publishes++
				}
				variant.publish(b, publisher, m.message(), true)
				publishes++
			}
			b.ReportMetric(float64(publishes)/float64(b.N), "publishes/op")
		})
	}
}
