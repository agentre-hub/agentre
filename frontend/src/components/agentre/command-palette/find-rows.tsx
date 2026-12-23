// ⌘P 查找模式的行与标签渲染：文本高亮（包在行内 span 里，绝不因 flex gap 拆断词）、
// 会话行（头像 / 标题 / 项目字形+项目名·Agent名 / 可选 sess-<id> / 状态与时间）、
// 筛选候选行（@ 模式与「只看」共用）以及输入框里的筛选标签芯片。

import * as React from "react";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  ProjectGlyph,
  formatCompactRelativeTime,
} from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { ProjectFlat } from "@/hooks/use-project-list";

import { AgentAvatar } from "../primitives";
import { indexRowFromMeta } from "../session-index/row-model";
import { SessionStatusTail } from "../session-index/session-status-tail";
import type { AgentColor } from "../types";
import { highlightSegments, isSessionIdQuery } from "./find-match";
import type {
  FindFilterOption,
  FindFilterTag,
  FindSessionItem,
} from "./find-types";

export function HighlightedText({
  text,
  query,
  className,
}: {
  text: string;
  query: string;
  className?: string;
}) {
  const segments = highlightSegments(text, query);
  // 统一包在单个 span 里，避免父级是 flex gap 时把匹配词与前后文拆出间距。
  return (
    <span className={className}>
      {segments.map((seg, idx) =>
        seg.match ? (
          <mark
            key={idx}
            className="bg-transparent font-semibold text-primary-text"
          >
            {seg.text}
          </mark>
        ) : (
          <React.Fragment key={idx}>{seg.text}</React.Fragment>
        ),
      )}
    </span>
  );
}

export function FindSessionRow({
  item,
  query,
}: {
  item: FindSessionItem;
  query: string;
}) {
  const { t } = useTranslation();
  const row = indexRowFromMeta({
    sessionID: item.sessionId,
    title: item.title,
    lastMessageAt: item.lastMessageAt,
    agentStatus: item.status,
    reason: item.attentionReason,
    t,
  });

  const projectLabel = item.projectName || t("commandPalette.project.none");
  const showSessionId = isSessionIdQuery(query);

  return (
    <div className="flex w-full min-w-0 items-center gap-3">
      <AgentAvatar
        name={item.agentName}
        initials={item.agentName.charAt(0)}
        color={item.agentColor}
        avatarIcon={item.agentAvatarIcon}
        avatarDataUrl={item.agentAvatarDataUrl}
        size="md"
        className="size-7 rounded-md text-xs"
      />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <div
          className="truncate text-sm font-medium text-foreground"
          title={item.title}
        >
          <HighlightedText text={item.title} query={query} />
        </div>
        <div className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground">
          <ProjectGlyph
            project={
              item.projectId > 0 && item.projectName
                ? {
                    name: item.projectName,
                    color: item.projectColor,
                    icon: item.projectIcon,
                  }
                : null
            }
            className="size-3 shrink-0 rounded-[3px]"
          />
          <HighlightedText
            text={projectLabel}
            query={query}
            className="truncate"
          />
          {item.agentName ? (
            <>
              <span aria-hidden="true">·</span>
              <HighlightedText
                text={item.agentName}
                query={query}
                className="truncate"
              />
            </>
          ) : null}
          {showSessionId ? (
            <>
              <span aria-hidden="true">·</span>
              <span className="shrink-0 font-mono text-2xs">
                sess-{item.sessionId}
              </span>
            </>
          ) : null}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <SessionStatusTail row={row} reason={item.attentionReason} />
        {item.lastMessageAt > 0 ? (
          <span className="w-10 shrink-0 text-right font-mono text-2xs text-muted-foreground tabular-nums">
            {formatCompactRelativeTime(item.lastMessageAt)}
          </span>
        ) : null}
      </div>
    </div>
  );
}

export function FindFilterRow({
  option,
  needle,
  showTabHint,
}: {
  option: FindFilterOption;
  needle: string;
  showTabHint: boolean;
}) {
  return (
    <div className="flex h-5 w-full min-w-0 items-center gap-2.5 text-sm">
      {option.tag.kind === "project" ? (
        <ProjectGlyph
          project={option.project ?? null}
          className="size-4 shrink-0 rounded-[4px]"
        />
      ) : option.agent ? (
        <AgentAvatar
          name={option.agent.name}
          initials={option.agent.name.charAt(0)}
          color={(option.agent.avatarColor as AgentColor) || "agent-1"}
          avatarIcon={option.agent.avatarIcon || undefined}
          avatarDataUrl={option.agent.avatarDataUrl || undefined}
          size="xs"
          className="size-4 rounded-[4px] text-2xs"
        />
      ) : null}
      <HighlightedText
        text={option.label}
        query={needle}
        className="truncate"
      />
      {option.parentPath ? (
        <span className="truncate text-2xs text-muted-foreground">
          {option.parentPath}
        </span>
      ) : null}
      <span className="flex-1" />
      {showTabHint ? (
        <kbd
          className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-sm bg-field-fill px-1.5 font-mono text-2xs font-medium text-muted-foreground"
          aria-hidden="true"
        >
          Tab
        </kbd>
      ) : null}
    </div>
  );
}

export function FindFilterChip({
  tag,
  projects,
  agents,
  onRemove,
}: {
  tag: FindFilterTag;
  projects: readonly ProjectFlat[];
  agents: readonly AgentSlim[];
  onRemove: (tag: FindFilterTag) => void;
}) {
  const { t } = useTranslation();

  let label: string;
  let glyph: React.ReactNode;

  if (tag.kind === "project") {
    const project =
      tag.projectId > 0
        ? projects.find((p) => p.id === tag.projectId)
        : undefined;
    label = project?.name ?? t("commandPalette.project.none");
    glyph = (
      <ProjectGlyph
        project={
          project
            ? { name: project.name, color: project.color, icon: project.icon }
            : null
        }
        className="size-3.5 shrink-0 rounded-[4px]"
      />
    );
  } else {
    const agent = agents.find((a) => a.id === tag.agentId);
    label = agent?.name ?? "";
    glyph = (
      <AgentAvatar
        name={label}
        initials={label.charAt(0)}
        color={(agent?.avatarColor as AgentColor) || "agent-1"}
        avatarIcon={agent?.avatarIcon || undefined}
        avatarDataUrl={agent?.avatarDataUrl || undefined}
        size="xs"
        className="size-3.5 rounded-[4px] text-2xs"
      />
    );
  }

  return (
    <span className="inline-flex h-6 max-w-[12rem] shrink-0 items-center gap-1.5 rounded-sm bg-field-fill pl-1 pr-1.5 text-xs font-medium text-foreground">
      {glyph}
      <span className="truncate">{label}</span>
      <button
        type="button"
        tabIndex={-1}
        aria-label={t("commandPalette.find.removeFilter", { name: label })}
        onClick={() => onRemove(tag)}
        className="inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-sm text-muted-foreground transition-colors hover:text-foreground focus-visible:focus-outline"
      >
        <X className="size-3" aria-hidden="true" />
      </button>
    </span>
  );
}
