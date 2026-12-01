// 桌面端宿主只用引擎配置的新名字（spec 2026-11-30「内部整理」、决策 13）：
// Wails 绑定、生成的 models 命名空间、设置页 id 与 i18n key 都不留旧名。
// 共享包 agentre-ui 里的组件与类型命名属于另一项任务，这里只看宿主 src/。

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const guardFile = path.resolve(__dirname, "engine-profile-naming.test.ts");

const legacyBindings = [
  "TestAgentBackend",
  "CancelTestAgentBackend",
  "ResolveAgentBackendCLIPath",
  "GetBackendCredentialStatus",
  "LoginHermesBackend",
  "LogoutHermesBackend",
  "TestBackendRequest",
  "TestBackendResponse",
  "CancelTestBackendRequest",
  "CancelTestBackendResponse",
  "BackendCredentialStatusRequest",
  "BackendCredentialStatusResponse",
  "agent_backend_svc",
  "AgentBackendSvc",
];

const legacyI18nKeys = [
  "settings.agentBackend",
  "settings.nav.agentBackend",
  "agentBackendGap",
];

function walk(dir: string, out: string[] = []): string[] {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const fullPath = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walk(fullPath, out);
      continue;
    }
    if (/\.(ts|tsx|json)$/.test(entry.name)) out.push(fullPath);
  }
  return out;
}

function scan(): { files: number; violations: string[] } {
  const root = path.resolve(process.cwd(), "src");
  const files = walk(root).filter((file) => file !== guardFile);
  const violations: string[] = [];

  for (const file of files) {
    const rel = path.relative(process.cwd(), file);
    const source = fs.readFileSync(file, "utf8");
    for (const name of legacyBindings) {
      if (new RegExp(`\\b${name}\\b`).test(source)) {
        violations.push(`${rel}: 仍用旧绑定名 ${name}`);
      }
    }
    if (/["'`]agent-backend["'`]/.test(source)) {
      violations.push(`${rel}: 设置页 id 仍叫 agent-backend`);
    }
    if (/"agentBackend\w*"\s*:/.test(source)) {
      violations.push(`${rel}: 语言文件里仍有旧 key agentBackend*`);
    }
    for (const key of legacyI18nKeys) {
      if (source.includes(key)) {
        violations.push(`${rel}: 仍用旧 i18n key ${key}`);
      }
    }
  }

  return { files: files.length, violations: violations.sort() };
}

describe("engine profile naming in the desktop host", () => {
  it("Given the desktop sources, Then no old engine-profile name survives", () => {
    const { files, violations } = scan();

    expect(files).toBeGreaterThan(100);
    expect(violations).toEqual([]);
  });
});
