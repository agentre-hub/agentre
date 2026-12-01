import * as React from "react";

import { ListEngineProfiles } from "../../../../wailsjs/go/app/App";
import type { engine_profile_svc } from "../../../../wailsjs/go/models";

import { useRefreshSignal } from "../use-refresh-signal";

export type ChatEngineProfile = engine_profile_svc.EngineProfileItem;

/**
 * 会话入口要的引擎配置清单（规格 2026-11-25「会话」）：模型胶囊「引擎配置」一节的选项、
 * 首发时引擎配置的账号级同步身份（派到另一台桌面端用）、新会话跟随的模型与权限预设。
 * 只列活的；读失败时为空 —— 那一节不画，发送照常（后端按成员生效的那份派发）。
 *
 * 本机写完配置（`config:changed`）或同步落地了东西（`sync:applied`）就重读一次：已经
 * 打开的页面不用重新加载。重读期间和重读失败都保留屏幕上已有的清单，只有第一次就没
 * 读到才留空。
 */
export function useEngineProfiles(enabled: boolean): {
  profiles: ChatEngineProfile[];
  /** 清单真的读到了（读失败 / 还在读时为 false）：只有这时才能断定某份配置已经不在。 */
  loaded: boolean;
} {
  const [profiles, setProfiles] = React.useState<ChatEngineProfile[]>([]);
  const [loaded, setLoaded] = React.useState(false);
  const refreshSignal = useRefreshSignal();
  React.useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    void (async () => {
      try {
        const res = await ListEngineProfiles();
        // 卸载、enabled 变 false 或又有一次刷新时，这个答案已经过时，丢掉。
        if (cancelled) return;
        setProfiles((res?.items ?? []).filter((p) => p.active !== false));
        setLoaded(true);
      } catch (e) {
        if (cancelled) return;
        console.error("[chat] list engine profiles failed", e);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [enabled, refreshSignal]);
  return { profiles, loaded };
}
