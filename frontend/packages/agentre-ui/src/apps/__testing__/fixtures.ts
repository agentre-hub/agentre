import { vi } from "vitest";

import type {
  AppAgentOption,
  AppShareView,
  AppStartedSessionView,
  AppView,
  AppsPort,
} from "../types";
import type { PluginDeviceOption } from "../../plugins/types";

export const sampleAppDevices: PluginDeviceOption[] = [
  {
    fingerprint: "dev-mac",
    name: "MacBook Pro",
    kind: "desktop",
    online: true,
    isCurrent: true,
  },
  {
    fingerprint: "dev-linux",
    name: "Linux Box",
    kind: "daemon",
    online: true,
  },
  {
    fingerprint: "dev-off",
    name: "Office iMac",
    kind: "desktop",
    online: false,
  },
];

export const sampleAppAgents: AppAgentOption[] = [
  {
    syncId: "agent-dev",
    name: "Developer",
    avatarColor: "agent-1",
  },
  {
    syncId: "agent-ops",
    name: "SRE Assistant",
    avatarColor: "agent-4",
  },
  {
    syncId: "agent-writer",
    name: "Tech Writer",
    avatarColor: "agent-9",
  },
];

export const sampleAppSessions: AppStartedSessionView[] = [
  {
    conversationId: "conv-app-1",
    title: "Investigate API latency spike",
    agentName: "SRE Assistant",
    agentSyncId: "agent-ops",
    state: "done",
    updatedAt: 1_760_000_000_000,
  },
  {
    conversationId: "conv-app-2",
    title: "Check staging health endpoint",
    agentName: "Developer",
    agentSyncId: "agent-dev",
    state: "running",
    updatedAt: 1_760_000_500_000,
  },
];

export const sampleRunningProgramApp: AppView = {
  id: "app-status",
  name: "Status Board",
  description: "Monitors internal services and alerts on downtime.",
  version: "1.2.0",
  kind: "program",
  state: "running",
  deviceFingerprint: "dev-mac",
  deviceName: "MacBook Pro",
  deviceOnline: true,
  source: {
    type: "market",
    managed: true,
    sourceName: "Official Market",
  },
  autostart: true,
  entry: "/",
  configFields: [
    {
      key: "CHECK_INTERVAL",
      title: "Check Interval (seconds)",
      type: "number",
      default: "30",
    },
    {
      key: "WEBHOOK_SECRET",
      title: "Webhook Secret",
      type: "string",
      secret: true,
      required: true,
    },
  ],
  config: {
    CHECK_INTERVAL: "30",
  },
  secretsSet: ["WEBHOOK_SECRET"],
  permissions: ["network", "subprocess"],
  usesAgents: true,
  visitorAware: false,
  agentAccess: {
    enabled: true,
    agentSyncIds: ["agent-ops"],
    pending: false,
  },
  share: {
    enabled: true,
    url: "https://apps.example.com/s/status-abc",
    hasPassword: false,
    expiry: "7d",
    openCount: 14,
  },
  sessions: sampleAppSessions,
};

export const sampleDirectoryApp: AppView = {
  id: "app-notes",
  name: "Local Notes",
  description: "Quick scratchpad running from a local project folder.",
  version: "0.3.0",
  kind: "program",
  state: "stopped",
  deviceFingerprint: "dev-mac",
  deviceName: "MacBook Pro",
  deviceOnline: true,
  source: {
    type: "directory",
    managed: false,
    directory: "/Users/me/tools/local-notes",
  },
  autostart: false,
  usesAgents: true,
  visitorAware: false,
  agentAccess: {
    enabled: false,
    agentSyncIds: [],
    pending: true,
  },
  share: {
    enabled: false,
    hasPassword: false,
    expiry: "7d",
    openCount: 0,
  },
};

export const sampleFailedApp: AppView = {
  id: "app-crash",
  name: "Broken Cron",
  description: "Scheduled helper that crashed repeatedly.",
  version: "1.0.0",
  kind: "program",
  state: "failed",
  reasonCode: "crash_loop",
  reason: "process exited 4 times within 10 minutes: EADDRINUSE",
  crashLoopStopped: true,
  deviceFingerprint: "dev-linux",
  deviceName: "Linux Box",
  deviceOnline: true,
  source: {
    type: "market",
    managed: true,
    sourceName: "Official Market",
  },
  autostart: true,
  missingConfig: ["API_KEY"],
  configFields: [
    {
      key: "API_KEY",
      title: "Monitor API Key",
      type: "string",
      secret: true,
      required: true,
    },
  ],
  secretsSet: [],
};

export const sampleOfflineApp: AppView = {
  id: "app-offline",
  name: "Office Printer Queue",
  description: "Displays local printer queue in the office.",
  kind: "program",
  state: "running",
  deviceFingerprint: "dev-off",
  deviceName: "Office iMac",
  deviceOnline: false,
  source: {
    type: "directory",
    managed: false,
    directory: "/Users/office/printer-ui",
  },
  autostart: true,
};

export const sampleWebApp: AppView = {
  id: "app-calc",
  name: "Cache Cost Calculator",
  description:
    "Interactive single-file HTML calculator synced with your account.",
  kind: "web",
  state: "running",
  source: {
    type: "agent",
    originConversationId: "conv-origin-1",
  },
  html: "<!doctype html><html><body><h1>Calculator</h1></body></html>",
  share: {
    enabled: true,
    url: "https://apps.example.com/s/calc-xyz",
    hasPassword: true,
    expiry: "30d",
    openCount: 5,
    contentOutdated: true,
  },
};

export const sampleStartingApp: AppView = {
  id: "app-booting",
  name: "Booting Dashboard",
  description: "Starting up right now.",
  kind: "program",
  state: "starting",
  deviceFingerprint: "dev-mac",
  deviceName: "MacBook Pro",
  deviceOnline: true,
  source: {
    type: "market",
    managed: true,
  },
};

export function createMockAppsPort(
  overrides: Partial<AppsPort> = {},
): AppsPort {
  const store = new Map<string, AppView>([
    [sampleRunningProgramApp.id, sampleRunningProgramApp],
    [sampleDirectoryApp.id, sampleDirectoryApp],
    [sampleFailedApp.id, sampleFailedApp],
    [sampleOfflineApp.id, sampleOfflineApp],
    [sampleWebApp.id, sampleWebApp],
  ]);

  return {
    listApps: vi.fn(async () => Array.from(store.values())),
    getApp: vi.fn(async (id: string) => store.get(id) ?? null),
    listDevices: vi.fn(async () => sampleAppDevices),
    listAgents: vi.fn(async () => sampleAppAgents),

    controlApp: vi.fn(async (id, action) => {
      const cur = store.get(id)!;
      const next: AppView = {
        ...cur,
        state: action === "stop" ? "stopped" : "running",
        crashLoopStopped: action === "stop" ? cur.crashLoopStopped : false,
        reason: action === "stop" ? cur.reason : undefined,
        reasonCode: action === "stop" ? cur.reasonCode : undefined,
      };
      store.set(id, next);
      return next;
    }),
    deleteApp: vi.fn(async (id) => {
      store.delete(id);
    }),
    updateApp: vi.fn(async (id, patch) => {
      const cur = store.get(id)!;
      const next: AppView = {
        ...cur,
        autostart: patch.autostart ?? cur.autostart,
        config: patch.config ? { ...patch.config } : cur.config,
        agentAccess: patch.agentAccess
          ? {
              ...cur.agentAccess,
              enabled: patch.agentAccess.enabled,
              agentSyncIds: patch.agentAccess.agentSyncIds,
              pending: false,
            }
          : cur.agentAccess,
      };
      store.set(id, next);
      return next;
    }),
    setAppSecrets: vi.fn(async () => {}),
    getAppLog: vi.fn(async () => "2026-12-14 10:00:00 Listening on :41234\n"),
    answerAgentAccess: vi.fn(async (id, input) => {
      const cur = store.get(id)!;
      const next: AppView = {
        ...cur,
        agentAccess: {
          ...cur.agentAccess,
          enabled: input.allow,
          agentSyncIds: input.allow ? input.agentSyncIds : [],
          pending: false,
        },
      };
      store.set(id, next);
      return next;
    }),
    listAppSessions: vi.fn(async (id) => store.get(id)?.sessions ?? []),

    getAppShare: vi.fn(async (id: string): Promise<AppShareView> => {
      const cur = store.get(id);
      return (
        cur?.share ?? {
          enabled: false,
          hasPassword: false,
          expiry: "7d",
          openCount: 0,
        }
      );
    }),
    updateAppShare: vi.fn(async (id, input) => {
      const cur = store.get(id)!;
      const prev = cur.share ?? {
        enabled: false,
        hasPassword: false,
        expiry: "7d" as const,
        openCount: 0,
      };
      const nextShare: AppShareView = {
        ...prev,
        enabled: input.enabled,
        url: prev.url ?? `https://apps.example.com/s/${id}`,
        hasPassword:
          input.password === undefined
            ? prev.hasPassword
            : input.password.length > 0,
        expiry: input.expiry ?? prev.expiry,
      };
      store.set(id, { ...cur, share: nextShare });
      return nextShare;
    }),
    rotateAppShare: vi.fn(async (id) => {
      const cur = store.get(id)!;
      const prev = cur.share!;
      const nextShare: AppShareView = {
        ...prev,
        url: `https://apps.example.com/s/${id}-rotated`,
      };
      store.set(id, { ...cur, share: nextShare });
      return nextShare;
    }),
    refreshWebAppShare: vi.fn(async (id) => {
      const cur = store.get(id)!;
      const nextShare: AppShareView = {
        ...cur.share!,
        contentOutdated: false,
      };
      store.set(id, { ...cur, share: nextShare });
      return nextShare;
    }),

    registerDirectoryApp: vi.fn(async (input) => {
      const created: AppView = {
        id: "app-registered",
        name: "Registered Tool",
        description: "Registered from local directory",
        kind: "program",
        state: "running",
        deviceFingerprint: input.deviceFingerprint ?? "dev-mac",
        deviceName: "MacBook Pro",
        deviceOnline: true,
        source: {
          type: "directory",
          managed: false,
          directory: input.path,
        },
        autostart: false,
      };
      store.set(created.id, created);
      return created;
    }),
    pickDirectory: vi.fn(async () => "/Users/me/picked-app"),
    openMarket: vi.fn(),
    createWithAgent: vi.fn(),
    editWithAgent: vi.fn(),
    openSession: vi.fn(),
    fillComposerFromApp: vi.fn(),
    openExternalUrl: vi.fn(),
    ...overrides,
  };
}
