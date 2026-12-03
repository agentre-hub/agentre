import type { TFunction } from "i18next";

import { PROTOCOL_VERSION } from "@agentre-hub/agentre-wire";
import { parseCodedError } from "@/lib/app-error";

import { protocolMismatchPeer } from "./agentred-version";

// frontend/src/components/agentre/remote-devices/format.ts

const IP_RE = /^\d{1,3}(\.\d{1,3}){3}$/;

export function deriveDeviceName(
  url: string,
  existing: Array<{ name: string }>,
): string {
  try {
    const u = new URL(url);
    const host = u.hostname;
    if (!host) return "";
    if (IP_RE.test(host)) {
      let n = 1;
      const used = new Set(
        existing.map((d) => d.name).filter((n) => /^agentred-\d+$/.test(n)),
      );
      while (used.has(`agentred-${n}`)) n++;
      return `agentred-${n}`;
    }
    return host.split(".")[0] || host;
  } catch {
    return "";
  }
}

export function friendlyLastError(le: string, t: TFunction): string {
  if (!le) return "";
  if (le === "tofu_mismatch") return t("remoteDevices.errors.tofuMismatch");
  if (le === "unauthorized") return t("remoteDevices.errors.unauthorized");
  // 协议层的拒绝写明两端的版本,不判断哪一端更旧。对端没报版本、或根本不认这套协议时,
  // 只摆得出桌面端自己的。
  if (le === "protocol_unsupported")
    return t("remoteDevices.errors.protocolUnsupported", {
      version: PROTOCOL_VERSION,
    });
  const peer = protocolMismatchPeer(le);
  if (peer)
    return t("remoteDevices.errors.protocolMismatch", {
      agentred: peer,
      desktop: PROTOCOL_VERSION,
    });
  if (peer === "")
    return t("remoteDevices.errors.protocolMissing", {
      version: PROTOCOL_VERSION,
    });
  if (le.startsWith("dial_failed:"))
    return t("remoteDevices.errors.dialFailed", {
      message: le.slice("dial_failed:".length),
    });
  return le;
}

/** Formats a whole-second countdown as M:SS, clamped at 0:00. */
export function formatCountdown(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds));
  const m = Math.floor(s / 60);
  const sec = s % 60;
  return `${m}:${String(sec).padStart(2, "0")}`;
}

/** Extracts host[:port] from a URL for display; falls back to the raw input. */
export function hostOf(url: string): string {
  try {
    return new URL(url).host || url;
  } catch {
    return url;
  }
}

// server_svc's login/poll bindings return raw Go error strings (not
// i18n.NewError-wrapped — see internal/app/server.go), so the frontend maps
// the known server_svc sentinels to translated copy and falls back to the
// raw message for anything else, mirroring friendlyLastError above.
export function friendlyLoginError(e: unknown, t: TFunction): string {
  const msg = e instanceof Error ? e.message : typeof e === "string" ? e : "";
  switch (msg) {
    case "server: unreachable":
      return t("remoteDevices.login.errors.unreachable");
    case "server: access denied":
      return t("remoteDevices.login.errors.accessDenied");
    case "server: device code expired":
      return t("remoteDevices.login.errors.expired");
    case "server: login already in progress":
      return t("remoteDevices.login.errors.inProgress");
    default: {
      // server_svc 的登录错误可能带 `agentre-code:<码> ` 前缀（codedError 过桥）；
      // 前缀是内部记号，不上面。业务文案本身已经按界面语言渲染好了。
      const coded = parseCodedError(msg);
      return coded?.message || msg || t("remoteDevices.login.errors.generic");
    }
  }
}
