package app

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// localAppForwards 是本机应用那一份监听在 App.appForwards 里的键；其余的键是设备指纹。
const localAppForwards = "local"

// openedApp 记着一个应用的入口在哪一份监听里，关闭时按它找。
type openedApp struct {
	listeners *portforward.Listeners
	target    portforward.Target
}

// appForwarder 让应用服务在这台电脑上开、关应用的入口。它是单独的类型：App 的公开方法会生成给前端。
type appForwarder struct{ app *App }

var _ app_svc.AppForwarder = appForwarder{}

func (f appForwarder) OpenApp(ctx context.Context, forward app_svc.AppForward) (app_svc.AppEntry, error) {
	a := f.app
	target := portforward.Target{DeviceID: 1, MappingID: strconv.FormatInt(forward.MappingID, 10)}
	var listeners *portforward.Listeners
	switch {
	case forward.Local:
		listeners = a.appForwardsFor(localAppForwards, localAppDevice{})
	case forward.RemoteDeviceID > 0:
		// 与这台设备上的手动转发共用一份，解除配对时一起关掉。
		listeners, target.DeviceID = a.forwards(), forward.RemoteDeviceID
	case forward.DeviceFingerprint != "":
		listeners = a.appForwardsFor(forward.DeviceFingerprint,
			relayDesktopForwardDevices{fingerprint: devicefp.Carrier(forward.DeviceFingerprint)})
	default:
		return app_svc.AppEntry{}, app_svc.ErrDeviceOffline
	}
	openID := uuid.NewString()
	key := openedAppKey(forward.DeviceFingerprint, forward.AppID)
	address, err := listeners.OpenApp(ctx, portforward.AppTarget{
		Target: target, Key: key, Path: forward.Path,
		Embedded: forward.Embedded, Loopback: forward.Loopback, SameProcess: forward.SameProcess,
		OnRedeemed: func() {
			a.emit(a.appContext(), app_svc.AppEntryOpenedEvent, map[string]any{"openId": openID})
		},
	})
	if err != nil {
		switch {
		case errors.Is(err, portforward.ErrCannotEmbed):
			return app_svc.AppEntry{}, app_svc.ErrAppCannotEmbed
		case forward.Local:
			return app_svc.AppEntry{}, err
		}
		return app_svc.AppEntry{}, codedError(mapForwardOpenErr(ctx, err))
	}
	a.appForwardsMu.Lock()
	if a.openedApps == nil {
		a.openedApps = make(map[string]openedApp)
	}
	a.openedApps[key] = openedApp{listeners: listeners, target: target}
	a.appForwardsMu.Unlock()
	return app_svc.AppEntry{URL: address, OpenID: openID}, nil
}

func (f appForwarder) CloseApp(deviceFingerprint, appID string) {
	a := f.app
	key := openedAppKey(deviceFingerprint, appID)
	a.appForwardsMu.Lock()
	opened, ok := a.openedApps[key]
	delete(a.openedApps, key)
	a.appForwardsMu.Unlock()
	if ok {
		opened.listeners.CloseMapping(opened.target.DeviceID, opened.target.MappingID)
	}
}

func openedAppKey(deviceFingerprint, appID string) string { return deviceFingerprint + "/" + appID }

func (a *App) appForwardsFor(key string, devices portforward.Devices) *portforward.Listeners {
	a.appForwardsMu.Lock()
	defer a.appForwardsMu.Unlock()
	listeners, ok := a.appForwards[key]
	if !ok {
		if a.appForwards == nil {
			a.appForwards = make(map[string]*portforward.Listeners)
		}
		listeners = portforward.NewListeners(devices)
		a.appForwards[key] = listeners
	}
	return listeners
}

func (a *App) closeAllAppForwards() {
	a.appForwardsMu.Lock()
	all := a.appForwards
	a.appForwards, a.openedApps = nil, nil
	a.appForwardsMu.Unlock()
	for _, listeners := range all {
		listeners.CloseAll()
	}
}

// localAppDevice 把这台电脑自己当成一台设备。
type localAppDevice struct{}

func (localAppDevice) Borrow(context.Context, int64) (portforward.DeviceConn, error) {
	svc := app_svc.App()
	if svc == nil {
		return nil, app_svc.ErrDeviceOffline
	}
	return portforward.NewLocalConn(svc.ServeLocalForward), nil
}
