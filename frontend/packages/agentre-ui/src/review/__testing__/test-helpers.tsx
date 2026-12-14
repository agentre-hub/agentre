import { render, type RenderOptions } from "@testing-library/react";
import { createInstance } from "i18next";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import type {
  ProjectBranchesResult,
  ReviewAgent,
  ReviewDetail,
  ReviewHost,
  ReviewNav,
  ReviewPorts,
  ReviewProject,
  ReviewSummary,
  ReviewTaskOption,
  ReviewThread,
} from "../types";

export function createTestI18n(lng: "zh-CN" | "en" = "zh-CN") {
  const instance = createInstance();
  void instance.use(initReactI18next).init({
    lng,
    fallbackLng: "en",
    defaultNS: AGENTRE_UI_NAMESPACE,
    interpolation: { escapeValue: false },
    resources: {
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
    },
    react: { useSuspense: false },
  });
  return instance;
}

export function renderWithI18n(
  ui: React.ReactElement,
  options?: { lng?: "zh-CN" | "en" } & Omit<RenderOptions, "wrapper">,
) {
  const lng = options?.lng ?? "zh-CN";
  const instance = createTestI18n(lng);
  return render(ui, {
    ...options,
    wrapper: ({ children }) => (
      <I18nextProvider i18n={instance}>{children}</I18nextProvider>
    ),
  });
}

export const SAMPLE_AGENT: ReviewAgent = {
  kind: "agent",
  id: "agent-sync-1",
  name: "Coder",
  color: "agent-1",
};

export const SAMPLE_REVIEWER_AGENT: ReviewAgent = {
  kind: "agent",
  id: "agent-sync-2",
  name: "Reviewer",
  color: "agent-3",
};

export const SAMPLE_HOST: ReviewHost = {
  kind: "local",
  deviceName: "MacBook",
  online: true,
};

export const SAMPLE_HOST_2: ReviewHost = {
  kind: "server",
  online: true,
};

export const SAMPLE_PROJECT: ReviewProject = {
  id: "proj-sync-1",
  name: "agentre",
  color: "agent-2",
  icon: "rocket",
};

export const SAMPLE_PROJECT_2: ReviewProject = {
  id: "proj-sync-2",
  name: "server",
  color: "agent-4",
  icon: "server",
};

export const SAMPLE_BRANCHES_BY_PROJECT: Record<string, ProjectBranchesResult> =
  {
    "proj-sync-1": {
      ok: true,
      branches: ["main", "feat/review-ui", "fix/sync-bug"],
      defaultBase: "main",
      host: SAMPLE_HOST,
      hosted: false,
    },
    "proj-sync-2": {
      ok: true,
      branches: ["main", "feat/git-host"],
      defaultBase: "main",
      host: SAMPLE_HOST_2,
      hosted: true,
    },
  };

export const SAMPLE_TASKS: ReviewTaskOption[] = [
  {
    id: "task-sync-1",
    number: 12,
    title: "Implement review UI",
    stage: "doing",
    projectId: "proj-sync-1",
  },
  {
    id: "task-sync-2",
    title: "Web-only task without number",
    stage: "todo",
    projectId: "proj-sync-1",
  },
  {
    id: "task-sync-3",
    number: 5,
    title: "Server git hosting",
    stage: "review",
    projectId: "proj-sync-2",
  },
];

export function makeSummary(
  overrides: Partial<ReviewSummary> = {},
): ReviewSummary {
  return {
    id: "rev-sync-1",
    number: 42,
    title: "Add local branch review",
    project: SAMPLE_PROJECT,
    code: { source: "feat/review-ui", base: "main" },
    status: "pending",
    round: 1,
    unresolved: 2,
    reviewers: [{ kind: "me" }],
    origin: {
      kind: "session",
      sessionId: "sess-sync-1",
      title: "Build review module",
      agent: SAMPLE_AGENT,
    },
    host: SAMPLE_HOST,
    updatedAt: Date.now() - 60_000,
    needsMe: true,
    task: {
      id: "task-sync-1",
      number: 12,
      title: "Implement review UI",
      stage: "review",
    },
    ...overrides,
  };
}

export function makeThread(
  overrides: Partial<ReviewThread> & {
    path?: string;
    side?: "original";
    startLine?: number;
    endLine?: number;
  } = {},
): ReviewThread {
  const { path, side, startLine, endLine, anchor, ...rest } = overrides;
  return {
    id: "th-sync-1",
    round: 1,
    anchor: anchor ?? {
      kind: "codeLine",
      path: path ?? "src/review/index.ts",
      ...(side ? { side } : {}),
      startLine: startLine ?? 10,
      endLine: endLine ?? 12,
    },
    messages: [
      {
        id: "msg-1",
        author: { kind: "me" },
        at: Date.now() - 30_000,
        body: "Please handle empty list",
      },
    ],
    resolved: false,
    ...rest,
  };
}

export function makeDetail(
  overrides: Partial<ReviewDetail> = {},
): ReviewDetail {
  return {
    ...makeSummary(),
    description: "Implements review list and detail pages.",
    rounds: [
      {
        n: 1,
        head: "abc1234",
        at: Date.now() - 120_000,
        commits: [{ sha: "abc1234", subject: "feat: review UI" }],
      },
    ],
    threads: [makeThread()],
    timeline: [
      {
        id: "ev-1",
        at: Date.now() - 120_000,
        actor: SAMPLE_AGENT,
        kind: "created",
      },
      {
        id: "ev-2",
        at: Date.now() - 110_000,
        actor: SAMPLE_AGENT,
        kind: "pushed",
        round: 1,
        commits: [{ sha: "abc1234", subject: "feat: review UI" }],
      },
    ],
    ...overrides,
  };
}

export function createMockPorts(
  overrides: Partial<ReviewPorts> = {},
): ReviewPorts & { emit: () => void } {
  const listeners = new Set<() => void>();
  const ports: ReviewPorts = {
    list: vi.fn().mockResolvedValue([makeSummary()]),
    get: vi.fn().mockResolvedValue(makeDetail()),
    files: vi.fn().mockResolvedValue({
      ok: true,
      files: [
        {
          path: "src/review/index.ts",
          status: "modified",
          original: "export {};\n",
          modified: "export * from './types';\n",
          leftLabel: "main",
          rightLabel: "feat/review-ui",
        },
      ],
    }),
    addThread: vi.fn().mockResolvedValue(undefined),
    updateDraft: vi.fn().mockResolvedValue(undefined),
    deleteDraft: vi.fn().mockResolvedValue(undefined),
    reply: vi.fn().mockResolvedValue(undefined),
    comment: vi.fn().mockResolvedValue(undefined),
    setReviewer: vi.fn().mockResolvedValue(undefined),
    withdraw: vi.fn().mockResolvedValue(""),
    stopWork: vi.fn().mockResolvedValue(undefined),
    resumeWork: vi.fn().mockResolvedValue(undefined),
    resolveThread: vi.fn().mockResolvedValue(undefined),
    submit: vi.fn().mockResolvedValue(undefined),
    ready: vi.fn().mockResolvedValue(undefined),
    merge: vi.fn().mockResolvedValue({ ok: true }),
    retryUpstream: vi.fn().mockResolvedValue({ ok: true }),
    setClosed: vi.fn().mockResolvedValue(undefined),
    create: vi.fn().mockResolvedValue("rev-sync-new"),
    projects: vi.fn().mockResolvedValue([SAMPLE_PROJECT, SAMPLE_PROJECT_2]),
    branches: vi.fn((projectId: string) =>
      Promise.resolve(
        SAMPLE_BRANCHES_BY_PROJECT[projectId] ?? {
          ok: false,
          reason: "missing" as const,
        },
      ),
    ),
    agents: vi.fn().mockResolvedValue([SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT]),
    tasks: vi.fn().mockResolvedValue(SAMPLE_TASKS),
    subscribe: vi.fn((cb: () => void) => {
      listeners.add(cb);
      return () => {
        listeners.delete(cb);
      };
    }),
    ...overrides,
  };
  return Object.assign(ports, {
    emit: () => {
      for (const cb of listeners) cb();
    },
  });
}

export function createMockNav(overrides: Partial<ReviewNav> = {}): ReviewNav {
  return {
    toList: vi.fn(),
    toDetail: vi.fn(),
    openSession: vi.fn(),
    openTask: vi.fn(),
    ...overrides,
  };
}
