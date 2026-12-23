package transcript

// source.go 把「提交方的设备身份」盖进一条用户消息的正文块。
//
// 它是**两个宿主共用的那一份**:agentred 与桌面端都要为「别人发过来的那一句」留下
// 来源标识,而这份标识骑在文本块的 data 里(不是消息级的一列)—— 块→帧投影原样把它
// 带给消费方,消费方据它渲染来源 pill。两边各写一份就会在键名、覆盖时机或「盖第几个
// 块」上分叉,而分叉的表现是同一句话在两台宿主上渲染出不同的来源(规格 2026-09-05
// 决策 2:一份投影,一份实现)。

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// UserSource 是一条用户消息的**提交方设备身份**与可选附带元数据。空值(Device 为空且
// 没有 SurfaceReplies)表示本机普通发送 —— 不盖任何附加字段,与「没有来源」是同一种字节。
//
// 它是宿主之间传这些格的那一份形状:agentred 从 runtime.run 取,桌面端从请求/中继连接取,
// 最后都交给 StampUserMessageSource / StampUserMessageSurfaceReplies 盖进同一个位置。
type UserSource struct {
	Device         devicefp.Initiator
	Name           string
	Origin         *agentruntime.TurnOrigin
	SurfaceReplies []agentruntime.SurfaceReply
}

// StampUserMessageSurfaceReplies 把用户消息带的 SurfaceReply 盖进 blocksJSON 里第一个文本块的
// data.surface_replies，交回改写后的 JSON；没有时原样交回。
func StampUserMessageSurfaceReplies(blocksJSON string, replies []agentruntime.SurfaceReply) (string, error) {
	if len(replies) == 0 {
		return blocksJSON, nil
	}
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return "", fmt.Errorf("decode user message surface replies: %w", err)
	}
	for index := range stored {
		if stored[index].Type != "text" && stored[index].Type != "display_text" {
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(stored[index].Data, &data); err != nil {
			return "", fmt.Errorf("decode user text surface replies: %w", err)
		}
		encodedReplies, err := json.Marshal(replies)
		if err != nil {
			return "", fmt.Errorf("encode surface replies: %w", err)
		}
		data["surface_replies"] = encodedReplies
		encoded, err := json.Marshal(data)
		if err != nil {
			return "", fmt.Errorf("encode user text surface replies: %w", err)
		}
		stored[index].Data = encoded
		all, err := json.Marshal(stored)
		if err != nil {
			return "", fmt.Errorf("encode user message surface replies: %w", err)
		}
		return string(all), nil
	}
	return blocksJSON, nil
}

// UserMessageSurfaceReplies 从用户消息的 blocksJSON 读回落库的 SurfaceReply；没有或无法解码时
// 返回 nil。
func UserMessageSurfaceReplies(blocksJSON string) []agentruntime.SurfaceReply {
	var stored []blocks.StoredBlock
	if json.Unmarshal([]byte(blocksJSON), &stored) != nil {
		return nil
	}
	for _, block := range stored {
		if block.Type != "text" && block.Type != "display_text" {
			continue
		}
		var data struct {
			SurfaceReplies []agentruntime.SurfaceReply `json:"surface_replies"`
		}
		if json.Unmarshal(block.Data, &data) == nil && len(data.SurfaceReplies) > 0 {
			return data.SurfaceReplies
		}
	}
	return nil
}

// StampUserMessageSource 把 device / name 盖进 blocksJSON 里**第一个**文本块的 data,
// 交回改写后的 JSON。
//
// 只盖第一个:一条用户消息的来源是整条的属性,重复盖在每个块上只会让载荷变大、并给
// 「块之间来源不一致」留下表达空间。device 为空(本机发的)时原样交回,不做任何改写 ——
// 空来源和「没有来源」必须是同一种字节,否则同一句话在两台宿主上投影出不同的帧。
//
// name 为空只盖设备指纹:名字是可选的展示信息,拿不到时消费方回退成指纹。
func StampUserMessageSource(blocksJSON string, device devicefp.Initiator, name string) (string, error) {
	if device == "" {
		return blocksJSON, nil
	}
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return "", fmt.Errorf("decode user message source: %w", err)
	}
	for index := range stored {
		if stored[index].Type != "text" && stored[index].Type != "display_text" {
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(stored[index].Data, &data); err != nil {
			return "", fmt.Errorf("decode user text source: %w", err)
		}
		encodedDevice, _ := json.Marshal(device)
		data["sourceDevice"] = encodedDevice
		if name != "" {
			encodedName, _ := json.Marshal(name)
			data["sourceDeviceName"] = encodedName
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			return "", fmt.Errorf("encode user text source: %w", err)
		}
		stored[index].Data = encoded
		all, err := json.Marshal(stored)
		if err != nil {
			return "", fmt.Errorf("encode user message source: %w", err)
		}
		return string(all), nil
	}
	return blocksJSON, nil
}

// StampUserMessageOrigin 把应用或插件发起本轮的来源信息盖进 blocksJSON 里第一个文本块的
// data.origin，供转录投影还原 UserMessage.Origin；origin 为空时原样返回。
func StampUserMessageOrigin(blocksJSON string, origin *agentruntime.TurnOrigin) (string, error) {
	if origin == nil || (strings.TrimSpace(origin.Kind) == "" && strings.TrimSpace(origin.Name) == "") {
		return blocksJSON, nil
	}
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return "", fmt.Errorf("decode user message origin: %w", err)
	}
	for index := range stored {
		if stored[index].Type != "text" && stored[index].Type != "display_text" {
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(stored[index].Data, &data); err != nil {
			return "", fmt.Errorf("decode user text origin: %w", err)
		}
		encodedOrigin, err := json.Marshal(origin)
		if err != nil {
			return "", fmt.Errorf("encode user origin: %w", err)
		}
		data["origin"] = encodedOrigin
		encoded, err := json.Marshal(data)
		if err != nil {
			return "", fmt.Errorf("encode user text origin: %w", err)
		}
		stored[index].Data = encoded
		all, err := json.Marshal(stored)
		if err != nil {
			return "", fmt.Errorf("encode user message origin: %w", err)
		}
		return string(all), nil
	}
	return blocksJSON, nil
}
