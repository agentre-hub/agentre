import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

import {
  SURFACE_CALL_ERROR_KEYS,
  surfaceCallErrorKind,
} from "@agentre-hub/agentre-ui";

import {
  surfaceCallErrors,
  toSurfaceCallEndFromError,
  toSurfaceCallSendError,
} from "../plugin-call-errors";

function extractCallEndReasons(relativePath: string): Map<string, string> {
  const repoRoot = path.resolve(process.cwd(), "..");
  const content = fs.readFileSync(path.join(repoRoot, relativePath), "utf8");
  const map = new Map<string, string>();
  for (const m of content.matchAll(
    /\b(CallEnd\w+)\s+CallEndReason\s*=\s*"([^"]+)"/g,
  )) {
    map.set(m[1]!, m[2]!);
  }
  return map;
}

function extractCallCodes(
  relativePath: string,
  endReasons: Map<string, string>,
): string[] {
  const repoRoot = path.resolve(process.cwd(), "..");
  const content = fs.readFileSync(path.join(repoRoot, relativePath), "utf8");
  const codes: string[] = [];
  for (const m of content.matchAll(
    /\b(?:Call\w+|call\w+)\s+CallCode\s*=\s*"([^"]+)"/g,
  )) {
    codes.push(m[1]!);
  }
  for (const m of content.matchAll(
    /\b(?:Call\w+|call\w+)\s+plugingate\.CallCode\s*=\s*"([^"]+)"/g,
  )) {
    codes.push(m[1]!);
  }
  for (const m of content.matchAll(
    /\bCall\w+\s*=\s*CallCode\(pluginhost\.(CallEnd\w+)\)/g,
  )) {
    const resolved = endReasons.get(m[1]!);
    if (!resolved) {
      throw new Error(`Unresolved pluginhost.${m[1]}`);
    }
    codes.push(resolved);
  }
  return codes;
}

describe("exhaustive plugin call backend code mapping", () => {
  it("Given every plugingate.CallCode plus send_in_progress, When mapped for surfaces, Then every non-result code maps to a category and safe text without internal addresses", () => {
    const endReasons = extractCallEndReasons(
      "internal/pkg/pluginhost/open_call.go",
    );
    const gateCodes = extractCallCodes(
      "internal/pkg/plugingate/call.go",
      endReasons,
    );
    const svcCodes = extractCallCodes(
      "internal/service/plugin_svc/calls.go",
      endReasons,
    );

    const allCodes = Array.from(new Set([...gateCodes, ...svcCodes])).sort();
    expect(allCodes).toContain("result");
    expect(allCodes).toContain("send_in_progress");
    expect(allCodes.length).toBeGreaterThanOrEqual(28);

    const errorCodes = allCodes.filter((code) => code !== "result");
    expect(Object.keys(SURFACE_CALL_ERROR_KEYS).sort()).toEqual(errorCodes);

    for (const code of errorCodes) {
      const kind = surfaceCallErrorKind(code);
      expect(kind, `code ${code}`).toBe(code);

      const text = surfaceCallErrors.text(kind);
      expect(text.length, `empty text for ${code}`).toBeGreaterThan(0);

      const end = toSurfaceCallEndFromError(
        new Error(
          `agentre-plugin:${code} dial tcp 10.0.0.42:7456 sha256:deadbeef secret-token`,
        ),
      );
      expect(end.ok).toBe(false);
      if (!end.ok) {
        expect(end.error.kind).toBe(kind);
        expect(end.error.message).toBe(text);
        expect(end.error.message).not.toContain("agentre-plugin:");
        expect(end.error.message).not.toContain("10.0.0.42");
        expect(end.error.message).not.toContain("sha256:");
        expect(end.error.message).not.toContain("secret-token");
      }

      const sendErr = toSurfaceCallSendError(
        new Error(`agentre-plugin:${code} internal 192.168.1.9:9000`),
      );
      expect(sendErr.message).not.toContain("192.168.1.9");
      expect(sendErr.message).not.toContain("agentre-plugin:");
    }
  });

  it("Given an unrecognized raw error, When converted to SurfaceCallEnd, Then it falls back to plugin_error without leaking internal addresses", () => {
    const end = toSurfaceCallEndFromError(
      new Error("rpc failed: 127.0.0.1:7456 peer sha256:abcdef"),
    );
    expect(end.ok).toBe(false);
    if (!end.ok) {
      expect(end.error.kind).toBe("plugin_error");
      expect(end.error.message.length).toBeGreaterThan(0);
      expect(end.error.message).not.toContain("127.0.0.1");
      expect(end.error.message).not.toContain("sha256:");
    }
  });
});
