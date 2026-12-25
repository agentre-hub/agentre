import * as React from "react";
import { useTranslation } from "react-i18next";

import { Switch } from "@agentre-hub/agentre-ui";

import {
  GetAppSetting,
  UpdateAppSettings,
} from "../../../../wailsjs/go/app/App";
import type { app_settings_svc } from "../../../../wailsjs/go/models";
import { toastFailure } from "../failure-toast";

// 只存本机（app_settings），不参与同步；缺省关闭。闸门在 internal/peer/terminal.go。
const KEY = "device.console_terminal";

async function readAllowed(): Promise<boolean> {
  try {
    const r = await GetAppSetting({ key: KEY });
    return r?.value === "true";
  } catch {
    // 键不存在（AppSettingNotFound）= 没设置过 = 关闭。
    return false;
  }
}

/** 设置 → 设备：「允许控制台使用终端」。 */
export function ConsoleTerminalSwitch() {
  const { t } = useTranslation();
  const id = React.useId();
  const hintId = `${id}-hint`;
  const [allowed, setAllowed] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    void readAllowed().then((v) => {
      if (alive) setAllowed(v);
    });
    return () => {
      alive = false;
    };
  }, []);

  const save = async (next: boolean) => {
    try {
      await UpdateAppSettings({
        entries: [{ key: KEY, value: next ? "true" : "false" }],
      } as app_settings_svc.UpdateRequest);
      setAllowed(next);
    } catch (err) {
      toastFailure(t("common.saveFailed"), err);
    }
  };

  return (
    <div className="flex items-start justify-between gap-4 rounded-md bg-field-fill px-3 py-2.5">
      <div className="flex min-w-0 flex-col gap-0.5">
        <label htmlFor={id} className="text-sm font-medium">
          {t("settings.consoleTerminal.label")}
        </label>
        <p id={hintId} className="text-xs text-muted-foreground">
          {t("settings.consoleTerminal.hint")}
        </p>
      </div>
      <Switch
        id={id}
        checked={allowed}
        aria-describedby={hintId}
        onCheckedChange={(next) => void save(next)}
      />
    </div>
  );
}
