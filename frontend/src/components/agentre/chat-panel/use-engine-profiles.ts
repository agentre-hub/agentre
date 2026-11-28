import * as React from "react";

import { ListEngineProfiles } from "../../../../wailsjs/go/app/App";
import type { agent_backend_svc } from "../../../../wailsjs/go/models";

export type ChatEngineProfile = agent_backend_svc.EngineProfileItem;

/**
 * 会话入口要的引擎配置清单（规格 2026-11-25「会话」）：模型胶囊「引擎配置」一节的选项、
 * 首发时引擎配置的账号级同步身份（派到另一台桌面端用）、新会话跟随的模型与权限预设。
 * 只列活的；读失败时为空 —— 那一节不画，发送照常（后端按成员生效的那份派发）。
 */
export function useEngineProfiles(enabled: boolean): {
  profiles: ChatEngineProfile[];
  /** 清单真的读到了（读失败 / 还在读时为 false）：只有这时才能断定某份配置已经不在。 */
  loaded: boolean;
} {
  const [profiles, setProfiles] = React.useState<ChatEngineProfile[]>([]);
  const [loaded, setLoaded] = React.useState(false);
  React.useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    void (async () => {
      try {
        const res = await ListEngineProfiles();
        if (!cancelled) {
          setProfiles((res?.items ?? []).filter((p) => p.active !== false));
          setLoaded(true);
        }
      } catch (e) {
        if (!cancelled) {
          console.error("[chat] list engine profiles failed", e);
          setProfiles([]);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [enabled]);
  return { profiles, loaded };
}
