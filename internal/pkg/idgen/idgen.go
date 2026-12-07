// Package idgen 生成随机标识符。
//
// 这里只有 UUID v4 一种形态：claudecode 的隔离 id 与 chat_svc 的入队 id 都要求
// 「同一进程内足够唯一、跨设备不冲突」的随机串，两处原本各抄了一份同样的实现。
package idgen

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
)

// New 返回一个 UUID v4 字符串。
//
// 熵源不可用时退化成「时间戳兜底」，而不是 panic：这两处调用点都在会话热路径上
// （起一轮对话、入队一条插话），为了一个随机号把整轮打断不值得，时间戳兜底至少
// 保住唯一性的量级。
func New() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.BigEndian.PutUint64(b[0:8], uint64(time.Now().UnixNano()))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
