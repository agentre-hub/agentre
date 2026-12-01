// 引擎配置的「各设备上」要说「为什么这台设备跑不了」：原因码来自共享派发函数
// （pkg/syncwire/dispatch），措辞在这里一处落地，桌面端与控制台都用它。
import type { Translate } from "./engine-profiles-shared";
import {
  DISPATCH_REASON_CODES,
  type DispatchReasonCode,
} from "./dispatch-vocabulary.gen";
import type { EngineDeviceReasonView } from "./ports";

const KEY = "engineProfiles.profile.reason";

function isReasonCode(code: string): code is DispatchReasonCode {
  return (DISPATCH_REASON_CODES as readonly string[]).includes(code);
}

export function engineDeviceReasonText(
  reason: EngineDeviceReasonView,
  t: Translate,
): string {
  const { code } = reason;
  if (!isReasonCode(code)) return t(`${KEY}.unknown`);
  // 没有 default：词表多出一个码而这里没写，类型检查会报错。
  switch (code) {
    case "offline":
      return reason.lastSeen
        ? t(`${KEY}.offline`, {
            time: new Date(reason.lastSeen).toLocaleString(),
          })
        : t(`${KEY}.offlineNever`);
    case "app_not_running":
    case "not_paired":
    case "not_in_devices":
      return t(`${KEY}.${code}`);
    case "label_missing":
      return t(`${KEY}.label_missing`, {
        labels: (reason.labels ?? []).join(", "),
      });
    case "runtime_desktop_only":
    case "runtime_missing":
    case "runtime_too_old":
    case "not_logged_in": {
      // 文案里的运行时名取自类型标签（Claude Code / Codex…），不直接显示内部 id；
      // builtin / openclaw 没有短名，回落到完整类型标签。
      const runtime = reason.runtime
        ? t(`engineProfiles.backendType.${reason.runtime}.shortLabel`, {
            defaultValue: t(
              `engineProfiles.backendType.${reason.runtime}.label`,
            ),
          })
        : "";
      return t(`${KEY}.${code}`, { runtime });
    }
    case "provider_not_found":
    case "provider_disabled":
    case "provider_unreachable":
      return t(`${KEY}.${code}`, { provider: reason.provider ?? "" });
    case "no_credential":
      return t(`${KEY}.no_credential`, { engine: reason.engine ?? "" });
    case "no_project_path":
      return t(`${KEY}.no_project_path`, { project: reason.project ?? "" });
  }
}
