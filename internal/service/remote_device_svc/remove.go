// internal/service/remote_device_svc/remove.go
package remote_device_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// unpairRevokeTimeout 是解除配对时等那台 agentred 答 auth.revoke 的预算(含冷拨号)。连不上
// 不挡本机的解除,只是让用户知道它那边还留着配对,所以不值得让对话框转满一次拨号期限。
const unpairRevokeTimeout = 10 * time.Second

// Remove 软删一行并清掉它在钥匙串里的凭据。软删行是「用户不要这台机器」的墓碑，
// 按指纹挡住后续收编与下发（adopt.go 的 tombstonedFingerprints）。
//
// 「来自账号的直连」行先退回收编行的形状再软删（D15）：墓碑只需要指纹，下发的地址列表、
// 当前地址与 pin-cert 证书都得跟着移除一起从本机消失。清不掉就不删——宁可让用户再点一次，
// 也不留一块带着地址与证书的墓碑。退回收编形状的墓碑随后也和收编来的墓碑一样，在那台
// 机器离开账号后被回收。
//
// LAN 配对的行在删本机之前先请那台 agentred 解除对这台桌面端的配对(auth.revoke):它那边
// 的配对没了,这台桌面端随各轮附带、仍被会话进程持着的供应商租约才会立即作废(spec
// 2026-11-25「agentred:按需租用」)。必须先于删行:借连接要读这一行。连不上或被拒时本机
// 照删,结果里说明它那边还留着配对。
func (s *service) Remove(ctx context.Context, id int64) (*RemoveResult, error) {
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	res := &RemoveResult{}
	if hasLANPairing(row) {
		res.AgentredStillPaired = !s.revokeOwnPairing(ctx, id)
	}
	if row.IsAccountDirect() {
		if err := s.repo.ClearAccountDirect(ctx, id); err != nil {
			return nil, err
		}
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return nil, err
	}
	if err := s.keychain.Delete(keychainAccountForToken(id)); err != nil {
		logger.Ctx(ctx).Warn("remote_device remove: keychain delete failed; id not reused, leak is harmless",
			zap.Int64("id", id), zap.Error(err))
	}
	s.stopWatching(id)
	return res, nil
}

// hasLANPairing 这一行是不是这台桌面端在那台 agentred 上配过对(auth.pair)的那种:收编来的
// 纯中转行与「来自账号的直连」行都没有配对,那台 agentred 上没有可解除的东西。
func hasLANPairing(row *paired_agentred_entity.PairedAgentred) bool {
	return row != nil && !row.IsAccountDirect() && !row.IsRelayOnly()
}

// revokeOwnPairing 经到 deviceID 的连接请那台 agentred 解除对这台桌面端的配对,解除成了才
// 返回 true。解除的是这条连接握手时出示的那个指纹 —— 那台 agentred 认这台桌面端的身份。
func (s *service) revokeOwnPairing(ctx context.Context, deviceID int64) bool {
	if s.pool == nil {
		logger.Ctx(ctx).Warn("remote_device_svc.Remove: no connection pool, agentred keeps the pairing",
			zap.Int64("deviceId", deviceID))
		return false
	}
	callCtx, cancel := context.WithTimeout(ctx, unpairRevokeTimeout)
	defer cancel()
	lease, err := s.pool.Borrow(callCtx, deviceID)
	if err != nil {
		logger.Ctx(ctx).Warn("remote_device_svc.Remove: agentred unreachable, it keeps the pairing",
			zap.Int64("deviceId", deviceID), zap.Error(err))
		return false
	}
	defer lease.Release()
	conn := lease.Client()
	self := conn.SelfFingerprint()
	if self == "" {
		logger.Ctx(ctx).Warn("remote_device_svc.Remove: connection presented no fingerprint, agentred keeps the pairing",
			zap.Int64("deviceId", deviceID))
		return false
	}
	if _, err := wirecall.AuthRevoke(callCtx, conn, &agentrewire.AuthRevokeRequest{DeviceFingerprint: self}); err != nil {
		logger.Ctx(ctx).Warn("remote_device_svc.Remove: agentred refused or did not answer auth.revoke, it keeps the pairing",
			zap.Int64("deviceId", deviceID), zap.Error(err))
		return false
	}
	logger.Ctx(ctx).Info("remote_device_svc.Remove: agentred revoked this desktop's pairing",
		zap.Int64("deviceId", deviceID))
	return true
}

// stopWatching 停掉一台被移出本机的设备的在线监视。停掉的 watcher 不会再报离线:由这里
// 撤掉池子对它的保温,池连接回到空闲回收(Remove 与登出时的 DiscardAdoptedDevices 共用)。
func (s *service) stopWatching(id int64) {
	if s.watcher != nil {
		s.watcher.Stop(id)
	}
	if sink, ok := s.pool.(DeviceOnlineSink); ok {
		sink.SetDeviceOnline(id, false)
	}
}
