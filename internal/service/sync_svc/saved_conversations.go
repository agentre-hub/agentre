package sync_svc

import "context"

//go:generate mockgen -source saved_conversations.go -destination mock_sync_svc/mock_saved_conversations.go

// SavedConversationLookup 问账号里保存着哪些会话。哪些会话保存到账号只由 server 决定，本机
// 没有这份记录。
//
// 它是同步出入口的可选能力（server_svc 实现它）：没有它（单机构建、测试替身）时，只上传已保存
// 会话的那些对象一条也不传。
type SavedConversationLookup interface {
	// SavedConversations 交回 conversationIDs 里已保存到账号的那些。条数不限，由实现分批；
	// 问不到时是错误，不是「都没保存」。
	SavedConversations(ctx context.Context, conversationIDs []string) (map[string]bool, error)
}
