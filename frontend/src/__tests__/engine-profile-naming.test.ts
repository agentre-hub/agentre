// 桌面端宿主与共享包 agentre-ui 只用引擎配置的新名字（spec 2026-11-30「内部整理」、
// 决策 13）：Wails 绑定、生成的 models 命名空间、设置页 id、组件/端口/i18n key 都不留
// 旧名。运行时适配层仍叫 backend，所以 BackendType、resolveBackendCLIPath、
// providerCompatibleForBackend 这类「指运行时」的名字不在此列。

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const guardFile = path.resolve(here, "engine-profile-naming.test.ts");
// 这份用例自己写着旧名字（它证明那些名字已经不在），不能被自己判红。
const staleNameGuards = new Set([
  guardFile,
  path.resolve(
    process.cwd(),
    "packages/agentre-ui/src/engine/public-api.test.ts",
  ),
]);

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

// 旧端口方法、桥函数与桥里的请求类型。它们只描述引擎配置，不描述运行时。
const legacyPortNames = [
  "listBackends",
  "createBackend",
  "updateBackend",
  "deleteBackend",
  "testBackend",
  "cancelBackendTest",
  "createOpenClawBackend",
  "updateOpenClawBackend",
  "testOpenClawBackend",
  "loginHermesBackend",
  "logoutHermesBackend",
  "backendCredentialStatus",
  "ListAgentBackends",
  "CreateAgentBackend",
  "UpdateAgentBackend",
  "DeleteAgentBackend",
  "TestAgentBackend",
  "CancelTestAgentBackend",
  "CreateOpenClawAgentBackend",
  "UpdateOpenClawAgentBackend",
  "TestOpenClawAgentBackend",
  "BackendItem",
  "TestBackendResponse",
  "TestBackendRequest",
  "CancelTestBackendRequest",
  "CreateBackendRequest",
  "UpdateBackendRequest",
  "DeleteBackendRequest",
  "SharedAgentBackendsPanel",
];

// 引擎配置的列表行、编辑器与草稿。按运行时类型判断的 BackendTypePicker、
// isCliBackend 等不在此列。
const legacyEditorNames = [
  "BackendDraft",
  "BackendDraftFields",
  "buildBackendDraft",
  "saveBackendDraft",
  "SaveBackendDraftBridge",
  "changedBackendFields",
  "BackendEditor",
  "BackendEditorGroup",
  "BackendEditorTarget",
  "BackendEditorFooter",
  "BackendEditorPage",
  "BackendRow",
  "BackendRowBinding",
  "useBackendCredentialStatus",
  "backendTestErrorMessage",
];

// 视图/输入类型。BackendType 说的是运行时，保留。
const legacyTypes = [
  "BackendView",
  "BackendInput",
  "BackendTopLevelField",
  "BackendConfigField",
  "BackendChangedField",
  "BackendCredentialStatusInput",
  "BackendCredentialStatusView",
];

const legacyI18nKeys = [
  "settings.agentBackend",
  "settings.nav.agentBackend",
  "agentBackendGap",
  "refBackends",
  "goToBackend",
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

function stalePathSegment(rel: string): string | null {
  for (const segment of rel.split(path.sep)) {
    if (
      segment.startsWith("agent-backends") ||
      segment === "backend-editor" ||
      segment === "backend-credential-editor"
    ) {
      return segment;
    }
  }
  return null;
}

function scan(): {
  hostFiles: number;
  sharedFiles: number;
  violations: string[];
} {
  const root = process.cwd();
  const hostRoot = path.resolve(root, "src");
  const sharedRoot = path.resolve(root, "packages/agentre-ui/src");
  const files = [...walk(hostRoot), ...walk(sharedRoot)].filter(
    (file) => !staleNameGuards.has(file),
  );
  const violations: string[] = [];
  let hostFiles = 0;
  let sharedFiles = 0;

  for (const file of files) {
    const rel = path.relative(root, file);
    if (file.startsWith(hostRoot + path.sep)) hostFiles++;
    if (file.startsWith(sharedRoot + path.sep)) sharedFiles++;
    const source = fs.readFileSync(file, "utf8");
    const segment = stalePathSegment(rel);
    if (segment) {
      violations.push(`${rel}: 文件/目录仍叫 ${segment}`);
    }
    for (const name of legacyBindings) {
      if (new RegExp(`\\b${name}\\b`).test(source)) {
        violations.push(`${rel}: 仍用旧绑定名 ${name}`);
      }
    }
    for (const name of legacyPortNames) {
      if (new RegExp(`\\b${name}\\b`).test(source)) {
        violations.push(`${rel}: 仍用旧端口/桥名字 ${name}`);
      }
    }
    for (const name of legacyTypes) {
      if (new RegExp(`\\b${name}\\b`).test(source)) {
        violations.push(`${rel}: 仍用旧视图类型 ${name}`);
      }
    }
    for (const name of legacyEditorNames) {
      if (new RegExp(`\\b${name}\\b`).test(source)) {
        violations.push(`${rel}: 仍用旧编辑器/列表名字 ${name}`);
      }
    }
    if (/\bbackendId\b/.test(source)) {
      violations.push(`${rel}: 引擎配置 id 仍叫 backendId`);
    }
    if (/\bbackends\??:\s*(?:number|\d)/.test(source)) {
      violations.push(`${rel}: 引用计数里的引擎配置数仍叫 backends`);
    }
    // 名字里任何位置带 AgentBackend / agentBackend（如 onOpenAgentBackends）都是引擎配置的
    // 旧名；avatar id 用的是 agent_backend（下划线），不在这条规则里。
    const legacyName = /\w*[Aa]gentBackend\w*/.exec(source)?.[0];
    if (legacyName) {
      violations.push(`${rel}: 仍用旧名字 ${legacyName}`);
    }
    if (/["'`]agent-backend["'`]/.test(source)) {
      violations.push(`${rel}: 设置页 id 仍叫 agent-backend`);
    }
    for (const key of legacyI18nKeys) {
      if (source.includes(key)) {
        violations.push(`${rel}: 仍用旧 i18n key ${key}`);
      }
    }
    if (source.includes("{{backends}}")) {
      violations.push(`${rel}: i18n 参数仍叫 {{backends}}`);
    }
  }

  return { hostFiles, sharedFiles, violations: violations.sort() };
}

const requiredFiles = [
  "src/components/agentre/engine-profiles.tsx",
  "src/components/agentre/__tests__/engine-profiles.test.tsx",
  "packages/agentre-ui/src/engine/engine-profiles.tsx",
  "packages/agentre-ui/src/engine/engine-profiles-shared.ts",
  "packages/agentre-ui/src/engine/engine-profile-editor/draft.ts",
  "packages/agentre-ui/src/engine/engine-profile-credential-editor.test.tsx",
  "packages/agentre-ui/src/i18n/locales/en/llm.json",
  "packages/agentre-ui/src/i18n/locales/zh-CN/llm.json",
];

const staleFiles = [
  "src/components/agentre/agent-backends.tsx",
  "src/components/agentre/__tests__/agent-backends.test.tsx",
  "packages/agentre-ui/src/engine/agent-backends.tsx",
  "packages/agentre-ui/src/engine/agent-backends-list.tsx",
  "packages/agentre-ui/src/engine/agent-backends-shared.ts",
  "packages/agentre-ui/src/engine/backend-editor/draft.ts",
  "packages/agentre-ui/src/engine/backend-credential-editor.test.tsx",
];

describe("engine profile naming in the desktop host and the shared package", () => {
  it("Given both source trees, Then no old engine-profile name survives", () => {
    const { hostFiles, sharedFiles, violations } = scan();

    // 扫描范围自证不空过：目录改名或路径写错时必须红，而不是「一个文件都没查」。
    expect(hostFiles).toBeGreaterThan(500);
    expect(sharedFiles).toBeGreaterThan(500);
    expect(violations).toEqual([]);
  });

  it("Given the renamed sources, Then each guard reads a real file", () => {
    const missing = requiredFiles.filter(
      (rel) => !fs.existsSync(path.resolve(process.cwd(), rel)),
    );
    expect(missing).toEqual([]);

    const stillThere = staleFiles.filter((rel) =>
      fs.existsSync(path.resolve(process.cwd(), rel)),
    );
    expect(stillThere).toEqual([]);
  });
});
