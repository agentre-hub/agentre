// Package conversationid 拥有 conversation_id —— 一条对话在桌面端、agentred 与
// server 三套库以及线格式上的**唯一身份**。
//
// New() 铸 UUIDv7,给新建的对话。发起端在建档那一刻铸,无 I/O、无网络,因此未登录 /
// 离线也建得起对话;铸出来的值落进 chat_sessions.conversation_id,此后这条对话在
// 哪台设备上、由谁执行都用这一个值寻址。
package conversationid

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrInvalid 表示这个字符串不是一个可用作 conversation_id 的规范 uuid。
var ErrInvalid = errors.New("conversationid: not a canonical conversation id")

// New 铸一条新对话的 conversation_id(UUIDv7)。
//
// v7 的前 48 位是毫秒时间戳,因此新铸的 id 在索引里天然近似有序;剩余位取自
// crypto/rand,唯一性无需任何协调。错误只可能来自系统熵源不可用。
func New() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("conversationid.New: %w", err)
	}
	return id.String(), nil
}

// Validate 判定一个线上取值能否用作 conversation_id。
//
// 只接受**规范形式**:36 字符、小写、带连字符、非全零。uuid.Parse 本身还认花括号 /
// urn: / 无连字符三种变体与大写,放行它们等于让同一条对话有多种写法,而这个值要当
// 数据库主键和路由键用。全零 uuid 能解析但不指称任何对话,一律视为"没给"。
func Validate(id string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return fmt.Errorf("%w: %q", ErrInvalid, id)
	}
	if parsed == uuid.Nil || parsed.String() != id {
		return fmt.Errorf("%w: %q", ErrInvalid, id)
	}
	return nil
}
