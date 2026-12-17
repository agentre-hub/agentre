import * as React from "react";
import { KeyRound } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import { Input } from "../ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { Skeleton } from "../ui/skeleton";
import { StatusMark, type StatusMarkState } from "../ui/status-mark";
import { Switch } from "../ui/switch";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import { formatPermissionList } from "../plugins/format";
import type {
  AppAgentOption,
  AppStartedSessionView,
  AppView,
  AppsPort,
} from "./types";

function statusMarkForSession(
  state?: AppStartedSessionView["state"],
): StatusMarkState | null {
  switch (state) {
    case "running":
      return "running";
    case "waiting":
      return "unknown";
    case "done":
      return "done";
    case "failed":
      return "failed";
    case "stopped":
      return "stopped";
    default:
      return null;
  }
}

export interface AppSettingsTabProps {
  app: AppView;
  agents: AppAgentOption[];
  port: AppsPort;
  /** 页签切回可见时在后台静默刷新并保留已加载的会话列表。 */
  active?: boolean;
  /** 宿主外部刷新信号，变化时静默重新拉取会话列表。 */
  refreshKey?: number;
  onAppChanged: (updated: AppView, announcement?: string) => void;
  onOpenSecrets: (fieldKey?: string) => void;
  onOpenAgentAccess: () => void;
}

/**
 * 程序应用的「设置」页签：
 * - 开机自动运行；
 * - 清单配置项与密钥（后台刷新保留正在输入的非密钥草稿，密钥仅显示状态不回填值）；
 * - 使用 agent 授权开关、可选 agent 列表、未登录设备提示、以及它发起过的会话列表；
 * - 来源与权限信息（权限标识映射为可读文案）。
 */
export function AppSettingsTab({
  app,
  agents,
  port,
  active = true,
  refreshKey = 0,
  onAppChanged,
  onOpenSecrets,
  onOpenAgentAccess,
}: AppSettingsTabProps) {
  const { t } = useUiTranslation();
  const deviceOnline = app.deviceOnline !== false;

  const configFields = React.useMemo(
    () => app.configFields ?? [],
    [app.configFields],
  );
  const nonSecretFields = React.useMemo(
    () => configFields.filter((f) => !f.secret),
    [configFields],
  );

  const [configDraft, setConfigDraft] = React.useState<Record<string, string>>(
    () => {
      const init: Record<string, string> = {};
      for (const field of nonSecretFields) {
        init[field.key] = app.config?.[field.key] ?? field.default ?? "";
      }
      return init;
    },
  );
  const [savingConfig, setSavingConfig] = React.useState(false);
  const [busyAutostart, setBusyAutostart] = React.useState(false);
  const [busyAgentAccess, setBusyAgentAccess] = React.useState(false);
  const [sectionError, setSectionError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  const [sessions, setSessions] = React.useState<AppStartedSessionView[]>(
    () => app.sessions ?? [],
  );
  const [sessionsState, setSessionsState] = React.useState<
    "loading" | "loaded" | "error"
  >(() => (app.sessions ? "loaded" : "loading"));

  // 后台刷新只同步用户未编辑过的字段，绝不打断输入或重置草稿。
  const touchedFieldsRef = React.useRef<Set<string>>(new Set());
  const sessionsSeqRef = React.useRef(0);
  const hasLoadedSessionsRef = React.useRef(Boolean(app.sessions));
  const sessionsAppIdRef = React.useRef(app.id);

  React.useEffect(() => {
    setConfigDraft((prev) => {
      let changed = false;
      const next: Record<string, string> = { ...prev };
      for (const field of nonSecretFields) {
        if (touchedFieldsRef.current.has(field.key)) continue;
        const serverVal = app.config?.[field.key] ?? field.default ?? "";
        if (next[field.key] !== serverVal) {
          next[field.key] = serverVal;
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [app.config, nonSecretFields]);

  const loadSessions = React.useCallback(async () => {
    if (!port.listAppSessions) return;
    const seq = ++sessionsSeqRef.current;
    if (!hasLoadedSessionsRef.current) {
      setSessionsState("loading");
    }
    try {
      const list = await port.listAppSessions(app.id);
      if (seq !== sessionsSeqRef.current) return;
      hasLoadedSessionsRef.current = true;
      setSessions(list);
      setSessionsState("loaded");
    } catch {
      if (seq !== sessionsSeqRef.current) return;
      // 已经加载出结果时刷新失败保留旧列表，避免把已有会话冲成报错或闪烁。
      if (!hasLoadedSessionsRef.current) {
        setSessionsState("error");
      }
    }
  }, [app.id, port]);

  React.useEffect(() => {
    if (sessionsAppIdRef.current !== app.id) {
      sessionsAppIdRef.current = app.id;
      hasLoadedSessionsRef.current = Boolean(app.sessions);
      setSessions(app.sessions ?? []);
      setSessionsState(app.sessions ? "loaded" : "loading");
    }
    if (!active || !port.listAppSessions) return;
    void loadSessions();
  }, [
    active,
    app.id,
    app.sessions,
    loadSessions,
    port.listAppSessions,
    refreshKey,
  ]);

  const updateDraftField = (key: string, value: string) => {
    touchedFieldsRef.current.add(key);
    setConfigDraft((prev) => ({
      ...prev,
      [key]: value,
    }));
  };

  const configDirty = React.useMemo(
    () =>
      nonSecretFields.some(
        (field) =>
          (configDraft[field.key] ?? "") !==
          (app.config?.[field.key] ?? field.default ?? ""),
      ),
    [configDraft, nonSecretFields, app.config],
  );

  const handleToggleAutostart = async (autostart: boolean) => {
    if (busyAutostart || !deviceOnline) return;
    setBusyAutostart(true);
    setSectionError(null);
    try {
      const updated = await port.updateApp(app.id, { autostart });
      onAppChanged(updated, t("apps.announcements.autostartUpdated"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    } finally {
      setBusyAutostart(false);
    }
  };

  const handleSaveConfig = async (event: React.FormEvent) => {
    event.preventDefault();
    if (savingConfig || !configDirty || !deviceOnline) return;
    setSavingConfig(true);
    setSectionError(null);
    try {
      const updated = await port.updateApp(app.id, {
        config: { ...configDraft },
      });
      touchedFieldsRef.current.clear();
      onAppChanged(updated, t("apps.announcements.configSaved"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    } finally {
      setSavingConfig(false);
    }
  };

  const agentAccess = app.agentAccess;
  const agentEnabled = Boolean(agentAccess?.enabled);
  const agentSyncIds = agentAccess?.agentSyncIds ?? [];
  const deviceUnauth = Boolean(agentAccess?.deviceUnauthenticated);

  const handleToggleAgentAccess = async (enabled: boolean) => {
    if (busyAgentAccess || !deviceOnline || deviceUnauth) return;
    // 开启时若尚未指定任何 agent，弹授权窗口让用户先勾选。
    if (enabled && agentSyncIds.length === 0) {
      onOpenAgentAccess();
      return;
    }
    setBusyAgentAccess(true);
    setSectionError(null);
    try {
      const updated = await port.updateApp(app.id, {
        agentAccess: { enabled, agentSyncIds },
      });
      onAppChanged(updated, t("apps.announcements.agentAccessUpdated"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    } finally {
      setBusyAgentAccess(false);
    }
  };

  const handleToggleAllowedAgent = async (syncId: string, checked: boolean) => {
    if (busyAgentAccess || !deviceOnline || deviceUnauth) return;
    const nextIds = checked
      ? Array.from(new Set([...agentSyncIds, syncId]))
      : agentSyncIds.filter((id) => id !== syncId);
    setBusyAgentAccess(true);
    setSectionError(null);
    try {
      const updated = await port.updateApp(app.id, {
        agentAccess: {
          enabled: nextIds.length > 0 ? agentEnabled : false,
          agentSyncIds: nextIds,
        },
      });
      onAppChanged(updated, t("apps.announcements.agentAccessUpdated"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    } finally {
      setBusyAgentAccess(false);
    }
  };

  const originText = React.useMemo(() => {
    const src = app.source;
    if (src.directory) {
      return `${t("apps.settings.sourceDirectory")} · ${src.directory}`;
    }
    if (src.sourceName) {
      return `${t("apps.settings.sourceMarket")} · ${src.sourceName}`;
    }
    switch (src.type) {
      case "market":
      case "index":
        return t("apps.settings.sourceMarket");
      case "directory":
        return t("apps.settings.sourceDirectory");
      case "agent":
        return t("apps.settings.sourceAgent");
      case "file":
        return t("apps.settings.sourceFile");
      case "git":
        // 只有仓库地址可说，由下面的链接展示。
        return src.url ? "" : src.type;
    }
  }, [app.source, t]);

  const originUrl =
    app.source.url && /^https?:\/\//i.test(app.source.url)
      ? app.source.url
      : undefined;

  const showAgentSection =
    Boolean(app.usesAgents) || Boolean(app.agentAccess) || sessions.length > 0;

  return (
    <div className="flex flex-col gap-6">
      {sectionError ? (
        <div
          role="alert"
          className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
        >
          <PluginErrorText
            code={sectionError.code}
            raw={sectionError.raw}
            subject="app"
          />
        </div>
      ) : null}

      <section className="flex flex-col gap-2">
        <h2 className="text-xs font-semibold text-foreground">
          {t("apps.settings.runtimeHeading")}
        </h2>
        <div className="rounded-lg bg-field-fill p-1">
          <label
            className={cn(
              "flex min-h-11 items-center justify-between gap-3 px-2.5 text-xs",
              deviceOnline
                ? "cursor-pointer text-foreground"
                : "cursor-not-allowed text-muted-foreground",
            )}
          >
            <span>{t("apps.settings.autostart")}</span>
            <Switch
              checked={Boolean(app.autostart)}
              disabled={!deviceOnline || busyAutostart}
              aria-label={t("apps.settings.autostart")}
              onCheckedChange={(checked) => void handleToggleAutostart(checked)}
            />
          </label>
        </div>
      </section>

      {configFields.length > 0 ? (
        <section className="flex flex-col gap-2">
          <h2 className="text-xs font-semibold text-foreground">
            {t("apps.settings.configHeading")}
          </h2>
          <form
            onSubmit={handleSaveConfig}
            className="flex flex-col gap-3 rounded-lg bg-field-fill p-3.5"
          >
            {configFields.map((field) => {
              if (field.secret) {
                const isSet = (app.secretsSet ?? []).includes(field.key);
                return (
                  <div
                    key={field.key}
                    className="grid grid-cols-1 items-center gap-2 sm:grid-cols-[10rem_1fr] sm:gap-3"
                  >
                    <div>
                      <div className="text-xs font-medium text-foreground">
                        {field.title}
                        {field.required ? (
                          <span className="ml-1 text-destructive-text">*</span>
                        ) : null}
                      </div>
                      {field.description ? (
                        <div className="text-2xs text-muted-foreground">
                          {field.description}
                        </div>
                      ) : null}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                      <KeyRound
                        className="size-3.5 shrink-0"
                        aria-hidden="true"
                      />
                      <span className="min-w-0 flex-1 truncate">
                        {isSet
                          ? t("apps.settings.secretSaved")
                          : t("apps.settings.secretNotSet")}
                      </span>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="h-7 shrink-0 text-xs"
                        disabled={!deviceOnline}
                        onClick={() => onOpenSecrets(field.key)}
                      >
                        {isSet
                          ? t("apps.actions.replace")
                          : t("apps.actions.fill")}
                      </Button>
                    </div>
                  </div>
                );
              }

              const value = configDraft[field.key] ?? "";
              return (
                <div
                  key={field.key}
                  className="grid grid-cols-1 items-center gap-2 sm:grid-cols-[10rem_1fr] sm:gap-3"
                >
                  <div>
                    <label
                      htmlFor={`app-cfg-${field.key}`}
                      className="text-xs font-medium text-foreground"
                    >
                      {field.title}
                      {field.required ? (
                        <span className="ml-1 text-destructive-text">*</span>
                      ) : null}
                    </label>
                    {field.description ? (
                      <div className="text-2xs text-muted-foreground">
                        {field.description}
                      </div>
                    ) : null}
                  </div>
                  <div>
                    {field.type === "boolean" ? (
                      <Switch
                        id={`app-cfg-${field.key}`}
                        aria-label={field.title}
                        disabled={!deviceOnline}
                        checked={value === "true"}
                        onCheckedChange={(checked) =>
                          updateDraftField(
                            field.key,
                            checked ? "true" : "false",
                          )
                        }
                      />
                    ) : field.type === "select" &&
                      field.options &&
                      field.options.length > 0 ? (
                      <Select
                        value={value}
                        disabled={!deviceOnline}
                        onValueChange={(next) =>
                          updateDraftField(field.key, next)
                        }
                      >
                        <SelectTrigger
                          id={`app-cfg-${field.key}`}
                          size="sm"
                          className="h-8 w-full text-xs"
                          aria-label={field.title}
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {field.options.map((opt) => (
                            <SelectItem key={opt} value={opt}>
                              {opt}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    ) : (
                      <Input
                        id={`app-cfg-${field.key}`}
                        type={field.type === "number" ? "number" : "text"}
                        disabled={!deviceOnline}
                        value={value}
                        onChange={(e) =>
                          updateDraftField(field.key, e.target.value)
                        }
                        className="h-8 text-xs"
                        aria-label={field.title}
                      />
                    )}
                  </div>
                </div>
              );
            })}

            {nonSecretFields.length > 0 ? (
              <div className="flex justify-end pt-1">
                <Button
                  type="submit"
                  size="sm"
                  disabled={!deviceOnline || !configDirty || savingConfig}
                >
                  {savingConfig
                    ? t("common.saving")
                    : t("apps.settings.saveConfig")}
                </Button>
              </div>
            ) : null}
          </form>
        </section>
      ) : null}

      {showAgentSection ? (
        <section className="flex flex-col gap-3">
          <h2 className="text-xs font-semibold text-foreground">
            {t("apps.settings.agentHeading")}
          </h2>

          <div className="flex flex-col gap-2 rounded-lg bg-field-fill p-1">
            <label
              className={cn(
                "flex min-h-11 items-center justify-between gap-3 px-2.5 text-xs font-medium",
                deviceOnline && !deviceUnauth
                  ? "cursor-pointer text-foreground"
                  : "cursor-not-allowed text-muted-foreground",
              )}
            >
              <span>{t("apps.settings.allowAgent")}</span>
              <Switch
                checked={agentEnabled && !deviceUnauth}
                disabled={!deviceOnline || deviceUnauth || busyAgentAccess}
                aria-label={t("apps.settings.allowAgent")}
                onCheckedChange={(checked) =>
                  void handleToggleAgentAccess(checked)
                }
              />
            </label>

            {deviceUnauth ? (
              <p className="px-2.5 pb-2.5 text-2xs text-muted-foreground">
                {t("apps.settings.deviceUnauthenticated")}
              </p>
            ) : agentEnabled ? (
              <div className="flex flex-col gap-1 px-1 pt-1 pb-1">
                <span className="px-1.5 text-2xs text-muted-foreground">
                  {t("apps.settings.allowedAgents")}
                </span>
                {agents.length === 0 ? (
                  <p className="px-1.5 py-3 text-xs text-muted-foreground">
                    {t("apps.settings.noAgents")}
                  </p>
                ) : (
                  <div className="grid grid-cols-1 gap-0.5 sm:grid-cols-2">
                    {agents.map((agent) => {
                      const checked = agentSyncIds.includes(agent.syncId);
                      return (
                        <label
                          key={agent.syncId}
                          className={cn(
                            "flex min-h-9 items-center gap-2 rounded-md px-2 py-1 text-xs",
                            deviceOnline
                              ? "cursor-pointer text-foreground hover:bg-field-fill-hover"
                              : "cursor-not-allowed text-muted-foreground",
                          )}
                        >
                          <Checkbox
                            disabled={!deviceOnline || busyAgentAccess}
                            checked={checked}
                            onCheckedChange={(v) =>
                              void handleToggleAllowedAgent(
                                agent.syncId,
                                v === true,
                              )
                            }
                          />
                          <AgentAvatar
                            size="sm"
                            name={agent.name}
                            color={agent.avatarColor}
                            avatarDataUrl={agent.avatarDataUrl}
                            iconKey={agent.iconKey}
                            className="size-5"
                          />
                          <span className="truncate">{agent.name}</span>
                        </label>
                      );
                    })}
                  </div>
                )}
              </div>
            ) : null}
          </div>

          {port.listAppSessions ? (
            <div className="flex flex-col gap-2">
              <h3 className="text-xs font-semibold text-foreground">
                {t("apps.settings.sessionsHeading")}
              </h3>
              {sessionsState === "loading" ? (
                <div
                  aria-busy="true"
                  className="flex flex-col gap-2 rounded-lg bg-field-fill p-3.5"
                >
                  <Skeleton className="h-4 w-3/4" />
                  <Skeleton className="h-4 w-1/2" />
                </div>
              ) : sessionsState === "error" ? (
                <div
                  role="alert"
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-destructive-soft px-3 py-2.5 text-xs text-destructive-text"
                >
                  <span>{t("apps.settings.sessionsLoadFailed")}</span>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 shrink-0 text-xs"
                    onClick={() => void loadSessions()}
                  >
                    {t("apps.actions.retry")}
                  </Button>
                </div>
              ) : sessions.length === 0 ? (
                <p className="rounded-lg bg-field-fill px-3.5 py-4 text-xs text-muted-foreground">
                  {t("apps.settings.noSessions")}
                </p>
              ) : (
                <div className="flex flex-col rounded-lg bg-field-fill p-1">
                  {sessions.map((session) => {
                    const mark = statusMarkForSession(session.state);
                    const matchedAgent = agents.find(
                      (a) => a.syncId === session.agentSyncId,
                    );
                    const agentLabel = session.agentName ?? matchedAgent?.name;
                    return (
                      <button
                        key={session.conversationId}
                        type="button"
                        disabled={!port.openSession}
                        onClick={() =>
                          port.openSession?.(session.conversationId)
                        }
                        className={cn(
                          "flex min-h-10 w-full flex-wrap items-center gap-x-2.5 gap-y-1 rounded-md px-2.5 py-2 text-left text-xs transition-colors focus-visible:focus-outline",
                          port.openSession
                            ? "cursor-pointer hover:bg-field-fill-hover"
                            : "cursor-default",
                        )}
                      >
                        {matchedAgent || agentLabel ? (
                          <AgentAvatar
                            size="sm"
                            name={agentLabel ?? "?"}
                            color={matchedAgent?.avatarColor}
                            avatarDataUrl={matchedAgent?.avatarDataUrl}
                            iconKey={matchedAgent?.iconKey}
                            className="size-5 shrink-0"
                          />
                        ) : null}
                        <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                          {session.title}
                        </span>
                        {agentLabel ? (
                          <span className="shrink-0 text-2xs text-muted-foreground">
                            {agentLabel}
                          </span>
                        ) : null}
                        {mark ? <StatusMark state={mark} /> : null}
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          ) : null}
        </section>
      ) : null}

      <section className="flex flex-col gap-2">
        <h2 className="text-xs font-semibold text-foreground">
          {t("apps.settings.originHeading")}
        </h2>
        <div className="flex flex-col gap-2 rounded-lg bg-field-fill p-3.5 text-xs">
          <p className="select-text break-all font-mono text-2xs text-muted-foreground">
            {originText}
            {originUrl ? (
              <>
                {originText ? " · " : null}
                <a
                  href={originUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="underline decoration-muted-foreground/50 underline-offset-2 hover:text-foreground"
                  onClick={(event) => {
                    // 桌面端的内嵌页面打不开新窗口，交给宿主用系统浏览器打开。
                    if (!port.openExternalUrl) return;
                    event.preventDefault();
                    port.openExternalUrl(originUrl);
                  }}
                >
                  {originUrl}
                </a>
              </>
            ) : null}
          </p>
          {app.permissions && app.permissions.length > 0 ? (
            <p className="text-2xs text-muted-foreground">
              {t("apps.settings.permissions")}:{" "}
              {formatPermissionList(app.permissions, t)}
            </p>
          ) : null}
        </div>
      </section>
    </div>
  );
}
