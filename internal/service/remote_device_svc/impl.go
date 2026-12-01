package remote_device_svc

import (
	"sync"

	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type service struct {
	repo     remote_device_repo.PairedAgentredRepo
	dial     DaemonDialPort
	keychain KeychainPort
	pool     ConnPool
	watcher  WatcherPort // 可空:测试不注入时 Add/Remove/UpdateTLS 跳过 watcher 调用

	providerCacheMu sync.RWMutex
	providerCache   map[int64][]ProviderSummary

	// buildsMu / builds 是 watcher 从 health.ping 记下的构建标识（决策 4）。
	// 同为进程内缓存:daemon 换了版本,下一次心跳直接覆盖。
	buildsMu sync.RWMutex
	builds   map[int64]daemonBuild

	// osesMu / oses 是 watcher 从 health.ping 记下的系统(GOOS/GOARCH)。同为进程内缓存。
	osesMu sync.RWMutex
	oses   map[int64]string

	// accountMu / accountDevices 是最近一次**成功**读到的账号设备指纹集合（见
	// session_device.go）。nil = 还没成功读过，或已登出：那时「账号里没有这台机器」不成立。
	accountMu      sync.RWMutex
	accountDevices map[devicefp.Carrier]struct{}
}

// daemonBuild 是远端 agentred 自报的一对构建标识。Commit 为空串是有意义的取值
// （非发布构建),所以两者一起存、一起覆盖,不做「有则更新」的合并。
type daemonBuild struct {
	version string
	commit  string
}

// New constructs a service. Production wiring lives in bootstrap; tests
// inject mock ports directly. pool 由 bootstrap 用 NewConnPool 构造后注入。
func New(repo remote_device_repo.PairedAgentredRepo, dial DaemonDialPort, kc KeychainPort, pool ConnPool) RemoteDeviceSvc {
	s := &service{
		repo:          repo,
		dial:          dial,
		keychain:      kc,
		pool:          pool,
		providerCache: make(map[int64][]ProviderSummary),
		builds:        make(map[int64]daemonBuild),
		oses:          make(map[int64]string),
	}
	// pool 由 bootstrap 先于 service 构造完成（NewConnPool 在 New 之前调用），
	// 账号握手下发内容（D3/D4,task 9）的落地端口就是 service 自己——用一次性
	// 类型断言接进去，不必改动 bootstrap 的构造顺序或新增导出 setter。测试用的
	// 假 ConnPool（不是这个包自己的 *pool）不实现这个未导出接口，断言直接跳过。
	if p, ok := pool.(interface {
		setAccountDirectRecorder(AccountDirectRecorderPort)
	}); ok {
		p.setAccountDirectRecorder(s)
	}
	return s
}

// RecordDeviceProviders overwrites the cached provider list for deviceID.
func (s *service) RecordDeviceProviders(deviceID int64, ps []ProviderSummary) {
	cp := make([]ProviderSummary, len(ps))
	copy(cp, ps)
	s.providerCacheMu.Lock()
	s.providerCache[deviceID] = cp
	s.providerCacheMu.Unlock()
}

// RecordDeviceBuild overwrites the cached build identity for deviceID and, when
// it changed, tells the open device page to read the list again.
func (s *service) RecordDeviceBuild(deviceID int64, version, commit string) {
	build := daemonBuild{version: version, commit: commit}
	s.buildsMu.Lock()
	changed := s.builds[deviceID] != build
	s.builds[deviceID] = build
	s.buildsMu.Unlock()
	if changed {
		NotifyDevicesChanged()
	}
}

// DeviceBuild returns the cached build identity for deviceID; 未探过 → 两个空串。
func (s *service) DeviceBuild(deviceID int64) (string, string) {
	s.buildsMu.RLock()
	b := s.builds[deviceID]
	s.buildsMu.RUnlock()
	return b.version, b.commit
}

// RecordDeviceOS overwrites the cached OS for deviceID, announcing a change like
// RecordDeviceBuild.
func (s *service) RecordDeviceOS(deviceID int64, os string) {
	s.osesMu.Lock()
	changed := s.oses[deviceID] != os
	s.oses[deviceID] = os
	s.osesMu.Unlock()
	if changed {
		NotifyDevicesChanged()
	}
}

// deviceOS returns the cached OS for deviceID; 未探过 → 空串。
func (s *service) deviceOS(deviceID int64) string {
	s.osesMu.RLock()
	defer s.osesMu.RUnlock()
	return s.oses[deviceID]
}

// ListDeviceProviders returns a defensive copy of the cached provider list for
// deviceID, or nil if none has been recorded.
func (s *service) ListDeviceProviders(deviceID int64) []ProviderSummary {
	s.providerCacheMu.RLock()
	ps, ok := s.providerCache[deviceID]
	s.providerCacheMu.RUnlock()
	if !ok {
		return nil
	}
	cp := make([]ProviderSummary, len(ps))
	copy(cp, ps)
	return cp
}

// SetWatcher 注入 watcher port。
func (s *service) SetWatcher(w WatcherPort) {
	s.watcher = w
}

// DeviceFingerprint 交出本机设备指纹。与 Add 共用 ensureDeviceFingerprint:同一个
// keychain 账号、同一把生成逻辑,保证 R5 硬不变量(两条路径解析出同一对端标识)。
func (s *service) DeviceFingerprint() (devicefp.Carrier, error) {
	return s.ensureDeviceFingerprint()
}

// Pool 返回 chat_svc / engine_profile_svc 共享的 per-device 连接池。
func (s *service) Pool() ConnPool { return s.pool }

// keychainAccountForToken returns the keychain account name for a paired
// device's deviceToken.
func keychainAccountForToken(id int64) string {
	return "agentre-daemon-token-" + itoa(id)
}
