import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import * as ts from "typescript";
import { describe, expect, it } from "vitest";

import * as pkg from "../index";

/**
 * `src/index.ts` 是这个包唯一的门：没从 barrel 放出去的东西，消费方
 * （agentre-server 经 git 依赖、桌面端经 workspace）根本看不见。
 *
 * 类型只能从源码读：`import * as pkg` 只拿得到运行时值。所以这里用 TypeScript
 * 自己的解析器把 barrel 的每个导出名（值和类型）都收出来。
 */
const here = path.dirname(fileURLToPath(import.meta.url));
const barrel = path.resolve(here, "..", "index.ts");

function exportedNames(): string[] {
  const source = fs.readFileSync(barrel, "utf8");
  const parsed = ts.createSourceFile(
    barrel,
    source,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TS,
  );
  const names: string[] = [];
  const add = (node: ts.Node | undefined) => {
    if (node && ts.isIdentifier(node)) names.push(node.text);
  };
  parsed.forEachChild((node) => {
    if (ts.isExportDeclaration(node)) {
      if (!node.exportClause || !ts.isNamedExports(node.exportClause)) {
        throw new Error(
          "index.ts 只能用具名导出；`export *` 会让这份守卫看不到名字",
        );
      }
      for (const element of node.exportClause.elements) add(element.name);
      return;
    }
    const modifiers = ts.canHaveModifiers(node) ? ts.getModifiers(node) : [];
    if (!modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)) {
      return;
    }
    if (
      ts.isFunctionDeclaration(node) ||
      ts.isClassDeclaration(node) ||
      ts.isInterfaceDeclaration(node) ||
      ts.isTypeAliasDeclaration(node) ||
      ts.isEnumDeclaration(node) ||
      ts.isModuleDeclaration(node)
    ) {
      add(node.name);
      return;
    }
    if (ts.isVariableStatement(node)) {
      for (const declaration of node.declarationList.declarations) {
        add(declaration.name);
      }
    }
  });
  return names;
}

describe("引擎配置的对外契约", () => {
  it("从 barrel 出得去", () => {
    const names = exportedNames();

    // 守卫自证不空过：读错路径或 barrel 被掏空时，下面的断言不能全绿。
    expect(names.length).toBeGreaterThan(200);
    expect(names).toContain("EngineProfilesPanel");
    expect(names).toContain("BackendLogo");
    expect(names).toContain("EngineProfileView");
  });

  it("运行时值也出得去", () => {
    const missing = [
      "LlmProvidersPanel",
      "EngineProfilesPanel",
      "BackendLogo",
      "ModelTargetPicker",
      "engineDeviceReasonText",
      "followsMemberEngine",
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });

  it("没有任何导出的值或类型叫 Backend 系的名字", () => {
    const stale = exportedNames().filter((name) =>
      /AgentBackend|BackendView|BackendInput/.test(name),
    );

    expect(stale).toEqual([]);
  });
});
