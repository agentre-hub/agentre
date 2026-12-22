// 账号从未有过引擎配置时，按已装的 CLI 自动建好（规格 2026-12-18「自动添加」）。
import * as React from "react";

import { useUiTranslation as useTranslation } from "../../i18n";
import type { CLIScanDeviceView, EngineSettingsPorts } from "../ports";
import { cliScanRows, createScannedProfile } from "./scan";
import type { ScannableRuntime } from "./scan";

export type AutoAddResult = {
  /** 建出来的配置名，按建的顺序；没找到任何 CLI 时为空。 */
  added: string[];
  devices: CLIScanDeviceView[];
};

type AutoAddPorts = Pick<
  EngineSettingsPorts,
  "listEngineProfiles" | "createEngineProfile" | "scanCLIs"
>;

let running: Promise<AutoAddResult | null> | null = null;

/**
 * 账号的配置列表为空才扫、才建；不为空或宿主扫不了时回 null。账号默认那份两端都删不掉，
 * 所以有过配置的账号列表不会变空，不会把用户删掉的配置建回来。
 *
 * 同一时刻只跑一份：页面切走又切回、或两处同时触发，都等同一次的结果。
 */
export function autoAddEngineProfiles(
  ports: AutoAddPorts,
  nameOf: (type: ScannableRuntime) => string,
): Promise<AutoAddResult | null> {
  running ??= run(ports, nameOf).finally(() => {
    running = null;
  });
  return running;
}

async function run(
  ports: AutoAddPorts,
  nameOf: (type: ScannableRuntime) => string,
): Promise<AutoAddResult | null> {
  if (!ports.scanCLIs) return null;
  if ((await ports.listEngineProfiles()).length > 0) return null;
  const devices = await ports.scanCLIs({ localOnly: true });
  // 扫描可能要几秒，期间用户或别的设备也许已经建了一份。
  if ((await ports.listEngineProfiles()).length > 0) return null;

  const added: string[] = [];
  for (const row of cliScanRows(devices, [])) {
    if (row.status !== "new") continue;
    // 逐份建：第一份会成为账号默认，顺序要稳定；一份失败不影响其余。
    try {
      added.push(
        (await createScannedProfile(ports, row.type, nameOf(row.type))).name,
      );
    } catch (err) {
      console.warn(`engine profile auto-add: ${row.type} was not created`, err);
    }
  }
  return { added, devices };
}

export type AutoAddState =
  | { status: "idle" }
  | { status: "running" }
  | { status: "done"; result: AutoAddResult | null };

/** `enabled` 第一次为真时跑一遍，一次挂载只跑一次。 */
export function useAutoAddEngineProfiles(
  ports: AutoAddPorts,
  enabled: boolean,
  onDone?: (result: AutoAddResult | null) => void,
): AutoAddState {
  const { t } = useTranslation();
  const [state, setState] = React.useState<AutoAddState>({ status: "idle" });
  const startedRef = React.useRef(false);
  const latest = React.useRef({ ports, onDone, t });
  React.useEffect(() => {
    latest.current = { ports, onDone, t };
  });
  React.useEffect(() => {
    if (!enabled || startedRef.current) return;
    startedRef.current = true;
    const finish = (result: AutoAddResult | null) => {
      setState({ status: "done", result });
      latest.current.onDone?.(result);
    };
    setState({ status: "running" });
    autoAddEngineProfiles(latest.current.ports, (type) =>
      latest.current.t(`engineProfiles.backendType.${type}.label`),
    ).then(finish, (err: unknown) => {
      // 不打扰用户：清单仍为空时可以手动新建，下次打开也会再试。
      console.warn("engine profile auto-add failed", err);
      finish(null);
    });
  }, [enabled]);
  return state;
}
