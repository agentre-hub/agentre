// 编辑器打开时查一次本机上的凭据状态。状态不能靠同步字段猜（决策 7）：这里只在
// 凭据门未拦时才发请求，拦下与查询失败都归零到 null，调用方据此回落到「未知」而不是
// 编造。
import * as React from "react";

import type {
  EngineProfileCredentialStatusView,
  EngineSettingsPorts,
} from "../ports";
import type { BackendType } from "../engine-profiles-shared";

import type { CredentialDeviceGate } from "./credential-gate";

export function useEngineProfileCredentialStatus(args: {
  type: BackendType;
  /** OpenClaw 后端已保存的 sync_id；未保存草稿时为空，查不了。 */
  syncId: string;
  /** Hermes 规范化后可查询的 URL；loopback / 还没填完时为空，查不了。 */
  hermesQueryUrl: string;
  gate: CredentialDeviceGate;
  engineProfileCredentialStatus?: EngineSettingsPorts["engineProfileCredentialStatus"];
}): EngineProfileCredentialStatusView | null {
  const { type, syncId, hermesQueryUrl, gate, engineProfileCredentialStatus } =
    args;
  const [status, setStatus] =
    React.useState<EngineProfileCredentialStatusView | null>(null);

  const identifier = type === "hermes" ? hermesQueryUrl : syncId;
  const queryable =
    gate === "" &&
    Boolean(engineProfileCredentialStatus) &&
    (type === "hermes" || type === "openclaw") &&
    identifier !== "";

  React.useEffect(() => {
    if (!queryable) {
      setStatus(null);
      return;
    }
    let cancelled = false;
    void engineProfileCredentialStatus!({
      type,
      syncId: type === "openclaw" ? syncId : undefined,
      hermesUrl: type === "hermes" ? hermesQueryUrl : undefined,
    })
      .then((res) => {
        if (!cancelled) setStatus(res);
      })
      .catch(() => {
        if (!cancelled) setStatus(null);
      });
    return () => {
      cancelled = true;
    };
    // queryable 已经把 gate/engineProfileCredentialStatus/type/identifier 折进真值里，
    // 但 effect 仍要在这些值本身变化时重跑（Hermes 地址改了要重查）。
  }, [queryable, engineProfileCredentialStatus, type, syncId, hermesQueryUrl]);

  return status;
}
