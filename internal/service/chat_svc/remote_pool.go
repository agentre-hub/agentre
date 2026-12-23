package chat_svc

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/remotepool"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// remote_pool.go 是 chat_svc 到 remotepool 的接线:租约缓存本身住在那个兄弟包里,
// 这里只留三样宿主侧的东西 —— backend → 设备解析的入口、i18n 错误码翻译,以及
// *remote.Runtime 的装配(五类通知 observer 与重连端口只有 chat_svc 知道)。

// remotePool 惰性构造设备租约池。惰性是必需的:不少单测直接字面量构造 chatSvc,
// 拿不到 NewChat 的构造时机(与 pool() / tokenCache() 同一理由)。
func (s *chatSvc) remotePool() *remotepool.Pool {
	s.remotePoolOnce.Do(func() {
		s.remotePoolImpl = remotepool.New(remotePoolHost{s: s})
	})
	return s.remotePoolImpl
}

// remotePoolHost 把 chatSvc 适配成 remotepool.Host。用独立适配器而不是给 chatSvc
// 加一组导出方法:池要的四件事是它对宿主的窄端口,不是 chat_svc 的对外面貌。
type remotePoolHost struct{ s *chatSvc }

func (h remotePoolHost) ConnPool() remote_device_svc.ConnPool { return h.s.pool() }

func (h remotePoolHost) PairedDeviceID(ctx context.Context, deviceRef devicefp.Carrier) (int64, error) {
	view, err := remote_device_svc.ByDaemonFingerprint(ctx, deviceRef)
	if err != nil {
		return 0, operationFailedWithCause(ctx, err, zap.String("deviceFingerprint", string(deviceRef)))
	}
	if view == nil {
		return 0, remotepool.ErrInvalidDevice
	}
	return view.ID, nil
}

func (h remotePoolHost) DaemonFingerprint(ctx context.Context, deviceID int64) devicefp.Carrier {
	return h.s.daemonFingerprint(ctx, deviceID)
}

func (h remotePoolHost) RecordExecDaemon(
	ctx context.Context, sessionID, deviceID int64, fingerprint devicefp.Carrier,
) {
	h.s.recordExecDaemon(ctx, sessionID, deviceID, fingerprint)
}

func (h remotePoolHost) NewRuntime(
	deviceID int64, entry *remotepool.Entry, conn client.ProtobufConnection, fingerprint devicefp.Carrier,
) *remote.Runtime {
	return remote.New(conn,
		remote.WithDaemonFingerprint(fingerprint),
		// 出线的对话身份取自 chat_sessions.conversation_id 那一列(spec 决策 1/12):
		// runtime 只认进程内的 int64 会话键,这条注入是它与那一列之间的唯一一座桥。
		remote.WithConversationIDResolver(sessionConversationID),
		remote.WithConnStateObserver(remote.ConnStateFunc(h.s.onRemoteConnState)),
		// 预览帧的呈现出口:它不进 Run 交回的那条事件流(那条流是本轮的转录来源),
		// 由本轮的 turnRun 单独消费 —— 逐 token 照旧实时长出来,转录只认持久帧
		// (规格 2026-09-05「两级帧与补齐」)。
		remote.WithPreviewSink(remote.PreviewSinkFunc(h.s.onRemotePreviewEvent)),
		remote.WithReconnect(remote.ReconnectFunc(func(rctx context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			return h.s.reconnectRemote(rctx, deviceID, entry)
		})),
		// agentred 记下的用量逐笔转来,照抄进本机账本;随每一轮报出本机登录的账号,由它决定
		// 谁向账号上报。
		remote.WithUsageSink(remote.UsageSinkFunc(h.s.onRemoteUsage)),
		remote.WithAccount(desktopAccount),
		// 经局域网直连派发的一轮随行附带本机的供应商租约(经中继时 agentred 自己去租)。
		remote.WithProviderLeases(desktopProviderLeases{}),
	)
}

// pool 返回当前生效的 ConnPool。测试通过 setConnPoolForTest 注入 mock。
func (s *chatSvc) pool() remote_device_svc.ConnPool {
	if s.testHookPool != nil {
		return s.testHookPool
	}
	return remote_device_svc.Default().Pool()
}

// borrowRemoteRuntime 借该 backend 所指设备上共享的 *remote.Runtime,并同步预取一次
// 能力矩阵。预取失败不阻断借用 —— rt.Capabilities() 回退到占位值,UI gating 不挂死。
func (s *chatSvc) borrowRemoteRuntime(
	ctx context.Context, be *engine_profile_entity.Backend, sessionID int64,
) (*remote.Runtime, error) {
	rt, err := s.remotePool().Borrow(ctx, be.DeviceFingerprint, sessionID)
	if err != nil {
		return nil, s.mapBorrowError(ctx, err)
	}
	s.prefetchRemoteCapabilities(ctx, rt, be)
	return rt, nil
}

// holdRemoteRuntime 与 borrowRemoteRuntime 相同,但占的是一个不属于任何会话的引用,
// 由调用方在用完时释放(见 remotepool.Pool.Hold)。出错时 release 是可安全调用的 no-op。
func (s *chatSvc) holdRemoteRuntime(
	ctx context.Context, be *engine_profile_entity.Backend,
) (*remote.Runtime, func(), error) {
	rt, release, err := s.remotePool().Hold(ctx, be.DeviceFingerprint)
	if err != nil {
		return nil, func() {}, s.mapBorrowError(ctx, err)
	}
	s.prefetchRemoteCapabilities(ctx, rt, be)
	return rt, release, nil
}

// borrowRemoteRuntimeForTurn 与 borrowRemoteRuntime 相同,但带上本轮自己的
// generation token,并交回该轮的释放函数(迟到的旧 release 顶不掉新一轮的引用)。
//
// 错误契约(调用方按它写,别按实现猜):err != nil 时一件资源都没占住,交回的
// release 是可安全调用的 no-op —— 不为 nil,也不必被调用。上游 selectTurnRunner
// 在错误路径上直接 return、从不调 release,正是靠这条契约才不泄漏租约。
// 由 TestBorrowRemoteRuntimeForTurn_DialFailure_HoldsNothingAndReleaseIsANoop 守住。
func (s *chatSvc) borrowRemoteRuntimeForTurn(
	ctx context.Context, be *engine_profile_entity.Backend, sessionID int64,
) (*remote.Runtime, func(), error) {
	rt, release, err := s.remotePool().BorrowForTurn(ctx, be.DeviceFingerprint, sessionID)
	if err != nil {
		return nil, func() {}, s.mapBorrowError(ctx, err)
	}
	s.prefetchRemoteCapabilities(ctx, rt, be)
	return rt, release, nil
}

// prefetchRemoteCapabilities 同步拉一次远端 backend 的 capability 矩阵缓存到本地,
// 之后 rt.Capabilities() 直接返实际能力。已缓存过的 backendType 直接 noop
// (cache 命中不会再发 RPC)。
func (s *chatSvc) prefetchRemoteCapabilities(
	ctx context.Context, rt *remote.Runtime, be *engine_profile_entity.Backend,
) {
	if err := rt.Prefetch(ctx, engine_profile_entity.BackendType(be.Type)); err != nil {
		deviceID, _ := localPairedDeviceID(ctx, be.DeviceFingerprint)
		logger.Ctx(ctx).Warn("borrowRemoteRuntime: capability prefetch failed",
			zap.Int64("deviceID", deviceID),
			zap.String("backendType", be.Type),
			zap.Error(err))
	}
}

// mapBorrowError 把池的哨兵错误翻成 chat_svc 的 i18n 错误码。
func (s *chatSvc) mapBorrowError(ctx context.Context, err error) error {
	if errors.Is(err, remotepool.ErrInvalidDevice) {
		return i18n.NewError(ctx, code.EngineProfileInvalidDevice)
	}
	var dial *remotepool.DialError
	if errors.As(err, &dial) {
		return i18n.NewError(ctx, code.RemoteRunnerDialFailed)
	}
	return err
}

// cachedRemoteRuntime 见 remotepool.Pool.Cached:只读控制路径专用,一件副作用都不做。
func (s *chatSvc) cachedRemoteRuntime(deviceID int64) *remote.Runtime {
	return s.remotePool().Cached(deviceID)
}

// peekRemoteRuntime 见 remotepool.Pool.Peek:只读读账路径专用,轮间 lease 已还也照样交出。
func (s *chatSvc) peekRemoteRuntime(deviceID int64) *remote.Runtime {
	return s.remotePool().Peek(deviceID)
}

// releaseRemoteRuntime 见 remotepool.Pool.Release。
func (s *chatSvc) releaseRemoteRuntime(deviceID, sessionID int64) {
	s.remotePool().Release(deviceID, sessionID)
}

// remoteRuntimeCount 是测试用的引用计数探针。
func (s *chatSvc) remoteRuntimeCount(deviceID int64) int {
	return s.remotePool().Count(deviceID)
}

// 编译期确认适配器满足端口。
var _ remotepool.Host = remotePoolHost{}

// sessionConversationID 交出这条本机会话在线上的身份。
//
// 没有调用方的 ctx:remote.Runtime 每条会话只问一次(问到就记在它自己的双向映射
// 里),而这一问只读一列建档时就写死、此后不再改的数据,没有需要取消的长操作。
// 行不在了(已软删)时交回空串 —— 由 runtime 按「说不出这条会话在线上叫什么」处理,
// 而不是编一个指向不存在对话的身份发上线。
func sessionConversationID(sessionID int64) string {
	if sessionID <= 0 {
		return ""
	}
	session, err := chat_repo.Session().Find(context.Background(), sessionID)
	if err != nil || session == nil {
		return ""
	}
	return session.ConversationID
}
