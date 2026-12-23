import {
  AUTOMATION_RUN_STATUSES,
  AUTOMATION_TRIGGERS,
  type AutomationAgentIdentity,
  type AutomationDraft,
  type AutomationDryRunResult,
  type AutomationEditorField,
  type AutomationExecDeviceView,
  type AutomationFieldErrors,
  type AutomationInterpreterOption,
  type AutomationRunStatus,
  type AutomationRunView,
  type AutomationSourceDraft,
  type AutomationTrigger,
  type AutomationView,
} from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import { classifyAppError, errorText, parseCodedError } from "@/lib/app-error";

import { automation_svc } from "../../../wailsjs/go/models";

/** 未保存的新建草稿在详情区展示时用的临时标识（绝不放进左侧列表）。 */
export const DRAFT_AUTOMATION_ID = "__draft__";

const VALID_RUN_STATUSES = new Set<string>(AUTOMATION_RUN_STATUSES);
const VALID_TRIGGERS = new Set<string>(AUTOMATION_TRIGGERS);

/**
 * 后端自动化校验错误码 → 编辑器字段名。
 * 数值出处：`internal/pkg/code/code.go`（稳定 wire 码）。
 */
const FIELD_BY_ERROR_CODE: Readonly<Record<number, AutomationEditorField>> = {
  16014: "name", // AutomationNameRequired
  16015: "name", // AutomationNameDuplicated
  16016: "agent", // AutomationAgentRequired
  16017: "prompt", // AutomationPromptRequired
  16018: "cron", // AutomationInvalidSchedule
  16019: "timezone", // AutomationInvalidTimezone
  16020: "interpreter", // AutomationInvalidInterpreter
  16021: "script", // AutomationScriptRequired
  16022: "env", // AutomationInvalidEnv
  16024: "agent", // AutomationAgentNotFound
  16026: "execDevice", // AutomationExecutionDeviceInvalid
  16046: "permissionMode", // AutomationDispatchPermissionModeUnsupported
};

/** 编码模型目标字符串：供应商 key 在前，模型 key 在后（与后端 overridesOf 对齐）。 */
export function encodeModelTarget(
  providerKey?: string,
  modelKey?: string,
): string {
  const provider = (providerKey ?? "").trim();
  const model = (modelKey ?? "").trim();
  if (!provider) return "";
  return model ? `${provider}/${model}` : provider;
}

/** 解码模型目标字符串为供应商 key 与模型 key（按首个 `/` 拆，允许模型名自带 `/`）。 */
export function decodeModelTarget(modelTarget: string): {
  providerKey: string;
  modelKey: string;
} {
  const raw = modelTarget.trim();
  if (!raw) return { providerKey: "", modelKey: "" };
  const slash = raw.indexOf("/");
  if (slash === -1) return { providerKey: raw, modelKey: "" };
  return {
    providerKey: raw.slice(0, slash),
    modelKey: raw.slice(slash + 1),
  };
}

/** 取本机 IANA 时区，取不到时退回 Asia/Shanghai。 */
export function resolveDefaultTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (tz && tz.trim().length > 0) return tz;
  } catch {
    // 某些精简运行环境可能不提供时区。
  }
  return "Asia/Shanghai";
}

export function createEmptyDraft(opts: {
  defaultAgentId: number | null;
  defaultProjectId?: number | null;
  defaultExecDeviceFingerprint?: string;
}): AutomationDraft {
  return {
    name: "",
    execDeviceFingerprint: opts.defaultExecDeviceFingerprint ?? "",
    schedule: {
      enabled: true,
      cron: "0 9 * * 1-5",
      timezone: resolveDefaultTimezone(),
    },
    webhookEnabled: false,
    source: null,
    projectId: opts.defaultProjectId ?? null,
    agentId: opts.defaultAgentId,
    engineProfileId: null,
    deviceFingerprint: "",
    modelTarget: "",
    permissionMode: "",
    prompt: "",
  };
}

const EMPTY_SOURCE: AutomationSourceDraft = {
  enabled: false,
  interpreter: "",
  commandPath: "",
  script: "",
  env: [],
};

export function automationToDraft(
  item: automation_svc.AutomationItem,
): AutomationDraft {
  const rawSource = item.source;
  const hasSource =
    rawSource != null &&
    (Boolean(rawSource.enabled) ||
      Boolean(rawSource.interpreter) ||
      Boolean(rawSource.interpreterPath) ||
      Boolean(rawSource.script) ||
      (rawSource.env?.length ?? 0) > 0);
  const source: AutomationSourceDraft | null = hasSource
    ? {
        enabled: Boolean(rawSource.enabled),
        interpreter: rawSource.enabled
          ? rawSource.interpreter || "bash"
          : (rawSource.interpreter ?? ""),
        commandPath: rawSource.interpreterPath ?? "",
        script: rawSource.script ?? "",
        env: (rawSource.env ?? []).map((row) => ({
          key: row.key,
          value: row.value,
          secret: Boolean(row.secret),
          missing: Boolean(row.missing),
        })),
      }
    : null;
  return {
    name: item.name ?? "",
    execDeviceFingerprint: item.executionDevice?.fingerprint ?? "",
    schedule: {
      enabled: Boolean(item.schedule?.enabled),
      cron: item.schedule?.cron ?? "",
      timezone: item.schedule?.timezone || resolveDefaultTimezone(),
    },
    webhookEnabled: Boolean(item.webhookEnabled),
    source,
    projectId: item.action?.projectId > 0 ? item.action.projectId : null,
    agentId: item.action?.agentId > 0 ? item.action.agentId : null,
    engineProfileId:
      item.action?.engineProfileId > 0 ? item.action.engineProfileId : null,
    deviceFingerprint: item.action?.deviceFingerprint ?? "",
    modelTarget: encodeModelTarget(
      item.action?.llmProviderKey,
      item.action?.llmModelKey,
    ),
    permissionMode: item.action?.permissionMode ?? "",
    prompt: item.action?.prompt ?? "",
  };
}

export function draftToSaveRequest(
  draft: AutomationDraft,
  meta: { id: number; enabled: boolean },
): automation_svc.SaveAutomationRequest {
  const { providerKey, modelKey } = decodeModelTarget(draft.modelTarget);
  return automation_svc.SaveAutomationRequest.createFrom({
    id: meta.id,
    name: draft.name,
    enabled: meta.enabled,
    executionDeviceFingerprint: draft.execDeviceFingerprint,
    schedule: {
      enabled: draft.schedule.enabled,
      cron: draft.schedule.cron,
      timezone: draft.schedule.timezone,
    },
    webhookEnabled: draft.webhookEnabled,
    source: draft.source
      ? {
          enabled: draft.source.enabled,
          interpreter: draft.source.interpreter,
          interpreterPath: draft.source.commandPath,
          script: draft.source.script,
          env: draft.source.env.map((row) => ({
            key: row.key,
            value: row.value,
            secret: Boolean(row.secret),
          })),
        }
      : {
          enabled: false,
          interpreter: "",
          interpreterPath: "",
          script: "",
          env: [],
        },
    action: {
      projectId: draft.projectId ?? 0,
      agentId: draft.agentId ?? 0,
      engineProfileId: draft.engineProfileId ?? 0,
      deviceFingerprint: draft.deviceFingerprint,
      llmProviderKey: providerKey,
      llmModelKey: modelKey,
      permissionMode: draft.permissionMode,
      prompt: draft.prompt,
    },
  });
}

/** 两份草稿内容逐字段相等：决定当前是否处于未保存的脏态。 */
export function draftsEqual(a: AutomationDraft, b: AutomationDraft): boolean {
  if (
    a.name !== b.name ||
    a.execDeviceFingerprint !== b.execDeviceFingerprint ||
    a.schedule.enabled !== b.schedule.enabled ||
    a.schedule.cron !== b.schedule.cron ||
    a.schedule.timezone !== b.schedule.timezone ||
    a.webhookEnabled !== b.webhookEnabled ||
    a.projectId !== b.projectId ||
    a.agentId !== b.agentId ||
    a.engineProfileId !== b.engineProfileId ||
    a.deviceFingerprint !== b.deviceFingerprint ||
    a.modelTarget !== b.modelTarget ||
    a.permissionMode !== b.permissionMode ||
    a.prompt !== b.prompt
  ) {
    return false;
  }
  const srcA = a.source ?? EMPTY_SOURCE;
  const srcB = b.source ?? EMPTY_SOURCE;
  return (
    srcA.enabled === srcB.enabled &&
    srcA.interpreter === srcB.interpreter &&
    srcA.commandPath === srcB.commandPath &&
    srcA.script === srcB.script &&
    srcA.env.length === srcB.env.length &&
    srcA.env.every((row, index) => {
      const other = srcB.env[index];
      return (
        row.key === other.key &&
        row.value === other.value &&
        Boolean(row.secret) === Boolean(other.secret)
      );
    })
  );
}

function toAgentIdentity(
  agentId: number | null | undefined,
  agentByID: ReadonlyMap<number, AgentSlim>,
): AutomationAgentIdentity | null {
  if (!agentId || agentId <= 0) return null;
  const agent = agentByID.get(agentId);
  if (!agent) return null;
  return {
    id: String(agent.id),
    name: agent.name,
    color: agent.avatarColor,
    iconKey: agent.avatarIcon,
    avatarDataUrl: agent.avatarDataUrl,
  };
}

function normalizeRunStatus(raw: string | undefined): AutomationRunStatus {
  if (raw && VALID_RUN_STATUSES.has(raw)) {
    return raw as AutomationRunStatus;
  }
  return "failed";
}

function normalizeTrigger(raw: string | undefined): AutomationTrigger {
  if (raw && VALID_TRIGGERS.has(raw)) {
    return raw as AutomationTrigger;
  }
  return "manual";
}

export function automationToView(
  item: automation_svc.AutomationItem,
  agentByID: ReadonlyMap<number, AgentSlim>,
): AutomationView {
  const execDevice = item.executionDevice;
  return {
    id: String(item.id),
    name: item.name,
    enabled: Boolean(item.enabled),
    // 设备清单没读到时不声称任何设备信息（名字未知不等于已移除）；读到了而名字为空才是
    // 「那台机器已从账号移除」，界面据此明说。指纹与「是不是本机」不受影响（见 automationToDraft）。
    execDevice:
      execDevice && execDevice.nameKnown
        ? {
            fingerprint: execDevice.fingerprint,
            name: execDevice.name,
            online: Boolean(execDevice.online),
            isCurrent: Boolean(execDevice.isCurrent),
          }
        : null,
    schedule: {
      enabled: Boolean(item.schedule?.enabled),
      cron: item.schedule?.cron ?? "",
      timezone: item.schedule?.timezone ?? "",
      nextRunAt: item.nextRunAt ?? 0,
    },
    webhookEnabled: Boolean(item.webhookEnabled),
    source: item.source?.enabled
      ? {
          enabled: true,
          interpreter: item.source.interpreter,
          lastCheckedAt: item.lastCheckedAt ?? 0,
        }
      : { enabled: false },
    agent: toAgentIdentity(item.action?.agentId, agentByID),
    lastRun: item.lastRun
      ? {
          status: normalizeRunStatus(item.lastRun.status),
          at: item.lastRun.at,
        }
      : null,
  };
}

export function draftToPreviewView(
  draft: AutomationDraft,
  opts: {
    execDevices: AutomationExecDeviceView[] | null;
    agentByID: ReadonlyMap<number, AgentSlim>;
  },
): AutomationView {
  const fingerprint = draft.execDeviceFingerprint.trim();
  let execDevice: AutomationExecDeviceView | null = null;
  if (opts.execDevices !== null) {
    if (fingerprint) {
      // 清单里找不到就是已移除：不能退化成「本机」。
      execDevice = opts.execDevices.find(
        (device) => device.fingerprint === fingerprint,
      ) ?? { fingerprint, name: "", online: false, isCurrent: false };
    } else {
      execDevice = opts.execDevices.find((device) => device.isCurrent) ?? null;
    }
  }
  return {
    id: DRAFT_AUTOMATION_ID,
    name: draft.name,
    enabled: true,
    execDevice,
    schedule: {
      enabled: draft.schedule.enabled,
      cron: draft.schedule.cron,
      timezone: draft.schedule.timezone,
      nextRunAt: 0,
    },
    webhookEnabled: draft.webhookEnabled,
    source: draft.source?.enabled
      ? { enabled: true, interpreter: draft.source.interpreter }
      : { enabled: false },
    agent: toAgentIdentity(draft.agentId, opts.agentByID),
    lastRun: null,
  };
}

/** 跨端运行记录在 server 上没有本机自增 id（为 0），按触发时刻 + 会话标识拼稳定键。 */
export function runItemId(
  item: automation_svc.AutomationRunItem,
  index: number,
): string {
  if (item.id > 0) return String(item.id);
  return `remote:${item.firedAt}:${item.session?.conversationId || index}`;
}

export function runItemToView(
  item: automation_svc.AutomationRunItem,
  index: number,
  currentDeviceFingerprint?: string,
): AutomationRunView {
  const session = item.session;
  const openable = Boolean(
    session &&
    (session.id > 0 || (session.conversationId && session.deviceFingerprint)),
  );
  const isLocalDevice = Boolean(
    session &&
    session.id > 0 &&
    !session.deviceName &&
    (!currentDeviceFingerprint ||
      !session.deviceFingerprint ||
      session.deviceFingerprint === currentDeviceFingerprint),
  );
  return {
    id: runItemId(item, index),
    status: normalizeRunStatus(item.status),
    trigger: normalizeTrigger(item.trigger),
    firedAt: item.firedAt,
    durationMs: item.durationMs ?? 0,
    itemCount: item.itemCount ?? item.items?.length ?? 0,
    items: (item.items ?? []).map((entry) => ({
      title: entry.title,
      dedupeKey: entry.dedupeKey ?? "",
    })),
    prompt: item.prompt ?? "",
    reason: item.reason ?? "",
    session: session
      ? {
          title: session.title ?? "",
          deviceName: session.deviceName ?? "",
          isLocalDevice,
          openable,
        }
      : null,
  };
}

export function dryRunResultToView(
  res: automation_svc.DryRunResult,
): AutomationDryRunResult {
  return {
    ok: !res.failed,
    exitCode: res.exitCode,
    durationMs: res.durationMs,
    items: (res.items ?? []).map((item) => ({
      title: item.title,
      dedupeKey: item.dedupeKey ?? "",
      isNew: !item.seen,
    })),
    prompt: res.prompt ?? "",
    timedOut: Boolean(res.timedOut),
    stderr: res.stderr || undefined,
    stdout: res.stdout || undefined,
    parseError: res.parseError || undefined,
    error: res.failed ? res.reason || undefined : undefined,
  };
}

export function toInterpreterOptions(
  list: automation_svc.InterpreterOption[] | null | undefined,
): AutomationInterpreterOption[] {
  return (list ?? []).map((opt) => ({
    key: opt.key,
    path: opt.path,
    installed: Boolean(opt.installed),
  }));
}

export function mapAutomationSaveError(
  err: unknown,
  fallbackMessage: string,
): AutomationFieldErrors {
  const raw = errorText(err).trim();
  const coded = parseCodedError(raw);
  const classified = classifyAppError(err);
  const text = classified.message || classified.detail || fallbackMessage;
  if (coded) {
    const field = FIELD_BY_ERROR_CODE[coded.code];
    if (field) {
      return { [field]: text };
    }
  }
  return { form: text };
}

/**
 * 判断当前草稿 / 选中项的执行设备是不是本机。
 * 未登录时 execDevices 为 null，执行设备永远是本机。
 */
export function resolveIsCurrentExecDevice(
  draft: AutomationDraft | null,
  selected: automation_svc.AutomationItem | null,
  execDevices: AutomationExecDeviceView[] | null,
): boolean {
  const fp =
    draft?.execDeviceFingerprint ??
    selected?.executionDevice?.fingerprint ??
    "";
  if (!fp) return true;
  const matched = execDevices?.find((device) => device.fingerprint === fp);
  if (matched) return matched.isCurrent;
  if (selected?.executionDevice?.fingerprint === fp) {
    // 设备清单未知时仍以后端对这条自动化的判断为准：名字未知不代表它就是本机。
    return Boolean(selected.executionDevice.isCurrent);
  }
  // 清单未知（未登录或读取失败）且没有别的线索：按「未登录 = 本机」处理。
  return execDevices === null;
}

export function resolveExecDeviceName(
  draft: AutomationDraft | null,
  selected: automation_svc.AutomationItem | null,
  execDevices: AutomationExecDeviceView[] | null,
): string | undefined {
  const fp =
    draft?.execDeviceFingerprint ??
    selected?.executionDevice?.fingerprint ??
    "";
  if (!fp) {
    return (
      execDevices?.find((device) => device.isCurrent)?.name ??
      selected?.executionDevice?.name
    );
  }
  return (
    execDevices?.find((device) => device.fingerprint === fp)?.name ??
    (selected?.executionDevice?.fingerprint === fp
      ? selected.executionDevice.name
      : undefined)
  );
}

// ── 5 段 cron 表达式即时格式校验（用于编辑态副标题提示；权威校验仍在后端） ──

const MONTH_NAMES: Readonly<Record<string, number>> = {
  jan: 1,
  feb: 2,
  mar: 3,
  apr: 4,
  may: 5,
  jun: 6,
  jul: 7,
  aug: 8,
  sep: 9,
  oct: 10,
  nov: 11,
  dec: 12,
};

const DOW_NAMES: Readonly<Record<string, number>> = {
  sun: 0,
  mon: 1,
  tue: 2,
  wed: 3,
  thu: 4,
  fri: 5,
  sat: 6,
};

const MAX_DAYS_BY_MONTH: readonly number[] = [
  0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31,
];

function parseCronToken(
  token: string,
  min: number,
  max: number,
  names?: Readonly<Record<string, number>>,
): number | null {
  const lower = token.toLowerCase();
  if (names && lower in names) return names[lower];
  if (!/^\d+$/.test(token)) return null;
  const n = Number(token);
  return n >= min && n <= max ? n : null;
}

function expandCronField(
  field: string,
  min: number,
  max: number,
  names?: Readonly<Record<string, number>>,
): Set<number> | null {
  const values = new Set<number>();
  const parts = field.split(",");
  for (const part of parts) {
    if (!part) return null;
    const stepSplit = part.split("/");
    if (stepSplit.length > 2) return null;
    const [rangePart, stepStr] = stepSplit;
    let step = 1;
    if (stepStr !== undefined) {
      if (!/^\d+$/.test(stepStr)) return null;
      step = Number(stepStr);
      if (step <= 0) return null;
    }

    let start: number;
    let end: number;
    if (rangePart === "*" || rangePart === "?") {
      start = min;
      end = max;
    } else if (rangePart.includes("-")) {
      const bounds = rangePart.split("-");
      if (bounds.length !== 2) return null;
      const a = parseCronToken(bounds[0], min, max, names);
      const b = parseCronToken(bounds[1], min, max, names);
      if (a === null || b === null || a > b) return null;
      start = a;
      end = b;
    } else {
      const single = parseCronToken(rangePart, min, max, names);
      if (single === null) return null;
      start = single;
      end = stepStr !== undefined ? max : single;
    }

    for (let v = start; v <= end; v += step) {
      values.add(v);
    }
  }
  return values.size > 0 ? values : null;
}

/** 校验 5 段（分 时 日 月 周）cron 表达式，与后端 robfig/cron/v3 规则保持一致。 */
export function isValidCronExpression(expr: string): boolean {
  const trimmed = expr.trim();
  if (!trimmed) return false;
  const fields = trimmed.split(/\s+/);
  if (fields.length !== 5) return false;
  const minute = expandCronField(fields[0], 0, 59);
  const hour = expandCronField(fields[1], 0, 23);
  const dom = expandCronField(fields[2], 1, 31);
  const month = expandCronField(fields[3], 1, 12, MONTH_NAMES);
  const dow = expandCronField(fields[4], 0, 6, DOW_NAMES);
  if (!minute || !hour || !dom || !month || !dow) return false;

  // 至少存在一个「月 + 日」真实存在的组合（排除 2 月 30 日这类永不触发的表达式）。
  for (const m of month) {
    const maxDay = MAX_DAYS_BY_MONTH[m];
    for (const d of dom) {
      if (d <= maxDay) return true;
    }
  }
  return false;
}
