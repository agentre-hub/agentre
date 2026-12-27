package syncwire

import (
	"crypto/sha256"
	"encoding/hex"
)

// SessionIssueLinkPayload 是 kind=session_issue_link 的载荷:一条会话关联了一个任务。
// 只有两个标识,GuardPayload 不收别的键。它没有可改的内容:要么在,要么不在;取消之后
// 再关联用新的同步标识(墓碑不会复活)。
type SessionIssueLinkPayload struct {
	// ConversationID 是会话在账号里的身份(uuid)。接收端可以没有这条会话:关联照样保留,
	// 只是不显示。
	ConversationID string `json:"conversation_id"`
	IssueSyncID    string `json:"issue_sync_id"`
}

// SessionIssueLinkKey 是 kind=session_issue_link 的账号内自然键,放在 ScopeSyncID 列,
// AgentredFingerprint 恒空。同一个键只留一行存活:两台设备各自关联同一对时后推上来的胜出,
// 另一行落墓碑。用摘要是因为两段拼起来可能放不进那一列。
//
// 缺任何一段都返回空串:那份载荷不合法。server 从载荷自己算出这个值来判重,不信任上行项
// 带来的那一个。
func SessionIssueLinkKey(conversationID, issueSyncID string) string {
	if conversationID == "" || issueSyncID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(conversationID + "\x00" + issueSyncID))
	return hex.EncodeToString(sum[:])
}
