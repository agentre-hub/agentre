package protowire

import (
	"fmt"

	"github.com/cago-frame/agents/agent/blocks"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// claim.go:领取应答的编码与尺寸预算。内容是完整的,所以靠分批守住载荷上限(超过它拆掉的是整条物理
// 连接):装不下的留在原处,应答标 more。

// maxClaimBytes 是一个领取应答里消息合起来最多多少,余下的留给 RPC 信封。
const maxClaimBytes = wirelimits.MaxPayloadBytes - 64<<10

// ClaimOneResponse 从 candidates 里领走一个应答装得下的几条;装不下的留在原处,标 More。take 把点名的几条移出
// 队列并交回拿得到的,这几条一条都拿不到时接着试后面的,全拿不到才返回它的错误。只丢弃时应答不带内容,不分批。
func ClaimOneResponse(
	candidates []turnhandover.Message, discard bool, take func(ids []string) ([]turnhandover.Message, error),
) (got turnhandover.Claimed, failed error) {
	for left := candidates; len(left) > 0; {
		page := len(left)
		if !discard {
			var err error
			if page, err = claimPageLen(left); err != nil {
				return turnhandover.Claimed{}, err
			}
		}
		taken, err := take(turnhandover.MessageIDs(left[:page]))
		left = left[page:]
		if len(taken) > 0 {
			got = turnhandover.Claimed{Removed: turnhandover.MessageIDs(taken), More: len(left) > 0}
			if !discard {
				got.Messages = taken
			}
			return got, nil
		}
		if failed == nil {
			failed = err
		}
	}
	return got, failed
}

// claimPageLen 是一个应答装得下 msgs 开头的几条。第一条总放得下:它本来就是经一帧收到的,单独交回不会超限。
func claimPageLen(msgs []turnhandover.Message) (int, error) {
	var used int64
	for i, m := range msgs {
		size, err := claimedSize(m)
		if err != nil {
			return 0, err
		}
		if used += size; i > 0 && used > maxClaimBytes {
			return i, nil
		}
	}
	return len(msgs), nil
}

// claimedSize 是 msg 在应答里占多少:它的内容,加 removed 里的编号。
func claimedSize(msg turnhandover.Message) (int64, error) {
	claimed, err := claimedMessageToProto(msg)
	if err != nil {
		return 0, err
	}
	const prefix = 16 // 两处的字段标签与长度前缀
	return int64(proto.Size(claimed)+len(msg.ID)) + prefix, nil
}

// ClaimResponseOf 把一次领取的结果编上线。
func ClaimResponseOf(got turnhandover.Claimed) (*agentrewire.RuntimeCancelSteerResponse, error) {
	out := &agentrewire.RuntimeCancelSteerResponse{Removed: got.Removed, More: got.More}
	for _, m := range got.Messages {
		claimed, err := claimedMessageToProto(m)
		if err != nil {
			return nil, err
		}
		out.Contents = append(out.Contents, claimed)
	}
	return out, nil
}

// ClaimResponseFrom 是 ClaimResponseOf 的反向。
func ClaimResponseFrom(r *agentrewire.RuntimeCancelSteerResponse) (turnhandover.Claimed, error) {
	out := turnhandover.Claimed{Removed: r.GetRemoved(), More: r.GetMore()}
	for _, claimed := range r.GetContents() {
		attachments, err := blocks.DecodeAll(blocksFromProto(claimed.GetUserBlocks()))
		if err != nil {
			return turnhandover.Claimed{}, fmt.Errorf("protowire: decode claimed message: %w", err)
		}
		msg := turnhandover.Message{ID: claimed.GetQueuedId(), Text: claimed.GetText(), Blocks: attachments}
		if len(attachments) > 0 && msg.Text != "" {
			msg.Blocks = append([]blocks.ContentBlock{blocks.TextBlock{Text: msg.Text}}, attachments...)
		}
		out.Messages = append(out.Messages, msg)
	}
	return out, nil
}

// claimedMessageToProto 的 user_blocks 只放附件:正文已经在 text 里,带两份会让一个应答翻倍。
func claimedMessageToProto(m turnhandover.Message) (*agentrewire.ClaimedMessage, error) {
	stored, err := blocks.EncodeAll(transcript.TurnAttachments(m.Text, m.Blocks))
	if err != nil {
		return nil, fmt.Errorf("protowire: encode claimed message: %w", err)
	}
	return &agentrewire.ClaimedMessage{QueuedId: m.ID, Text: m.Text, UserBlocks: blocksToProto(stored)}, nil
}
