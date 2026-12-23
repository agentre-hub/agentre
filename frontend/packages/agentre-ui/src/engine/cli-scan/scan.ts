// 扫描 CLI 的规则：各设备的结果怎么汇总、哪些运行时该建、建成什么样。两个宿主只提供
// 「扫描」（EngineSettingsPorts.scanCLIs）与新建，判断全在这里（规格 2026-12-18 决策 12）。
import { newEngineProfileDefaults } from "../engine-profile-defaults";
import {
  buildEngineProfileDraft,
  changedEngineProfileFields,
  emptyRoutes,
} from "../engine-profile-editor/draft";
import { AUTO_CREATE_CLIS } from "../engine-runtimes.gen";
import type {
  CLIScanDeviceView,
  EngineProfileView,
  EngineSettingsPorts,
} from "../ports";

export type ScannableRuntime = keyof typeof AUTO_CREATE_CLIS;

export type CLIScanRow = {
  type: ScannableRuntime;
  binary: string;
  /** 找到它的设备；path 只有本机才有。 */
  devices: { name: string; isLocal: boolean; path?: string }[];
  /** new = 会建；existing = 已有走 CLI 登录的同类配置，跳过；missing = 哪台都没找到。 */
  status: "new" | "existing" | "missing";
  existingName?: string;
};

export function cliScanRows(
  devices: CLIScanDeviceView[],
  profiles: Pick<EngineProfileView, "type" | "name" | "llmProviderKey">[],
): CLIScanRow[] {
  return (Object.keys(AUTO_CREATE_CLIS) as ScannableRuntime[]).map((type) => {
    const found = devices.flatMap((device) =>
      device.clis
        .filter((cli) => cli.type === type)
        .map((cli) => ({
          name: device.name,
          isLocal: device.isLocal === true,
          path: cli.path,
        })),
    );
    // 绑了供应商的同类配置是另一种用法，可以并存，不算「已有」。
    const existing = profiles.find(
      (p) => p.type === type && p.llmProviderKey === "",
    );
    return {
      type,
      binary: AUTO_CREATE_CLIS[type],
      devices: found,
      status:
        found.length === 0
          ? "missing"
          : existing !== undefined
            ? "existing"
            : "new",
      existingName: existing?.name,
    };
  });
}

/** 有没有任何一台设备在线。全部离线时「没找到 CLI」是没问过，不是没装。 */
export function anyDeviceOnline(devices: CLIScanDeviceView[]): boolean {
  return devices.some((device) => device.status !== "offline");
}

/** 建一份走 CLI 自身登录的配置，字段与手动新建后直接保存的一样。 */
export async function createScannedProfile(
  ports: Pick<EngineSettingsPorts, "createEngineProfile">,
  type: ScannableRuntime,
  name: string,
): Promise<EngineProfileView> {
  const defaults = newEngineProfileDefaults(type);
  const draft = buildEngineProfileDraft({
    type,
    name,
    llmProviderKey: "",
    llmModelKey: "",
    routes: emptyRoutes(),
    sandbox: defaults.sandbox,
    approval: defaults.approval,
    envEntries: defaults.env,
    reasoningEffort: "",
    defaultPermissionMode: defaults.defaultPermissionMode,
    defaultModel: "",
    openClawGatewayURL: "",
    openClawAgentID: "",
    openClawDefaultModel: "",
    hermesUrl: "",
    hermesAuthProvider: "",
    hermesUserId: "",
  });
  return ports.createEngineProfile({
    ...draft,
    changedFields: changedEngineProfileFields(null, draft),
  });
}
