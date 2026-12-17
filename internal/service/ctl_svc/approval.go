package ctl_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// ApprovalPendingHeader 是写请求挂起等审批前，执行者先发的 102 Processing 里带的头：
// `session=<id>` 表示审批卡在该会话里，`desktop` 表示在桌面端弹窗里。agrctl 据此打印
// waiting 行（它在 ctlcmd 里有一份同值常量，两边由 ctlcmd 的端到端测试钉住）。
const ApprovalPendingHeader = "Agentre-Ctl-Approval"

// SessionApprovals 在会话的对话流里登记 / 决议审批卡（chat_svc 通用工具审批的窄投影）。
type SessionApprovals interface {
	BeginToolApproval(ctx context.Context, sessionID int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error)
	FinishToolApproval(ctx context.Context, sessionID int64, requestID, status, result string, decision agenttool.Decision) error
}

// ExternalApproval 是一条等桌面端用户审批的外部调用写请求。
type ExternalApproval struct {
	RequestID string
	Input     blocks.CtlApprovalInput
	// Caller 是 agrctl 上报的调用方进程信息（CtlWriteRequest.caller_info），只作提示、
	// 不作为信任依据（spec「外部调用的审批弹窗」）；没上报时为 nil。
	Caller *CallerInfo
}

// CallerInfo 是外部调用方的父进程名、pid 与工作目录；json 标签与桌面弹窗那份
// DesktopApprovalItem 快照一致（camelCase），供前端直接反序列化。
type CallerInfo struct {
	ParentProcess string `json:"parentProcess"`
	Pid           int64  `json:"pid"`
	WorkingDir    string `json:"workingDir"`
}

// ExternalApprovals 是桌面端全局审批弹窗背后的待审批队列（外部调用：握手 token、stdin
// 不是 TTY）。执行者只管入队与撤下，4 分钟的挂起上限由执行者计时（spec 决策 12）。
type ExternalApprovals interface {
	// Enqueue 由执行者调用：把请求放上队列，返回应答 channel（true = 批准）。
	Enqueue(ctx context.Context, a ExternalApproval) (<-chan bool, error)
	// Answer 由桌面弹窗调用；关闭弹窗等同 Answer(id, false)。请求不在队列里（已撤下、
	// 已答过）时返回错误。
	Answer(requestID string, allow bool) error
	// Withdraw 由执行者在超时或调用方断开时调用：撤下请求，此后的 Answer 一律无效。
	// 返回 false 表示请求已不在队列里——恰好在撤下前被答了，答案已在应答 channel 里。
	Withdraw(requestID string) bool
	// Pending 是此刻的待审批快照（按入队顺序），弹窗挂载时据此补上订阅之前入队的请求。
	Pending() []DesktopApprovalItem
}

// chatApprovals 是生产用的会话审批网关：每次现取 chat_svc 单例。
type chatApprovals struct{}

func (chatApprovals) BeginToolApproval(ctx context.Context, sessionID int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error) {
	return chat_svc.Chat().BeginToolApproval(ctx, sessionID, blk)
}

func (chatApprovals) FinishToolApproval(ctx context.Context, sessionID int64, requestID, status, result string, decision agenttool.Decision) error {
	return chat_svc.Chat().FinishToolApproval(ctx, sessionID, requestID, status, result, decision)
}
