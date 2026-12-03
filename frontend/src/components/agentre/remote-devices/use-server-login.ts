import { useCallback, useEffect, useState } from "react";

import {
  ServerCancelLogin,
  ServerCheckURL,
  ServerGetState,
  ServerLogout,
  ServerOffline,
  ServerPollLoginToken,
  ServerStartLogin,
  SyncStatus,
} from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";
import type { server_state_entity } from "../../../../wailsjs/go/models";
import type { SyncVersionMismatch } from "../sync/version-mismatch";

/** 后端 server_svc 发在这个频道上的联机状态变化。 */
export const SERVER_STATE_EVENT = "server.state";

export type ServerState = server_state_entity.ServerState;

// Mirrors server_state_entity.ServerState.IsLoggedIn() (Go) — the
// desktop is only "logged in" once user, device, and keychain are all bound.
// Kept in sync by hand since the entity method isn't reachable from the
// frontend; internal/model/entity/server_state_entity/server_state.go is the
// source of truth this must match.
export function isLoggedIn(state: ServerState | null): boolean {
  return (
    !!state &&
    state.ServerUserID !== 0 &&
    state.DeviceID !== 0 &&
    state.KeychainAccount !== ""
  );
}

/**
 * Wraps the existing ServerXxx Wails bindings (internal/app/server.go) for
 * the account login entry point + identity/logout card in RemoteDevicesPanel.
 * Owns only state-fetch/refresh; the device-flow polling machinery lives in
 * LoginDialog (login-dialog.tsx), which receives the raw action functions.
 */
export function useServerLogin() {
  const [state, setState] = useState<ServerState | null>(null);
  const [loading, setLoading] = useState(true);
  // 服务端够不着 ≠ 登出:登录态原样留着,后端在退避重试,界面只标「服务端离线」。
  const [serverOffline, setServerOffline] = useState(false);
  // 同步契约版本不一致也属于账号区要显示的状态:数据源与设置里的同步页是同一个
  // sync_svc.Status,不从 lastError 里解析。
  const [syncVersionMismatch, setSyncVersionMismatch] =
    useState<SyncVersionMismatch | null>(null);

  const refresh = useCallback(async () => {
    try {
      const s = await ServerGetState();
      setState(s);
    } catch {
      // Fresh install / DB hiccup: treat as logged-out rather than crash the
      // panel — matches useRemoteDevices' account.known=false precedent.
      setState(null);
    }
    try {
      const status = await SyncStatus();
      setSyncVersionMismatch(status?.versionMismatch ?? null);
    } catch {
      setSyncVersionMismatch(null);
    }
  }, []);

  useEffect(() => {
    void refresh().finally(() => setLoading(false));
    // 初值从后端读:离线是开机热身时就可能发生的事,那会儿这个面板还没挂载,
    // 光订阅事件会漏掉它。
    ServerOffline()
      .then(setServerOffline)
      .catch(() => {});
  }, [refresh]);

  useEffect(() => {
    const off = EventsOn(SERVER_STATE_EVENT, (payload: unknown) => {
      const kind = (payload as { kind?: string } | null)?.kind;
      if (kind === "server_offline") {
        setServerOffline(true);
        return;
      }
      if (kind === "server_online") {
        setServerOffline(false);
        return;
      }
      // logged_in / logged_out:身份变了,重读 server_state —— 它才是登录态的事实源;
      // sync_version_*:同步版本变得不一致或恢复一致,随 refresh 一起重读。
      void refresh().catch(() => {});
    });
    return () => off?.();
  }, [refresh]);

  return {
    state,
    loggedIn: isLoggedIn(state),
    serverOffline,
    syncVersionMismatch,
    loading,
    refresh,
    // refresh 放在 finally:ServerLogout 会真的失败(logout.go 的 ClearLoginFields
    // 落库出错),而失败意味着登录状态一点没变。排在 await 之后的话这一步会被整个
    // 跳过,界面就停在退登之前那一帧、与真相脱节。错误照常抛给调用方 —— 由它决定
    // 怎么告诉用户,这里不吞。
    logout: async () => {
      try {
        await ServerLogout();
      } finally {
        await refresh();
      }
    },
    checkURL: ServerCheckURL,
    startLogin: ServerStartLogin,
    pollLoginToken: ServerPollLoginToken,
    cancelLogin: ServerCancelLogin,
  };
}
