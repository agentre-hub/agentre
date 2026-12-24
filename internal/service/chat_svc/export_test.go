package chat_svc

import (
	"context"
	"sync"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// MessageTextExport 暴露 messageText 给外部测试包验证纯文本拼接逻辑。
func MessageTextExport(m *chat_entity.Message) (string, error) {
	return messageText(m)
}

// ToChatMessageForTest 暴露 toChatMessage 给外部测试包:用**真实的转录读路径**
// (内部走 transcript.UserMessageSource,只认落库 block data 里的来源)把一条已落库的消息行
// 投影成前端 DTO。断言「刷新 / 重开会话之后来源还在」必须走这条路 —— 在 BlocksJSON
// 里找子串既证明不了读得回来,也会把实时事件里的临时覆盖误判为已落库。
func ToChatMessageForTest(m *chat_entity.Message) (ChatMessage, error) {
	return toChatMessage(m)
}

// DriveAutonomousTurnForTest 暴露 driveAutonomousTurn 给外部测试包,直接驱动一轮
// 自主续轮(不经 watcher goroutine,便于同步断言落库 + stream)。
func DriveAutonomousTurnForTest(ctx context.Context, svc ChatSvc, sessionID int64, be *engine_profile_entity.Backend, at agentruntime.AutonomousTurn) {
	svc.(*chatSvc).driveAutonomousTurn(ctx, sessionID, be, at)
}

// AwaitingQueuedTurnForTest 报告某会话是否有一轮已经结束、正等引擎为排队消息开下一轮。
func AwaitingQueuedTurnForTest(svc ChatSvc, sessionID int64) bool {
	return svc.(*chatSvc).turnHandover.Waiting(sessionID)
}

// StartAutonomousWatcherForTest 暴露 startAutonomousWatcher 给外部测试包,验证
// watcher goroutine 起停 + 逐轮驱动。
func StartAutonomousWatcherForTest(svc ChatSvc, sessionID int64, be *engine_profile_entity.Backend, src agentruntime.AutonomousTurnSource) {
	svc.(*chatSvc).startAutonomousWatcher(sessionID, 0, be, src)
}

// IsAutonomousWatcherActiveForTest 报告某 session 是否还有活跃 watcher(去重位是否
// 占着)。watcher 在底层 AutonomousTurns channel close 后退出并清位 → 返 false。
func IsAutonomousWatcherActiveForTest(svc ChatSvc, sessionID int64) bool {
	return hasSessionWatcher(&svc.(*chatSvc).autoWatchers, sessionID)
}

// TakeContextWindowForTest 让一条上下文长度上报走一遍在跑的那一轮的入口。
func TakeContextWindowForTest(ctx context.Context, svc ChatSvc, sess *chat_entity.Session, be *engine_profile_entity.Backend, ev agentruntime.Event) {
	svc.(*chatSvc).takeContextWindow(ctx, sess, be, StreamName(sess.ID, 1), ev)
}

// DriveSubagentActivityForTest 暴露 driveSubagentActivity 给外部测试包,直接驱动一轮
// 后台 subagent 内部活动流(不经 watcher goroutine,便于同步断言落库 + stream)。
func DriveSubagentActivityForTest(ctx context.Context, svc ChatSvc, sessionID int64, be *engine_profile_entity.Backend, act agentruntime.SubagentActivity) {
	svc.(*chatSvc).driveSubagentActivity(ctx, sessionID, be, act, nil)
}

// StartSubagentActivityWatcherForTest 暴露 startSubagentActivityWatcher 给外部测试包。
func StartSubagentActivityWatcherForTest(svc ChatSvc, sessionID int64, be *engine_profile_entity.Backend, src agentruntime.SubagentActivitySource) {
	svc.(*chatSvc).startSubagentActivityWatcher(sessionID, 0, be, src, nil)
}

// IsSubagentActivityWatcherActiveForTest 报告某 session 是否还有活跃 subagent-activity
// watcher(去重位是否占着)。channel close 后退出并清位 → 返 false。
func IsSubagentActivityWatcherActiveForTest(svc ChatSvc, sessionID int64) bool {
	return hasSessionWatcher(&svc.(*chatSvc).subagentActivityWatchers, sessionID)
}

func StartSessionHintsWatcherForTest(svc ChatSvc, sessionID int64, src agentruntime.SessionHintsSource) {
	svc.(*chatSvc).startSessionHintsWatcher(sessionID, 0, src)
}

func IsSessionHintsWatcherActiveForTest(svc ChatSvc, sessionID int64) bool {
	return hasSessionWatcher(&svc.(*chatSvc).sessionHintsWatchers, sessionID)
}

func RunAutoGenerateTitleForTest(ctx context.Context, svc ChatSvc, sess *chat_entity.Session, runner agentruntime.Runtime, firstUserText string) {
	svc.(*chatSvc).runAutoGenerateTitle(ctx, sess, runner, firstUserText)
}

func HandleExternalTitleChangedForTest(ctx context.Context, svc ChatSvc, sessionID int64, title string) {
	svc.(*chatSvc).handleExternalTitleChanged(ctx, sessionID, title)
}

// hasSessionWatcher 报告 watchers 里是否有这条会话(任一进程)的订阅。
func hasSessionWatcher(watchers *sync.Map, sessionID int64) bool {
	found := false
	watchers.Range(func(k, _ any) bool {
		found = k.(processWatcherKey).sessionID == sessionID
		return !found
	})
	return found
}

// DeliverRemotePreviewForTest 暴露 onRemotePreviewEvent 给外部测试包:模拟
// *remote.Runtime 的读循环交来一条**预览帧**里的事件(即时呈现用,不进转录)。
func DeliverRemotePreviewForTest(svc ChatSvc, sessionID int64, ev agentruntime.Event) {
	svc.(*chatSvc).onRemotePreviewEvent(sessionID, ev)
}

// DispatchProfileToForTest 让第一轮派发把引擎配置 profileID 落到 device 上（见
// testmain_test.go 的 fixtureDispatch；用例结束时撤掉）。
func DispatchProfileToForTest(t testing.TB, profileID int64, device devicefp.Carrier) {
	dispatchProfileTo(t, profileID, device)
}

// ResetFixtureEnginesForTest 把 TestMain 装的引擎与派发默认装回去，并清掉 DispatchProfileToForTest
// 记下的设备。goconvey 的每个叶子都重跑 setupChatTest，而 t.Cleanup 要等整个用例结束才跑：
// 不在这里清，上一个叶子指的设备会漏进下一个叶子。
func ResetFixtureEnginesForTest() {
	clear(fixtureDevices)
	installFixtureEngineDefaults()
}

// MarkTurnActiveForTest 把一个会话登记成「这一轮正在跑」(等外部测试包验证「生成中的
// 那条回复不能分叉」)。返回的函数撤销这次登记。
func MarkTurnActiveForTest(svc ChatSvc, sessionID int64) func() {
	s := svc.(*chatSvc)
	s.activeCancels.Store(sessionID, &activeTurnControl{})
	return func() { s.activeCancels.Delete(sessionID) }
}

// MarkTurnFinalizingForTest 登记「用户发起的那一轮还在收尾,当前那一行是 messageID、里面
// 发起过 toolCallID,尚未整条落库」。返回的函数标记落库完成。
func MarkTurnFinalizingForTest(svc ChatSvc, sessionID, messageID int64, toolCallID string) func() {
	s := svc.(*chatSvc)
	acc := turn.New()
	acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: toolCallID, Name: "Agent"}, "tool_use:"+toolCallID)
	t := &turnRun{svc: s, acc: acc, assistantMsg: &chat_entity.Message{ID: messageID, SessionID: sessionID}}
	s.activeTurns.Store(sessionID, t)
	return t.markPersisted
}

// MarkAutonomousWatcherForTest 登记一个会话「挂着自主续轮监听器」(Claude Code 会话起过
// 一轮之后整段生命周期都挂着),但不代表此刻有自主轮在跑。返回的函数撤销这次登记。
func MarkAutonomousWatcherForTest(svc ChatSvc, sessionID int64) func() {
	s := svc.(*chatSvc)
	key := processWatcherKey{sessionID: sessionID}
	s.autoWatchers.Store(key, struct{}{})
	return func() { s.autoWatchers.Delete(key) }
}

// MarkAutonomousTurnInFlightForTest 登记「此刻有一轮自主续轮正在落库」。返回的函数撤销。
func MarkAutonomousTurnInFlightForTest(svc ChatSvc, sessionID int64) func() {
	s := svc.(*chatSvc)
	return s.enterAutonomousTurn(sessionID)
}

// ClaimTaskForTest 让进程 pid 认领 (sessionID, taskID/toolCallID) 那个任务,模拟新进程已把它接了手。
func ClaimTaskForTest(svc ChatSvc, sessionID int64, taskID, toolCallID string, pid agentruntime.ProcessID) {
	_, _ = svc.(*chatSvc).taskOwners.Claim(taskowner.KeyFor(sessionID, taskID, toolCallID), pid, func() error { return nil })
}

// WaitForCardUpdatesForTest 等轮外卡片更新的写回收场(来源关闭之后)。
func WaitForCardUpdatesForTest(svc ChatSvc) { svc.(*chatSvc).cardFollowers.Wait() }
