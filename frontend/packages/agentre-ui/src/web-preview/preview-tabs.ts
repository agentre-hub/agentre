import { loopbackURLPort } from "../lib/loopback-url";

import type { LocalPageEntry } from "./ports";

export type PreviewTab = {
  /** Port tab `port:<port>`, or ad-hoc tab `url:<origin>`. */
  key: string;
  /** Listening port for port tabs; null for ad-hoc tabs. */
  port: number | null;
  /** Command listening on the port; empty for ad-hoc tabs. */
  command: string;
  /** True while the port is still listening; always true for ad-hoc tabs. */
  listening: boolean;
  history: string[];
  index: number;
  /** Incremented on Reload / Refresh to trigger re-resolve and reload. */
  reloadSeq: number;
};

export type SessionPreview = {
  tabs: PreviewTab[];
  activeKey: string | null;
};

export const EMPTY_SESSION_PREVIEW: SessionPreview = {
  tabs: [],
  activeKey: null,
};

export function selectActivePreviewTab(
  session: SessionPreview | undefined,
): PreviewTab | null {
  if (!session) return null;
  return session.tabs.find((t) => t.key === session.activeKey) ?? null;
}

export function currentPreviewUrl(tab: PreviewTab): string {
  return tab.history[tab.index];
}

function portTab(entry: LocalPageEntry): PreviewTab {
  return {
    key: `port:${entry.port}`,
    port: entry.port,
    command: entry.command,
    listening: true,
    history: [`http://localhost:${entry.port}/`],
    index: 0,
    reloadSeq: 0,
  };
}

function adhocTab(url: string): PreviewTab {
  return {
    key: `url:${new URL(url).origin}`,
    port: null,
    command: "",
    listening: true,
    history: [url],
    index: 0,
    reloadSeq: 0,
  };
}

function pushUrl(tab: PreviewTab, url: string): PreviewTab {
  if (tab.history[tab.index] === url) {
    return { ...tab, reloadSeq: tab.reloadSeq + 1 };
  }
  return {
    ...tab,
    history: [...tab.history.slice(0, tab.index + 1), url],
    index: tab.index + 1,
  };
}

function mapTab(
  session: SessionPreview,
  key: string,
  fn: (tab: PreviewTab) => PreviewTab,
): SessionPreview {
  if (!session.tabs.some((t) => t.key === key)) return session;
  return {
    ...session,
    tabs: session.tabs.map((t) => (t.key === key ? fn(t) : t)),
  };
}

/**
 * Align tabs with currently listening ports: new ports open tabs (adopting an
 * existing ad-hoc tab pointing at that port); disappeared ports mark the active
 * tab as not listening and drop non-active tabs.
 */
export function syncPreviewPorts(
  session: SessionPreview,
  ports: readonly LocalPageEntry[],
): SessionPreview {
  const live = new Map(ports.map((p) => [p.port, p]));
  let changed = false;
  const tabs: PreviewTab[] = [];

  for (const tab of session.tabs) {
    if (tab.port === null) {
      tabs.push(tab);
      continue;
    }
    const entry = live.get(tab.port);
    live.delete(tab.port);
    if (entry) {
      if (tab.listening && tab.command === entry.command) {
        tabs.push(tab);
      } else {
        changed = true;
        tabs.push({ ...tab, listening: true, command: entry.command });
      }
    } else if (tab.key === session.activeKey) {
      if (tab.listening) {
        changed = true;
        tabs.push({ ...tab, listening: false });
      } else {
        tabs.push(tab);
      }
    } else {
      changed = true;
    }
  }

  let activeKey = session.activeKey;
  for (const entry of live.values()) {
    changed = true;
    const adopt = tabs.findIndex(
      (t) =>
        t.port === null && loopbackURLPort(currentPreviewUrl(t)) === entry.port,
    );
    if (adopt < 0) {
      tabs.push(portTab(entry));
      continue;
    }
    const adhoc = tabs[adopt];
    const adopted: PreviewTab = {
      ...adhoc,
      key: portTab(entry).key,
      port: entry.port,
      command: entry.command,
      listening: true,
    };
    tabs[adopt] = adopted;
    if (activeKey === adhoc.key) activeKey = adopted.key;
  }

  if (!changed) return session;
  activeKey =
    activeKey !== null && tabs.some((t) => t.key === activeKey)
      ? activeKey
      : (tabs[0]?.key ?? null);
  return { tabs, activeKey };
}

export function openPreviewUrl(
  session: SessionPreview,
  url: string,
): SessionPreview {
  const port = loopbackURLPort(url);
  const owner =
    port === null ? undefined : session.tabs.find((t) => t.port === port);
  let tabs: PreviewTab[];
  let key: string;
  if (owner) {
    key = owner.key;
    tabs = session.tabs.map((t) => (t === owner ? pushUrl(t, url) : t));
  } else {
    const fresh = adhocTab(url);
    key = fresh.key;
    tabs = session.tabs.some((t) => t.key === key)
      ? session.tabs.map((t) => (t.key === key ? pushUrl(t, url) : t))
      : [...session.tabs, fresh];
  }
  return { tabs, activeKey: key };
}

export function navigatePreview(
  session: SessionPreview,
  key: string,
  url: string,
): SessionPreview {
  return mapTab(session, key, (t) => pushUrl(t, url));
}

export function backPreview(
  session: SessionPreview,
  key: string,
): SessionPreview {
  const tab = session.tabs.find((t) => t.key === key);
  if (!tab || tab.index === 0) return session;
  return mapTab(session, key, (t) => ({ ...t, index: t.index - 1 }));
}

export function reloadPreview(
  session: SessionPreview,
  key: string,
): SessionPreview {
  return mapTab(session, key, (t) => ({ ...t, reloadSeq: t.reloadSeq + 1 }));
}

export function activatePreview(
  session: SessionPreview,
  key: string,
): SessionPreview {
  if (session.activeKey === key) return session;
  if (!session.tabs.some((t) => t.key === key)) return session;
  return { ...session, activeKey: key };
}

export function closePreviewTab(
  session: SessionPreview,
  key: string,
): SessionPreview {
  const tab = session.tabs.find((t) => t.key === key);
  if (!tab || tab.port !== null) return session;
  const tabs = session.tabs.filter((t) => t.key !== key);
  const activeKey =
    session.activeKey === key ? (tabs[0]?.key ?? null) : session.activeKey;
  return { tabs, activeKey };
}
