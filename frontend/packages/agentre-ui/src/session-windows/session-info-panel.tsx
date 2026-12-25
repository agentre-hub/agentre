import * as React from "react";

import { useUiTranslation } from "../i18n";
import { formatTokens } from "../lib/format-tokens";
import {
  PERMISSION_MODE_META_UI,
  fallbackPermissionModeMetaUI,
} from "../permission-mode";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import type { SessionInfoView } from "./session-info";

export interface SessionInfoPanelProps {
  view: SessionInfoView | null;
}

function Row({
  rowKey,
  label,
  children,
}: {
  rowKey: string;
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div
      data-testid={`session-info-row-${rowKey}`}
      className="flex flex-col gap-0.5 px-3 py-1.5"
    >
      <dt className="text-3xs font-semibold tracking-wide text-muted-foreground">
        {label}
      </dt>
      {/* 值只读、可选中复制（不放复制按钮）。 */}
      <dd
        data-testid="session-info-value"
        data-selectable-text="true"
        className="m-0 min-w-0 text-xs break-words text-foreground"
      >
        {children}
      </dd>
    </div>
  );
}

function ContextBar({ used, max }: { used: number; max: number }) {
  const ratio = max > 0 ? Math.min(1, Math.max(0, used) / max) : 0;
  return (
    <div className="flex flex-col gap-1">
      <div
        aria-hidden="true"
        className="h-1 w-full overflow-hidden rounded-full bg-muted"
      >
        <div
          className="h-full rounded-full bg-primary"
          style={{ width: `${Math.round(ratio * 100)}%` }}
        />
      </div>
      <span className="font-mono tabular-nums">
        {formatTokens(Math.max(0, used))} / {formatTokens(max)}
      </span>
    </div>
  );
}

function CarriedMemory({
  sections,
}: {
  sections: ReadonlyArray<readonly string[]>;
}) {
  const { t } = useUiTranslation();
  const count = sections.reduce((n, s) => n + Math.max(0, s.length - 1), 0);
  if (count === 0) return <>{t("sessionWindows.sessionInfo.memory.none")}</>;
  return (
    <span className="flex items-center gap-2">
      <span>{t("sessionWindows.sessionInfo.memory.count", { count })}</span>
      <Popover>
        <PopoverTrigger asChild>
          <Button type="button" variant="ghost" size="xs">
            {t("sessionWindows.sessionInfo.memory.view")}
          </Button>
        </PopoverTrigger>
        <PopoverContent
          align="end"
          className="max-h-80 w-80 overflow-auto p-3"
          data-testid="session-info-memory-view"
          data-selectable-text="true"
        >
          <p className="pb-2 text-xs font-semibold">
            {t("sessionWindows.sessionInfo.memory.title")}
          </p>
          {sections.map(([heading, ...entries]) => (
            <section key={heading} className="pb-2">
              <h5 className="text-3xs font-semibold text-muted-foreground">
                {heading}
              </h5>
              <ul className="m-0 list-none p-0 text-xs">
                {entries.map((entry) => (
                  <li key={entry} className="py-0.5">
                    {entry}
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </PopoverContent>
      </Popover>
    </span>
  );
}

/**
 * 「会话信息」共享工具窗：只读键值列表。每个值都是可选中的文本；某项数据不可得时
 * 整行不显示，从不编造值。
 */
export function SessionInfoPanel({ view }: SessionInfoPanelProps) {
  const { t } = useUiTranslation();

  if (!view) return null;

  const permissionLabel =
    view.permissionMode != null && view.permissionMode !== ""
      ? (
          PERMISSION_MODE_META_UI[view.permissionMode] ??
          fallbackPermissionModeMetaUI(view.permissionMode)
        ).label
      : null;

  const modelText = view.modelLabel
    ? view.reasoningEffort
      ? `${view.modelLabel} · ${view.reasoningEffort}`
      : view.modelLabel
    : null;

  const otherWorktrees = view.location?.otherWorktrees ?? 0;

  return (
    <div className="min-h-0 flex-1 overflow-auto py-1">
      <dl className="m-0 flex flex-col">
        {view.agent ? (
          <Row
            rowKey="agent"
            label={t("sessionWindows.sessionInfo.rows.agent")}
          >
            <span className="flex items-center gap-1.5">
              <AgentAvatar
                name={view.agent.name}
                color={view.agent.color}
                iconKey={view.agent.iconKey}
                avatarDataUrl={view.agent.avatarDataUrl}
                size="sm"
              />
              <span>{view.agent.name}</span>
            </span>
          </Row>
        ) : null}
        {view.engineProfileName ? (
          <Row
            rowKey="engine"
            label={t("sessionWindows.sessionInfo.rows.engine")}
          >
            {view.deviceLabel
              ? `${view.engineProfileName} · ${view.deviceLabel}`
              : view.engineProfileName}
          </Row>
        ) : null}
        {modelText ? (
          <Row
            rowKey="model"
            label={t("sessionWindows.sessionInfo.rows.model")}
          >
            {modelText}
          </Row>
        ) : null}
        {permissionLabel ? (
          <Row
            rowKey="permission"
            label={t("sessionWindows.sessionInfo.rows.permission")}
          >
            {permissionLabel}
          </Row>
        ) : null}
        {view.contextUsage && view.contextUsage.max > 0 ? (
          <Row
            rowKey="context"
            label={t("sessionWindows.sessionInfo.rows.context")}
          >
            <ContextBar
              used={view.contextUsage.used}
              max={view.contextUsage.max}
            />
          </Row>
        ) : null}
        {view.usage ? (
          <Row
            rowKey="usage"
            label={t("sessionWindows.sessionInfo.rows.usage")}
          >
            {t("sessionWindows.sessionInfo.usage", {
              input: formatTokens(view.usage.input),
              output: formatTokens(view.usage.output),
              cache: formatTokens(view.usage.cacheHits),
            })}
          </Row>
        ) : null}
        {view.carriedMemory != null ? (
          <Row
            rowKey="memory"
            label={t("sessionWindows.sessionInfo.rows.memory")}
          >
            <CarriedMemory sections={view.carriedMemory} />
          </Row>
        ) : null}
        {view.location ? (
          <Row
            rowKey="location"
            label={t("sessionWindows.sessionInfo.rows.location")}
          >
            {view.location.name} ·{" "}
            {view.location.isWorktree
              ? t("sessionWindows.sessionInfo.worktree")
              : t("sessionWindows.sessionInfo.mainRepo")}
            {otherWorktrees > 0
              ? ` · ${t("sessionWindows.sessionInfo.otherWorktrees", { count: otherWorktrees })}`
              : ""}
          </Row>
        ) : null}
        {view.createdAt != null && view.createdAt > 0 ? (
          <Row
            rowKey="created"
            label={t("sessionWindows.sessionInfo.rows.created")}
          >
            {new Date(view.createdAt).toLocaleString()}
            {view.turns != null
              ? ` · ${t("sessionWindows.sessionInfo.turns", { count: view.turns })}`
              : ""}
          </Row>
        ) : null}
        {view.cliSessionId ? (
          <Row
            rowKey="cliSession"
            label={t("sessionWindows.sessionInfo.rows.cliSession")}
          >
            <span className="font-mono">{view.cliSessionId}</span>
          </Row>
        ) : null}
      </dl>
      {view.onCopyLaunchCommand ? (
        <div className="px-3 pt-2 pb-1">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={view.onCopyLaunchCommand}
          >
            {t("sessionWindows.sessionInfo.copyLaunchCommand")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}
