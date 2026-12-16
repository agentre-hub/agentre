import * as React from "react";
import { Plus } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { Switch } from "../ui/switch";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import {
  isRemoteOnlyPlugin,
  type PluginAgentOption,
  type PluginEventKind,
  type PluginLinkView,
  type PluginView,
  type PluginsPort,
} from "./types";

const EMPTY_LINK: PluginLinkView = {
  events: {},
  includeBody: false,
  can: { reply: true, approve: true, create: false },
  createAgentSyncIds: [],
  people: [],
};

export interface PluginLinkTabProps {
  plugin: PluginView;
  agents: PluginAgentOption[];
  port: PluginsPort;
  onPluginChanged: (updated: PluginView, announcement?: string) => void;
  onReload: () => void;
  onOpenBind: () => void;
}

/**
 * 「通知与回复」页签：
 * - 绑定的人（生成 6 位码确认绑定、逐个解除）；
 * - 通知事件开关与正文开关（只列出插件声明过的种类）；
 * - 回调能力开关（回复 / 审批 / 开新会话）；开启「开新会话」时强制勾选可用 agent 并必选默认 agent。
 */
export function PluginLinkTab({
  plugin,
  agents,
  port,
  onPluginChanged,
  onReload,
  onOpenBind,
}: PluginLinkTabProps) {
  const { t } = useUiTranslation();
  const link = plugin.link ?? EMPTY_LINK;
  const declaredEvents = plugin.manifest.events ?? [];
  const declaredCallbacks = isRemoteOnlyPlugin(plugin)
    ? []
    : (plugin.manifest.callbacks ?? []);

  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 「开新会话」草稿态：开启时允许用户在提交前先选定可用 agent 与默认 agent，保证不发出非法组合。
  const [createOpen, setCreateOpen] = React.useState(link.can.create);
  const [draftCreateAgents, setDraftCreateAgents] = React.useState<string[]>(
    link.createAgentSyncIds,
  );
  const [draftDefaultAgent, setDraftDefaultAgent] = React.useState<string>(
    link.defaultAgentSyncId ?? "",
  );

  // 记录「开新会话」草稿中哪些部分被用户改动过，后台刷新时只同步未改动字段。
  const touchedCreateRef = React.useRef({
    open: false,
    agents: false,
    defaultAgent: false,
  });
  const prevSyncIdRef = React.useRef(plugin.syncId);

  React.useEffect(() => {
    if (prevSyncIdRef.current !== plugin.syncId) {
      prevSyncIdRef.current = plugin.syncId;
      touchedCreateRef.current = {
        open: false,
        agents: false,
        defaultAgent: false,
      };
      setCreateOpen(link.can.create);
      setDraftCreateAgents(link.createAgentSyncIds);
      setDraftDefaultAgent(link.defaultAgentSyncId ?? "");
      setError(null);
      return;
    }

    if (!touchedCreateRef.current.open) {
      setCreateOpen((prev) =>
        prev === link.can.create ? prev : link.can.create,
      );
    }
    if (!touchedCreateRef.current.agents) {
      setDraftCreateAgents((prev) => {
        if (
          prev.length === link.createAgentSyncIds.length &&
          prev.every((id, idx) => id === link.createAgentSyncIds[idx])
        ) {
          return prev;
        }
        return link.createAgentSyncIds;
      });
    }
    if (!touchedCreateRef.current.defaultAgent) {
      const serverDefault = link.defaultAgentSyncId ?? "";
      setDraftDefaultAgent((prev) =>
        prev === serverDefault ? prev : serverDefault,
      );
    }
  }, [
    plugin.syncId,
    link.can.create,
    link.createAgentSyncIds,
    link.defaultAgentSyncId,
  ]);

  const eventLabel = (kind: PluginEventKind): string => {
    switch (kind) {
      case "turn.ended":
        return t("plugins.events.turnEnded");
      case "session.waiting":
        return t("plugins.events.sessionWaiting");
      case "session.failed":
        return t("plugins.events.sessionFailed");
      case "app.stopped":
        return t("plugins.events.appStopped");
    }
  };

  const patchLink = async (next: PluginLinkView, announcement?: string) => {
    setBusy(true);
    setError(null);
    try {
      const updated = await port.patchPlugin(plugin.syncId, { link: next });
      onPluginChanged(updated, announcement);
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  const handleUnbind = async (externalId: string) => {
    setBusy(true);
    setError(null);
    try {
      await port.unbindPerson(plugin.syncId, externalId);
      onReload();
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  const handleToggleCreate = (checked: boolean) => {
    setCreateOpen(checked);
    if (!checked) {
      touchedCreateRef.current = {
        open: false,
        agents: false,
        defaultAgent: false,
      };
      void patchLink(
        {
          ...link,
          can: { ...link.can, create: false },
        },
        t("plugins.announcements.linkUpdated"),
      );
      return;
    }

    // 若已存有合法的 agent 集合与默认 agent，打开开关后立即保存；否则先展开让用户选好再点保存。
    const storedDefault = link.defaultAgentSyncId ?? "";
    const hasValidStoredSelection =
      link.createAgentSyncIds.length > 0 &&
      storedDefault.length > 0 &&
      link.createAgentSyncIds.includes(storedDefault);
    if (hasValidStoredSelection) {
      touchedCreateRef.current = {
        open: false,
        agents: false,
        defaultAgent: false,
      };
      void patchLink(
        {
          ...link,
          can: { ...link.can, create: true },
          createAgentSyncIds: link.createAgentSyncIds,
          defaultAgentSyncId: storedDefault,
        },
        t("plugins.announcements.linkUpdated"),
      );
      return;
    }

    touchedCreateRef.current.open = true;
    if (
      draftCreateAgents.length > 0 &&
      !draftCreateAgents.includes(draftDefaultAgent)
    ) {
      touchedCreateRef.current.defaultAgent = true;
      setDraftDefaultAgent(draftCreateAgents[0]);
    }
  };

  const handleToggleCreateAgent = (agentSyncId: string, checked: boolean) => {
    touchedCreateRef.current.agents = true;
    const nextAgents = checked
      ? Array.from(new Set([...draftCreateAgents, agentSyncId]))
      : draftCreateAgents.filter((id) => id !== agentSyncId);
    setDraftCreateAgents(nextAgents);

    // 默认 agent 必须始终落在已勾选列表内；取消当前默认或首次勾选时自动对齐。
    if (nextAgents.length === 0) {
      touchedCreateRef.current.defaultAgent = true;
      setDraftDefaultAgent("");
    } else if (!nextAgents.includes(draftDefaultAgent)) {
      touchedCreateRef.current.defaultAgent = true;
      setDraftDefaultAgent(nextAgents[0]);
    }
  };

  const createSelectionValid =
    draftCreateAgents.length > 0 &&
    draftDefaultAgent.length > 0 &&
    draftCreateAgents.includes(draftDefaultAgent);

  const handleSaveCreate = () => {
    if (!createSelectionValid) return;
    touchedCreateRef.current = {
      open: false,
      agents: false,
      defaultAgent: false,
    };
    void patchLink(
      {
        ...link,
        can: { ...link.can, create: true },
        createAgentSyncIds: draftCreateAgents,
        defaultAgentSyncId: draftDefaultAgent,
      },
      t("plugins.announcements.linkUpdated"),
    );
  };

  const checkedAgentOptions = agents.filter((a) =>
    draftCreateAgents.includes(a.syncId),
  );

  return (
    <div className="flex flex-col gap-6">
      {error ? (
        <div
          role="alert"
          className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
        >
          <PluginErrorText code={error.code} raw={error.raw} />
        </div>
      ) : null}

      <section className="flex flex-col gap-2">
        <div className="flex h-7 items-center justify-between gap-2">
          <h2 className="text-xs font-semibold text-foreground">
            {t("plugins.link.peopleHeading")}
          </h2>
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 text-xs"
            disabled={busy}
            onClick={onOpenBind}
          >
            <Plus className="size-3.5" aria-hidden="true" />
            {t("plugins.link.bindButton")}
          </Button>
        </div>
        <div className="rounded-lg bg-field-fill p-1">
          {link.people.length === 0 ? (
            <p className="px-2.5 py-3 text-xs text-muted-foreground">
              {t("plugins.link.noPeople")}
            </p>
          ) : (
            link.people.map((person) => (
              <div
                key={person.externalId}
                className="flex min-h-10 items-center gap-3 px-2.5 text-xs"
              >
                <span className="font-medium text-foreground">
                  {person.name}
                </span>
                <span className="font-mono text-2xs text-muted-foreground">
                  {person.externalId}
                </span>
                <span className="flex-1" />
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-7 text-xs text-muted-foreground hover:text-destructive-text"
                  disabled={busy}
                  onClick={() => void handleUnbind(person.externalId)}
                >
                  {t("plugins.link.unbind")}
                </Button>
              </div>
            ))
          )}
        </div>
      </section>

      {declaredEvents.length > 0 ? (
        <section className="flex flex-col gap-2">
          <h2 className="text-xs font-semibold text-foreground">
            {t("plugins.link.eventsHeading")}
          </h2>
          <div className="rounded-lg bg-field-fill p-1">
            {declaredEvents.map((kind) => (
              <label
                key={kind}
                className="flex min-h-10 cursor-pointer items-center justify-between gap-4 px-2.5 text-xs text-foreground"
              >
                <span>{eventLabel(kind)}</span>
                <Switch
                  disabled={busy}
                  checked={Boolean(link.events[kind])}
                  onCheckedChange={(checked) =>
                    void patchLink(
                      {
                        ...link,
                        events: { ...link.events, [kind]: checked },
                      },
                      t("plugins.announcements.linkUpdated"),
                    )
                  }
                />
              </label>
            ))}
            {plugin.manifest.eventBody ? (
              <label className="flex min-h-10 cursor-pointer items-center justify-between gap-4 px-2.5 text-xs text-foreground">
                <span>{t("plugins.link.includeBody")}</span>
                <Switch
                  disabled={busy}
                  checked={link.includeBody}
                  onCheckedChange={(checked) =>
                    void patchLink(
                      { ...link, includeBody: checked },
                      t("plugins.announcements.linkUpdated"),
                    )
                  }
                />
              </label>
            ) : null}
          </div>
        </section>
      ) : null}

      {declaredCallbacks.length > 0 ? (
        <section className="flex flex-col gap-2">
          <h2 className="text-xs font-semibold text-foreground">
            {t("plugins.link.callbacksHeading", { name: plugin.name })}
          </h2>
          <div className="rounded-lg bg-field-fill p-1">
            {declaredCallbacks.includes("reply") ? (
              <label className="flex min-h-10 cursor-pointer items-center justify-between gap-4 px-2.5 text-xs text-foreground">
                <span>{t("plugins.callbacks.reply")}</span>
                <Switch
                  disabled={busy}
                  checked={link.can.reply}
                  onCheckedChange={(checked) =>
                    void patchLink(
                      { ...link, can: { ...link.can, reply: checked } },
                      t("plugins.announcements.linkUpdated"),
                    )
                  }
                />
              </label>
            ) : null}

            {declaredCallbacks.includes("approve") ? (
              <label className="flex min-h-10 cursor-pointer items-center justify-between gap-4 px-2.5 text-xs text-foreground">
                <span>{t("plugins.callbacks.approve")}</span>
                <Switch
                  disabled={busy}
                  checked={link.can.approve}
                  onCheckedChange={(checked) =>
                    void patchLink(
                      { ...link, can: { ...link.can, approve: checked } },
                      t("plugins.announcements.linkUpdated"),
                    )
                  }
                />
              </label>
            ) : null}

            {declaredCallbacks.includes("create") ? (
              <div className="flex flex-col">
                <label className="flex min-h-10 cursor-pointer items-center justify-between gap-4 px-2.5 text-xs text-foreground">
                  <span>{t("plugins.callbacks.create")}</span>
                  <Switch
                    disabled={busy}
                    checked={createOpen}
                    onCheckedChange={handleToggleCreate}
                  />
                </label>

                {createOpen ? (
                  <div className="flex flex-col gap-3 px-2.5 pb-3 pt-1">
                    <div className="flex flex-col gap-1">
                      <span className="text-2xs font-medium text-muted-foreground">
                        {t("plugins.link.createAgentsLabel")}
                      </span>
                      <div className="grid grid-cols-1 gap-1 sm:grid-cols-2">
                        {agents.map((agent) => (
                          <label
                            key={agent.syncId}
                            className={cn(
                              "flex min-h-9 items-center gap-2 rounded-md px-2 text-xs",
                              agent.backendSupported
                                ? "cursor-pointer hover:bg-field-fill-hover"
                                : "cursor-not-allowed text-muted-foreground",
                            )}
                          >
                            <Checkbox
                              disabled={!agent.backendSupported || busy}
                              checked={draftCreateAgents.includes(agent.syncId)}
                              onCheckedChange={(v) =>
                                handleToggleCreateAgent(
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
                        ))}
                      </div>
                    </div>

                    <div className="flex flex-col gap-1.5">
                      <span className="text-2xs font-medium text-muted-foreground">
                        {t("plugins.link.defaultAgentLabel")}
                      </span>
                      {checkedAgentOptions.length === 0 ? (
                        <p className="text-2xs text-destructive-text">
                          {t("plugins.link.selectCreateAgentRequired")}
                        </p>
                      ) : (
                        <Select
                          value={draftDefaultAgent}
                          onValueChange={(next) => {
                            touchedCreateRef.current.defaultAgent = true;
                            setDraftDefaultAgent(next);
                          }}
                        >
                          <SelectTrigger
                            size="sm"
                            className="h-8 w-56 text-xs"
                            aria-label={t("plugins.link.defaultAgentLabel")}
                          >
                            <SelectValue
                              placeholder={t(
                                "plugins.link.defaultAgentPlaceholder",
                              )}
                            />
                          </SelectTrigger>
                          <SelectContent>
                            {checkedAgentOptions.map((agent) => (
                              <SelectItem
                                key={agent.syncId}
                                value={agent.syncId}
                              >
                                {agent.name}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      )}
                    </div>

                    <div className="flex justify-end">
                      <Button
                        type="button"
                        size="sm"
                        disabled={!createSelectionValid || busy}
                        onClick={handleSaveCreate}
                      >
                        {t("plugins.link.saveCreate")}
                      </Button>
                    </div>
                  </div>
                ) : null}
              </div>
            ) : null}
          </div>
        </section>
      ) : null}
    </div>
  );
}
