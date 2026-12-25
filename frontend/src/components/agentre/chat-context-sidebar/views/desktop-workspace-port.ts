import * as React from "react";
import {
  createWorkspaceError,
  type WorkspacePort,
  type WorkspaceRowFileActions,
} from "@agentre-hub/agentre-ui";

import {
  WorkspaceFsGitChanges,
  WorkspaceFsGitState,
  WorkspaceFsListDir,
  WorkspaceFsSearchFiles,
} from "@/../wailsjs/go/app/App";
import { classifyAppError } from "@/lib/app-error";
import {
  useFilePreviewTabsStore,
  type FilePreviewTab,
} from "@/stores/file-preview-tabs-store";
import { useFileSettingsStore } from "@/stores/file-settings-store";

import { openTarget, useOpenFile, useRevealFile } from "./use-open-file";

function toWorkspaceError(err: unknown): Error {
  const classified = classifyAppError(err);
  if (classified.kind === "offline") {
    return createWorkspaceError("offline");
  }
  // WorkspaceFs* Wails bindings return cago i18n-localized errors directly (without
  // the agentre-code prefix); coded errors carry their stripped message in classified.message.
  const userMessage = classified.message || classified.detail || undefined;
  return createWorkspaceError("error", userMessage);
}

export function createDesktopWorkspacePort(sessionId: number): WorkspacePort {
  return {
    async listDir({ root, relPath, showIgnored }) {
      try {
        const res = await WorkspaceFsListDir(
          sessionId,
          root,
          relPath,
          showIgnored,
        );
        return {
          path: res.path,
          entries: res.entries ?? [],
          truncated: res.truncated,
        };
      } catch (err) {
        throw toWorkspaceError(err);
      }
    },
    async searchFiles({ root, query, showIgnored }) {
      try {
        const res = await WorkspaceFsSearchFiles(
          sessionId,
          root,
          query,
          showIgnored,
        );
        return {
          hits: res.hits ?? [],
          truncated: res.truncated,
        };
      } catch (err) {
        throw toWorkspaceError(err);
      }
    },
    async gitChanges({ root }) {
      try {
        const view = await WorkspaceFsGitChanges(
          sessionId,
          root,
          "uncommitted",
          "",
        );
        return {
          notARepo: view.notARepo,
          baseRef: view.baseRef,
          truncated: view.truncated,
          changes: view.changes ?? [],
        };
      } catch (err) {
        throw toWorkspaceError(err);
      }
    },
    async gitState({ root }) {
      try {
        return await WorkspaceFsGitState(sessionId, root);
      } catch (err) {
        throw toWorkspaceError(err);
      }
    },
  };
}

export function useDesktopWorkspacePort(sessionId: number): WorkspacePort {
  return React.useMemo(
    () => createDesktopWorkspacePort(sessionId),
    [sessionId],
  );
}

/**
 * 桌面端文件行交互适配器：把共享 SidebarRow 的可选回调接到桌面端的预览标签 store、
 * 文件设置与本机 OpenPath / RevealPath。远端会话或无 cwd 时不提供本机能力。
 */
export function useDesktopFileActions(
  sessionId: number,
  cwd: string,
  remote: boolean,
): WorkspaceRowFileActions {
  const openPreview = useFilePreviewTabsStore((s) => s.openPreview);
  const openPreviewInNewTab = useFilePreviewTabsStore(
    (s) => s.openPreviewInNewTab,
  );
  const restoreClobberedPreviewTab = useFilePreviewTabsStore(
    (s) => s.restoreClobberedPreviewTab,
  );
  const activePreviewPath = useFilePreviewTabsStore(
    (s) => s.previewTabsBySession[sessionId]?.activePath,
  );
  const activePreviewRoot = useFilePreviewTabsStore(
    (s) => s.previewTabsBySession[sessionId]?.activeRoot,
  );
  const openAction = useFileSettingsStore((s) => s.settings.openAction);
  const openFile = useOpenFile(cwd);
  const revealFile = useRevealFile(cwd);
  const clobberedTempRef = React.useRef<FilePreviewTab | null>(null);

  const canLocal = !remote && cwd !== "";

  return React.useMemo<WorkspaceRowFileActions>(() => {
    const activePreview =
      activePreviewPath != null && activePreviewRoot != null
        ? { path: activePreviewPath, root: activePreviewRoot }
        : null;

    return {
      openAction,
      activePreview,
      onPreview: (path, { sourceMode, root, clickCount }) => {
        const clobbered = openPreview(sessionId, { root, path }, sourceMode);
        if (clickCount < 2) clobberedTempRef.current = clobbered;
      },
      onPreviewInNewTab: (path, { sourceMode, root, fromDoubleClick }) => {
        openPreviewInNewTab(sessionId, { root, path }, sourceMode);
        if (fromDoubleClick) {
          const clobbered = clobberedTempRef.current;
          clobberedTempRef.current = null;
          if (clobbered) {
            restoreClobberedPreviewTab(sessionId, clobbered);
          }
        }
      },
      ...(canLocal
        ? {
            resolveAbsPath: (path: string) => openTarget(path, cwd),
            onOpenExternal: (path: string) => {
              clobberedTempRef.current = null;
              openFile(path);
            },
            onReveal: (path: string) => revealFile(path),
          }
        : {}),
    };
  }, [
    activePreviewPath,
    activePreviewRoot,
    canLocal,
    cwd,
    openAction,
    openFile,
    openPreview,
    openPreviewInNewTab,
    restoreClobberedPreviewTab,
    revealFile,
    sessionId,
  ]);
}
