// Package syncwire 承载桌面端**本端**对工作区同步协议的那几样东西：业务码的客户端
// 表达（ErrResyncRequired / ErrCursorUnknown）、版本不一致的本地化文案与账号级实时
// 通道的解码。
//
// 协议本身——线上结构、对象类型词表、状态字面量、上限、载荷守卫与载荷类型——归共享
// module github.com/agentre-hub/agentre/pkg/syncwire 所有，桌面端与 agentre-server
// 消费的是同一份定义。本包不再对它做别名再导出：同步引擎
// （internal/service/sync_svc）与网络出入口（internal/service/server_svc）直接
// import 那个 module，载荷守卫由共享 module 在上行前与落库前分别强制执行。
//
// 它是一个叶子包：同步引擎与网络出入口都依赖它，因此两者之间不需要互相 import。
//
// 载荷里不出现任何桌面端的本地自增 ID：跨机引用一律是同步标识、agentred 指纹或
// provider_key，全是字符串（pkg/syncwire.GuardPayload 是这条边界的唯一执行点）。
package syncwire

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// ErrResyncRequired 是共享 module 里 CodeResyncRequired 的客户端表达：上行一律被拒，
// 必须先拉一份全量快照并以之为准。
var ErrResyncRequired = errors.New("sync: resync required")

// ErrCursorUnknown 是 CodeCursorUnknown 的客户端表达。
//
// 它与 ErrResyncRequired **不是**一回事,处置也相反:
//
//   - ErrResyncRequired(上行时)＝「你离线太久」。server 的历史是全的、本端的不全,
//     以快照为准,队列里基版本对不上的一律拦下(R6a)—— 那正是防复活的那一条。
//   - ErrCursorUnknown(下行时)＝「我不认识你说的那段历史」。server 的历史没了、
//     本端的才是全的,因此必须把 server 不认识的本地行**重新上行**,否则整个工作区
//     静默留在本机,而界面上待同步是 0、没有任何错误可循。
var ErrCursorUnknown = errors.New("sync: server does not recognize this cursor")

// ── 账号级实时通道 ─────────────────────────────────────────────────────────

// AccountChannelSyncVersion 是「这个账号的同步版本推进到了
// AccountChannelFrame.Version」的信号。
const AccountChannelSyncVersion = "sync_version"

// AccountChannelDevicePresence 是「账号的设备清单变了」的信号：有设备上线、新配对或
// 已移除。它不带数据，也不带版本，只说明该重读一次设备清单。离线不发这个信号，仍靠
// 设备页可见时的 20 秒轮询发现。
const AccountChannelDevicePresence = "device_presence"

// AccountChannelAutomationInbox 是「账号 server 告知这些执行设备上有自动化收件箱
// 触发事件待拉取」的信号。每台桌面端按自己的设备指纹过滤，空列表不指向任何设备。
// 漏帧无害：桌面端也会按周期兜底轮询。
const AccountChannelAutomationInbox = "automation_inbox"

// AccountChannelUsageUpdated 是「账号用量有更新」的信号:打开着的「整个账号」页面重读一次。
// 它不带数据;漏帧无害,页面打开时本来就会取。
const AccountChannelUsageUpdated = "usage_updated"

// AccountChannelFrame 是账号级实时通道交给同步引擎的业务信号。线上由统一
// Protobuf Codec 承载，transport 与业务结构不直接依赖线上表示。
//
// 通道**只送信号，不送对象内容**：收到之后照常走 Pull。因此漏帧、乱序、重复都
// 无害，通道断了也只退化成 30 秒轮询（规格「账号级实时通道 · 失败处理」）。
type AccountChannelFrame struct {
	// Type 是信号种类，取值见 AccountChannelSyncVersion / AccountChannelDevicePresence /
	// AccountChannelAutomationInbox。不认识的种类一律忽略：通道日后会承载别的通知，
	// 多出别的种类不该让连接断开。
	Type string `json:"type"`
	// Version 是该账号同步版本序列推进到的位置。它**只**用于「该拉了」的判断——
	// 拉哪些由本端自己的游标决定，绝不拿它当游标用，否则乱序信号就会跳过变更。
	Version int64 `json:"version"`
	// DeviceFingerprints 是 AccountChannelAutomationInbox 指向的执行设备指纹列表；
	// 仅在 Type == AccountChannelAutomationInbox 时有意义，空列表不指向任何设备。
	DeviceFingerprints []string `json:"device_fingerprints,omitempty"`
}

// DecodeAccountChannelFrame 解账号通知。未知通知返回 known=false，调用方应忽略
// 该帧但保持连接。
func DecodeAccountChannelFrame(payload []byte) (frame AccountChannelFrame, known bool, err error) {
	var envelope agentrewire.WireFrame
	if err := proto.Unmarshal(payload, &envelope); err != nil {
		return frame, false, fmt.Errorf("decode account channel envelope: %w", err)
	}
	notification := envelope.GetNotification()
	if notification == nil {
		return frame, false, nil
	}
	if notification.GetAccountDevicePresence() != nil {
		return AccountChannelFrame{Type: AccountChannelDevicePresence}, true, nil
	}
	if inbox := notification.GetAccountAutomationInbox(); inbox != nil {
		var fingerprints []string
		if raw := inbox.GetDeviceFingerprints(); len(raw) > 0 {
			fingerprints = append([]string(nil), raw...)
		}
		return AccountChannelFrame{
			Type:               AccountChannelAutomationInbox,
			DeviceFingerprints: fingerprints,
		}, true, nil
	}
	if notification.GetAccountUsageUpdated() != nil {
		return AccountChannelFrame{Type: AccountChannelUsageUpdated}, true, nil
	}
	syncVersion := notification.GetAccountSyncVersion()
	if syncVersion == nil {
		return frame, false, nil
	}
	if syncVersion.Version > uint64(^uint64(0)>>1) {
		return frame, false, fmt.Errorf("decode account sync version: version overflows int64")
	}
	return AccountChannelFrame{Type: AccountChannelSyncVersion, Version: int64(syncVersion.Version)}, true, nil
}
