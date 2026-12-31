/**
 * 新会话「在哪台设备上跑」的桌面端接缝（规格 2026-11-25「会话」）。
 *
 * 呈现住在共享包：设备芯片画进输入框文字上方那一行（`chipSlot`），没有设备能跑的原因与修复就地
 * 画在输入框下方（规格 2026-12-23-home-redesign）。这里只做桌面端的事：经
 * `ListNewSessionCandidates` 拿派发方案（带本会话换用的引擎配置与手动指定的设备），
 * 配置变更 / 同步落地（`useRefreshSignal`）、设备上下线推送（`remote.device.state`）或
 * 账号设备清单变化（`remote.devices.changed`）时重算，读写项目默认设备，就地修复（项目
 * 设置聚焦那台设备的路径、设置 › 设备展开那台、成员的「在哪跑」），以及无处可跑时找一份
 * 能跑的引擎配置。
 *
 * 选中的设备与所用引擎配置经 `onTarget` 报给父级：首发时据此决定走本地 Send 还是派到
 * 另一台桌面端（PeerRunFresh），模型胶囊也据此跟随引擎配置。`null` = 所有设备都不通过，
 * 父级禁用发送；`undefined` = 没有方案（首次还没算出来 / 算失败），不拦发送，交给后端派发
 * 兜底。参数（成员、项目、引擎配置、手动设备）变了而新方案还没回来时经 `onPending(true)`
 * 报给父级：手里那份是旧参数算的，父级要先拦住发送，不能按它派发。
 */
import * as React from "react";
import { createPortal } from "react-dom";
import { useNavigate } from "react-router-dom";

import {
  NewSessionDeviceChip,
  NewSessionDeviceProblem,
  type NewSessionAlternativeEngine,
  type NewSessionDeviceFix,
  type NewSessionDeviceView,
  type NewSessionPlanState,
} from "@agentre-hub/agentre-ui";

import { openAgentSetup } from "@/lib/agent-setup-link";

import {
  GetProjectDefaultDevice,
  ListNewSessionCandidates,
  SetProjectDefaultDevice,
} from "../../../../wailsjs/go/app/App";
import type { dispatch_svc } from "../../../../wailsjs/go/models";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import { deviceStatusView } from "../engine-ports-desktop";
import { ProjectSettingsDrawer } from "../project-settings-drawer";
import { DEVICE_LIST_CHANGED_EVENT } from "../remote-devices/use-remote-devices";
import { openDeviceInSettings } from "../settings/device-focus";
import { useRefreshSignal } from "../use-refresh-signal";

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
  cliModel: string;
  reasoningEffort: string;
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
  /** 输入框里放设备芯片的那一格；不在时（命令模式）只是不画芯片。 */
  chipSlot: HTMLElement | null;
  /** 发送在途：不能再改。 */
  disabled?: boolean;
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
  /** 用户选定了设备或改用的引擎配置：宿主把焦点放回输入框。 */
  onPicked?: () => void;
  onTarget: (target: NewSessionTarget | null | undefined) => void;
  /** 参数变了、新方案还没回来：true 时父级拦住发送（手里的派发结果是旧参数算的）。 */
  onPending: (pending: boolean) => void;
};

// remote_device_watcher_svc 的在线态推送通道（Go 侧 remote_device_watcher_svc.EventName）。
const REMOTE_DEVICE_STATE_EVENT = "remote.device.state";

function deviceView(d: dispatch_svc.DeviceResult): NewSessionDeviceView {
  return {
    ...deviceStatusView(d),
    chosen: d.chosen,
    projectPath: d.projectPath,
  };
}

function planKey(
  agentId: number,
  projectId: number,
  engineProfileId: number,
  manualDevice: string,
): string {
  return JSON.stringify([agentId, projectId, engineProfileId, manualDevice]);
}

function targetOf(
  plan: dispatch_svc.Plan,
  memberEngineProfileId: number,
): NewSessionTarget | null {
  const chosen = plan.found
    ? (plan.devices ?? []).find((d) => d.fingerprint === plan.chosen)
    : undefined;
  if (!chosen) return null;
  const engine = plan.engine as
    | (dispatch_svc.EngineView & {
        cliModel?: string;
        reasoningEffort?: string;
      })
    | undefined;
  return {
    kind: chosen.isSelf
      ? "local"
      : chosen.kind === "agentred"
        ? "daemon"
        : "desktop",
    deviceId: chosen.isSelf ? "" : chosen.fingerprint,
    deviceName: chosen.name,
    backendType: engine?.runtime ?? "",
    llmProviderKey: engine?.providerKey ?? "",
    llmModelKey: engine?.modelKey ?? "",
    cliModel: engine?.cliModel ?? "",
    reasoningEffort: engine?.reasoningEffort ?? "",
    engineProfileId: engine?.id ?? 0,
    memberEngineProfileId,
  };
}

export function NewSessionDeviceHost({
  chipSlot,
  disabled,
  agentId,
  agentName,
  projectId,
  projectName,
  engineProfileId,
  manualDevice,
  profiles,
  onManualDevice,
  onUseEngineProfile,
  onPicked,
  onTarget,
  onPending,
}: NewSessionDeviceHostProps) {
  // 方案连同算它时用的参数一起存：「成员默认」只能从没换引擎配置时算出的那份里取；参数
  // 变了之后旧方案只算「待定」，不再拿来显示、上报或派发。
  const key = planKey(agentId, projectId, engineProfileId, manualDevice);
  const [result, setResult] = React.useState<{
    plan: dispatch_svc.Plan;
    engineProfileId: number;
    key: string;
  } | null>(null);
  const fresh = result?.key === key ? result : null;
  const plan = fresh?.plan ?? null;
  // 算失败的那组参数；与当前参数相同才显示「失败」。
  const [failedKey, setFailedKey] = React.useState<string | null>(null);
  const failed = failedKey === key;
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
  // 外部变化（本机写配置、同步落地、设备上下线、账号设备清单变化）只说明「该重读一次」：
  // 并进一个计数，派发方案与下面「这次改用」的查找都按它重算。首帧为 0，不额外请求。
  const refreshSignal = useRefreshSignal();
  const [externalRefresh, setExternalRefresh] = React.useState(0);
  const bumpExternal = React.useCallback(
    () => setExternalRefresh((n) => n + 1),
    [],
  );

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
      setResult({
        plan: next,
        engineProfileId,
        key: planKey(agentId, projectId, engineProfileId, manualDevice),
      });
      setProjectDefault(def ?? "");
      setFailedKey(null);
    } catch (e) {
      if (req !== reqRef.current) return;
      console.error("[chat] new-session device plan failed", e);
      setFailedKey(planKey(agentId, projectId, engineProfileId, manualDevice));
    }
  }, [agentId, projectId, engineProfileId, manualDevice]);

  // 参数变化与外部变化共用这一处：改参数只读一次，不会因为之前来过外部通知再多读一次。
  React.useEffect(() => {
    void reload();
  }, [reload, externalRefresh]);
  React.useEffect(
    () => () => {
      reqRef.current++;
    },
    [],
  );
  React.useEffect(() => {
    if (refreshSignal === 0) return;
    bumpExternal();
  }, [refreshSignal, bumpExternal]);
  React.useEffect(() => {
    const offs = [REMOTE_DEVICE_STATE_EVENT, DEVICE_LIST_CHANGED_EVENT].map(
      (name) => EventsOn(name, bumpExternal),
    );
    return () => {
      for (const off of offs) off?.();
    };
  }, [bumpExternal]);

  // 手动选的设备之后变得不可用：方案已回落到自动结果，手动指定随之作废，不留一个死指向。
  React.useEffect(() => {
    if (plan?.manualUnavailable && manualDevice) onManualDevice("");
  }, [plan, manualDevice, onManualDevice]);

  // 待定 = 手里有旧参数算的方案、新参数的还没回来也没失败；首次加载不算（没有旧结果可误用）。
  const pending = result !== null && !fresh && !failed;
  React.useEffect(() => {
    onPending(pending);
  }, [pending, onPending]);
  React.useEffect(() => () => onPending(false), [onPending]);

  React.useEffect(() => {
    if (fresh) {
      const { plan: current, engineProfileId: requested } = fresh;
      if (requested === 0 && current.engine?.id) {
        memberEngineRef.current = current.engine.id;
      }
      onTarget(
        targetOf(current, memberEngineRef.current || (current.engine?.id ?? 0)),
      );
      return;
    }
    // 当前参数算失败：撤回旧参数的派发结果，交给后端派发。
    if (failed && result) onTarget(undefined);
  }, [fresh, failed, result, onTarget]);

  // 无处可跑时找一份能跑的引擎配置（按列表顺序第一份），点击只改本会话。它读的也是派发
  // 数据（设备清单、供应商状态），外部变化后和方案一样重算。
  const blockedEngineId = plan && !plan.found ? (plan.engine?.id ?? 0) : 0;
  // 被挡的引擎配置或查找范围变了，旧答案当场作废（它可能正是现在被挡的那份）；只是外部
  // 变化引起的重查则留着旧答案，等新答案再换，按钮不会每次设备推送都闪掉。
  React.useEffect(() => {
    setAlternative(null);
  }, [blockedEngineId, profiles, agentId, projectId]);
  React.useEffect(() => {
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
      if (!cancelled) setAlternative(null);
    })();
    return () => {
      cancelled = true;
    };
  }, [blockedEngineId, profiles, agentId, projectId, externalRefresh]);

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
    onPickDevice: (fingerprint: string) => {
      onManualDevice(fingerprint);
      onPicked?.();
    },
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
      {chipSlot
        ? createPortal(
            <NewSessionDeviceChip {...common} disabled={disabled} />,
            chipSlot,
          )
        : null}
      {plan && !plan.found ? (
        <NoDeviceWithFixes
          {...common}
          agentId={agentId}
          alternative={alternative}
          onUseAlternative={(id) => {
            onUseEngineProfile(Number(id));
            onPicked?.();
          }}
          onAddPath={(device) => setPathsDevice(device.fingerprint)}
        />
      ) : null}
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
}: React.ComponentProps<typeof NewSessionDeviceProblem> & {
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
        openAgentSetup(navigate, agentId);
        return;
    }
  };
  return <NewSessionDeviceProblem {...props} onFix={onFix} />;
}
