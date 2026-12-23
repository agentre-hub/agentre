import { describe, expect, it } from "vitest";

import * as pkg from "../index";

/**
 * `src/index.ts` 是这个包唯一的门：没从 barrel 放出去的东西，消费方
 * （agentre-server 经 git 依赖、桌面端经 workspace）根本看不见。
 */
describe("转录的对外契约（手机形态新件）", () => {
  it("从 barrel 出得去", () => {
    const missing = [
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
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });

  it("界面插件接入宿主要用到的部分出得去", () => {
    const missing = [
      "SurfaceRegistry",
      "identifySurfaces",
      "useKeepMountedRows",
      "MAX_SURFACE_VALUES_BYTES",
      "MAX_SURFACE_TEXT_BYTES",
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
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });
});
