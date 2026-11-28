// 引擎配置的「各设备上」要说「为什么这台设备跑不了」：原因码来自共享派发函数
// （pkg/syncwire/dispatch），措辞在这里一处落地，桌面端与控制台都用它。
import type { Translate } from "./agent-backends-shared";
import type { EngineDeviceReasonView } from "./ports";

const KEY = "agentBackends.profile.reason";

// 带运行时名插值的原因：文案里的运行时名取自类型标签（Claude Code / Codex…），
// 不直接显示 runtime 的内部 id。
const RUNTIME_CODES = new Set([
  "runtime_desktop_only",
  "runtime_missing",
  "runtime_too_old",
  "not_logged_in",
]);

export function engineDeviceReasonText(
  reason: EngineDeviceReasonView,
  t: Translate,
): string {
  switch (reason.code) {
    case "offline":
      return reason.lastSeen
        ? t(`${KEY}.offline`, {
            time: new Date(reason.lastSeen).toLocaleString(),
          })
        : t(`${KEY}.offlineNever`);
    case "app_not_running":
    case "not_paired":
    case "not_in_devices":
      return t(`${KEY}.${reason.code}`);
    case "label_missing":
      return t(`${KEY}.label_missing`, {
        labels: (reason.labels ?? []).join(", "),
      });
    case "provider_unreachable":
      return t(`${KEY}.provider_unreachable`, {
        provider: reason.provider ?? "",
      });
    case "no_credential":
      return t(`${KEY}.no_credential`, { engine: reason.engine ?? "" });
    case "no_project_path":
      return t(`${KEY}.no_project_path`, { project: reason.project ?? "" });
    default:
      if (RUNTIME_CODES.has(reason.code)) {
        // builtin / openclaw 没有短名，回落到完整类型标签。
        const runtime = reason.runtime
          ? t(`agentBackends.backendType.${reason.runtime}.shortLabel`, {
              defaultValue: t(
                `agentBackends.backendType.${reason.runtime}.label`,
              ),
            })
          : "";
        return t(`${KEY}.${reason.code}`, { runtime });
      }
      return t(`${KEY}.unknown`);
  }
}
