import * as React from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { toast } from "sonner";

import type {
  AutomationDiscardConfirm,
  AutomationDraft,
  AutomationDryRunPort,
  AutomationDryRunResult,
  AutomationExecDeviceView,
  AutomationFieldErrors,
  AutomationInterpreterOption,
  AutomationLoadState,
  AutomationRunsState,
  AutomationRunView,
  AutomationTab,
  AutomationView,
  AutomationWebhookPort,
  AutomationWebhookStatus,
} from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import { classifyAppError, type AppError } from "@/lib/app-error";
import {
  useRouteLeaveGuard,
  type RouteLeaveGuard,
} from "@/lib/route-leave-guard";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { readLastAgentId } from "@/stores/last-agent-persistence";

import {
  CreateAutomation,
  DeleteAutomation,
  DryRunAutomation,
  GetAutomationWebhook,
  ListAutomationExecDevices,
  ListAutomationRuns,
  ListAutomations,
  ProbeInterpreters,
  RotateAutomationWebhook,
  RunAutomationNow,
  SetAutomationEnabled,
  SetAutomationWebhookSecret,
  UpdateAutomation,
} from "../../../wailsjs/go/app/App";
import { automation_svc } from "../../../wailsjs/go/models";
import { EventsOn } from "../../../wailsjs/runtime/runtime";

import {
  automationToDraft,
  automationToView,
  createEmptyDraft,
  draftsEqual,
  draftToPreviewView,
  draftToSaveRequest,
  dryRunResultToView,
  isValidCronExpression,
  mapAutomationSaveError,
  resolveExecDeviceName,
  resolveIsCurrentExecDevice,
  runItemId,
  runItemToView,
  toInterpreterOptions,
} from "./automations-page-model";
import { toastFailure } from "./failure-toast";

const RUNS_LIMIT = 200;

type PendingLeave =
  | { kind: "select"; id: number }
  | { kind: "create" }
  | { kind: "route"; proceed: () => void };

type WebhookLocalState = {
  status: Exclude<AutomationWebhookStatus, "logged_out" | "unsaved">;
  url?: string;
  hasSecret?: boolean;
  error?: AppError | null;
  busy?: boolean;
};

/**
 * 桌面端 `/automations` 页的状态与 Wails 绑定编排：
 * - 列表 / 运行记录 / Webhook / 执行设备 / 解释器探测
 * - 新建草稿不进入列表直到保存；离开未保存草稿前弹出放弃确认
 * - `automation:changed` / `sync:applied` / `server.state` 就地刷新但不覆盖未保存编辑
 * - 切换自动化时丢弃旧自动化的迟到响应（运行记录、Webhook、试运行）
 */
export function useAutomationsPage(agents: AgentSlim[]) {
  const { t } = useTranslation();
  const navigate = useNavigate();

  const [automations, setAutomations] = React.useState<
    automation_svc.AutomationItem[]
  >([]);
  const [loadState, setLoadState] =
    React.useState<AutomationLoadState>("loading");
  const [loadError, setLoadError] = React.useState<AppError | null>(null);
  const [loadAttempt, setLoadAttempt] = React.useState(0);

  const [execDevices, setExecDevices] = React.useState<
    AutomationExecDeviceView[] | null
  >(null);
  // accountLoggedIn 是设备清单那次读交回的登录态：true / false = 读到了一次明确答复，null = 还不知道
  // （首次读就失败）。它与清单分开存：读不到只是「不知道有哪些设备」，不能说成「没登录」。
  const [accountLoggedIn, setAccountLoggedIn] = React.useState<boolean | null>(
    null,
  );
  const [interpreters, setInterpreters] = React.useState<
    AutomationInterpreterOption[]
  >([]);

  const [selectedId, setSelectedId] = React.useState<number | null>(null);
  const [creating, setCreating] = React.useState(false);
  const [draft, setDraft] = React.useState<AutomationDraft | null>(null);
  const [fieldErrors, setFieldErrors] = React.useState<AutomationFieldErrors>(
    {},
  );
  const [tab, setTab] = React.useState<AutomationTab>("settings");
  const [query, setQuery] = React.useState("");
  const [pendingLeave, setPendingLeave] = React.useState<PendingLeave | null>(
    null,
  );

  const [saving, setSaving] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [running, setRunning] = React.useState(false);

  const [runsStatus, setRunsStatus] =
    React.useState<AutomationLoadState>("ready");
  const [runsRawList, setRunsRawList] = React.useState<
    automation_svc.AutomationRunItem[]
  >([]);
  const [runsRawById, setRunsRawById] = React.useState<
    Map<string, automation_svc.AutomationRunItem>
  >(() => new Map());
  const [runsError, setRunsError] = React.useState<AppError | null>(null);

  const [webhookState, setWebhookState] = React.useState<WebhookLocalState>({
    status: "loading",
  });

  const [dryRunRunning, setDryRunRunning] = React.useState(false);
  const [dryRunResult, setDryRunResult] =
    React.useState<AutomationDryRunResult | null>(null);

  const [createBaseline, setCreateBaseline] =
    React.useState<AutomationDraft | null>(null);
  const mountedRef = React.useRef(true);
  const selectedIdRef = React.useRef<number | null>(null);
  const selectedNameRef = React.useRef("");
  const creatingRef = React.useRef(false);
  const dirtyRef = React.useRef(false);
  const locallyDeletedIdsRef = React.useRef<Set<number>>(new Set());
  const listReqRef = React.useRef(0);
  // listLoadingRef 标明页面正停在首次加载 / 重试的 loading 态：后台刷新若顶掉首次加载
  // 并胜出，就由它接手把页面带出 loading（成功进 ready，失败进 failed）。
  const listLoadingRef = React.useRef(true);
  const execDevicesReqRef = React.useRef(0);
  const runsReqRef = React.useRef(0);
  // runsEagerRef 数着「用户正等着结果」的运行记录加载：静默后台刷新顶掉这样一次加载时，
  // 它接过那次加载的结果责任，失败时也必须交出失败态（见 loadRuns）。
  const runsEagerRef = React.useRef(0);
  const webhookReqRef = React.useRef(0);
  const dryRunReqRef = React.useRef(0);

  const agentByID = React.useMemo(
    () => new Map(agents.map((agent) => [agent.id, agent])),
    [agents],
  );

  const selectedItem = React.useMemo(
    () =>
      selectedId !== null
        ? (automations.find((item) => item.id === selectedId) ?? null)
        : null,
    [automations, selectedId],
  );

  const baselineDraft = React.useMemo(() => {
    if (creating) return createBaseline;
    return selectedItem ? automationToDraft(selectedItem) : null;
  }, [createBaseline, creating, selectedItem]);

  const dirty =
    draft !== null &&
    baselineDraft !== null &&
    !draftsEqual(draft, baselineDraft);

  const selectedDisplayName = selectedItem?.name || draft?.name || "";
  React.useLayoutEffect(() => {
    dirtyRef.current = dirty;
  }, [dirty]);
  React.useEffect(() => {
    selectedIdRef.current = selectedId;
    selectedNameRef.current = selectedDisplayName;
    creatingRef.current = creating;
  }, [creating, selectedDisplayName, selectedId]);

  const cancelPendingDryRun = React.useCallback(() => {
    dryRunReqRef.current += 1;
    setDryRunRunning(false);
    setDryRunResult(null);
  }, []);

  const pickDefaultAgentId = React.useCallback((): number | null => {
    const lastId = readLastAgentId();
    if (lastId && agents.some((a) => a.id === lastId)) return lastId;
    return agents[0]?.id ?? null;
  }, [agents]);

  const loadExecDevices = React.useCallback(async () => {
    const req = ++execDevicesReqRef.current;
    try {
      const devices = await ListAutomationExecDevices();
      if (req !== execDevicesReqRef.current) return null;
      if (!devices) {
        setExecDevices(null);
        setAccountLoggedIn(false);
        return null;
      }
      const mapped: AutomationExecDeviceView[] = devices.map((d) => ({
        fingerprint: d.fingerprint,
        name: d.name,
        online: Boolean(d.online),
        isCurrent: Boolean(d.isCurrent),
      }));
      setExecDevices(mapped);
      setAccountLoggedIn(true);
      return mapped;
    } catch {
      // 读不到**保留上一次那份**（第一次就失败时仍是 null）：换成空数组等于谎报
      // 「这个账号没有桌面端」，而下拉会因此被禁用且一个字都不说。登录态同样不动。
      return null;
    }
  }, []);

  const loadRuns = React.useCallback(
    async (automationId: number, opts?: { silent?: boolean }) => {
      const req = ++runsReqRef.current;
      // 静默刷新一旦顶掉用户正在等的那次加载，就得替它给出结果：否则旧请求被丢弃、
      // 静默的这次又不敢覆盖屏幕状态，运行记录会永远停在「加载中」。
      const ownsResult = !opts?.silent || runsEagerRef.current > 0;
      if (ownsResult) runsEagerRef.current += 1;
      if (!opts?.silent) {
        setRunsStatus("loading");
        setRunsError(null);
      }
      try {
        const list = (await ListAutomationRuns(automationId, RUNS_LIMIT)) ?? [];
        if (
          req !== runsReqRef.current ||
          selectedIdRef.current !== automationId ||
          creatingRef.current
        ) {
          return;
        }
        const rawMap = new Map<string, automation_svc.AutomationRunItem>();
        list.forEach((item, idx) => {
          rawMap.set(runItemId(item, idx), item);
        });
        setRunsRawById(rawMap);
        setRunsRawList(list);
        setRunsError(null);
        setRunsStatus("ready");
      } catch (err) {
        if (
          req !== runsReqRef.current ||
          selectedIdRef.current !== automationId ||
          creatingRef.current
        ) {
          return;
        }
        // 静默后台刷新失败不覆盖屏幕上已有的运行记录，只有用户主动等待的加载（或接过它
        // 结果责任的那次静默刷新）才进入错误态。
        if (!ownsResult) return;
        setRunsError(classifyAppError(err));
        setRunsStatus("failed");
      } finally {
        if (ownsResult) runsEagerRef.current -= 1;
      }
    },
    [],
  );

  const loadWebhook = React.useCallback(async (automationId: number) => {
    const req = ++webhookReqRef.current;
    setWebhookState({ status: "loading" });
    try {
      const hook = await GetAutomationWebhook(automationId);
      if (
        req !== webhookReqRef.current ||
        selectedIdRef.current !== automationId ||
        creatingRef.current
      ) {
        return;
      }
      setWebhookState({
        status: "ready",
        url: hook?.url ?? "",
        hasSecret: Boolean(hook?.hasSecret),
      });
    } catch (err) {
      if (
        req !== webhookReqRef.current ||
        selectedIdRef.current !== automationId ||
        creatingRef.current
      ) {
        return;
      }
      setWebhookState({
        status: "failed",
        error: classifyAppError(err),
      });
    }
  }, []);

  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  /** 静默刷新列表（事件推送与操作后共用），绝不覆盖正在编辑的未保存草稿。 */
  const refreshList = React.useCallback(
    async (opts?: { preferId?: number | null; forceSyncDraft?: boolean }) => {
      const req = ++listReqRef.current;
      try {
        const list = (await ListAutomations()) ?? [];
        if (!mountedRef.current || req !== listReqRef.current) return list;
        setAutomations(list);
        listLoadingRef.current = false;
        setLoadError(null);
        setLoadState("ready");

        if (opts?.preferId !== undefined) {
          const target =
            opts.preferId !== null
              ? (list.find((item) => item.id === opts.preferId) ??
                list[0] ??
                null)
              : (list[0] ?? null);
          if (target) {
            const changedSelection = selectedIdRef.current !== target.id;
            selectedIdRef.current = target.id;
            selectedNameRef.current = target.name;
            creatingRef.current = false;
            dirtyRef.current = false;
            setCreating(false);
            setSelectedId(target.id);
            setDraft(automationToDraft(target));
            if (changedSelection) {
              cancelPendingDryRun();
              setFieldErrors({});
              setPendingLeave(null);
            }
            void loadRuns(target.id);
          } else {
            selectedIdRef.current = null;
            selectedNameRef.current = "";
            creatingRef.current = false;
            dirtyRef.current = false;
            cancelPendingDryRun();
            runsReqRef.current += 1;
            webhookReqRef.current += 1;
            setCreating(false);
            setSelectedId(null);
            setDraft(null);
            setFieldErrors({});
            setPendingLeave(null);
            setRunsRawList([]);
            setRunsRawById(new Map());
            setRunsError(null);
            setRunsStatus("ready");
          }
          return list;
        }

        // 正在新建未保存草稿时不动当前编辑态。
        if (creatingRef.current) {
          return list;
        }

        const currentId = selectedIdRef.current;
        const current =
          currentId !== null
            ? (list.find((item) => item.id === currentId) ?? null)
            : null;
        if (current) {
          // 选中项仍在且有未保存编辑时不动草稿，避免覆盖用户输入。
          if (dirtyRef.current && !opts?.forceSyncDraft) {
            return list;
          }
          setDraft(automationToDraft(current));
          return list;
        }

        // 选中项在本次刷新里消失了：若不是本机刚删的且带有未保存编辑，先告知用户再切走。
        if (
          currentId !== null &&
          dirtyRef.current &&
          !locallyDeletedIdsRef.current.has(currentId)
        ) {
          const name = selectedNameRef.current.trim();
          toast.info(
            name
              ? t("automations.toast.deletedOnOtherDevice", { name })
              : t("automations.toast.deletedOnOtherDeviceFallback"),
          );
        }
        if (currentId !== null) {
          locallyDeletedIdsRef.current.delete(currentId);
        }

        dirtyRef.current = false;
        cancelPendingDryRun();
        setFieldErrors({});
        setPendingLeave(null);

        if (list[0]) {
          selectedIdRef.current = list[0].id;
          selectedNameRef.current = list[0].name;
          setSelectedId(list[0].id);
          setDraft(automationToDraft(list[0]));
          void loadRuns(list[0].id);
        } else {
          selectedIdRef.current = null;
          selectedNameRef.current = "";
          runsReqRef.current += 1;
          webhookReqRef.current += 1;
          setSelectedId(null);
          setDraft(null);
          setRunsRawList([]);
          setRunsRawById(new Map());
          setRunsError(null);
          setRunsStatus("ready");
        }
        return list;
      } catch (err) {
        if (
          mountedRef.current &&
          req === listReqRef.current &&
          listLoadingRef.current
        ) {
          listLoadingRef.current = false;
          setLoadError(classifyAppError(err));
          setLoadState("failed");
        }
        return null;
      }
    },
    [cancelPendingDryRun, loadRuns, t],
  );

  // 首次加载（以及失败后点击重试）。
  React.useEffect(() => {
    let alive = true;
    listLoadingRef.current = true;
    const req = ++listReqRef.current;
    void (async () => {
      try {
        const [list] = await Promise.all([
          ListAutomations(),
          loadExecDevices(),
          ProbeInterpreters()
            .then((opts) => {
              if (alive) setInterpreters(toInterpreterOptions(opts));
            })
            .catch(() => {
              if (alive) setInterpreters([]);
            }),
        ]);
        if (!alive || req !== listReqRef.current) return;
        const items = list ?? [];
        setAutomations(items);
        if (items[0]) {
          selectedIdRef.current = items[0].id;
          selectedNameRef.current = items[0].name;
          setSelectedId(items[0].id);
          setDraft(automationToDraft(items[0]));
          void loadRuns(items[0].id);
        } else {
          selectedIdRef.current = null;
          selectedNameRef.current = "";
          setSelectedId(null);
          setDraft(null);
        }
        listLoadingRef.current = false;
        setLoadError(null);
        setLoadState("ready");
      } catch (err) {
        if (!alive || req !== listReqRef.current) return;
        listLoadingRef.current = false;
        setLoadError(classifyAppError(err));
        setLoadState("failed");
      }
    })();
    return () => {
      alive = false;
    };
  }, [loadAttempt, loadExecDevices, loadRuns]);

  // 选中项开启了 Webhook 且已登录时拉取 Webhook 地址与密钥状态。
  // 登录态有两个互不依赖的事实源：设备清单那次读（null = 未登录）与自动化条目本身
  // （`executionDevice` 只在登录时才有，toItem）。读不到清单时条目那份仍然成立，
  // 所以 Webhook 不会因为一次读失败就说「需要登录」。
  const itemsLoggedIn = React.useMemo(
    () => automations.some((item) => item.executionDevice != null),
    [automations],
  );
  const loggedIn = accountLoggedIn === true || itemsLoggedIn;
  const selectedWebhookEnabled = Boolean(selectedItem?.webhookEnabled);
  React.useEffect(() => {
    if (
      !loggedIn ||
      creating ||
      selectedId === null ||
      !selectedWebhookEnabled
    ) {
      webhookReqRef.current += 1;
      return;
    }
    void loadWebhook(selectedId);
  }, [loggedIn, creating, selectedId, selectedWebhookEnabled, loadWebhook]);

  // 订阅自动化变更、多端同步落地与账号/设备状态变化。
  React.useEffect(() => {
    const offChanged = EventsOn(
      "automation:changed",
      (payload?: { automationId?: number }) => {
        void refreshList();
        const currentId = selectedIdRef.current;
        if (
          currentId !== null &&
          !creatingRef.current &&
          (!payload?.automationId || payload.automationId === currentId)
        ) {
          void loadRuns(currentId, { silent: true });
        }
      },
    );
    const offSync = EventsOn("sync:applied", () => {
      void loadExecDevices();
      void refreshList();
      const currentId = selectedIdRef.current;
      if (currentId !== null && !creatingRef.current) {
        void loadRuns(currentId, { silent: true });
      }
    });
    const offServer = EventsOn("server.state", () => {
      void loadExecDevices();
      void refreshList();
    });
    const offDevices = EventsOn("remote.device.state", () => {
      void loadExecDevices();
    });
    const offDevicesChanged = EventsOn("remote.devices.changed", () => {
      void loadExecDevices();
      void refreshList();
    });
    return () => {
      offChanged?.();
      offSync?.();
      offServer?.();
      offDevices?.();
      offDevicesChanged?.();
    };
  }, [loadExecDevices, loadRuns, refreshList]);

  const retryLoad = React.useCallback(() => {
    listLoadingRef.current = true;
    setLoadState("loading");
    setLoadError(null);
    setLoadAttempt((n) => n + 1);
  }, []);

  const retryUnknownExecDevices = React.useCallback(() => {
    // 首次读失败时（清单与登录态都还不知道），打开编辑器 / 新建顺手重试一次：
    // 不用刷新页面就能恢复。
    if (execDevices === null && accountLoggedIn !== false) {
      void loadExecDevices();
    }
  }, [accountLoggedIn, execDevices, loadExecDevices]);

  const enterCreateMode = React.useCallback(() => {
    const currentDevice =
      execDevices?.find((d) => d.isCurrent)?.fingerprint ?? "";
    const fresh = createEmptyDraft({
      defaultAgentId: pickDefaultAgentId(),
      defaultProjectId: null,
      defaultExecDeviceFingerprint: currentDevice,
    });
    setCreateBaseline(fresh);
    selectedIdRef.current = null;
    selectedNameRef.current = "";
    creatingRef.current = true;
    dirtyRef.current = false;
    runsReqRef.current += 1;
    webhookReqRef.current += 1;
    cancelPendingDryRun();
    setCreating(true);
    setSelectedId(null);
    setDraft(fresh);
    setFieldErrors({});
    setRunsRawList([]);
    setRunsRawById(new Map());
    setRunsError(null);
    setRunsStatus("ready");
    setTab("settings");
    retryUnknownExecDevices();
  }, [
    cancelPendingDryRun,
    execDevices,
    pickDefaultAgentId,
    retryUnknownExecDevices,
  ]);

  const enterSelectMode = React.useCallback(
    (id: number) => {
      const target = automations.find((item) => item.id === id);
      if (!target) return;
      selectedIdRef.current = target.id;
      selectedNameRef.current = target.name;
      creatingRef.current = false;
      dirtyRef.current = false;
      cancelPendingDryRun();
      setCreating(false);
      setSelectedId(target.id);
      setDraft(automationToDraft(target));
      setFieldErrors({});
      retryUnknownExecDevices();
      void loadRuns(target.id);
    },
    [automations, cancelPendingDryRun, loadRuns, retryUnknownExecDevices],
  );

  const performLeave = React.useCallback(
    (target: PendingLeave) => {
      if (target.kind === "route") {
        dirtyRef.current = false;
        target.proceed();
        return;
      }
      if (target.kind === "create") {
        enterCreateMode();
      } else {
        enterSelectMode(target.id);
      }
    },
    [enterCreateMode, enterSelectMode],
  );

  // 草稿有未保存修改时，拦截离开 `/automations` 的一切应用内导航并复用意图确认弹窗。
  const handleRouteLeave = React.useCallback<RouteLeaveGuard>((req) => {
    if (!dirtyRef.current) return false;
    if (
      req.toPathname !== null &&
      (req.toPathname === "/automations" ||
        req.toPathname.startsWith("/automations/"))
    ) {
      return false;
    }
    setPendingLeave({ kind: "route", proceed: req.proceed });
    return true;
  }, []);

  useRouteLeaveGuard(dirty ? handleRouteLeave : null);

  const handleSelect = React.useCallback(
    (idStr: string) => {
      const id = Number(idStr);
      if (!Number.isFinite(id)) return;
      if (!creating && id === selectedId) return;
      if (dirty) {
        setPendingLeave({ kind: "select", id });
      } else {
        enterSelectMode(id);
      }
    },
    [creating, dirty, enterSelectMode, selectedId],
  );

  const handleCreate = React.useCallback(() => {
    if (creating && !dirty) return;
    if (dirty) {
      setPendingLeave({ kind: "create" });
    } else {
      enterCreateMode();
    }
  }, [creating, dirty, enterCreateMode]);

  const handleDraftChange = React.useCallback((next: AutomationDraft) => {
    setDraft(next);
    setFieldErrors({});
  }, []);

  const selectedEnabled = selectedItem?.enabled ?? true;
  const save =
    React.useCallback(async (): Promise<automation_svc.AutomationItem | null> => {
      if (!draft) return null;
      setSaving(true);
      setFieldErrors({});
      try {
        let saved: automation_svc.AutomationItem;
        if (creating || selectedId === null) {
          saved = await CreateAutomation(
            draftToSaveRequest(draft, { id: 0, enabled: true }),
          );
          toast.success(t("automations.toast.created", { name: saved.name }));
        } else {
          saved = await UpdateAutomation(
            draftToSaveRequest(draft, {
              id: selectedId,
              enabled: selectedEnabled,
            }),
          );
          toast.success(t("automations.toast.updated", { name: saved.name }));
        }

        // 先把已保存项写回本地状态，再静默重拉完整列表以同步排序 / nextRunAt 等派生字段。
        selectedIdRef.current = saved.id;
        creatingRef.current = false;
        dirtyRef.current = false;
        setCreating(false);
        setSelectedId(saved.id);
        setDraft(automationToDraft(saved));
        setAutomations((prev) => {
          const exists = prev.some((item) => item.id === saved.id);
          return exists
            ? prev.map((item) => (item.id === saved.id ? saved : item))
            : [saved, ...prev];
        });

        const refreshed = await refreshList({
          preferId: saved.id,
          forceSyncDraft: true,
        });
        if (refreshed && !refreshed.some((item) => item.id === saved.id)) {
          setAutomations([saved, ...refreshed]);
        }
        return saved;
      } catch (err) {
        setFieldErrors(
          mapAutomationSaveError(err, t("automations.toast.saveFailed")),
        );
        setTab("settings");
        return null;
      } finally {
        setSaving(false);
      }
    }, [creating, draft, refreshList, selectedEnabled, selectedId, t]);

  const handleRunNow = React.useCallback(async () => {
    setRunning(true);
    try {
      let targetId = selectedId;
      let targetItem = selectedItem;
      if (dirty || creating) {
        const saved = await save();
        if (!saved) return;
        targetId = saved.id;
        targetItem = saved;
      }
      if (targetId === null) return;

      let res: automation_svc.TriggerResult;
      try {
        res = await RunAutomationNow(targetId);
      } catch (err) {
        toastFailure(t("automations.toast.runFailed"), err);
        return;
      }

      switch (res.outcome) {
        case "started":
          toast.success(t("automations.toast.runStarted"));
          break;
        case "no_items":
          toast.info(t("automations.toast.runNoItems"));
          break;
        case "queued":
          toast.info(t("automations.toast.runQueued"));
          break;
        case "merged":
          toast.info(t("automations.toast.runMerged"));
          break;
        case "skipped":
          toast.info(t("automations.toast.runSkipped"), {
            description: res.reason || undefined,
          });
          break;
        case "sent": {
          const device =
            res.deviceName ||
            targetItem?.executionDevice?.name ||
            t("automations.unknownDevice");
          if (res.deviceOnline) {
            toast.success(t("automations.toast.runSentOnline", { device }));
          } else {
            toast.info(t("automations.toast.runSentOffline", { device }));
          }
          break;
        }
        case "script_failed":
          toast.error(t("automations.toast.runScriptFailed"), {
            description: res.reason || undefined,
            action: {
              label: t("automations.toast.viewRuns"),
              onClick: () => setTab("runs"),
            },
          });
          break;
        case "dispatch_failed":
          toast.error(t("automations.toast.runDispatchFailed"), {
            description: res.reason || undefined,
            action: {
              label: t("automations.toast.viewRuns"),
              onClick: () => setTab("runs"),
            },
          });
          break;
        default:
          break;
      }

      // 立刻刷新列表与运行记录，无需等用户手动刷新。
      void refreshList();
      void loadRuns(targetId, { silent: true });
    } finally {
      setRunning(false);
    }
  }, [
    creating,
    dirty,
    loadRuns,
    refreshList,
    save,
    selectedId,
    selectedItem,
    t,
  ]);

  const handleToggle = React.useCallback(
    async (idStr: string, nextEnabled: boolean) => {
      const id = Number(idStr);
      if (!Number.isFinite(id)) return;
      setBusy(true);
      try {
        const updated = await SetAutomationEnabled(id, nextEnabled);
        setAutomations((prev) =>
          prev.map((item) => (item.id === updated.id ? updated : item)),
        );
        toast.success(
          updated.enabled
            ? t("automations.toast.enabled")
            : t("automations.toast.disabled"),
        );
      } catch (err) {
        toastFailure(
          nextEnabled
            ? t("automations.toast.enableFailed")
            : t("automations.toast.disableFailed"),
          err,
        );
      } finally {
        setBusy(false);
      }
    },
    [t],
  );

  const handleDelete = React.useCallback(
    async (idStr: string) => {
      const id = Number(idStr);
      if (!Number.isFinite(id)) return;
      const target = automations.find((item) => item.id === id);
      const wasSelected = selectedIdRef.current === id;
      setBusy(true);
      locallyDeletedIdsRef.current.add(id);
      try {
        await DeleteAutomation(id);
      } catch (err) {
        locallyDeletedIdsRef.current.delete(id);
        toastFailure(t("automations.toast.deleteFailed"), err);
        setBusy(false);
        return;
      }
      toast.success(
        t("automations.toast.deleted", { name: target?.name ?? "" }),
      );
      // 先同步清掉已删项与脏态，避免并发的 automation:changed 刷新抢先覆盖 listReqRef
      // 时把已删自动化的未保存草稿与选中态留下来。
      setAutomations((prev) => prev.filter((item) => item.id !== id));
      if (wasSelected) {
        selectedIdRef.current = null;
        selectedNameRef.current = "";
        dirtyRef.current = false;
        cancelPendingDryRun();
        runsReqRef.current += 1;
        webhookReqRef.current += 1;
        setSelectedId(null);
        setDraft(null);
        setFieldErrors({});
        setPendingLeave(null);
        setRunsRawList([]);
        setRunsRawById(new Map());
        setRunsError(null);
        setRunsStatus("ready");
      }
      await refreshList({
        preferId: wasSelected ? null : selectedIdRef.current,
      });
      locallyDeletedIdsRef.current.delete(id);
      setBusy(false);
    },
    [automations, cancelPendingDryRun, refreshList, t],
  );

  const handleOpenSession = React.useCallback(
    (runView: AutomationRunView) => {
      const raw = runsRawById.get(runView.id);
      const session = raw?.session;
      if (!session) return;
      if (session.id > 0) {
        useChatTabsStore.getState().openSession(session.id);
        navigate("/chat");
        return;
      }
      if (session.conversationId && session.deviceFingerprint) {
        useChatTabsStore.getState().openPeerTab({
          fingerprint: session.deviceFingerprint,
          conversationId: session.conversationId,
          title: session.title || selectedItem?.name || "",
          deviceName:
            session.deviceName || selectedItem?.executionDevice?.name || "",
        });
        navigate("/chat");
      }
    },
    [navigate, runsRawById, selectedItem],
  );

  const isCurrentExecDevice = React.useMemo(
    () => resolveIsCurrentExecDevice(draft, selectedItem, execDevices),
    [draft, execDevices, selectedItem],
  );

  const execDeviceName = React.useMemo(
    () => resolveExecDeviceName(draft, selectedItem, execDevices),
    [draft, execDevices, selectedItem],
  );

  const handleDryRun = React.useCallback(async () => {
    if (!draft?.source?.enabled || !isCurrentExecDevice) return;
    const reqId = ++dryRunReqRef.current;
    const targetId = creating ? 0 : (selectedId ?? 0);
    setDryRunRunning(true);
    try {
      const res = await DryRunAutomation(
        automation_svc.DryRunRequest.createFrom({
          automationId: targetId,
          draft: draftToSaveRequest(draft, {
            id: targetId,
            enabled: selectedEnabled,
          }),
        }),
      );
      if (reqId !== dryRunReqRef.current) return;
      setDryRunResult(dryRunResultToView(res));
    } catch (err) {
      if (reqId !== dryRunReqRef.current) return;
      toastFailure(t("automations.toast.dryRunFailed"), err);
    } finally {
      if (reqId === dryRunReqRef.current) {
        setDryRunRunning(false);
      }
    }
  }, [creating, draft, isCurrentExecDevice, selectedEnabled, selectedId, t]);

  const dryRunPort = React.useMemo<AutomationDryRunPort>(
    () => ({
      available: isCurrentExecDevice,
      unavailableReason: isCurrentExecDevice
        ? undefined
        : execDeviceName
          ? t("automations.dryRun.notExecDevice", { device: execDeviceName })
          : t("automations.dryRun.notExecDeviceGeneric"),
      running: dryRunRunning,
      result: dryRunResult,
      onRun: handleDryRun,
    }),
    [
      dryRunResult,
      dryRunRunning,
      execDeviceName,
      handleDryRun,
      isCurrentExecDevice,
      t,
    ],
  );

  const handleRegenerateWebhook = React.useCallback(async () => {
    if (selectedId === null) return;
    const targetId = selectedId;
    setWebhookState((prev) => ({ ...prev, busy: true }));
    try {
      const hook = await RotateAutomationWebhook(targetId);
      if (selectedIdRef.current !== targetId || creatingRef.current) return;
      setWebhookState({
        status: "ready",
        url: hook?.url ?? "",
        hasSecret: Boolean(hook?.hasSecret),
        busy: false,
      });
      toast.success(t("automations.toast.webhookRotated"));
    } catch (err) {
      if (selectedIdRef.current !== targetId || creatingRef.current) return;
      setWebhookState((prev) => ({ ...prev, busy: false }));
      toastFailure(t("automations.toast.webhookRotateFailed"), err);
    }
  }, [selectedId, t]);

  const handleSetWebhookSecret = React.useCallback(
    async (secret: string) => {
      if (selectedId === null) return;
      const targetId = selectedId;
      setWebhookState((prev) => ({ ...prev, busy: true }));
      try {
        const hook = await SetAutomationWebhookSecret(targetId, secret);
        if (selectedIdRef.current !== targetId || creatingRef.current) return;
        setWebhookState({
          status: "ready",
          url: hook?.url ?? "",
          hasSecret: Boolean(hook?.hasSecret),
          busy: false,
        });
        toast.success(
          secret
            ? t("automations.toast.webhookSecretSaved")
            : t("automations.toast.webhookSecretCleared"),
        );
      } catch (err) {
        if (selectedIdRef.current !== targetId || creatingRef.current) return;
        setWebhookState((prev) => ({ ...prev, busy: false }));
        toastFailure(t("automations.toast.webhookSecretFailed"), err);
      }
    },
    [selectedId, t],
  );

  const webhookPort = React.useMemo<AutomationWebhookPort>(() => {
    if (!loggedIn) {
      return { status: "logged_out" };
    }
    if (creating || selectedId === null || !selectedWebhookEnabled) {
      return { status: "unsaved" };
    }
    return {
      status: webhookState.status,
      url: webhookState.url,
      hasSecret: webhookState.hasSecret,
      error: webhookState.error,
      busy: webhookState.busy,
      onRetry: () => {
        if (selectedId !== null) void loadWebhook(selectedId);
      },
      onRegenerate: handleRegenerateWebhook,
      onSetSecret: (secret: string) => handleSetWebhookSecret(secret),
      onClearSecret: () => handleSetWebhookSecret(""),
    };
  }, [
    creating,
    handleRegenerateWebhook,
    handleSetWebhookSecret,
    loadWebhook,
    loggedIn,
    selectedId,
    selectedWebhookEnabled,
    webhookState,
  ]);

  const automationViews = React.useMemo<AutomationView[]>(
    () => automations.map((item) => automationToView(item, agentByID)),
    [agentByID, automations],
  );

  const activeAutomation = React.useMemo<AutomationView | null>(() => {
    if (creating && draft) {
      return draftToPreviewView(draft, { execDevices, agentByID });
    }
    return null;
  }, [agentByID, creating, draft, execDevices]);

  const currentDeviceFingerprint = React.useMemo(
    () => execDevices?.find((d) => d.isCurrent)?.fingerprint ?? "",
    [execDevices],
  );
  const runsItems = React.useMemo(
    () =>
      runsRawList.map((item, idx) =>
        runItemToView(item, idx, currentDeviceFingerprint),
      ),
    [currentDeviceFingerprint, runsRawList],
  );
  const runsState = React.useMemo<AutomationRunsState>(
    () => ({
      status: runsStatus,
      items: runsItems,
      error: runsError,
      onRetry:
        selectedId !== null ? () => void loadRuns(selectedId) : undefined,
    }),
    [loadRuns, runsError, runsItems, runsStatus, selectedId],
  );

  const draftName = draft?.name || undefined;
  const discardConfirm = React.useMemo<AutomationDiscardConfirm | null>(() => {
    if (!pendingLeave) return null;
    return {
      open: true,
      name: draftName,
      onConfirm: () => {
        const next = pendingLeave;
        setPendingLeave(null);
        performLeave(next);
      },
      onCancel: () => setPendingLeave(null),
    };
  }, [draftName, pendingLeave, performLeave]);

  const scheduleEnabled = draft?.schedule.enabled ?? false;
  const scheduleCron = draft?.schedule.cron ?? "";
  const cronValid = React.useMemo(() => {
    if (!scheduleEnabled) return true;
    return isValidCronExpression(scheduleCron);
  }, [scheduleCron, scheduleEnabled]);

  return {
    loadState,
    loadError,
    retryLoad,
    automations: automationViews,
    selectedId: selectedId !== null ? String(selectedId) : null,
    selectedItem,
    activeAutomation,
    draft,
    setDraft: handleDraftChange,
    fieldErrors,
    tab,
    setTab,
    query,
    setQuery,
    dirty,
    saving,
    busy,
    running,
    execDevices,
    interpreters,
    isCurrentExecDevice,
    cronValid,
    runsState,
    webhookPort,
    dryRunPort,
    discardConfirm,
    onCreate: handleCreate,
    onSelect: handleSelect,
    onSave: () => void save(),
    onRunNow: () => void handleRunNow(),
    onToggle: (id: string, nextEnabled: boolean) =>
      void handleToggle(id, nextEnabled),
    onDelete: (id: string) => void handleDelete(id),
    onOpenSession: handleOpenSession,
  };
}
