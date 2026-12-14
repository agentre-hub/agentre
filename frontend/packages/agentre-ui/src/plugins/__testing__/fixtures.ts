import { vi } from "vitest";

import type {
  MarketCatalogItemView,
  MarketSourceView,
  PluginAgentOption,
  PluginDeviceOption,
  PluginView,
  PluginsPort,
} from "../types";

export const sampleDevices: PluginDeviceOption[] = [
  {
    fingerprint: "dev-mac",
    name: "MacBook Pro",
    kind: "desktop",
    online: true,
    isCurrent: true,
  },
  {
    fingerprint: "dev-build",
    name: "build-server",
    kind: "daemon",
    online: true,
  },
  {
    fingerprint: "dev-gpu",
    name: "gpu-box",
    kind: "daemon",
    online: false,
  },
];

export const sampleAgents: PluginAgentOption[] = [
  {
    syncId: "agent-1",
    name: "Backend Engineer",
    avatarColor: "agent-1",
    backendSupported: true,
    backendName: "Claude Code",
  },
  {
    syncId: "agent-2",
    name: "Code Reviewer",
    avatarColor: "agent-2",
    backendSupported: true,
    backendName: "Codex",
  },
  {
    syncId: "agent-3",
    name: "Legacy Bot",
    avatarColor: "agent-3",
    backendSupported: false,
    backendName: "OpenClaw",
  },
];

export const sampleGithubPlugin: PluginView = {
  syncId: "plg-github",
  key: "github",
  name: "GitHub",
  version: "2.0.0",
  description: "Repos, issues and PRs",
  enabled: true,
  source: {
    type: "git",
    url: "https://github.com/agentre-hub/extensions",
    commit: "4f1c9a2",
    path: "plugins/github",
    official: true,
  },
  manifest: {
    displayName: "GitHub",
    publisher: "Agentre",
    permissions: ["network", "subprocess"],
    domains: ["api.github.com"],
    config: [
      {
        key: "GITHUB_TOKEN",
        title: "Personal Access Token",
        description: "Needs repo scope",
        type: "string",
        secret: true,
        required: true,
      },
      {
        key: "DEFAULT_ORG",
        title: "Default Organization",
        type: "string",
        secret: false,
        required: false,
        default: "agentre-hub",
      },
    ],
    servers: [
      { name: "github", type: "stdio", command: "node", args: ["server.mjs"] },
    ],
  },
  config: { DEFAULT_ORG: "agentre-hub" },
  placement: { mode: "session" },
  toolModes: { list_issues: "allow", create_pr: "ask" },
  agentSyncIds: ["agent-1"],
  devices: [
    {
      fingerprint: "dev-mac",
      name: "MacBook Pro",
      online: true,
      state: "ready",
      secretsSet: ["GITHUB_TOKEN"],
      tools: [
        {
          name: "list_issues",
          description: "List repository issues",
          readOnly: true,
        },
        {
          name: "create_pr",
          description: "Create a pull request",
          readOnly: false,
        },
        {
          name: "internal_sync",
          description: "Hidden host tool",
          readOnly: true,
          hidden: true,
        },
      ],
    },
    {
      fingerprint: "dev-build",
      name: "build-server",
      online: true,
      state: "needs_config",
      missingConfig: ["GITHUB_TOKEN"],
      secretsSet: [],
    },
    {
      fingerprint: "dev-gpu",
      name: "gpu-box",
      online: false,
      state: "offline",
      secretsSet: [],
    },
  ],
  updateAvailable: {
    version: "2.1.0",
    commit: "9e8d7c6",
    changes: [
      {
        kind: "tool",
        action: "added",
        label: "delete_branch",
        detail: "Delete a git branch",
      },
      {
        kind: "permission",
        action: "added",
        label: "network: uploads.github.com",
      },
    ],
  },
};

export const sampleTelegramPlugin: PluginView = {
  syncId: "plg-telegram",
  key: "telegram",
  name: "Telegram",
  version: "1.0.0",
  description: "Receive notifications, reply and approve from Telegram",
  enabled: true,
  source: {
    type: "index",
    sourceSyncId: "src-official",
    sourceName: "Agentre Official",
    official: true,
  },
  manifest: {
    displayName: "Telegram",
    publisher: "Agentre",
    placement: "device",
    permissions: ["network", "subprocess"],
    events: ["turn.ended", "session.waiting", "session.failed", "app.stopped"],
    eventBody: true,
    callbacks: ["reply", "approve", "create"],
    botHandle: "@agentre_demo_bot",
    config: [
      {
        key: "BOT_TOKEN",
        title: "Bot Token",
        type: "string",
        secret: true,
        required: true,
      },
    ],
    servers: [
      { name: "tg", type: "stdio", command: "node", args: ["bot.mjs"] },
    ],
  },
  config: {},
  placement: { mode: "device", deviceFingerprint: "dev-mac" },
  toolModes: {},
  agentSyncIds: [],
  link: {
    events: { "turn.ended": true, "session.waiting": true },
    includeBody: true,
    can: { reply: true, approve: true, create: false },
    createAgentSyncIds: [],
    people: [
      {
        externalId: "@lin",
        name: "Lin",
        boundAt: 1700000000000,
      },
    ],
  },
  devices: [
    {
      fingerprint: "dev-mac",
      name: "MacBook Pro",
      online: true,
      state: "ready",
      secretsSet: ["BOT_TOKEN"],
    },
  ],
};

export const sampleLinearPlugin: PluginView = {
  syncId: "plg-linear",
  key: "linear",
  name: "Linear",
  version: "1.0.0",
  description: "Tasks and projects",
  enabled: true,
  source: {
    type: "remote",
    url: "https://mcp.linear.app/mcp",
    official: true,
  },
  manifest: {
    displayName: "Linear",
    publisher: "Agentre",
    oauth: true,
    permissions: ["network"],
    servers: [
      { name: "linear", type: "http", url: "https://mcp.linear.app/mcp" },
    ],
  },
  config: {},
  placement: { mode: "session" },
  toolModes: {},
  agentSyncIds: [],
  devices: [
    {
      fingerprint: "dev-mac",
      name: "MacBook Pro",
      online: true,
      state: "needs_login",
    },
    {
      fingerprint: "dev-build",
      name: "build-server",
      online: true,
      state: "missing_runtime",
      missingCommand: "node",
    },
    {
      fingerprint: "dev-gpu",
      name: "gpu-box",
      online: true,
      state: "failed",
      reasonCode: "connect_failed",
      reason: "dial tcp 127.0.0.1:8888: connect: connection refused",
    },
  ],
};

export const sampleSources: MarketSourceView[] = [
  {
    syncId: "src-official",
    name: "Agentre Official",
    url: "https://github.com/agentre-hub/extensions",
    official: true,
    fetchedAt: 1700000000000,
  },
  {
    syncId: "src-team",
    name: "Example Labs",
    url: "https://example.com/catalog.json",
    official: false,
    fetchedAt: 1700000000000,
  },
];

export const sampleCatalogItems: MarketCatalogItemView[] = [
  {
    id: "cat-github",
    kind: "plugin",
    key: "github",
    name: "GitHub",
    version: "2.1.0",
    description: "Repos, issues and PRs",
    publisher: "Agentre",
    categories: ["dev"],
    sourceSyncId: "src-official",
    sourceName: "Agentre Official",
    official: true,
    homepage: "https://github.com/agentre-hub/extensions",
    runsSummary: "node server.mjs",
    runsSubprocess: true,
    needsConfigSummary: "Personal Access Token",
    permissions: ["network", "subprocess"],
    tools: [
      { name: "list_issues", description: "List issues", readOnly: true },
      { name: "create_pr", description: "Create PR", readOnly: false },
    ],
    installedSyncId: "plg-github",
    installedVersion: "2.0.0",
    updateAvailable: sampleGithubPlugin.updateAvailable,
    sourceSpec: { type: "index", sourceSyncId: "src-official", official: true },
  },
  {
    id: "cat-postgres",
    kind: "plugin",
    key: "postgres",
    name: "Postgres Query",
    version: "1.2.0",
    description: "Read-only SQL queries for PostgreSQL",
    publisher: "example-labs",
    categories: ["data"],
    sourceSyncId: "src-team",
    sourceName: "Example Labs",
    official: false,
    runsSummary: "node server.mjs",
    runsSubprocess: true,
    needsConfigSummary: "Connection URL",
    permissions: ["network", "subprocess"],
    domains: ["db.internal"],
    tools: [
      { name: "query", description: "Run read-only SQL", readOnly: true },
    ],
    sourceSpec: { type: "index", sourceSyncId: "src-team", official: false },
  },
  {
    id: "cat-status-app",
    kind: "app",
    key: "status-board",
    name: "Status Board",
    version: "1.0.0",
    description: "Periodically check URLs and show status",
    publisher: "Agentre",
    categories: ["dev"],
    sourceSyncId: "src-official",
    sourceName: "Agentre Official",
    official: true,
    runsSummary: "node server.mjs",
    runsSubprocess: true,
    usesAgents: true,
    appKind: "program",
    permissions: ["network", "subprocess"],
    sourceSpec: { type: "index", sourceSyncId: "src-official", official: true },
  },
];

export function createMockPluginsPort(
  overrides: Partial<PluginsPort> = {},
): PluginsPort {
  const plugins = [
    sampleGithubPlugin,
    sampleTelegramPlugin,
    sampleLinearPlugin,
  ];

  return {
    listPlugins: vi.fn(async () => plugins),
    getPlugin: vi.fn(
      async (syncId) => plugins.find((p) => p.syncId === syncId) ?? null,
    ),
    listDevices: vi.fn(async () => sampleDevices),
    listAgents: vi.fn(async () => sampleAgents),
    inspectPluginSource: vi.fn(async (input) => ({
      key: "demo-git",
      name: "Demo Git Plugin",
      version: "1.0.0",
      commit: "abc1234",
      description: "Fetched from git",
      publisher: "third-party",
      official: false,
      runsSummary: "node index.mjs",
      runsSubprocess: true,
      needsConfig: ["API_KEY"],
      permissions: ["network", "subprocess"],
      domains: ["api.demo.dev"],
      callbacks: ["reply" as const],
      placementRequired: "device" as const,
      source: {
        type: input.type,
        url: input.type === "git" ? input.url : undefined,
        path: input.type === "directory" ? input.path : input.path,
        localOnly: input.type === "directory",
      },
    })),
    addPlugin: vi.fn(async () => sampleGithubPlugin),
    installFromMarket: vi.fn(async ({ item }) =>
      item.kind === "app"
        ? { appId: `app-${item.key}` }
        : { syncId: `plg-${item.key}` },
    ),
    updatePlugin: vi.fn(async () => ({
      ...sampleGithubPlugin,
      version: "2.1.0",
      updateAvailable: undefined,
    })),
    uninstallPlugin: vi.fn(async () => {}),
    patchPlugin: vi.fn(async (syncId, patch) => {
      const base =
        plugins.find((p) => p.syncId === syncId) ?? sampleGithubPlugin;
      return { ...base, ...patch };
    }),
    setSecrets: vi.fn(async () => {}),
    startOAuth: vi.fn(async () => ({
      authorizeUrl: "https://oauth.example/auth",
    })),
    logoutOAuth: vi.fn(async () => {}),
    retryDevice: vi.fn(async () => {}),
    getDeviceLog: vi.fn(async () => "ready on stdio\nlistening"),
    startBind: vi.fn(async () => ({
      code: "482913",
      expiresAt: Date.now() + 300_000,
      botHandle: "@agentre_demo_bot",
    })),
    pollBindStatus: vi.fn(async () => ({ state: "waiting" as const })),
    unbindPerson: vi.fn(async () => {}),
    listSources: vi.fn(async () => sampleSources),
    addSource: vi.fn(async (input) => ({
      syncId: "src-new",
      name: input.name || "Custom Source",
      url: input.url,
      ref: input.ref,
      official: false,
    })),
    removeSource: vi.fn(async () => {}),
    getCatalog: vi.fn(async () => ({
      items: sampleCatalogItems,
      fetchedAt: 1700000000000,
      stale: false,
    })),
    getCatalogItem: vi.fn(
      async (id) => sampleCatalogItems.find((item) => item.id === id) ?? null,
    ),
    pickDirectory: vi.fn(async () => "/Users/dev/my-plugin"),
    openApp: vi.fn(),
    openExternalUrl: vi.fn(),
    ...overrides,
  };
}
