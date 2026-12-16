package plugin_svc

import (
	"context"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// desktopDeviceDialer 按设备指纹经桌面端已有拨号通道（配对 agentred 连接池或账号中继）
// 借出已鉴权的 wire 连接，满足 pluginrpc.Dialer。
type desktopDeviceDialer struct {
	svc *Service
}

func (d *desktopDeviceDialer) DialDevice(ctx context.Context, deviceFingerprint string) (pluginrpc.ConnLease, error) {
	fp := devicefp.Carrier(strings.TrimSpace(deviceFingerprint))
	if fp == "" {
		return pluginrpc.ConnLease{}, pluginrpc.ErrInvalidParams.WithMessage("device_fingerprint is required")
	}

	// 1. 优先复用已配对 agentred 的共享连接池（自动覆盖 LAN 直连、账号直连竞速与 daemon 中继）。
	if rd := remote_device_svc.Default(); rd != nil {
		if devices, err := rd.List(ctx); err == nil {
			for _, dev := range devices {
				if dev == nil || dev.LeftAccount || dev.DaemonFingerprint != fp {
					continue
				}
				lease, berr := rd.Pool().Borrow(ctx, dev.ID)
				if berr != nil {
					return pluginrpc.ConnLease{}, berr
				}
				return pluginrpc.ConnLease{
					Caller:  lease.Client(),
					Release: lease.Release,
				}, nil
			}
		}
	}

	// 2. 其它桌面端或仅出现在账号清单中的设备：走账号中继（按设备类型选 DialDesktopRelay / DialDaemonRelay）。
	srv := server_svc.Server()
	if srv == nil {
		return pluginrpc.ConnLease{}, fmt.Errorf("device %s unreachable: server service unavailable", fp)
	}
	selfFP := devicefp.Initiator(d.svc.localFingerprint())
	if selfFP == "" {
		return pluginrpc.ConnLease{}, fmt.Errorf("device %s unreachable: local device fingerprint unavailable", fp)
	}

	kind := d.deviceKind(ctx, string(fp))
	dial := srv.DialDaemonRelay
	if kind == string(dispatch.KindDesktop) {
		dial = srv.DialDesktopRelay
	}
	conn, err := dial(ctx, fp, selfFP)
	if err != nil {
		return pluginrpc.ConnLease{}, err
	}
	return pluginrpc.ConnLease{
		Caller:  conn,
		Release: func() { _ = conn.Close() },
	}, nil
}

func (d *desktopDeviceDialer) deviceKind(ctx context.Context, fp string) string {
	if d.svc.deviceFacts != nil {
		if views, err := d.svc.deviceFacts.List(ctx); err == nil {
			for _, v := range views {
				if v != nil && string(v.Fingerprint) == fp && v.Kind != "" {
					return v.Kind
				}
			}
		}
	}
	for _, ad := range d.svc.getAccountDevices(ctx) {
		if string(ad.Fingerprint) == fp && ad.Kind != "" {
			return ad.Kind
		}
	}
	return string(dispatch.KindDesktop)
}
