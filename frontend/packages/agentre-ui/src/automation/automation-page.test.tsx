import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import { TouchProvider } from "../ui/touch";
import { AutomationPage } from "./automation-page";
import { AutomationSidebar } from "./automation-sidebar";
import type {
  AutomationPageProps,
  AutomationRunStatus,
  AutomationRunView,
  AutomationView,
} from "./types";

const NOW = new Date(2026, 11, 10, 10, 0, 0).getTime();
const LOCAL_TIMEZONE = Intl.DateTimeFormat().resolvedOptions().timeZone;
const OTHER_TIMEZONE =
  LOCAL_TIMEZONE === "America/New_York" ? "Asia/Tokyo" : "America/New_York";

function makeAutomation(
  overrides: Partial<AutomationView> = {},
): AutomationView {
  return {
    id: "auto-1",
    name: "PR Review",
    enabled: true,
    execDevice: {
      fingerprint: "fp-local",
      name: "MacBook Pro",
      online: true,
      isCurrent: true,
    },
    schedule: {
      enabled: true,
      cron: "0 9 * * 1-5",
      timezone: "Asia/Shanghai",
      nextRunAt: new Date(2026, 11, 11, 9, 0, 0).getTime(),
    },
    webhookEnabled: false,
    source: {
      enabled: true,
      interpreter: "python",
      lastCheckedAt: NOW - 30 * 60_000,
    },
    agent: {
      id: "agent-1",
      name: "Reviewer",
      color: "agent-2",
    },
    lastRun: {
      status: "waiting",
      at: NOW - 60 * 60_000,
    },
    ...overrides,
  };
}

function makeRun(
  overrides: Partial<AutomationRunView> = {},
): AutomationRunView {
  return {
    id: "run-1",
    status: "completed",
    trigger: "schedule",
    firedAt: NOW - 60 * 60_000,
    durationMs: 95_000,
    itemCount: 2,
    items: [
      { title: "#418 Dark mode", dedupeKey: "418" },
      { title: "#421 Safari fix", dedupeKey: "421" },
    ],
    prompt: "Review these PRs:\n- #418 Dark mode",
    reason: "",
    session: {
      title: "PR Review · 12-10",
      deviceName: "MacBook Pro",
      openable: true,
    },
    ...overrides,
  };
}

function renderPage(
  overrides: Partial<AutomationPageProps> = {},
  language: "en" | "zh-CN" = "en",
) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng: language,
    fallbackLng: "en",
    defaultNS: AGENTRE_UI_NAMESPACE,
    resources: {
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
    },
    interpolation: { escapeValue: false },
  });

  const automations = overrides.automations ?? [makeAutomation()];
  const props: AutomationPageProps = {
    loadState: "ready",
    automations,
    selectedId: automations[0]?.id ?? null,
    query: "",
    onQueryChange: vi.fn(),
    onCreate: vi.fn(),
    onSelect: vi.fn(),
    onRunNow: vi.fn(),
    onToggle: vi.fn(),
    onDelete: vi.fn(),
    onOpenSession: vi.fn(),
    tab: "settings",
    onTabChange: vi.fn(),
    runs: { status: "ready", items: [] },
    renderSettings: (item) => (
      <div data-testid="settings-slot">Settings for {item.name}</div>
    ),
    now: NOW,
    ...overrides,
  };

  const view = render(
    <I18nextProvider i18n={i18n}>
      <AutomationPage {...props} />
    </I18nextProvider>,
  );

  return {
    ...view,
    props,
    rerenderPage: (nextOverrides: Partial<AutomationPageProps>) =>
      view.rerender(
        <I18nextProvider i18n={i18n}>
          <AutomationPage {...props} {...nextOverrides} />
        </I18nextProvider>,
      ),
  };
}

describe("AutomationPage", () => {
  describe("loading, failed, and empty states", () => {
    it("Given loadState is loading, Then it renders a loading indicator", () => {
      renderPage({ loadState: "loading" });
      expect(screen.getByText("Loading automations...")).toBeInTheDocument();
    });

    it("Given loadState is failed with message and detail, When user clicks retry, Then onRetryLoad fires", async () => {
      const onRetryLoad = vi.fn();
      renderPage({
        loadState: "failed",
        loadError: { message: "Network unreachable", detail: "ECONNREFUSED" },
        onRetryLoad,
      });

      expect(
        screen.getByText("Failed to load automations"),
      ).toBeInTheDocument();
      expect(screen.getByText("Network unreachable")).toBeInTheDocument();
      expect(screen.getByText("ECONNREFUSED")).toBeInTheDocument();

      await userEvent.click(screen.getByRole("button", { name: "Retry" }));
      expect(onRetryLoad).toHaveBeenCalledTimes(1);
    });

    it("Given ready state with no automations, When user clicks create in empty state, Then onCreate fires", async () => {
      const onCreate = vi.fn();
      renderPage({ automations: [], selectedId: null, onCreate });

      expect(screen.getAllByText("No automations yet").length).toBeGreaterThan(
        0,
      );
      await userEvent.click(
        within(screen.getByRole("main")).getByRole("button", {
          name: "New automation",
        }),
      );
      expect(onCreate).toHaveBeenCalledTimes(1);
    });
  });

  describe("left sidebar", () => {
    it("Given automations with various triggers and statuses, Then rows display trigger summary, agent, status dots with accessible names, and disabled text", () => {
      const list = [
        makeAutomation({
          id: "a-waiting",
          name: "Waiting Auto",
          schedule: {
            enabled: true,
            cron: "0 9 * * *",
            timezone: LOCAL_TIMEZONE,
            nextRunAt: 0,
          },
          webhookEnabled: false,
          lastRun: { status: "waiting", at: NOW - 5_000 },
        }),
        makeAutomation({
          id: "a-queued",
          name: "Queued Webhook",
          schedule: { enabled: false, cron: "", timezone: "UTC", nextRunAt: 0 },
          webhookEnabled: true,
          lastRun: { status: "queued", at: NOW - 5_000 },
        }),
        makeAutomation({
          id: "a-both",
          name: "Both Triggers",
          schedule: {
            enabled: true,
            cron: "*/15 * * * *",
            timezone: "UTC",
            nextRunAt: 0,
          },
          webhookEnabled: true,
          lastRun: { status: "script_failed", at: NOW - 5_000 },
        }),
        makeAutomation({
          id: "a-manual",
          name: "Manual Only",
          schedule: { enabled: false, cron: "", timezone: "UTC", nextRunAt: 0 },
          webhookEnabled: false,
          lastRun: { status: "completed", at: NOW - 5_000 },
        }),
        makeAutomation({
          id: "a-disabled",
          name: "Disabled Auto",
          enabled: false,
          lastRun: { status: "failed", at: NOW - 5_000 },
        }),
      ];

      renderPage({ automations: list, selectedId: "a-waiting", dirty: true });

      const sidebar = screen.getByRole("complementary");
      expect(within(sidebar).getByText("5")).toBeInTheDocument();

      const waitingBtn = within(sidebar).getByRole("button", {
        name: /Waiting Auto/,
      });
      expect(waitingBtn).toHaveAttribute("aria-current", "true");
      expect(waitingBtn).toHaveTextContent("Daily at 9:00 · Reviewer");
      expect(
        within(waitingBtn).getByRole("img", { name: "Needs you" }),
      ).toHaveClass("bg-status-waiting");
      expect(
        within(waitingBtn).getByRole("img", { name: "Unsaved changes" }),
      ).toBeInTheDocument();

      const queuedBtn = within(sidebar).getByRole("button", {
        name: /Queued Webhook/,
      });
      expect(queuedBtn).toHaveTextContent("Webhook · Reviewer");
      expect(
        within(queuedBtn).getByRole("img", { name: "Queued" }),
      ).toHaveClass("bg-muted-foreground/40");

      const bothBtn = within(sidebar).getByRole("button", {
        name: /Both Triggers/,
      });
      expect(bothBtn).toHaveTextContent(
        "Every 15 minutes · Webhook · Reviewer",
      );
      expect(
        within(bothBtn).getByRole("img", { name: "Script failed" }),
      ).toHaveClass("bg-status-error");

      const manualBtn = within(sidebar).getByRole("button", {
        name: /Manual Only/,
      });
      expect(manualBtn).toHaveTextContent("Manual only · Reviewer");
      expect(
        within(manualBtn).getByRole("img", { name: "Completed" }),
      ).toHaveClass("bg-muted-foreground/40");

      const disabledBtn = within(sidebar).getByRole("button", {
        name: /Disabled Auto/,
      });
      expect(within(disabledBtn).getByText("Disabled")).toBeInTheDocument();
      expect(
        within(disabledBtn).queryByRole("img", { name: "Failed" }),
      ).toBeNull();
    });

    it("Given search query, Then sidebar filters matching automations and calls onQueryChange / onSelect", async () => {
      const onQueryChange = vi.fn();
      const onSelect = vi.fn();
      const list = [
        makeAutomation({ id: "1", name: "Daily Digest" }),
        makeAutomation({ id: "2", name: "PR Triage" }),
      ];

      renderPage({
        automations: list,
        selectedId: "1",
        query: "PR",
        onQueryChange,
        onSelect,
      });

      const sidebar = screen.getByRole("complementary");
      expect(
        within(sidebar).queryByRole("button", { name: /Daily Digest/ }),
      ).toBeNull();
      const prBtn = within(sidebar).getByRole("button", { name: /PR Triage/ });
      await userEvent.click(prBtn);
      expect(onSelect).toHaveBeenCalledWith("2");

      await userEvent.type(
        within(sidebar).getByLabelText("Search automations"),
        "s",
      );
      expect(onQueryChange).toHaveBeenCalled();
    });
  });

  describe("schedule in plain words", () => {
    const scheduled = (cron: string, timezone: string) =>
      makeAutomation({
        schedule: { enabled: true, cron, timezone, nextRunAt: 0 },
        lastRun: null,
      });

    it("Given a recognizable cron, Then the list and header read it in words, and the search box finds it by those words", () => {
      const auto = scheduled("0 9 * * 1-5", LOCAL_TIMEZONE);
      const { rerenderPage } = renderPage({ automations: [auto] }, "zh-CN");
      const row = within(screen.getByRole("complementary")).getByRole(
        "button",
        { name: /PR Review/ },
      );
      expect(row).toHaveTextContent("工作日 9:00 · Reviewer");
      expect(
        within(screen.getByRole("main")).getByText("工作日 9:00"),
      ).toBeInTheDocument();
      expect(screen.queryByText(/0 9 \* \* 1-5/)).toBeNull();

      rerenderPage({ automations: [auto], query: "工作日" });
      expect(
        within(screen.getByRole("complementary")).getByRole("button", {
          name: /PR Review/,
        }),
      ).toBeInTheDocument();
      // 按原表达式搜仍然找得到。
      rerenderPage({ automations: [auto], query: "0 9 * *" });
      expect(
        within(screen.getByRole("complementary")).getByRole("button", {
          name: /PR Review/,
        }),
      ).toBeInTheDocument();
    });

    it("Given a schedule in another timezone, Then the words name that timezone", () => {
      renderPage(
        { automations: [scheduled("0 9 * * *", OTHER_TIMEZONE)] },
        "zh-CN",
      );
      expect(
        within(screen.getByRole("main")).getByText(
          `每天 9:00（${OTHER_TIMEZONE}）`,
        ),
      ).toBeInTheDocument();
    });

    it("Given a cron that cannot be read reliably, Then the original expression stays", () => {
      renderPage({ automations: [scheduled("0 9 1 1 *", LOCAL_TIMEZONE)] });
      expect(
        within(screen.getByRole("main")).getByText("0 9 1 1 *"),
      ).toBeInTheDocument();
    });
  });

  describe("hosts with their own page header", () => {
    it("Given hideListHeader, Then the list drops its title, count and create button but keeps search", () => {
      const { rerenderPage } = renderPage();
      const sidebar = screen.getByRole("complementary");
      expect(within(sidebar).getByText("Automations")).toBeInTheDocument();
      expect(
        within(sidebar).getByRole("button", { name: "New automation" }),
      ).toBeInTheDocument();

      rerenderPage({ hideListHeader: true });
      expect(within(sidebar).queryByText("Automations")).toBeNull();
      expect(
        within(sidebar).queryByRole("button", { name: "New automation" }),
      ).toBeNull();
      expect(
        within(sidebar).getByLabelText("Search automations"),
      ).toBeInTheDocument();
    });

    it("Given hideDetailTitle, Then the header keeps status, summary and actions without repeating the name and avatar", () => {
      const { rerenderPage } = renderPage();
      const main = screen.getByRole("main");
      expect(within(main).getByText("PR Review")).toBeInTheDocument();
      expect(
        within(main).getByRole("img", { name: "Reviewer" }),
      ).toBeInTheDocument();

      rerenderPage({ hideDetailTitle: true });
      expect(within(main).queryByText("PR Review")).toBeNull();
      expect(within(main).queryByRole("img", { name: "Reviewer" })).toBeNull();
      expect(within(main).getByText("Needs you")).toBeInTheDocument();
      expect(within(main).getByText(/^Weekdays at 9:00/)).toBeInTheDocument();
      expect(
        within(main).getByRole("button", { name: "Run now" }),
      ).toBeInTheDocument();
    });
  });

  describe("header", () => {
    it("Given non-current execution device, Then header shows Runs on <device>; when current device, omits it", () => {
      const remoteAuto = makeAutomation({
        execDevice: {
          fingerprint: "fp-remote",
          name: "build-server",
          online: true,
          isCurrent: false,
        },
      });
      const { rerenderPage } = renderPage(
        { automations: [remoteAuto], selectedId: remoteAuto.id },
        "zh-CN",
      );
      expect(screen.getByText("由 build-server 执行")).toBeInTheDocument();

      const localAuto = makeAutomation({
        execDevice: {
          fingerprint: "fp-local",
          name: "MacBook Pro",
          online: true,
          isCurrent: true,
        },
      });
      rerenderPage({ automations: [localAuto], selectedId: localAuto.id });
      expect(screen.queryByText(/由 .* 执行/)).toBeNull();
    });

    it("Given an execution device with no known name, Then a removed device is stated while an unknown device says nothing", () => {
      const removed = makeAutomation({
        execDevice: {
          fingerprint: "fp-gone",
          name: "  ",
          online: false,
          isCurrent: false,
        },
      });
      const { rerenderPage } = renderPage(
        { automations: [removed], selectedId: removed.id },
        "zh-CN",
      );
      expect(screen.getByText("执行设备已移除")).toBeInTheDocument();
      expect(screen.queryByText(/由 .* 执行/)).toBeNull();

      // 设备清单没读到：不知道是谁在跑，但也不能说它被移除了。
      const unknown = makeAutomation({ execDevice: null });
      rerenderPage({ automations: [unknown], selectedId: unknown.id });
      expect(screen.queryByText("执行设备已移除")).toBeNull();

      renderPage({ automations: [removed], selectedId: removed.id }, "en");
      expect(
        screen.getAllByText("Execution device removed").length,
      ).toBeGreaterThan(0);
    });

    it("Given status badge rules, Then badge renders only for disabled, running, and waiting", () => {
      const waitingAuto = makeAutomation({
        lastRun: { status: "waiting", at: NOW - 10_000 },
      });
      const { rerenderPage } = renderPage({
        automations: [waitingAuto],
        selectedId: waitingAuto.id,
      });
      const main = screen.getByRole("main");
      expect(within(main).getByText("Needs you")).toBeInTheDocument();

      const completedAuto = makeAutomation({
        lastRun: { status: "completed", at: NOW - 10_000 },
      });
      rerenderPage({
        automations: [completedAuto],
        selectedId: completedAuto.id,
      });
      // Badge is not shown for completed (only subtitle mentions last run status)
      expect(main.querySelector('[data-slot="badge"]')).toBeNull();

      const disabledAuto = makeAutomation({ enabled: false });
      rerenderPage({
        automations: [disabledAuto],
        selectedId: disabledAuto.id,
      });
      expect(within(main).getByText("Disabled")).toBeInTheDocument();
    });

    it("Given dirty state, Then run button becomes Save & Run; toggle and delete confirm work", async () => {
      const onRunNow = vi.fn();
      const onToggle = vi.fn();
      const onDelete = vi.fn();
      const auto = makeAutomation({ id: "a1", name: "My Auto", enabled: true });

      renderPage(
        {
          automations: [auto],
          selectedId: "a1",
          dirty: true,
          onRunNow,
          onToggle,
          onDelete,
        },
        "zh-CN",
      );

      await userEvent.click(screen.getByRole("button", { name: "保存并运行" }));
      expect(onRunNow).toHaveBeenCalledTimes(1);

      await userEvent.click(screen.getByRole("button", { name: "停用" }));
      expect(onToggle).toHaveBeenCalledWith("a1", false);

      // Delete flow via dropdown + confirmation dialog
      await userEvent.click(screen.getByRole("button", { name: "更多操作" }));
      await userEvent.click(screen.getByRole("menuitem", { name: "删除" }));

      const dialog = screen.getByRole("dialog");
      expect(within(dialog).getByText(/My Auto/)).toBeInTheDocument();

      await userEvent.click(
        within(dialog).getByRole("button", { name: "取消" }),
      );
      expect(onDelete).not.toHaveBeenCalled();

      await userEvent.click(screen.getByRole("button", { name: "更多操作" }));
      await userEvent.click(screen.getByRole("menuitem", { name: "删除" }));
      await userEvent.click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "删除",
        }),
      );
      expect(onDelete).toHaveBeenCalledWith("a1");
    });
  });

  describe("saving from the header", () => {
    it("Given unsaved changes and onSave, Then Save is the primary action and Save & Run is secondary", async () => {
      const onSave = vi.fn();
      const onRunNow = vi.fn();
      const { rerenderPage } = renderPage({ dirty: true, onSave, onRunNow });

      const save = screen.getByRole("button", { name: "Save" });
      const saveAndRun = screen.getByRole("button", { name: "Save & Run" });
      expect(save).toHaveAttribute("data-variant", "default");
      expect(saveAndRun).toHaveAttribute("data-variant", "outline");

      await userEvent.click(save);
      expect(onSave).toHaveBeenCalledTimes(1);
      expect(onRunNow).not.toHaveBeenCalled();

      rerenderPage({ dirty: true, onSave, onRunNow, saving: true });
      expect(screen.getByRole("button", { name: "Saving..." })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Save & Run" })).toBeDisabled();

      // 没有改动时不需要保存，运行回到主按钮。
      rerenderPage({ dirty: false, onSave, onRunNow });
      expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
      expect(screen.getByRole("button", { name: "Run now" })).toHaveAttribute(
        "data-variant",
        "default",
      );
    });

    it("Given a new automation not yet named, Then Save is visible and the disabled run button says what is missing", () => {
      const draft = makeAutomation({ id: "draft", name: "", lastRun: null });
      const { rerenderPage } = renderPage(
        {
          automations: [makeAutomation()],
          selectedId: null,
          activeAutomation: draft,
          onSave: vi.fn(),
        },
        "zh-CN",
      );
      expect(screen.getByRole("button", { name: "保存" })).toBeEnabled();
      const run = screen.getByRole("button", { name: "立即运行" });
      expect(run).toBeDisabled();
      expect(run).toHaveAccessibleDescription("填写名称后可以运行");

      rerenderPage({
        automations: [makeAutomation()],
        selectedId: null,
        activeAutomation: { ...draft, name: "日报" },
        dirty: true,
        onSave: vi.fn(),
      });
      expect(screen.getByRole("button", { name: "保存并运行" })).toBeEnabled();
      expect(screen.queryByText("填写名称后可以运行")).toBeNull();
    });

    it("Given a run is in progress, Then the disabled run button adds no explanation", () => {
      renderPage({ running: true, onSave: vi.fn() });
      const run = screen.getByRole("button", { name: "Run now" });
      expect(run).toBeDisabled();
      expect(run).not.toHaveAccessibleDescription();
    });
  });

  describe("settings slot and discard dialog", () => {
    it("Given settings tab, Then renderSettings slot renders; discardConfirm dialog triggers confirm/cancel", async () => {
      const onConfirm = vi.fn();
      const onCancel = vi.fn();
      const { props, rerenderPage } = renderPage({
        tab: "settings",
      });

      expect(screen.getByTestId("settings-slot")).toHaveTextContent(
        "Settings for PR Review",
      );

      await userEvent.click(screen.getByRole("tab", { name: "Runs" }));
      expect(props.onTabChange).toHaveBeenCalledWith("runs");

      rerenderPage({
        discardConfirm: {
          open: true,
          name: "PR Review",
          onConfirm,
          onCancel,
        },
      });

      const dialog = screen.getByRole("dialog");
      await userEvent.click(
        within(dialog).getByRole("button", { name: "Keep editing" }),
      );
      expect(onCancel).toHaveBeenCalledTimes(1);

      await userEvent.click(
        within(dialog).getByRole("button", { name: "Discard" }),
      );
      expect(onConfirm).toHaveBeenCalledTimes(1);
    });
  });

  describe("runs tab", () => {
    it("Given runs loading, failed, and empty states, Then each renders appropriately", async () => {
      const onRetry = vi.fn();
      const { rerenderPage } = renderPage({
        tab: "runs",
        runs: { status: "loading", items: [] },
      });
      expect(screen.getByText("Loading runs...")).toBeInTheDocument();

      rerenderPage({
        tab: "runs",
        runs: {
          status: "failed",
          items: [],
          error: { message: "Server 500", detail: "trace-123" },
          onRetry,
        },
      });
      expect(screen.getByText("Server 500")).toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: "Retry" }));
      expect(onRetry).toHaveBeenCalledTimes(1);

      rerenderPage({
        tab: "runs",
        runs: { status: "ready", items: [] },
      });
      expect(screen.getByText("No runs yet")).toBeInTheDocument();
    });

    it("Given all 11 run statuses and all 4 triggers, Then list omits schedule trigger label, detail renders selectable reason/prompt without copy buttons, and selection survives refresh", async () => {
      const allStatuses: AutomationRunStatus[] = [
        "queued",
        "running",
        "waiting",
        "completed",
        "failed",
        "stopped",
        "skipped",
        "no_items",
        "script_failed",
        "dispatch_failed",
        "expired",
      ];

      const runs: AutomationRunView[] = allStatuses.map((status, idx) =>
        makeRun({
          id: `r-${status}`,
          status,
          trigger:
            idx === 0
              ? "schedule"
              : idx === 1
                ? "manual"
                : idx === 2
                  ? "remote"
                  : idx === 3
                    ? "webhook"
                    : "schedule",
          firedAt: NOW - (idx + 1) * 60_000,
          durationMs: status === "completed" ? 125_000 : 0,
          reason: status === "script_failed" ? "exit code 1\nstderr line" : "",
          prompt: status === "completed" ? "Rendered prompt text" : "",
          session:
            status === "completed"
              ? {
                  title: "Completed Session",
                  deviceName: "build-server",
                  openable: true,
                }
              : status === "failed"
                ? {
                    title: "Offline Session",
                    deviceName: "offline-box",
                    openable: false,
                  }
                : null,
        }),
      );

      const onOpenSession = vi.fn();
      const { rerenderPage } = renderPage({
        tab: "runs",
        runs: { status: "ready", items: runs },
        onOpenSession,
      });

      // Trigger label omitted for schedule in the list, shown for manual/remote/webhook
      const main = screen.getByRole("main");
      const queuedRow = within(main).getByRole("button", { name: /Queued/ });
      expect(queuedRow).not.toHaveTextContent("Schedule");

      const runningRow = within(main).getByRole("button", { name: /Running/ });
      expect(runningRow).toHaveTextContent("Manual");

      const waitingRow = within(main).getByRole("button", {
        name: /Needs you/,
      });
      expect(waitingRow).toHaveTextContent("Remote");

      const completedRow = within(main).getByRole("button", {
        name: /Completed/,
      });
      expect(completedRow).toHaveTextContent("Webhook");

      // Select completed run -> shows duration, items, selectable prompt, openable session
      await userEvent.click(completedRow);
      expect(screen.getByText("2m 5s")).toBeInTheDocument();
      expect(screen.getByText("Completed Session")).toBeInTheDocument();
      expect(screen.getByText("Rendered prompt text")).toHaveClass(
        "select-text",
      );
      expect(screen.queryByRole("button", { name: /copy/i })).toBeNull();

      await userEvent.click(
        screen.getByRole("button", { name: "Open session" }),
      );
      expect(onOpenSession).toHaveBeenCalledWith(runs[3]);

      // Select script_failed -> shows selectable reason, no copy buttons
      await userEvent.click(
        screen.getByRole("button", { name: /Script failed/ }),
      );
      const reasonEl = screen.getByText(/exit code 1/);
      expect(reasonEl).toHaveClass("select-text");
      expect(screen.queryByRole("button", { name: /copy/i })).toBeNull();

      // Refresh runs list with a new run prepended -> selection stays on r-script_failed
      const refreshedRuns = [
        makeRun({ id: "r-new", status: "running", firedAt: NOW }),
        ...runs,
      ];
      rerenderPage({
        tab: "runs",
        runs: { status: "ready", items: refreshedRuns },
      });
      expect(screen.getByText(/exit code 1/)).toBeInTheDocument();

      // Refresh runs list without r-script_failed -> falls back to first run
      rerenderPage({
        tab: "runs",
        runs: { status: "ready", items: [runs[4]] }, // failed with openable: false
      });
      expect(screen.getByText("Offline Session")).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Open session" }),
      ).toBeDisabled();
    });

    it("Given a local-device run with empty deviceName, When rendered, Then displays the i18n local-device label and omits the row for unnamed remote runs", async () => {
      const runs: AutomationRunView[] = [
        makeRun({
          id: "r-local",
          status: "completed",
          session: {
            title: "Local Session",
            deviceName: "",
            isLocalDevice: true,
            openable: true,
          },
        }),
        makeRun({
          id: "r-remote-unnamed",
          status: "failed",
          session: {
            title: "Remote Session",
            deviceName: "",
            openable: false,
          },
        }),
      ];

      renderPage({
        tab: "runs",
        runs: { status: "ready", items: runs },
      });

      expect(screen.getByText("Local Session")).toBeInTheDocument();
      expect(screen.getByText("Device")).toBeInTheDocument();
      expect(screen.getByText("This device")).toBeInTheDocument();

      await userEvent.click(screen.getByRole("button", { name: /Failed/ }));
      expect(screen.getByText("Remote Session")).toBeInTheDocument();
      expect(screen.queryByText("Device")).toBeNull();
    });

    const twoRuns = [
      makeRun({ id: "r1", status: "completed", prompt: "first prompt" }),
      makeRun({ id: "r2", status: "failed", prompt: "second prompt" }),
    ];

    /** 沿祖先找「窄容器里隐藏」的那一层：两栏由容器宽度的样式切换，DOM 始终都在。 */
    function hiddenWhenNarrow(el: HTMLElement): boolean {
      for (let node: HTMLElement | null = el; node; node = node.parentElement) {
        if (/@max-\[[^\]]+\]\/automation:hidden/.test(node.className))
          return true;
      }
      return false;
    }

    it("Given a narrow container, Then the list shows until a run is opened, and the back action returns to it", async () => {
      renderPage({ tab: "runs", runs: { status: "ready", items: twoRuns } });
      const main = screen.getByRole("main");
      const row = () => within(main).getByRole("button", { name: /Failed/ });

      // 宽容器仍默认显示第一条，窄容器只有列表。
      expect(hiddenWhenNarrow(screen.getByText("first prompt"))).toBe(true);
      expect(hiddenWhenNarrow(row())).toBe(false);
      expect(hiddenWhenNarrow(within(main).getByText("PR Review"))).toBe(false);

      await userEvent.click(row());
      expect(hiddenWhenNarrow(screen.getByText("second prompt"))).toBe(false);
      expect(hiddenWhenNarrow(row())).toBe(true);
      // 详情占满一屏时，头部操作与页签一并让开。
      expect(hiddenWhenNarrow(screen.getByRole("tablist"))).toBe(true);
      expect(
        hiddenWhenNarrow(screen.getByRole("button", { name: "Run now" })),
      ).toBe(true);

      await userEvent.click(within(main).getByRole("button", { name: "Runs" }));
      expect(hiddenWhenNarrow(row())).toBe(false);
      expect(hiddenWhenNarrow(screen.getByText("first prompt"))).toBe(true);
    });

    it("Given the host controls the open run, Then clicks only report intent and the host decides what is shown", async () => {
      const onRunIdChange = vi.fn();
      const runs = { status: "ready" as const, items: twoRuns };
      const { rerenderPage } = renderPage({
        tab: "runs",
        runs,
        runId: null,
        onRunIdChange,
      });
      await userEvent.click(screen.getByRole("button", { name: /Failed/ }));
      expect(onRunIdChange).toHaveBeenLastCalledWith("r2");
      expect(screen.getByText("first prompt")).toBeInTheDocument();

      rerenderPage({ tab: "runs", runs, runId: "r2", onRunIdChange });
      expect(hiddenWhenNarrow(screen.getByText("second prompt"))).toBe(false);
      await userEvent.click(screen.getByRole("button", { name: "Runs" }));
      expect(onRunIdChange).toHaveBeenLastCalledWith(null);

      // 宿主自己有返回键时不再画第二个。
      rerenderPage({
        tab: "runs",
        runs,
        runId: "r2",
        onRunIdChange,
        hideRunBack: true,
      });
      expect(screen.queryByRole("button", { name: "Runs" })).toBeNull();
    });

    it("Given the open run disappears on refresh or another automation is selected, Then the narrow view falls back to the list", async () => {
      const first = makeAutomation();
      const second = makeAutomation({ id: "auto-2", name: "Other" });
      const base = { automations: [first, second], tab: "runs" as const };
      const { rerenderPage } = renderPage({
        ...base,
        runs: { status: "ready", items: twoRuns },
      });
      await userEvent.click(screen.getByRole("button", { name: /Failed/ }));
      rerenderPage({ ...base, runs: { status: "ready", items: [twoRuns[0]] } });
      expect(hiddenWhenNarrow(screen.getByText("first prompt"))).toBe(true);

      rerenderPage({ ...base, runs: { status: "ready", items: twoRuns } });
      await userEvent.click(screen.getByRole("button", { name: /Failed/ }));
      rerenderPage({
        ...base,
        selectedId: "auto-2",
        runs: { status: "ready", items: twoRuns },
      });
      expect(hiddenWhenNarrow(screen.getByText("first prompt"))).toBe(true);
    });
  });

  it("Given 触屏档 Then 左栏搜索框 16px 字、44px 高", () => {
    render(
      <TouchProvider>
        <AutomationSidebar
          automations={[makeAutomation()]}
          filtered={[makeAutomation()]}
          query=""
          selectedId={null}
          dirty={false}
          onQueryChange={vi.fn()}
          onSelect={vi.fn()}
          onCreate={vi.fn()}
        />
      </TouchProvider>,
    );
    const search = screen.getByRole("searchbox");
    expect(search).toHaveClass("text-base");
    expect(search.closest('[data-slot="search-input"]')).toHaveClass(
      "min-h-11",
    );
  });
});
