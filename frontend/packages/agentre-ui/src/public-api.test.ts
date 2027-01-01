import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import * as ts from "typescript";
import { describe, expect, it } from "vitest";

import * as pkg from "./index";

/**
 * `src/index.ts` 是这个包唯一的门：package.json 的 exports 只把 `.` 映射到
 * `dist/index.js`，没从 barrel 放出去的东西，消费方（agentre-server 经 git 依赖、
 * 桌面端经 workspace）根本看不见。
 *
 * 类型在运行时没有值，`import * as pkg` 只拿得到运行时导出；用 TypeScript 解析器
 * 收集 barrel 的全部具名导出（含类型），并同时阻止 `export *`。
 */
const here = path.dirname(fileURLToPath(import.meta.url));
const barrel = path.resolve(here, "index.ts");

function exportedNames(): Set<string> {
  const source = fs.readFileSync(barrel, "utf8");
  const parsed = ts.createSourceFile(
    barrel,
    source,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TS,
  );
  const names = new Set<string>();
  const add = (node: ts.Node | undefined) => {
    if (node && ts.isIdentifier(node)) names.add(node.text);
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

const barrelNames = exportedNames();

function expectRuntimeExports(names: readonly string[]) {
  expect(names.filter((name) => !(name in pkg))).toEqual([]);
}

function expectTypeExports(names: readonly string[]) {
  expect(names.filter((name) => !barrelNames.has(name))).toEqual([]);
}

describe("@agentre-hub/agentre-ui public API", () => {
  describe("apps", () => {
    it("exports AppsView, AppDetail, dialogs, and helpers from the package barrel", () => {
      for (const name of [
        "AppsView",
        "AppDetail",
        "AgentAccessDialog",
        "ShareDialog",
        "encodeProgramAppId",
        "decodeProgramAppId",
        "AddDirectoryAppDialog",
        "DeleteAppDialog",
        "AppSecretDialog",
        "effectiveAppStatus",
        "isDirectoryApp",
        "isMarketManagedApp",
        "isCrashLoopStopped",
        "isShareExpired",
        "requiresShareVisitorAck",
        "appOriginFromDevice",
      ] as const) {
        expect(typeof pkg[name]).toBe("function");
      }
      expect(pkg.APP_PANEL_PERMISSIONS).toEqual([
        "clipboard-read",
        "clipboard-write",
        "fullscreen",
      ]);
    });

    it("maps device app source strings to AppOriginView with desktop rules", () => {
      expect(pkg.appOriginFromDevice(undefined)).toEqual({
        type: "directory",
        managed: false,
      });
      expect(pkg.appOriginFromDevice("")).toEqual({
        type: "directory",
        managed: false,
      });
      expect(pkg.appOriginFromDevice("  directory  ")).toEqual({
        type: "directory",
        managed: false,
      });
      expect(pkg.appOriginFromDevice("agent")).toEqual({
        type: "agent",
        managed: false,
      });
      expect(
        pkg.appOriginFromDevice("https://github.com/agentre-hub/extensions"),
      ).toEqual({
        type: "market",
        managed: true,
        url: "https://github.com/agentre-hub/extensions",
      });
      expect(pkg.appOriginFromDevice("http://example.com/repo")).toEqual({
        type: "market",
        managed: true,
        url: "http://example.com/repo",
      });
    });
  });

  // 看板与自动化页外壳为两端共享呈现件
  describe("board & automation", () => {
    it("看板呈现件、阶段常量与查询面都从 barrel 出得去", () => {
      expectRuntimeExports([
        "IssueBoard",
        "BOARD_STAGES",
        "ProjectScopePicker",
        "buildScopeRows",
        "BoardFilterBar",
        "activeConditions",
        "EMPTY_BOARD_QUERY",
        "ALL_PROJECTS_SCOPE",
        "TaskFormShell",
        "initialTaskFormValue",
        "BoardEnginePill",
        "BoardDevicePill",
        "LabelManagerPanel",
      ]);
    });

    it("自动化页外壳组件、编辑器、区块卡、状态常量与格式化辅助都从 barrel 出得去", () => {
      expectRuntimeExports([
        "AutomationPage",
        "AutomationEditor",
        "AutomationSectionCard",
        "AUTOMATION_RUN_STATUSES",
        "AUTOMATION_TRIGGERS",
        "AUTOMATION_TIMEZONES",
        "formatAutomationClock",
        "formatAutomationDuration",
        "formatAutomationTriggerSummary",
      ]);
    });
  });

  describe("composer", () => {
    it("输入框、排队条状态迁移与执行端排队动作都从 barrel 出得去", () => {
      expectRuntimeExports([
        "QueuedMessagesBar",
        "expectedSteerMode",
        "addSending",
        "applyQueueSnapshot",
        "createMessageQueue",
        "messageQueueActions",
        "noteDelivered",
        "noteInterrupted",
        "ownMessageIds",
        "queueView",
        "queuedReplies",
        "settleMissing",
        "settleSending",
        "useUnansweredClaims",
        "ChatComposer",
        "NewSessionDeviceLine",
        "newSessionDeviceFix",
        "resolveTextOnlyModelName",
      ]);
    });
  });

  // 设备页呈现件由桌面端与控制台复用
  describe("device", () => {
    it("设备列表与标签辅助从 barrel 出得去", () => {
      expectRuntimeExports([
        "DeviceListRow",
        "DeviceFactsDetail",
        "DeviceLocalFirstSwitch",
        "moveDeviceOrder",
        "deviceRuntimeSummary",
        "DEVICE_KNOWN_RUNTIMES",
        "deviceLabels",
        "DeviceLabel",
        "deviceLabelSuffix",
        "deviceLabelText",
        "DeviceSortableList",
        "SortableDevice",
      ]);
    });
  });

  describe("engine", () => {
    it("引擎配置的值与类型都从 barrel 出得去", () => {
      // 守卫自证不空过：读错路径或 barrel 被掏空时，下面的断言不能全绿。
      expect(barrelNames.size).toBeGreaterThan(200);
      expectTypeExports([
        "EngineProfilesPanel",
        "BackendLogo",
        "EngineProfileView",
      ]);
      expectRuntimeExports([
        "LlmProvidersPanel",
        "EngineProfilesPanel",
        "BackendLogo",
        "ModelTargetPicker",
        "engineDeviceReasonText",
        "followsMemberEngine",
      ]);
    });

    it("没有任何导出的值或类型叫 Backend 系的名字", () => {
      const stale = [...barrelNames].filter((name) =>
        /AgentBackend|BackendView|BackendInput/.test(name),
      );
      expect(stale).toEqual([]);
    });
  });

  describe("image-viewer", () => {
    it("ImageViewer 从 barrel 出得去", () => {
      expectRuntimeExports(["ImageViewer"]);
    });
  });

  describe("lib", () => {
    it("复制图片的宿主装口与复制入口从 barrel 出得去", () => {
      expectRuntimeExports([
        "copyImageToClipboard",
        "copyImageWithToast",
        "imageToPngBlob",
        "setClipboardImageWriter",
      ]);
    });
  });

  // 引导域由桌面端与控制台共享
  describe("onboarding", () => {
    it("呈现件、两条命令入口与常量都从 barrel 出得去", () => {
      expectRuntimeExports([
        "CommandCard",
        "GuideStepRail",
        "AgentredInstallSection",
        "AgentredInstallDocsLink",
        "AgentredServiceSection",
        "agentredLoginCommand",
        "agentredPairCommand",
        "AGENTRED_RELEASES_URL",
      ]);
    });

    it("宿主声明自身状态要用到的类型都在 barrel 上", () => {
      expectTypeExports([
        "AgentredInstallMethod",
        "AgentredTargetOS",
        "AgentredRunMode",
        "GuideStep",
      ]);
    });
  });

  // 组织索引与详情为两端共享呈现件
  describe("org", () => {
    it("投影、落点判据与呈现件都从 barrel 出得去", () => {
      expectRuntimeExports([
        "buildOrgIndex",
        "buildDepartmentTree",
        "departmentPath",
        "departmentChainReaches",
        "buildOrgReportsToOptions",
        "resolveOrgReportTo",
        "isValidOrgDrop",
        "isValidOrgDepartmentDrop",
        "resolveOrgDrop",
        "OrgAgentRow",
        "OrgGroupHeader",
        "OrgInsertLine",
        "OrgPlacementField",
        "OrgToolList",
        "OrgEngineField",
        "resolveOrgEngineCard",
        "OrgMemberModelStrip",
        "orgRuntimeLabel",
        "OrgExecConstraintField",
        "OrgMemberAvailability",
        "OrgSkillGrants",
        "buildOrgSkillChips",
        "DepartmentMark",
      ]);
    });
  });

  describe("plugins & market", () => {
    it("exports PluginsView, MarketView, dialogs, and helpers from the package barrel", () => {
      for (const name of [
        "PluginsView",
        "MemberPluginsBlock",
        "MarketView",
        "AddPluginDialog",
        "PluginSecretDialog",
        "UpdatePluginDiffDialog",
        "PluginBindDialog",
        "PluginLogDialog",
        "UninstallPluginDialog",
        "MarketSourcesDialog",
        "MarketInstallConfirmDialog",
        "PluginErrorText",
        "formatPluginErrorText",
        "PluginAvatar",
        "resolvePluginError",
        "requiresDevicePlacement",
        "hasPluginLinkTab",
        "hasPluginToolsTab",
        "hasPluginGrantsTab",
        "isUIOnlyPlugin",
        "isRemoteOnlyPlugin",
      ] as const) {
        expect(typeof pkg[name]).toBe("function");
      }
      expect(Array.isArray(pkg.PLUGIN_ERROR_CODES)).toBe(true);
    });
  });

  // 项目设置、新建、删除确认与组头动作各只保留一份实现
  describe("project", () => {
    it("共享的弹窗外壳、项目表单与组头动作都从 barrel 出得去", () => {
      expectRuntimeExports([
        "DialogShell",
        "DialogShellHeader",
        "DialogShellBody",
        "DialogShellFooter",
        "DialogShellSubmit",
        "IdentityFields",
        "ProjectSettingsDialog",
        "ProjectCreateDialog",
        "ProjectDeleteDialog",
        "ProjectHeaderActions",
        "ProjectHeaderContextMenu",
      ]);
    });

    it("宿主写 adapter 要用到的类型都在 barrel 上", () => {
      expectTypeExports([
        "IdentityFieldsProps",
        "ProjectFsPort",
        "ListDirOutcome",
        "MkdirOutcome",
        "PickerMachine",
        "ProjectSettingsPorts",
        "ProjectSettingsView",
        "ProjectMachineView",
        "ProjectMemberView",
        "ProjectCandidateView",
        "ProjectFieldValues",
        "ProjectWriteOutcome",
        "ProjectWriteFailure",
        "ProjectHostingPort",
        "ProjectHostingView",
        "ProjectHostingAction",
        "ProjectHostingOutcome",
        "ProjectCreatePorts",
        "ProjectDeletePorts",
        "ProjectHeaderActionsProps",
        "ProjectHeaderMember",
      ]);
    });
  });

  describe("sandbox", () => {
    it("exports SandboxFrame, buildFrameHtml, CSP helpers, and protocol parsers from the package barrel", () => {
      expect(typeof pkg.SandboxFrame).toBe("object"); // forwardRef
      for (const name of [
        "buildFrameHtml",
        "buildOuterCsp",
        "buildInnerCsp",
        "buildThemeStyle",
        "validateAllowedDomains",
        "parseFrameMessage",
        "parseAllowedLinkUrl",
        "isAllowedMessageSource",
      ] as const) {
        expect(typeof pkg[name]).toBe("function");
      }
      expect(pkg.SANDBOX_ATTRIBUTES).toBe("allow-scripts allow-forms");
      expect(pkg.MCP_APPS_PROTOCOL_VERSION).toBe("2026-01-26");
      expect(pkg.MAX_SANDBOX_MESSAGE_LENGTH).toBe(8000);
    });
  });

  describe("session-cleanup", () => {
    it("SessionCleanupSection 与宿主 adapter 类型都从 barrel 出得去", () => {
      expectRuntimeExports(["SessionCleanupSection"]);
      expectTypeExports([
        "SessionCleanupPorts",
        "CleanupFilter",
        "CleanupPreviewView",
        "CleanupExecuteView",
        "CleanupCopyView",
        "CleanupOption",
        "SessionCleanupSectionProps",
      ]);
    });
  });

  // 详情顶带是两端共用的四态统一外壳
  describe("session-detail", () => {
    it("顶带从 barrel 出得去", () => {
      expectRuntimeExports(["SessionHeaderBand", "SessionHeaderAgentMark"]);
    });
  });

  describe("session-import", () => {
    it("导入入口、对话框与宿主 adapter 类型都从 barrel 出得去", () => {
      expectRuntimeExports(["ImportLocalSessionMenu", "ImportSessionDialog"]);
      expectTypeExports([
        "SessionImportPorts",
        "ImportCandidatesResult",
        "ImportPreviewResult",
        "ImportOutcome",
        "ImportDialogPrefill",
      ]);
    });
  });

  describe("session-index", () => {
    it("会话索引的投影与呈现件都从 barrel 出得去", () => {
      expectRuntimeExports([
        "buildAxisGroups",
        "AxisPicker",
        "ProjectGroupHeader",
        "AgentGroupHeader",
        "MachineGroupHeader",
        "FreeGroupHeader",
        "OwnSessionsHeader",
        "ProjectGlyph",
        "RowLeadingSlot",
        "RowSecondaryLine",
        "UNASSIGNED_PROJECT_KEY",
        "UNNAMED_AGENT_KEY",
        "UNKNOWN_MACHINE_KEY",
        "lifecycleToAgentStatus",
        "SessionLifecycle",
        "SessionGroupList",
        "SessionRowSkeleton",
        "SessionFilterChips",
        "SessionIndexEmpty",
        "SessionGroupOverflow",
        "nestProjectGroups",
        "ProjectSessionGroup",
        "phaseSections",
        "ScopeList",
      ]);
    });
  });

  // 已移除设备视图和名称规则由桌面端与控制台共用
  describe("session-status", () => {
    it("视图从 barrel 出得去", () => {
      expectRuntimeExports(["MachineRemovedBanner"]);
    });

    it("有名称用名称，没有名称（含只有空白）用指纹前 12 位并给出完整指纹", () => {
      const fp = `sha256:${"0123456789ab".padEnd(64, "c")}`;
      expect(pkg.removedMachineLabel("build-box", fp)).toEqual({
        text: "build-box",
      });
      for (const name of ["", "  ", undefined]) {
        expect(pkg.removedMachineLabel(name, fp)).toEqual({
          text: "sha256:0123456789ab",
          title: fp,
        });
      }
    });
  });

  describe("transcript & surfaces", () => {
    it("转录新件与界面插件宿主接入入口都从 barrel 出得去", () => {
      expectRuntimeExports([
        "ToolPermissionDock",
        "UserAskCard",
        "DecisionCardEnvProvider",
        "ShortcutHintsProvider",
        "isPendingToolPermission",
        "PluginIcon",
        "PluginPageCard",
        "PluginNoticeRow",
        "TurnOriginLabel",
        "formatTurnOrigin",
        "messageTurnOrigin",
        "sessionTurnOrigin",
        "summarizeTranscriptBlock",
        "summarizeTranscriptBlocks",
        "SurfaceRegistry",
        "identifySurfaces",
        "useKeepMountedRows",
        "MAX_SURFACE_VALUES_BYTES",
        "SURFACE_ACTIONS",
        "LOCAL_DRAFT_STORAGE_PREFIX",
        "MAX_LOCAL_DRAFTS",
        "createLocalDraftStore",
        "SURFACE_DRAFT_PREFIX",
        "surfaceDraftScopePrefix",
        "formatSurfaceDraftKey",
        "createSurfaceDraftsPort",
        "clearSurfaceDraftsByScope",
        "isSurfaceAction",
        "normalizeSurfacePlugins",
        "createSurfaceRegistrySource",
      ]);
    });
  });

  describe("ui", () => {
    it("触屏上下文与宿主页头插槽从 barrel 出得去", () => {
      expectRuntimeExports([
        "TouchProvider",
        "useTouch",
        "PageHeaderSlotProvider",
        "usePageHeaderSlot",
      ]);
    });
  });
});
