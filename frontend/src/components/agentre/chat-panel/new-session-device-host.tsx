/**
 * 新会话「将在 [设备] 上运行」的桌面端接缝（规格 2026-11-25「会话」）。
 *
 * 呈现住在共享包（`NewSessionDeviceLine`，控制台同一份）；这里只做桌面端的事：经
 * `ListNewSessionCandidates` 拿派发方案（带本会话换用的引擎配置与手动指定的设备），设备
 * 上下线推送（`remote.device.state`）时重算，读写项目默认设备，就地修复（项目设置聚焦
 * 那台设备的路径、设置 › 设备展开那台、成员的「在哪跑」），以及无处可跑时找一份能跑的引擎配置。
 *
 * 选中的设备与所用引擎配置经 `onTarget` 报给父级：首发时据此决定走本地 Send 还是派到
 * 另一台桌面端（PeerRunFresh），模型胶囊也据此跟随引擎配置。`null` = 所有设备都不通过，
 * 父级禁用发送；方案还没算出来 / 算失败时不报（不拦发送，交给后端派发兜底）。
 */
import * as React from "react";
import { useNavigate } from "react-router-dom";

import {
  NewSessionDeviceLine,
  type NewSessionAlternativeEngine,
  type NewSessionDeviceFix,
  type NewSessionDeviceView,
  type NewSessionPlanState,
} from "@agentre-hub/agentre-ui";

import {
  GetProjectDefaultDevice,
  ListNewSessionCandidates,
  SetProjectDefaultDevice,
} from "../../../../wailsjs/go/app/App";
import type { dispatch_svc } from "../../../../wailsjs/go/models";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import { navigateToTarget } from "../not-chattable";
import { ProjectSettingsDrawer } from "../project-settings-drawer";
import { openDeviceInSettings } from "../settings/device-focus";

/** 首发要的派发结果：在哪台设备上、用哪份引擎配置。 */
export type NewSessionTarget = {
  /** local = 本机；desktop = 另一台桌面端（走 PeerRunFresh）；daemon = agentred。 */
  kind: "local" | "desktop" | "daemon";
  /** 设备指纹；本机为空串。 */
  deviceId: string;
  deviceName: string;
  /** 引擎配置的运行时。 */
  backendType: string;
  llmProviderKey: string;
  llmModelKey: string;
  /** 这次派发用的引擎配置（换用的那份，否则成员生效的那份）。 */
  engineProfileId: number;
  /** 成员生效的那份；没换过引擎配置时与 engineProfileId 相同。 */
  memberEngineProfileId: number;
};

/** 找「这次改用」时要的引擎配置字段。 */
export type HostEngineProfile = {
  id: number;
  name: string;
  type: string;
  active?: boolean;
};

export type NewSessionDeviceHostProps = {
  agentId: number;
  agentName: string;
  projectId: number;
  projectName?: string;
  /** 本会话换用的引擎配置；0 = 成员生效的那份。 */
  engineProfileId: number;
  /** 本会话手动指定的设备；空 = 自动。 */
  manualDevice: string;
  /** 全部引擎配置（找「这次改用」用）。 */
  profiles: readonly HostEngineProfile[];
  onManualDevice: (fingerprint: string) => void;
  onUseEngineProfile: (id: number) => void;
  onTarget: (target: NewSessionTarget | null) => void;
};

// remote_device_watcher_svc 的在线态推送通道（Go 侧 remote_device_watcher_svc.EventName）。
const REMOTE_DEVICE_STATE_EVENT = "remote.device.state";

function deviceView(d: dispatch_svc.DeviceResult): NewSessionDeviceView {
  return {
    fingerprint: d.fingerprint,
    name: d.name,
    kind: d.kind,
    isSelf: d.isSelf,
    version: d.version,
    eligible: d.eligible,
    chosen: d.chosen,
    projectPath: d.projectPath,
    reason: d.reason
      ? {
          code: d.reason.code,
          lastSeen: d.reason.lastSeen,
          runtime: d.reason.runtime,
          labels: d.reason.labels,
          project: d.reason.project,
          provider: d.reason.provider,
          engine: d.reason.engine,
        }
      : undefined,
  };
}

function targetOf(
  plan: dispatch_svc.Plan,
  memberEngineProfileId: number,
): NewSessionTarget | null {
  const chosen = plan.found
    ? (plan.devices ?? []).find((d) => d.fingerprint === plan.chosen)
    : undefined;
  if (!chosen) return null;
  return {
    kind: chosen.isSelf
      ? "local"
      : chosen.kind === "agentred"
        ? "daemon"
        : "desktop",
    deviceId: chosen.isSelf ? "" : chosen.fingerprint,
    deviceName: chosen.name,
    backendType: plan.engine?.runtime ?? "",
    llmProviderKey: plan.engine?.providerKey ?? "",
    llmModelKey: plan.engine?.modelKey ?? "",
    engineProfileId: plan.engine?.id ?? 0,
    memberEngineProfileId,
  };
}

export function NewSessionDeviceHost({
  agentId,
  agentName,
  projectId,
  projectName,
  engineProfileId,
  manualDevice,
  profiles,
  onManualDevice,
  onUseEngineProfile,
  onTarget,
}: NewSessionDeviceHostProps) {
  // 方案连同算它时用的引擎配置一起存：「成员默认」只能从没换引擎配置时算出的那份里取。
  const [result, setResult] = React.useState<{
    plan: dispatch_svc.Plan;
    engineProfileId: number;
  } | null>(null);
  const plan = result?.plan ?? null;
  const [failed, setFailed] = React.useState(false);
  const [projectDefault, setProjectDefault] = React.useState("");
  const [alternative, setAlternative] =
    React.useState<NewSessionAlternativeEngine | null>(null);
  // 「添加路径」那台设备的指纹；空 = 项目设置没开。
  const [pathsDevice, setPathsDevice] = React.useState("");
  // 成员生效的那份：没换引擎配置时算出来的那一次记下，换了之后「成员默认」仍指得出来。
  const memberEngineRef = React.useRef(0);
  // 只有最新一次请求可以写状态：设备推送与参数变化会让多次请求重叠，先发的晚回不能盖住
  // 新的（否则用户看着「将在 X 上运行」回车，实际跑到了别处）。卸载时也推进一格。
  const reqRef = React.useRef(0);

  const reload = React.useCallback(async () => {
    const req = ++reqRef.current;
    if (!agentId) return;
    try {
      const [next, def] = await Promise.all([
        ListNewSessionCandidates({
          agentId,
          projectId,
          engineProfileId,
          manualDevice,
        }),
        projectId > 0
          ? GetProjectDefaultDevice(projectId).catch(() => "")
          : Promise.resolve(""),
      ]);
      if (req !== reqRef.current) return;
      setResult({ plan: next, engineProfileId });
      setProjectDefault(def ?? "");
      setFailed(false);
    } catch (e) {
      if (req !== reqRef.current) return;
      console.error("[chat] new-session device plan failed", e);
      setFailed(true);
    }
  }, [agentId, projectId, engineProfileId, manualDevice]);

  React.useEffect(() => {
    void reload();
  }, [reload]);
  React.useEffect(
    () => () => {
      reqRef.current++;
    },
    [],
  );
  React.useEffect(() => {
    const off = EventsOn(REMOTE_DEVICE_STATE_EVENT, () => {
      void reload();
    });
    return () => off?.();
  }, [reload]);

  // 手动选的设备之后变得不可用：方案已回落到自动结果，手动指定随之作废，不留一个死指向。
  React.useEffect(() => {
    if (plan?.manualUnavailable && manualDevice) onManualDevice("");
  }, [plan, manualDevice, onManualDevice]);

  React.useEffect(() => {
    if (!result) return;
    const { plan: current, engineProfileId: requested } = result;
    if (requested === 0 && current.engine?.id) {
      memberEngineRef.current = current.engine.id;
    }
    onTarget(
      targetOf(current, memberEngineRef.current || (current.engine?.id ?? 0)),
    );
  }, [result, onTarget]);

  // 无处可跑时找一份能跑的引擎配置（按列表顺序第一份），点击只改本会话。
  const blockedEngineId = plan && !plan.found ? (plan.engine?.id ?? 0) : 0;
  React.useEffect(() => {
    setAlternative(null);
    if (!blockedEngineId) return;
    let cancelled = false;
    void (async () => {
      for (const p of profiles) {
        if (p.active === false || p.id === blockedEngineId) continue;
        try {
          const alt = await ListNewSessionCandidates({
            agentId,
            projectId,
            engineProfileId: p.id,
            manualDevice: "",
          });
          if (cancelled) return;
          if (alt?.found) {
            setAlternative({ id: String(p.id), name: p.name, runtime: p.type });
            return;
          }
        } catch {
          // 这一份算不出来就看下一份。
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [blockedEngineId, profiles, agentId, projectId]);

  const state: NewSessionPlanState = plan
    ? {
        kind: "ready",
        plan: {
          found: plan.found,
          chosen: plan.chosen,
          chosenBy: plan.chosenBy,
          engine: {
            name: plan.engine?.name ?? "",
            providerName: plan.engine?.providerName ?? "",
          },
          devices: (plan.devices ?? []).map(deviceView),
        },
      }
    : failed
      ? { kind: "failed" }
      : { kind: "loading" };

  const common = {
    state,
    agentName,
    projectName: projectId > 0 ? projectName : undefined,
    projectDefault,
    onPickDevice: onManualDevice,
    onSetProjectDefault:
      projectId > 0
        ? (fingerprint: string) => {
            void SetProjectDefaultDevice(projectId, fingerprint)
              .then(() => reload())
              .catch((e: unknown) =>
                console.error("[chat] set project default device failed", e),
              );
          }
        : undefined,
    onRetry: () => void reload(),
  };

  return (
    <>
      {plan && !plan.found ? (
        <NoDeviceWithFixes
          {...common}
          agentId={agentId}
          alternative={alternative}
          onUseAlternative={(id) => onUseEngineProfile(Number(id))}
          onAddPath={(device) => setPathsDevice(device.fingerprint)}
        />
      ) : (
        <NewSessionDeviceLine {...common} />
      )}
      <ProjectSettingsDrawer
        projectID={pathsDevice ? projectId : 0}
        focusDevice={pathsDevice}
        onClose={() => setPathsDevice("")}
        onChanged={() => void reload()}
      />
    </>
  );
}

/**
 * 无处可跑那一块单独成组件：只有它要 `useNavigate`（改成员的「在哪跑」），新会话态在很多
 * 没包路由的地方也会渲染，不能在外层就取 navigate。
 */
function NoDeviceWithFixes({
  agentId,
  onAddPath,
  ...props
}: React.ComponentProps<typeof NewSessionDeviceLine> & {
  agentId: number;
  onAddPath: (device: NewSessionDeviceView) => void;
}) {
  const navigate = useNavigate();
  const onFix = (device: NewSessionDeviceView, fix: NewSessionDeviceFix) => {
    switch (fix) {
      case "addPath":
        onAddPath(device);
        return;
      case "login":
      case "install":
        openDeviceInSettings(device.fingerprint);
        return;
      case "constraint":
        navigateToTarget(navigate, "org-agent:<id>", agentId);
        return;
    }
  };
  return <NewSessionDeviceLine {...props} onFix={onFix} />;
}
