package openclaw

import (
	"encoding/base64"
	"fmt"
	"strings"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// chatSendRequest 是 chat.send 的参数，开轮与运行中插话共用。IdempotencyKey 就是网关给这条
// 消息的 runId：送达回执、撤回都按它认。
type chatSendRequest struct {
	Message        string           `json:"message"`
	AgentID        string           `json:"agentId,omitempty"`
	SessionKey     string           `json:"sessionKey"`
	Deliver        bool             `json:"deliver"`
	IdempotencyKey string           `json:"idempotencyKey"`
	QueueMode      string           `json:"queueMode,omitempty"`
	Attachments    []chatAttachment `json:"attachments,omitempty"`
}

const (
	// queueModeSteer 让网关把消息插进在跑的 run。
	queueModeSteer = "steer"
	// queueModeFollowup 让消息等在跑的 run 结束再按自己的 runId 跑。
	queueModeFollowup = "followup"
)

type chatAttachment struct {
	Type     string `json:"type"`
	MimeType string `json:"mimeType"`
	FileName string `json:"fileName"`
	Content  string `json:"content"` // base64
}

// imageAttachments 把一条消息里的图片写成 chat.send 的附件；没有图片时为空。
func imageAttachments(blocks []cagoblocks.ContentBlock) []chatAttachment {
	attachments := agentruntime.ExtractInlineImages(blocks, func(data []byte, mimeType string) chatAttachment {
		if mimeType == "" {
			mimeType = "image/png"
		}
		return chatAttachment{Type: "image", MimeType: mimeType, Content: base64.StdEncoding.EncodeToString(data)}
	})
	for i := range attachments {
		_, ext, _ := strings.Cut(attachments[i].MimeType, "/")
		attachments[i].FileName = fmt.Sprintf("image-%d.%s", i+1, ext)
	}
	return attachments
}
