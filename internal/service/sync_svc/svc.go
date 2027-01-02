// Package sync_svc 是桌面端工作区多端同步的引擎：编辑当场上行、30 秒轮询下行、
// 按基版本判冲突、墓碑、乱序暂缓、离线队列、超窗口重同步。
//
// 三条贯穿全包的约束：
//
//   - **同步不阻塞本地写。** 域服务只在改动落库成功之后交出一条 LocalChange，
//     入队之外的一切都在后台；同步层的任何失败都不回传、更不回滚本地写入。
//   - **未登录 = 什么都没有。** 没有账号（或本地行属于另一个账号）时
//     不入队、不发请求、不写任何同步侧的表。
//   - **载荷、路径、prompt 与 EnvJSON 一律不进日志。** 日志里只有对象类型、同步
//     标识、版本号与条数。
package sync_svc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/sync_account_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// SyncSvc 桌面端同步引擎。
type SyncSvc interface {
	// NotifyLocalChange 由域服务在改动落库成功后调用：入队并当场触发一次上行。
	// 永不返回错误，也永不阻塞调用方。
	NotifyLocalChange(ctx context.Context, ch LocalChange)
	// SyncOnce 跑一次完整来回：先把出站队列推上去，再按游标拉下来。
	SyncOnce(ctx context.Context) error
	// Start 起 30 秒周期的轮询，并试着挂上账号级实时通道当第二个下行触发源；
	// 重复调用只起一次。通道连不上时只剩轮询，那本身是一个完整可用的形态。
	Start(ctx context.Context)
	// Stop 停掉轮询与实时通道，等它们真的退出才返回。
	Stop()
	// Status 设置里同步区要展示的状态。
	Status(ctx context.Context) (*Status, error)
	// ListLostChanges 「没能同步的改动」列表。
	ListLostChanges(ctx context.Context) ([]*LostChangeView, error)
	// RestoreLostChange 把某一版恢复成当前值；目标已被删除时明确失败。
	RestoreLostChange(ctx context.Context, id int64) (*RestoreOutcome, error)
	// RecreateFromLostChange 按这份内容新建一个对象：分配新的同步标识，正常上行。
	RecreateFromLostChange(ctx context.Context, id int64) error
	// DiscardLostChange 丢掉一条「没能同步的改动」。
	DiscardLostChange(ctx context.Context, id int64) error
	// BoardJoinNoticePending 报告「看板首次并入同步组」的一次性说明还欠着没给。Status 里也带着同一个值。
	BoardJoinNoticePending(ctx context.Context) (bool, error)
	// AcknowledgeBoardJoinNotice 记下那条说明已经给过：之后永不再出现。
	AcknowledgeBoardJoinNotice(ctx context.Context) error
	// SetEmitter 注入「下行落地了」的通知函数；不注入就是静默（单机构建 / 单元测试）。
	SetEmitter(emit Emitter)
	// DropAccountChannel 断开当前的账号级实时通道并立刻重连。登录身份变了就要调它
	// ——通道在建连那一刻钉死了服务端地址与设备凭据（见 downlink.go）。
	DropAccountChannel()
	// ReportLocalPathsNow 立刻上报一次本机路径整份快照。
	// 与 30 秒轮询共用同一条路径与同一枚内容指纹——内容没变时不发请求——
	// 区别只在触发时机：从 web 改完本机路径那一刻，界面就要能读到新值。
	ReportLocalPathsNow(ctx context.Context) error
}

// Emitter 把「这一轮下行落地了哪几类对象」推给上层（生产是 Wails EventsEmit，
// 单测是 spy）。只给类型不给条数：界面据此决定重拉哪几份数据，条数它不关心。
type Emitter func(kinds []string)

// AppliedEvent 是上面那条通知在 Wails 事件总线上的名字。常量放在这里而不是让
// 两端各自手抄一个字符串 —— 前端 `stores/sync-applied.ts` 订阅的就是它。
const AppliedEvent = "sync:applied"

var defaultSvc SyncSvc

// Default 取默认实现；未装配时返回 nil —— 调用方用包级 Notify 兜底。
func Default() SyncSvc { return defaultSvc }

// SetDefault 由 bootstrap 注入实现。
func SetDefault(s SyncSvc) { defaultSvc = s }

// Notify 是域服务侧的调用入口：同步未装配（单机构建 / 单元测试）时是空操作，
// 本地写入路径因此不需要知道同步存不存在。
func Notify(ctx context.Context, ch LocalChange) {
	if s := defaultSvc; s != nil {
		s.NotifyLocalChange(ctx, ch)
	}
}

// ReportLocalPathsNow 是包级调用入口：同步未装配（单机构建 / 单元测试）时是空
// 操作，写本机路径那条路径因此不需要知道同步存不存在（与 Notify 同一条口径）。
func ReportLocalPathsNow(ctx context.Context) error {
	if s := defaultSvc; s != nil {
		return s.ReportLocalPathsNow(ctx)
	}
	return nil
}

// NotifyCreate / NotifyUpdate / NotifyDelete 是三个调用点糖：域服务在改动落库
// **成功之后**交出这一行的同步元数据（同步标识由仓储层的 EnsureSyncID 生成）。
func NotifyCreate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta) {
	Notify(ctx, LocalChange{Kind: kind, LocalID: localID, Op: OpCreate, Meta: meta})
}

func NotifyUpdate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta) {
	Notify(ctx, LocalChange{Kind: kind, LocalID: localID, Op: OpUpdate, Meta: meta})
}

func NotifyDelete(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta) {
	Notify(ctx, LocalChange{Kind: kind, LocalID: localID, Op: OpDelete, Meta: meta})
}

type service struct {
	adapters map[string]adapter
	tx       TxRunner
	now      func() int64
	// background 跑一次后台同步；默认 go f()，测试注入同步执行让断言可判。
	background func(func())
	// pollEvery 是轮询周期。生产恒为 PollInterval，不缩短也不删除：它是通道的兜底，也是「不丢
	// 变更」的依据。这里留一个字段只为让「通道死掉时轮询照样把变更带回来」那条守卫真的跑一遍
	// 循环，而不是让测试等 30 秒或者只断言一句「没崩」。零值按 PollInterval 处理。
	pollEvery time.Duration
	// channelRetryWait 是账号级实时通道两次拨号之间的等待，返回 false 表示该收工。
	// 同样只是时钟接缝：生产等 accountChannelRetry，测试立刻返回。
	channelRetryWait func(ctx context.Context) bool

	mu        sync.Mutex
	transport Transport
	emit      Emitter
	lastErr   string
	// caughtUpAccount 是本次运行期间已经拉到头的账号，0 = 还没有。换账号后自然不再匹配。
	caughtUpAccount int64
	// provisionalMu 串行化对暂定引擎配置那份待办的「读出、改动、写回」（provisional.go）。
	provisionalMu sync.Mutex
	stopCh        chan struct{}
	// channelCancel 踢掉当前这一条账号级实时通道；channelRedialNow 让紧接着的那次
	// 重连跳过重连窗口（DropAccountChannel）。
	channelCancel    context.CancelFunc
	channelRedialNow bool
	// connectListeners 是账号级实时通道每次拨号成功时要通知的旁听者
	// (AccountChannelObserver)。
	connectListeners []func(ctx context.Context)
	// presenceListeners 是账号的设备清单变了（上线、配对或移除）时要通知的旁听者 (DevicePresenceObserver)。
	presenceListeners []func()
	// inboxListeners 是收件箱提醒点名本机时要通知的旁听者 (AutomationInboxObserver)。
	inboxListeners []func(ctx context.Context)
	// caughtUpListeners 是账号数据全部取回时要通知的旁听者 (AccountCaughtUpObserver)。
	caughtUpListeners []func(ctx context.Context, accountID int64)
	// cadenceListeners 是同步节奏上的旁听者 (CadenceObserver)。
	cadenceListeners []func(ctx context.Context)
	// doneCh 在轮询循环（连同它带起来的实时通道）真的退出之后关闭。Stop 等它：
	// 一个「已经返回、后台却还在写」的 Stop 是句空话，测试也就无从在停机之后
	// 如实读状态。
	doneCh chan struct{}
	// syncing 串行化上行/下行：轮询与「编辑当场上行」可能同时发生。
	syncing sync.Mutex
	// editSyncQueued 表示编辑触发的同步已经排了一轮、还没开跑（requestEditSync），由 mu 保护。
	editSyncQueued bool
	// pushSize / pullSize 是上行与下行此刻一次带多少条；unanswered 是没拿到应答的上行内容；
	// snapshotWins 表示正在拉的这份快照以账号为准（resync），resynced 表示这一次 flush 里已经
	// 重同步过。都由 syncing 保护。
	pushSize, pullSize adaptiveLimit
	unanswered         map[string]map[contentDigest]bool
	snapshotWins       bool
	resynced           bool
	// flushAgain 表示这一轮下行时又排进了要送出去的改动（landPlugin），由 syncing 保护。
	flushAgain bool
	// lookupOff 是 lookUpMoved 没翻完时的退让，由 syncing 保护。
	lookupOff backoff
	// knownUnsaved 是问过账号、还没保存的会话，值是第几次查询时问的（savedAmong）。与
	// savedLookups 都由 syncing 保护。
	knownUnsaved map[string]int64
	savedLookups int64
	// 本机路径上报的整段（读路径 → 发送 → 保存指纹）必须串行：30 秒轮询与
	// ReportLocalPathsNow 会重叠，晚到的旧快照不能覆盖较新的那份。用 channel 而不是
	// sync.Mutex，等待才尊重 ctx；它不碰 syncing / mu，网络请求期间不持有任何锁。
	localPathOnce sync.Once
	localPathGate chan struct{}
}

// New 构造引擎。transport 为 nil = 单机模式：入队照旧（未登录时连队都不入），
// 但一行也不会发出去。
func New(transport Transport) SyncSvc {
	return &service{
		adapters:         defaultAdapters(transport),
		tx:               dbTxRunner{},
		now:              func() int64 { return time.Now().UnixMilli() },
		background:       func(f func()) { go f() },
		transport:        transport,
		pollEvery:        PollInterval,
		channelRetryWait: waitAccountChannelRetry,
	}
}

func (s *service) getTransport() Transport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transport
}

// SetEmitter 由 App.Startup 在 wails ctx 就绪后绑定（与 server_svc / cc_usage_svc
// 同一个套路）。装配之前的那几轮同步没有听众，静默是对的。
func (s *service) SetEmitter(emit Emitter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emit = emit
}

func (s *service) getEmitter() Emitter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.emit
}

func (s *service) markCaughtUp(accountID int64) {
	s.mu.Lock()
	s.caughtUpAccount = accountID
	s.mu.Unlock()
}

func (s *service) hasCaughtUp(accountID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caughtUpAccount == accountID
}

func (s *service) setLastErr(err error) {
	s.mu.Lock()
	if err == nil {
		s.lastErr = ""
	} else {
		s.lastErr = err.Error()
	}
	s.mu.Unlock()
}

func (s *service) getLastErr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// account 取当前登录账号、本机设备 ID、本机指纹与 server 地址；未登录返回
// ok = false。
//
// 指纹是「最后修改来自哪台机器」落库与上行时记的那个值：server 的 devices.id 是它自己的本地主键，
// 本机离线创建的行没有它，而本工作区其余跨机引用一律用指纹。设备 ID 仍然取着，
// 它是日志里认这台机器的那一维。
//
// **accountID 不是 server 的 user_id**，而是本机为 (server 地址, 远端用户主键) 这
// 一对分配的账号键（sync_account_repo）。server 的 user_id 是它自己库里的自增主键，
// 两套自建部署的第一个用户都是 1；归属判定全落在这一个整数上，直接用它，换一套
// server 之后本机就会把 B 的 1 号用户认成 A 的 1 号用户，上一个账号的行照常上行到
// 新 server 里去。
//
// server 地址一并返回：它与账号键一起构成 identity.go 那条「本机这套同步坐标属于
// 谁」的判据，且必须与账号键来自同一次读，否则一次并发的登录/登出会让两者错配。
//
// 账号键取不到（DB 出错）时按未登录处置：这一轮什么都不做，下一轮再试——拿一个
// 猜的键去动归属，比停一轮糟得多。要分清「没登录」与「读不出来」的用 readAccount。
func (s *service) account(ctx context.Context) (accountID, deviceID int64, fingerprint devicefp.Carrier, serverURL string, ok bool) {
	who, err := s.readAccount(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("sync_svc.account: read the signed-in account failed", zap.Error(err))
	}
	if err != nil || who.accountID == 0 {
		return 0, 0, "", "", false
	}
	return who.accountID, who.deviceID, who.fingerprint, who.serverURL, true
}

// signedInAccount 是一次读出来的登录身份；accountID 为 0 表示没有登录。
type signedInAccount struct {
	accountID, deviceID int64
	fingerprint         devicefp.Carrier
	serverURL           string
}

// readAccount 是 account 的本体，把「读不出来」与「没有登录」分开。
func (s *service) readAccount(ctx context.Context) (signedInAccount, error) {
	row, err := server_state_repo.ServerState().Get(ctx)
	if err != nil {
		return signedInAccount{}, err
	}
	if row == nil || !row.IsLoggedIn() {
		return signedInAccount{}, nil
	}
	accounts := sync_account_repo.SyncAccount()
	if accounts == nil {
		// 仓储没装配 = 整个应用没 bootstrap（单机构建 / 只关心本地写入的单测）。
		// 与 Notify 未装配时是空操作同一条口径：这一轮什么都不做。
		return signedInAccount{}, nil
	}
	url := normalizeServerURL(row.ServerURL)
	key, err := accounts.EnsureKey(ctx, url, row.ServerUserID)
	if err != nil {
		return signedInAccount{}, fmt.Errorf("resolve local account key for %s: %w", url, err)
	}
	if key == 0 {
		return signedInAccount{}, fmt.Errorf("no local account key for %s", url)
	}
	return signedInAccount{
		accountID: key, deviceID: row.DeviceID, fingerprint: row.DeviceFingerprint, serverURL: url,
	}, nil
}

// Start 起 30 秒周期的轮询，同一个节奏也驱动本机路径的整份快照上报。
// 轮询失败只记状态，不打断循环。
//
// reportLocalPathsOnce 刻意只挂在这个 ticker 上，绝不并进 SyncOnce：
// NotifyLocalChange 会在账号级对象的编辑当场触发 SyncOnce，如果上报也挂在
// SyncOnce 里，编辑一个项目名字就会连带触发一次本机路径上报。
func (s *service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.stopCh != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.stopCh, s.doneCh = stop, done
	s.mu.Unlock()

	go func() {
		defer close(done)
		// 账号级实时通道与这个 ticker **并行**跑：它是第二个下行触发源，不是替代品
		// （通道在时即时，通道断时最多 30 秒）。两者共用同一段
		// 生命周期——收工时先取消通道、等它退干净，再宣告 done。
		watchCtx, cancelWatch := context.WithCancel(ctx)
		var watching sync.WaitGroup
		defer watching.Wait()
		defer cancelWatch()
		watching.Add(1)
		go func() {
			defer watching.Done()
			s.watchAccountChannel(watchCtx)
		}()

		ticker := time.NewTicker(s.tickEvery())
		defer ticker.Stop()
		// 两条链路各退各的：下行不通不该连带把本机路径上报也拖慢，反之亦然。
		var syncOff, reportOff backoff
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.notifyCadence(ctx)
				if syncOff.due() {
					err := s.syncOnce(ctx, true)
					syncOff.settle(err, false)
					if err != nil {
						logger.Ctx(ctx).Debug("sync_svc.Start: poll failed, backing off",
							zap.Int("failStreak", syncOff.streak), zap.Error(err))
					}
				}
				if reportOff.due() {
					err := s.reportLocalPathsOnce(ctx)
					reportOff.settle(err, true)
					if err != nil {
						logger.Ctx(ctx).Debug("sync_svc.Start: local path report failed",
							zap.Int("failStreak", reportOff.streak), zap.Error(err))
					}
				}
			}
		}
	}()
}

// OnCadence 见 CadenceObserver。
func (s *service) OnCadence(fn func(ctx context.Context)) {
	s.mu.Lock()
	s.cadenceListeners = append(s.cadenceListeners, fn)
	s.mu.Unlock()
}

// notifyCadence 在后台通知每一个节奏旁听者:它们做的事(拉收件箱、重试上报)不能拖住同步。
func (s *service) notifyCadence(ctx context.Context) {
	s.mu.Lock()
	listeners := append([]func(context.Context){}, s.cadenceListeners...)
	s.mu.Unlock()
	for _, fn := range listeners {
		s.background(func() { fn(ctx) })
	}
}

// OnAccountCaughtUp 见 AccountCaughtUpObserver。
func (s *service) OnAccountCaughtUp(fn func(ctx context.Context, accountID int64)) {
	s.mu.Lock()
	s.caughtUpListeners = append(s.caughtUpListeners, fn)
	s.mu.Unlock()
}

func (s *service) notifyCaughtUp(ctx context.Context, accountID int64) {
	s.mu.Lock()
	listeners := slices.Clone(s.caughtUpListeners)
	s.mu.Unlock()
	bgCtx := context.WithoutCancel(ctx)
	for _, fn := range listeners {
		s.background(func() { fn(bgCtx, accountID) })
	}
}

// tickEvery 是轮询周期。零值（直接构造的引擎，包括测试替身）按生产的 30 秒算。
func (s *service) tickEvery() time.Duration {
	if s.pollEvery > 0 {
		return s.pollEvery
	}
	return PollInterval
}

// maxBackoffTicks 是退让的上限，按轮询周期计：30s × 60 = 30 分钟。有上限是必须的
// ——退到「永不重试」等于把「联网后补齐」变成「联网后也不补」。
const maxBackoffTicks = 60

// backoff 落实「同步失败按退避重试」。轮询的**周期不变**，退让体现在
// 「失败后跳过几个周期」上：连续失败一次跳 1 个、两次跳 2 个、三次跳 4 个……封顶
// 30 分钟，任何一次成功立即复位。
//
// 编辑当场触发的那一次上行不看它：用户刚做的改动该立刻试一次，退让只约束
// 后台轮询。
type backoff struct {
	// streak 连续失败次数。
	streak int
	// pending 还要跳过几个周期。
	pending int
}

// due 报告这一个周期该不该跑，并消耗掉一次退让额度。
func (b *backoff) due() bool {
	if b.pending > 0 {
		b.pending--
		return false
	}
	return true
}

func (b *backoff) fail() {
	b.streak++
	skip := 1 << min(b.streak-1, 30)
	b.pending = min(skip, maxBackoffTicks)
}

func (b *backoff) succeed() { b.streak, b.pending = 0, 0 }

// settle 按这一次的结果退让或复位。ignoreMismatch 给本机路径上报用：暂停期间它一个请求
// 也不发，而同步恢复后它应该在下一个周期就跟上，不该再等最长 30 分钟的退让。
func (b *backoff) settle(err error, ignoreMismatch bool) {
	if err == nil || ignoreMismatch && isVersionMismatch(err) {
		b.succeed()
		return
	}
	b.fail()
}

func isVersionMismatch(err error) bool {
	var mismatch *syncwire.VersionMismatchError
	return errors.As(err, &mismatch)
}

// Stop 停掉轮询与实时通道，并**等它们真的退出**才返回。
func (s *service) Stop() {
	s.mu.Lock()
	done := s.doneCh
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh, s.doneCh = nil, nil
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

// SyncOnce 跑一次完整来回。上行在前：本端刚做的改动先出去，再拉别人的回来，
// 少一个轮询周期的往返。
func (s *service) SyncOnce(ctx context.Context) error {
	return s.syncOnce(ctx, true)
}

// syncOnce 的 recheckVersion 只在轮询与用户「立即重试」时为 true：版本不一致而暂停时，
// 先问一次 healthz。本地编辑与账号通道的信号传 false，暂停时直接返回，否则每改一次、每来
// 一条信号都是一次请求。没落地的带密钥的行（settleKeyed）按同一条规矩重试。
func (s *service) syncOnce(ctx context.Context, recheckVersion bool) error {
	return s.syncOnceStarting(ctx, recheckVersion, nil)
}

// syncOnceStarting 同 syncOnce，started 在轮到这一轮、还没读出站队列时调用。
func (s *service) syncOnceStarting(ctx context.Context, recheckVersion bool, started func()) error {
	s.syncing.Lock()
	if started != nil {
		started()
	}
	accountID, err := s.syncLocked(ctx, recheckVersion)
	s.syncing.Unlock()
	if accountID != 0 {
		s.notifyCaughtUp(ctx, accountID)
	}
	return err
}

// syncLocked 是 syncOnce 的本体；调用方持有 syncing。caughtUp 是数据已经全部取回的那个账号，没有
// 拉到头时为 0。
func (s *service) syncLocked(ctx context.Context, recheckVersion bool) (caughtUp int64, err error) {
	started := time.Now()
	accountID, deviceID, fingerprint, serverURL, ok := s.account(ctx)
	if !ok || s.getTransport() == nil {
		return 0, nil
	}
	if err := s.recoverSyncVersion(ctx, recheckVersion); err != nil {
		s.setLastErr(err)
		return 0, err
	}
	// 先认身份再干活：本机存着的游标与版本号是**某一套 server 的版本序列**里的
	// 坐标，换了 server（或换了账号）就必须先把它们摘掉，否则下面每一步都在拿
	// 上一段历史的坐标跟新 server 对话（identity.go）。
	//
	// 上一次重建没做完就先做完它，做完时本机已经在当前身份上，直接记下身份。
	identity := serverIdentity{ServerURL: serverURL, AccountID: accountID}
	resumed, err := s.resumeRebase(ctx, accountID, devicefp.LastWriter(fingerprint))
	if err == nil {
		if resumed {
			err = s.saveServerIdentity(ctx, identity)
		} else {
			err = s.ensureServerIdentity(ctx, identity)
		}
	}
	if err != nil {
		s.setLastErr(err)
		return 0, err
	}
	if err := s.claimAnonymousQueue(ctx, accountID); err != nil {
		s.setLastErr(err)
		return 0, err
	}
	held, err := s.loadProvisional(ctx)
	if err == nil {
		err = s.claimForCurrentAccount(ctx, accountID, held)
	}
	if err != nil {
		s.setLastErr(err)
		return 0, err
	}
	// 排在 flush 之前：补出来的墓碑要赶上这一轮的上行，而不是白等下一个 30 秒。
	if err := s.reconcileLostTombstones(ctx, accountID); err != nil {
		s.setLastErr(err)
		return 0, err
	}
	if err := s.flush(ctx, accountID, devicefp.LastWriter(fingerprint)); err != nil {
		s.pullDespite(ctx, accountID, err)
		s.setLastErr(err)
		return 0, err
	}
	complete, err := s.pull(ctx, accountID)
	if err == nil && complete {
		err = s.settleKeyed(ctx, accountID, devicefp.LastWriter(fingerprint), recheckVersion)
	}
	if err == nil && complete {
		err = s.claimAccountFirst(ctx, accountID, devicefp.LastWriter(fingerprint))
	}
	if err == nil && complete {
		err = s.pushKeptProvisional(ctx, accountID, devicefp.LastWriter(fingerprint), held)
	}
	if err != nil {
		// server 不认识本端的游标：它的历史被重建过（或换了一套自建服务端）。这不是
		// 一次可重试的失败——同一个游标下一轮还是死的——而是要求本端重建整份历史，
		// 并把 server 不认识的本地行重新上行（rebase.go）。重推排在 rebase 之后而不是
		// 交给下一个 30 秒周期：这条路径本来就是从「静默失联」里爬出来，没有理由再等。
		if !errors.Is(err, localsync.ErrCursorUnknown) {
			s.setLastErr(err)
			return 0, err
		}
		if complete, err = s.rebase(ctx, accountID); err != nil {
			s.setLastErr(err)
			return 0, err
		}
		s.flushAgain = true
	}
	if complete {
		if err := s.claimSaved(ctx, accountID, recheckVersion); err != nil {
			s.setLastErr(err)
			return 0, err
		}
	}
	if s.flushAgain {
		if err := s.flush(ctx, accountID, devicefp.LastWriter(fingerprint)); err != nil {
			s.setLastErr(err)
			return 0, err
		}
		s.flushAgain = false
	}
	s.setLastErr(nil)
	logger.Ctx(ctx).Debug("sync_svc.SyncOnce: completed",
		zap.Int64("accountId", accountID), zap.Int64("deviceId", deviceID),
		zap.Duration("duration", time.Since(started)))
	if !complete {
		return 0, nil
	}
	s.markCaughtUp(accountID)
	return accountID, nil
}

// recoverSyncVersion 是**唯一**的恢复驱动点：只有既有的同步重试节奏（轮询 / 立即
// 重试）会在这里问 healthz；其余触发在暂停时直接返回当前状态。
func (s *service) recoverSyncVersion(ctx context.Context, recheck bool) error {
	gate, ok := s.getTransport().(SyncVersionGate)
	if !ok {
		return nil
	}
	mismatch := gate.SyncVersionMismatch()
	if mismatch == nil {
		return nil
	}
	if !recheck {
		return &syncwire.VersionMismatchError{VersionMismatch: *mismatch}
	}
	latest, err := gate.CheckSyncVersion(ctx)
	if err != nil {
		// healthz 够不着 / 非 200 / 错误信封：网络故障，保留暂停与上一次已知版本。
		return err
	}
	if latest != nil {
		return &syncwire.VersionMismatchError{VersionMismatch: *latest}
	}
	return nil
}

// Active 报告同步引擎是否已装配。域服务用它避开「只为拿同步标识而多查一次库」的
// 开销——单机构建与单元测试里这些查询一次都不该发生。
func Active() bool { return defaultSvc != nil }
