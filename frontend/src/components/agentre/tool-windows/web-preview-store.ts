import { create } from "zustand";

import {
  activatePreview,
  backPreview,
  closePreviewTab,
  currentPreviewUrl,
  EMPTY_SESSION_PREVIEW,
  navigatePreview,
  openPreviewUrl,
  reloadPreview,
  selectActivePreviewTab,
  syncPreviewPorts,
  type LocalPageEntry,
  type PreviewTab,
  type SessionPreview,
} from "@agentre-hub/agentre-ui";

import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

export type { PreviewTab, SessionPreview };
export type PortEntry = LocalPageEntry;

export const selectActiveTab = selectActivePreviewTab;
export const currentUrl = currentPreviewUrl;

type State = { bySession: Record<number, SessionPreview> };

type Actions = {
  syncPorts: (sessionId: number, ports: readonly PortEntry[]) => void;
  openUrl: (sessionId: number, url: string) => void;
  navigate: (sessionId: number, key: string, url: string) => void;
  back: (sessionId: number, key: string) => void;
  reload: (sessionId: number, key: string) => void;
  activate: (sessionId: number, key: string) => void;
  closeTab: (sessionId: number, key: string) => void;
  forget: (sessionId: number) => void;
};

function updateSession(
  state: State,
  sessionId: number,
  fn: (session: SessionPreview) => SessionPreview,
): State | Partial<State> {
  const prev = state.bySession[sessionId] ?? EMPTY_SESSION_PREVIEW;
  const next = fn(prev);
  if (next === prev) return state;
  return {
    bySession: { ...state.bySession, [sessionId]: next },
  };
}

export const useWebPreviewStore = create<State & Actions>((set) => ({
  bySession: {},

  syncPorts: (sessionId, ports) =>
    set((s) =>
      updateSession(s, sessionId, (cur) => syncPreviewPorts(cur, ports)),
    ),

  openUrl: (sessionId, url) =>
    set((s) => updateSession(s, sessionId, (cur) => openPreviewUrl(cur, url))),

  navigate: (sessionId, key, url) =>
    set((s) =>
      updateSession(s, sessionId, (cur) => navigatePreview(cur, key, url)),
    ),

  back: (sessionId, key) =>
    set((s) => updateSession(s, sessionId, (cur) => backPreview(cur, key))),

  reload: (sessionId, key) =>
    set((s) => updateSession(s, sessionId, (cur) => reloadPreview(cur, key))),

  activate: (sessionId, key) =>
    set((s) => updateSession(s, sessionId, (cur) => activatePreview(cur, key))),

  closeTab: (sessionId, key) =>
    set((s) => updateSession(s, sessionId, (cur) => closePreviewTab(cur, key))),

  forget: (sessionId) =>
    set((s) => {
      if (!(sessionId in s.bySession)) return s;
      const bySession = { ...s.bySession };
      delete bySession[sessionId];
      return { bySession };
    }),
}));

/**
 * 「应用内预览」入口（转录悬浮卡、后台弹层的端口）：把地址递给网页预览窗并显示它。
 * 窗口还没渲染也没关系——地址已在 store 里，窗口出现时直接读。
 */
export function openWebPreview(sessionId: number, url: string) {
  useWebPreviewStore.getState().openUrl(sessionId, url);
  useToolWindowLayout.getState().show("webPreview");
}
