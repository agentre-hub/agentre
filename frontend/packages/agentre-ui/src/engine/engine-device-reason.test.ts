import { describe, expect, it } from "vitest";

import { agentreUiResources } from "../i18n";
import type { Translate } from "./engine-profiles-shared";
import { DISPATCH_REASON_CODES } from "./dispatch-vocabulary.gen";
import { engineDeviceReasonText } from "./engine-device-reason";

// 派发原因码 → 文案（规格「派发规则」表的原因措辞）。t 在这里是插值回显，
// 只验证「选了哪条文案、带了哪些参数」。
const fakeT = (key: string, options?: Record<string, unknown>) =>
  options ? `${key}|${JSON.stringify(options)}` : key;
const t = fakeT as unknown as Translate;

describe("engineDeviceReasonText", () => {
  it("maps each reason code to its copy with the interpolated values", () => {
    const base = "engineProfiles.profile.reason";
    const runtimeLabel = (rt: string) =>
      `engineProfiles.backendType.${rt}.shortLabel`;
    expect(engineDeviceReasonText({ code: "app_not_running" }, t)).toBe(
      `${base}.app_not_running`,
    );
    expect(engineDeviceReasonText({ code: "not_paired" }, t)).toBe(
      `${base}.not_paired`,
    );
    expect(engineDeviceReasonText({ code: "not_in_devices" }, t)).toBe(
      `${base}.not_in_devices`,
    );
    expect(
      engineDeviceReasonText(
        { code: "label_missing", labels: ["gpu", "arm"] },
        t,
      ),
    ).toBe(`${base}.label_missing|${JSON.stringify({ labels: "gpu, arm" })}`);
    for (const code of [
      "runtime_desktop_only",
      "runtime_missing",
      "runtime_too_old",
      "not_logged_in",
    ]) {
      expect(
        engineDeviceReasonText({ code, runtime: "codex" }, ((
          key: string,
          options?: Record<string, unknown>,
        ) =>
          key === runtimeLabel("codex")
            ? "Codex"
            : fakeT(key, options)) as unknown as Translate),
      ).toBe(`${base}.${code}|${JSON.stringify({ runtime: "Codex" })}`);
    }
    for (const code of [
      "provider_not_found",
      "provider_disabled",
      "provider_unreachable",
    ]) {
      expect(engineDeviceReasonText({ code, provider: "Ollama" }, t)).toBe(
        `${base}.${code}|${JSON.stringify({ provider: "Ollama" })}`,
      );
    }
    expect(
      engineDeviceReasonText(
        { code: "no_credential", engine: "OpenClaw prod" },
        t,
      ),
    ).toBe(
      `${base}.no_credential|${JSON.stringify({ engine: "OpenClaw prod" })}`,
    );
    expect(
      engineDeviceReasonText(
        { code: "no_project_path", project: "agentre" },
        t,
      ),
    ).toBe(`${base}.no_project_path|${JSON.stringify({ project: "agentre" })}`);
  });

  it("offline carries the last-seen time, and degrades to a bare 'offline' when never seen", () => {
    const seen = engineDeviceReasonText(
      { code: "offline", lastSeen: Date.parse("2026-11-20T08:00:00Z") },
      t,
    );
    expect(seen.startsWith("engineProfiles.profile.reason.offline|")).toBe(
      true,
    );
    expect(seen).toContain('"time"');
    expect(engineDeviceReasonText({ code: "offline" }, t)).toBe(
      "engineProfiles.profile.reason.offlineNever",
    );
  });

  it("an unknown code falls back to a generic line instead of exposing the raw code", () => {
    expect(engineDeviceReasonText({ code: "something_new" }, t)).toBe(
      "engineProfiles.profile.reason.unknown",
    );
  });
});

// 词表由 Go 常量生成（dispatch-vocabulary.gen.ts）。文案两边都要对上：每个码都有自己的
// 一句，也不留没有码会用到的文案。
describe("dispatch reason copy", () => {
  it("every reason code maps to its own copy", () => {
    for (const code of DISPATCH_REASON_CODES) {
      expect(engineDeviceReasonText({ code }, t), code).not.toBe(
        "engineProfiles.profile.reason.unknown",
      );
    }
  });

  it.each(["zh-CN", "en"] as const)(
    "%s has exactly one entry per reason code, plus the two fallbacks",
    (language) => {
      const { reason } = agentreUiResources[language].engineProfiles.profile;
      expect(Object.keys(reason).sort()).toEqual(
        [...DISPATCH_REASON_CODES, "offlineNever", "unknown"].sort(),
      );
    },
  );

  it("names the provider in the wording the spec gives", () => {
    const { reason } = agentreUiResources["zh-CN"].engineProfiles.profile;
    expect(reason.provider_not_found).toBe("找不到供应商 {{provider}}");
    expect(reason.provider_disabled).toBe("{{provider}} 已停用");
    expect(reason.provider_unreachable).toBe("{{provider}} 连不到这台设备");
  });
});
