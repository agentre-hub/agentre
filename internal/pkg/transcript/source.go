package transcript

// source.go 把「提交方的设备身份」等整条消息的属性盖进一条用户消息的正文块。
//
// 它是**两个宿主共用的那一份**:agentred 与桌面端都要为「别人发过来的那一句」留下
// 来源标识,而这份标识骑在块的 data 里(不是消息级的一列)—— 块→帧投影原样把它
// 带给消费方,消费方据它渲染来源 pill。两边各写一份就会在键名、覆盖时机或「盖第几个
// 块」上分叉,而分叉的表现是同一句话在两台宿主上渲染出不同的来源(规格 2026-09-05
// 决策 2:一份投影,一份实现)。
//
// 盖在哪一块由 messageCarrier 定:第一个文本块;只有图片的消息没有文本块,盖在第一张图上。

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// UserSource 是一条用户消息的**提交方设备身份**与可选附带元数据。零值表示本机普通发送
// —— 不盖任何附加字段,与「没有来源」是同一种字节。
//
// 它是宿主之间传这些格的那一份形状:agentred 从 runtime.run 取,桌面端从请求/中继连接取,
// 最后都交给 StampUserMessage 盖进同一个位置。
type UserSource struct {
	Device         devicefp.Initiator
	Name           string
	Origin         *agentruntime.TurnOrigin
	SurfaceReplies []agentruntime.SurfaceReply
	// Note 注明这条消息是在什么情况下写进转录的,空 = 正常送达。
	Note agentruntime.SteerNote
}

// SourceOf 交回一条送达的插话该盖的那几格。来源标识(Origin)不随插话走,由宿主另记。
func SourceOf(steer agentruntime.ConsumedSteer) UserSource {
	return UserSource{Device: steer.SourcePeer, Name: steer.SourceName, SurfaceReplies: steer.SurfaceReplies, Note: steer.Note}
}

// userMessageData 是盖进承载块 data 的那几格的落库形态。
type userMessageData struct {
	SourceDevice     string                      `json:"sourceDevice"`
	SourceDeviceName string                      `json:"sourceDeviceName"`
	Origin           *agentruntime.TurnOrigin    `json:"origin"`
	SurfaceReplies   []agentruntime.SurfaceReply `json:"surface_replies"`
	Note             agentruntime.SteerNote      `json:"note"`
}

func (d userMessageData) source() UserSource {
	return UserSource{
		Device: devicefp.Initiator(d.SourceDevice), Name: d.SourceDeviceName,
		Origin: d.Origin, SurfaceReplies: d.SurfaceReplies, Note: d.Note,
	}
}

// messageCarrier 交回承载整条消息属性的那一块的下标;一块都承载不了时为 -1。typeAt 报第 i 块的
// 块类型。
func messageCarrier(n int, typeAt func(i int) string) int {
	image := -1
	for i := range n {
		switch typeAt(i) {
		case "text", "display_text":
			return i
		case "image":
			if image < 0 {
				image = i
			}
		}
	}
	return image
}

func storedTypeAt(stored []blocks.StoredBlock) func(i int) string {
	return func(i int) string { return stored[i].Type }
}

// stampCarrier 把 fields 盖进 blocksJSON 的承载块,交回改写后的 JSON;没有承载块时原样交回。
// what 只进错误文案。
func stampCarrier(blocksJSON, what string, fields map[string]any) (string, error) {
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return "", fmt.Errorf("decode user message %s: %w", what, err)
	}
	index := messageCarrier(len(stored), storedTypeAt(stored))
	if index < 0 {
		return blocksJSON, nil
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(stored[index].Data, &data); err != nil {
		return "", fmt.Errorf("decode user message block for %s: %w", what, err)
	}
	for key, value := range fields {
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("encode %s: %w", what, err)
		}
		data[key] = encoded
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("encode user message block for %s: %w", what, err)
	}
	stored[index].Data = encoded
	all, err := json.Marshal(stored)
	if err != nil {
		return "", fmt.Errorf("encode user message %s: %w", what, err)
	}
	return string(all), nil
}

// StampUserMessage 把 source 里有值的几格都盖进 blocksJSON,零值原样交回。
func StampUserMessage(blocksJSON string, source UserSource) (string, error) {
	stamped, err := StampUserMessageSource(blocksJSON, source.Device, source.Name)
	if err != nil {
		return "", err
	}
	if stamped, err = StampUserMessageSurfaceReplies(stamped, source.SurfaceReplies); err != nil {
		return "", err
	}
	if stamped, err = StampUserMessageOrigin(stamped, source.Origin); err != nil {
		return "", err
	}
	return StampUserMessageNote(stamped, source.Note)
}

// UserMessageSource 读回盖进一条用户消息的那几格;没盖过或解不开时为零值。
func UserMessageSource(blocksJSON string) UserSource {
	var stored []blocks.StoredBlock
	if json.Unmarshal([]byte(blocksJSON), &stored) != nil {
		return UserSource{}
	}
	index := messageCarrier(len(stored), storedTypeAt(stored))
	if index < 0 {
		return UserSource{}
	}
	var data userMessageData
	if json.Unmarshal(stored[index].Data, &data) != nil {
		return UserSource{}
	}
	source := data.source()
	// 一轮开头那一行可能接着后来送达的几条（见 AppendToUserRow），各带各的答复。
	for _, block := range stored[index+1:] {
		var more userMessageData
		if json.Unmarshal(block.Data, &more) == nil {
			source.SurfaceReplies = append(source.SurfaceReplies, more.SurfaceReplies...)
		}
	}
	return source
}

// StampUserMessageSurfaceReplies 把用户消息带的 SurfaceReply 盖进 data.surface_replies，交回改写后的
// JSON；没有时原样交回。
func StampUserMessageSurfaceReplies(blocksJSON string, replies []agentruntime.SurfaceReply) (string, error) {
	if len(replies) == 0 {
		return blocksJSON, nil
	}
	return stampCarrier(blocksJSON, "surface replies", map[string]any{"surface_replies": replies})
}

// UserMessageSurfaceReplies 从用户消息的 blocksJSON 读回落库的 SurfaceReply；没有或无法解码时
// 返回 nil。
func UserMessageSurfaceReplies(blocksJSON string) []agentruntime.SurfaceReply {
	return UserMessageSource(blocksJSON).SurfaceReplies
}

// StampUserMessageNote 把送达注记盖进 data.note;空注记(引擎确认读到、或本来就是一轮的提问)
// 原样交回。
func StampUserMessageNote(blocksJSON string, note agentruntime.SteerNote) (string, error) {
	if note == "" {
		return blocksJSON, nil
	}
	return stampCarrier(blocksJSON, "note", map[string]any{"note": note})
}

// StampUserMessageSource 把 device / name 盖进 blocksJSON,交回改写后的 JSON。
//
// 只盖一块:一条用户消息的来源是整条的属性,重复盖在每个块上只会让载荷变大、并给
// 「块之间来源不一致」留下表达空间。device 为空(本机发的)时原样交回,不做任何改写 ——
// 空来源和「没有来源」必须是同一种字节,否则同一句话在两台宿主上投影出不同的帧。
//
// name 为空只盖设备指纹:名字是可选的展示信息,拿不到时消费方回退成指纹。
func StampUserMessageSource(blocksJSON string, device devicefp.Initiator, name string) (string, error) {
	if device == "" {
		return blocksJSON, nil
	}
	fields := map[string]any{"sourceDevice": device}
	if name != "" {
		fields["sourceDeviceName"] = name
	}
	return stampCarrier(blocksJSON, "source", fields)
}

// StampUserMessageOrigin 把应用或插件发起本轮的来源信息盖进 data.origin，供转录投影还原
// UserMessage.Origin；origin 为空时原样返回。
func StampUserMessageOrigin(blocksJSON string, origin *agentruntime.TurnOrigin) (string, error) {
	if origin == nil || (strings.TrimSpace(origin.Kind) == "" && strings.TrimSpace(origin.Name) == "") {
		return blocksJSON, nil
	}
	return stampCarrier(blocksJSON, "origin", map[string]any{"origin": origin})
}
