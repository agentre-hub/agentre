package chat_svc

import (
	"context"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// CatchUpRemoteSessions 是桌面 App 启动后的远端补齐入口:把「这段时间远端上发生的
// 全部内容」接回来。
//
// 它按 exec_device_id 寻址(该连哪条连接)。在此之前那一列只写不读:remote.Runtime 的补齐
// 只覆盖本进程内在飞的轮次,而 App 刚启动时那个集合必然是空的 —— 一条会话都不会被
// 补齐,重放上来的内容也没有落点。于是「合上笔记本、关掉 App,回来看到这段时间的
// 全部内容」这条用户故事整个不成立。
//
// 按设备分组是硬的:一台 daemon 一条池化连接、一次会话清单,再对该清单上真正落下
// 内容的会话逐条走补齐三步。某台 daemon 不在线只跳过它 —— 关着的远端盒子是常态,
// 不该让另一台上的会话跟着补不成。
func (s *chatSvc) CatchUpRemoteSessions(ctx context.Context) error {
	sessions, err := chat_repo.Session().ListRemoteExecSessions(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.CatchUpRemoteSessions: list remote sessions failed", zap.Error(err))
		return err
	}
	sessions = ranSessions(sessions)
	if len(sessions) == 0 {
		return nil
	}
	byDevice := map[int64][]*chat_entity.Session{}
	order := make([]int64, 0, len(sessions))
	for _, sess := range sessions {
		if _, seen := byDevice[sess.ExecDeviceID]; !seen {
			order = append(order, sess.ExecDeviceID)
		}
		byDevice[sess.ExecDeviceID] = append(byDevice[sess.ExecDeviceID], sess)
	}
	logger.Ctx(ctx).Info("chat_svc.CatchUpRemoteSessions: catching up remote sessions",
		zap.Int("sessions", len(sessions)), zap.Int("devices", len(order)))
	for _, deviceID := range order {
		s.catchUpDevice(ctx, deviceID, byDevice[deviceID])
	}
	return nil
}

// CatchUpRemoteDevice 在某台配对 daemon 重新上线时补齐它上面的会话。
//
// 启动补齐只跑一次(App.Startup 的一个 goroutine)。开机自启早于 Wi-Fi/VPN 就绪、或
// daemon 恰好在重启时,那一次拨号必然失败;补成过的设备之后断开又连上(agentred 重启、
// 网络断了又通),remote.Runtime 只为本进程里还在飞的一轮重连,空闲会话没有任何东西去接 ——
// 而 agentred 恰在这时改写卡片(重启清理、它的 agent 退出),新的持久帧就一直到不了桌面端。
// 所以每次上线都补一次,挂在设备监视本来就在报的上线信号上(见 app.onRemoteDeviceOnline),
// 不另起轮询。代价是一次会话清单:只有落下内容、或 daemon 说还在跑的会话才会 attach + pull。
//
// 本进程里正跑着一轮的会话不在这里补:那一轮的 remote.Runtime 自己重连、接管、补齐,这里
// 再按 daemon 的清单判它收尾,会把一轮还在收尾的会话判成失败。
func (s *chatSvc) CatchUpRemoteDevice(ctx context.Context, deviceID int64) error {
	sessions, err := chat_repo.Session().ListRemoteExecSessions(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.CatchUpRemoteDevice: list remote sessions failed",
			zap.Int64("deviceId", deviceID), zap.Error(err))
		return err
	}
	mine := make([]*chat_entity.Session, 0, len(sessions))
	for _, sess := range ranSessions(sessions) {
		if sess.ExecDeviceID != deviceID {
			continue
		}
		if _, busy := s.activeCancels.Load(sess.ID); busy {
			continue
		}
		mine = append(mine, sess)
	}
	if len(mine) == 0 {
		return nil
	}
	logger.Ctx(ctx).Info("chat_svc.CatchUpRemoteDevice: device online, catching up",
		zap.Int64("deviceId", deviceID), zap.Int("sessions", len(mine)))
	s.catchUpDevice(ctx, deviceID, mine)
	return nil
}

// ranSessions 留下已经钉住的会话。没钉住的从没跑过（例如刚从那台设备导入），那台 daemon 上没有
// 它的记录可补；给它接上轮次消费方还会把此刻的引擎配置留到它钉住之后。
func ranSessions(sessions []*chat_entity.Session) []*chat_entity.Session {
	out := make([]*chat_entity.Session, 0, len(sessions))
	for _, sess := range sessions {
		if sess.Pinned() {
			out = append(out, sess)
		}
	}
	return out
}

// catchUpDevice 补齐一台 daemon 上的会话。同一台设备的补齐一次只跑一趟(catchUpLocks):
// App 启动时启动补齐与设备监视的第一次上线几乎同时到达,并发的两趟会各自借连接、各自还
// 引用,把对方还在用的那份一起还掉;串起来之后,后一趟只剩一次会话清单。
//
// 拿不到判据就不下结论:拨不通、或补齐半途出错,一行都不碰,等这台设备下一次上线再来
// (CatchUpRemoteDevice)。反过来做是个**永久**的假失败 ——
// blanket 的 ResetStaleActiveSessions 已经不碰远端行,这条路是该状态此后唯一的写方,
// 而一条在桌面端离线期间没产出新内容的会话也不会被重放改写。
func (s *chatSvc) catchUpDevice(ctx context.Context, deviceID int64, sessions []*chat_entity.Session) {
	lock, _ := s.catchUpLocks.LoadOrStore(deviceID, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	sids := make([]int64, 0, len(sessions))
	for _, sess := range sessions {
		sids = append(sids, sess.ID)
	}
	rt, _, err := s.remotePool().ForDevice(ctx, deviceID, sids, nil)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.catchUpDevice: daemon unreachable, deferring catch-up",
			zap.Int64("deviceId", deviceID), zap.Int64s("sessionIds", sids), zap.Error(err))
		return
	}
	if err := rt.AwaitCaughtUp(ctx); err != nil {
		logger.Ctx(ctx).Warn("chat_svc.catchUpDevice: connection lost while reconnecting, deferring catch-up",
			zap.Int64("deviceId", deviceID), zap.Int64s("sessionIds", sids), zap.Error(err))
		return
	}
	// 消费方必须在补齐**之前**接上:没人 drain 就会把通知读循环顶住,内容也永远进不了
	// 转录。
	//
	// 重放交付的形状分两种(spec 2026-09-07「补齐与本地在飞的那一轮」):头一帧是带
	// 他方设备身份的用户消息时(R18)落成「用户行 + assistant 行」;否则是一轮没有
	// user 行的 assistant —— 而这一路里,若本地还留着派发那一轮时建下的在飞 assistant
	// 行,补齐续写它而不是另起一行。
	ready := make([]int64, 0, len(sessions))
	self := dispatch_svc.SelfOnce() // 一台设备上可能有上百条会话，钥匙串只读一次
	for _, sess := range sessions {
		if !s.watchCatchUpTurns(ctx, sess, rt, self) {
			continue
		}
		ready = append(ready, sess.ID)
	}
	live, err := rt.CatchUpSessions(ctx, ready)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.catchUpDevice: catch-up failed, deferring",
			zap.Int64("deviceId", deviceID), zap.Int64s("sessionIds", ready), zap.Error(err))
		return
	}
	// 判据只覆盖**真的问过 daemon 的那批**:解析不出后端的会话没进 ready,daemon 也就
	// 没为它表过态 —— 拿全量来判等于把「我补不了它」当成「daemon 说它没在跑」。
	s.failSessionsNotLiveOnDaemon(ctx, ready, live)
	for _, sid := range ready {
		s.hostedQueueConfirmed(sid) // 没落下内容的不会报「已接上」,在这里补
	}
	s.releaseCatchUpRefs(deviceID, sids, live)
}

// releaseCatchUpRefs 把补齐借的池连接引用还回去 —— daemon 说还在跑的那些除外。
//
// 引用是 remotePool().ForDevice 按会话逐条加的,而会话自己的那份引用只在 runTurn 收尾
// 时还:补齐出来的会话永远不跑 turn,不还就是 entry.sessions 永不
// 清空、lease.Release() 永不发生 —— 那条 daemon 连接在整个进程存活期内都不能被空闲回收,
// 开销还随「历史上远端跑过的会话数」线性增长。
//
// 两类会话不还:daemon 说还在跑/等拍板的(补齐为它接管了推送流,连接一旦被回收,它此后
// 推的每一条通知就都没有目标),以及本进程里正跑着一轮的(那一份引用归 runTurn 的 defer
// 还,这里抢着还会把它脚下的连接抽走)。
func (s *chatSvc) releaseCatchUpRefs(deviceID int64, all, live []int64) {
	liveSet := make(map[int64]struct{}, len(live))
	for _, sid := range live {
		liveSet[sid] = struct{}{}
	}
	for _, sid := range all {
		if _, isLive := liveSet[sid]; isLive {
			continue
		}
		if _, busy := s.activeCancels.Load(sid); busy {
			continue
		}
		s.releaseRemoteRuntime(deviceID, sid)
	}
}

// failSessionsNotLiveOnDaemon 把这台 daemon 上「它自己都说不在跑」的那些会话收尾成
// error(只动还停在 running / waiting 的行)。
//
// 这是启动期残留清理在远端会话那一半:bootstrap.ResetStaleActiveSessions 已经不碰远端
// 会话了 —— 在连上 daemon 之前无从判断,一律翻 error 就是报假失败,而一条在桌面端离线
// 期间一个字都没产出的会话不会被重放改写,那条假失败会永久留在界面上(R4:断连不终止
// 会话)。判据只能来自 daemon 交回的生命周期。
//
// 顺序上放在补齐之后是有意的:有内容可重放的会话由 driveAutonomousTurn 在重放收尾时写
// 自己的终态(idle / error),那一次写发生在这之后,是最终值;这里这一笔至多在中途把它
// 从 running 挪到 error,再被重放的终态覆盖。反过来先写就会被半途的 running 覆盖住。
func (s *chatSvc) failSessionsNotLiveOnDaemon(ctx context.Context, all, live []int64) {
	if len(all) == 0 {
		return
	}
	liveSet := make(map[int64]struct{}, len(live))
	for _, sid := range live {
		liveSet[sid] = struct{}{}
	}
	stale := make([]int64, 0, len(all))
	for _, sid := range all {
		if _, ok := liveSet[sid]; ok {
			continue
		}
		stale = append(stale, sid)
	}
	if len(stale) == 0 {
		return
	}
	n, err := chat_repo.Session().ResetActiveSessionsByIDs(ctx, stale)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.failSessionsNotLiveOnDaemon: reset failed",
			zap.Int64s("sessionIds", stale), zap.Error(err))
		return
	}
	if n > 0 {
		logger.Ctx(ctx).Info("chat_svc.failSessionsNotLiveOnDaemon: ended sessions the daemon is not running",
			zap.Int64s("sessionIds", stale), zap.Int64("rows", n))
	}
}

// watchCatchUpTurns 给一条待补齐的会话接上轮次消费方(与自主续轮同一条通道:
// driveAutonomousTurn 已经会把一轮内容落成消息)。
//
// 两者**不是**同一种东西:自主续轮恒是一轮没有 user 行的 assistant,
// 而补齐重放的一轮既可能带着发起方标记(R18,要落用户行),也可能正是本端自己派发过、
// 本地已经建了一行 assistant 的那一轮(要续写那一行,见 adoptInFlightAssistant)。
// 消费方据 Trigger 与本地状态分路,判据在 spec 2026-09-07「补齐与本地在飞的那一轮」。
//
// 解析不出后端就跳过这条会话:没有后端就没法落库,补齐它只会把内容重放进一个没人收的
// channel。
func (s *chatSvc) watchCatchUpTurns(
	ctx context.Context, sess *chat_entity.Session, src agentruntime.AutonomousTurnSource, self func() devicefp.Carrier,
) bool {
	be := pinnedBackend(ctx, sess, self)
	if be == nil {
		logger.Ctx(ctx).Warn("chat_svc.watchCatchUpTurns: backend unresolved, skipping session",
			zap.Int64("sessionId", sess.ID), zap.Int64("agentId", sess.AgentID))
		return false
	}
	s.startAutonomousWatcher(sess.ID, 0, be, src)
	s.observeHostedQueue(sess.ID, src)
	s.observeBackgroundWork(sess.ID, src)
	return true
}

// pinnedBackend 解析一条已钉住会话的后端：钉住的引擎配置，在钉住的设备上。成员不在了、没钉住或
// 读不出时返回 nil。self 由调用方给，一批会话共用一个。
func pinnedBackend(
	ctx context.Context, sess *chat_entity.Session, self func() devicefp.Carrier,
) *engine_profile_entity.Backend {
	if sess == nil {
		return nil
	}
	a, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil || a == nil {
		return nil
	}
	profile, pinned, err := sessionengine.Pinned(ctx, sess)
	if err != nil || !pinned {
		return nil
	}
	device, _ := dispatch_svc.ReadRecordedPlace(sess, self).Device() // 已钉住的一定定了设备
	return engine_profile_entity.NewBackend(profile, device)
}
