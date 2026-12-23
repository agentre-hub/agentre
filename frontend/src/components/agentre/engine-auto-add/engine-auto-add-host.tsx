// 启动后账号还没有任何引擎配置时，按本机已装的 CLI 自动建好（规格 2026-12-18）。
// 建哪些、写什么默认值都在共享包；这里只管「什么时候可以判断」与告诉用户。
import * as React from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  useAutoAddEngineProfiles,
  type AutoAddResult,
} from "@agentre-hub/agentre-ui";

import { ListEngineProfiles, SyncStatus } from "../../../../wailsjs/go/app/App";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { openSettings } from "@/stores/settings-dialog-store";

import { createDesktopEngineSettingsPorts } from "../engine-ports-desktop";
import { useEngineAutoAddStore } from "./engine-auto-add-store";

export const SYNC_POLL_MS = 5_000;

/** 本机的数据能不能代表整个账号：没登录就是；登录了要拉到头、且没有还没落地的行。 */
async function accountDataComplete(): Promise<boolean> {
  try {
    const status = await SyncStatus();
    return !status.enabled || (status.caughtUp && status.deferredCount === 0);
  } catch {
    return false;
  }
}

/**
 * 列表为空、且「空」可信时变为 true。已有配置就此打住；否则每隔几秒看一次同步进度——
 * 空账号拉到头时没有任何资源落地，不会有 sync:applied 事件可等。
 */
function useEmptyAccountConfirmed(): boolean {
  const [confirmed, setConfirmed] = React.useState(false);
  React.useEffect(() => {
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const check = async () => {
      if (await accountDataComplete()) {
        if (live) setConfirmed(true);
      } else if (live) {
        timer = setTimeout(() => void check(), SYNC_POLL_MS);
      }
    };
    ListEngineProfiles().then(
      (response) => {
        if (live && (response.items ?? []).length === 0) void check();
      },
      (err: unknown) => console.warn("engine profile auto-add skipped", err),
    );
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, []);
  return confirmed;
}

export function EngineAutoAddHost() {
  const { t } = useTranslation();
  const ports = React.useMemo(
    () => createDesktopEngineSettingsPorts({ autoAdded: true }),
    [],
  );
  const announce = (result: AutoAddResult | null) => {
    if (!result || result.added.length === 0) return;
    useEngineAutoAddStore.setState({ result });
    // 首页这时已经读过一遍 Agent，不重读就还停在「先准备一份引擎配置」。
    void useChatAgentsStore.getState().reload();
    toast.success(
      t("settings.engineProfile.autoAdded", {
        names: result.added.join(t("settings.engineProfile.nameSeparator")),
      }),
      {
        action: {
          label: t("settings.engineProfile.viewAutoAdded"),
          onClick: () => openSettings("engine-profile"),
        },
      },
    );
  };
  useAutoAddEngineProfiles(ports, useEmptyAccountConfirmed(), announce);
  return null;
}
