package app

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

type failingQueueChatSvc struct {
	chat_svc.ChatSvc
	err error
}

func (s failingQueueChatSvc) Enqueue(context.Context, *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
	return nil, s.err
}

func (s failingQueueChatSvc) ChangeQueuedMode(context.Context, *chat_svc.ChangeQueuedModeRequest) (*chat_svc.EnqueueResponse, error) {
	return nil, s.err
}

func (s failingQueueChatSvc) ClaimQueuedMessages(context.Context, *chat_svc.ClaimQueuedMessagesRequest) (*chat_svc.ClaimQueuedMessagesResponse, error) {
	return nil, s.err
}

// Given 会话在 agentred 上、等应答时断了线 When 本机界面插话、改送达方式或领取
// Then 业务码带过桥:少了它,前端会当成被拒绝,把可能已经送达的内容还给用户重发,或丢掉已经领到的内容。
func TestAppChatQueueBindings_CarryTheBusinessCode(t *testing.T) {
	prev := chat_svc.Chat()
	chat_svc.RegisterChat(failingQueueChatSvc{err: &httputils.Error{Code: code.RemoteRunnerConnectionLost, Msg: "连接已断开"}})
	t.Cleanup(func() { chat_svc.RegisterChat(prev) })
	a := &App{ctx: context.Background()}

	for name, call := range map[string]func() error{
		"EnqueueChatMessage":          func() error { _, err := a.EnqueueChatMessage(&chat_svc.EnqueueRequest{}); return err },
		"ChangeQueuedChatMessageMode": func() error { _, err := a.ChangeQueuedChatMessageMode(&chat_svc.ChangeQueuedModeRequest{}); return err },
		"ClaimQueuedChatMessages": func() error {
			_, err := a.ClaimQueuedChatMessages(&chat_svc.ClaimQueuedMessagesRequest{})
			return err
		},
	} {
		assert.EqualError(t, call(), "agentre-code:20502 连接已断开", name)
	}
}
