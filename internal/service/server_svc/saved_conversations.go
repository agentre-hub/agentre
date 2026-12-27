package server_svc

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
)

// lookupBatch 是 /v1/agent-sessions/lookup 一次请求的条数上限。
const lookupBatch = 500

type lookupSessionsReq struct {
	ConversationIDs []string `json:"conversation_ids"`
}

// lookupSessionsResp 只取身份；应答里的标题与状态这里用不着。
type lookupSessionsResp struct {
	Items []struct {
		ConversationID string `json:"conversation_id"`
	} `json:"items"`
}

// SavedConversations 问 server 这些会话里哪些保存到了账号（sync_svc.SavedConversationLookup）。
// 未登录不发请求。任何一批问不到就整体报错。
func (s *service) SavedConversations(ctx context.Context, conversationIDs []string) (map[string]bool, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	// server 逐条校验 uuid，一条不合法整批被拒；不合法的也不可能保存在账号里。
	ids := make([]string, 0, len(conversationIDs))
	seen := make(map[string]bool, len(conversationIDs))
	for _, id := range conversationIDs {
		if !seen[id] && conversationid.Validate(id) == nil {
			ids = append(ids, id)
		}
		seen[id] = true
	}
	saved := map[string]bool{}
	for batch := range slices.Chunk(ids, lookupBatch) {
		err := s.withAuth(ctx, func(ctx context.Context) error {
			var env envelope[lookupSessionsResp]
			if _, doErr := s.getClient().do(ctx, http.MethodPost, "/v1/agent-sessions/lookup",
				lookupSessionsReq{ConversationIDs: batch}, &env); doErr != nil {
				return doErr
			}
			if env.Code != 0 {
				return fmt.Errorf("server: session lookup rejected with code %d", env.Code)
			}
			for _, item := range env.Data.Items {
				saved[item.ConversationID] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return saved, nil
}
