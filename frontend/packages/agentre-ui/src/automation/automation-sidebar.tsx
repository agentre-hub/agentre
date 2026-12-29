import { Plus } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { SearchInput } from "../ui/search-input";
import { formatAutomationTriggerSummary, RUN_STATUS_META } from "./format";
import type { AutomationView } from "./types";

export interface AutomationSidebarProps {
  automations: AutomationView[];
  filtered: AutomationView[];
  query: string;
  selectedId: string | null;
  dirty: boolean;
  hideHeader?: boolean;
  onQueryChange: (query: string) => void;
  onSelect: (id: string) => void;
  onCreate: () => void;
}

/** 左栏：自动化标题与数量 + 新建 + 搜索 + 状态列表。 */
export function AutomationSidebar({
  automations,
  filtered,
  query,
  selectedId,
  dirty,
  hideHeader = false,
  onQueryChange,
  onSelect,
  onCreate,
}: AutomationSidebarProps) {
  const { t } = useUiTranslation();

  return (
    <aside
      className={cn(
        "flex w-64 shrink-0 flex-col",
        // 页头由宿主画时它就是整页（手机）：与其它手机页同一张白底。
        hideHeader ? "bg-sheet" : "bg-chrome",
      )}
    >
      <div
        className={cn(
          "flex flex-col gap-2.5",
          hideHeader ? "px-4 pt-2 pb-1" : "p-3.5",
        )}
      >
        {hideHeader ? null : (
          <div className="flex items-center gap-2">
            <span className="text-sm font-semibold text-foreground">
              {t("automation.title")}
            </span>
            <span className="font-mono text-2xs text-muted-foreground">
              {automations.length}
            </span>
            <span className="flex-1" />
            <Button
              type="button"
              size="icon-xs"
              className="cursor-pointer"
              aria-label={t("automation.list.create")}
              data-testid="automation-create"
              onClick={onCreate}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden />
            </Button>
          </div>
        )}
        <SearchInput
          value={query}
          onChange={onQueryChange}
          placeholder={t("automation.list.search")}
          aria-label={t("automation.list.search")}
        />
      </div>

      <div
        className={cn(
          "min-h-0 flex-1 overflow-y-auto",
          // 行自带 10px 内边距，合起来正文落在 16px。
          hideHeader ? "px-1.5 py-1" : "p-2",
        )}
      >
        {automations.length === 0 ? (
          <div className="flex flex-col items-center gap-1 px-3 py-10 text-center">
            <p className="text-xs text-muted-foreground">
              {t("automation.list.empty")}
            </p>
          </div>
        ) : filtered.length === 0 ? (
          <div className="flex flex-col items-center gap-1 px-3 py-10 text-center">
            <p className="text-xs text-muted-foreground">
              {t("automation.list.noMatches")}
            </p>
          </div>
        ) : (
          <div className="flex flex-col gap-0.5">
            {filtered.map((item) => (
              <AutomationListRow
                key={item.id}
                automation={item}
                selected={item.id === selectedId}
                dirty={dirty && item.id === selectedId}
                phone={hideHeader}
                onSelect={() => onSelect(item.id)}
              />
            ))}
          </div>
        )}
      </div>
    </aside>
  );
}

function AutomationListRow({
  automation,
  selected,
  dirty,
  phone,
  onSelect,
}: {
  automation: AutomationView;
  selected: boolean;
  dirty: boolean;
  /** 整页列表：字和头像放大到手机上看得清的一档。 */
  phone: boolean;
  onSelect: () => void;
}) {
  const { t } = useUiTranslation();
  const triggerSummary = formatAutomationTriggerSummary(automation, t);
  const subtitle = automation.agent?.name
    ? `${triggerSummary} · ${automation.agent.name}`
    : triggerSummary;
  const lastMeta = automation.lastRun
    ? RUN_STATUS_META[automation.lastRun.status]
    : null;
  const dotLabel = lastMeta
    ? t(lastMeta.labelKey)
    : t("automation.status.neverRun");

  return (
    <button
      type="button"
      onClick={onSelect}
      aria-current={selected ? "true" : undefined}
      className={cn(
        "flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2 text-left transition-colors outline-none focus-visible:focus-outline",
        phone && "min-h-14 gap-3",
        selected ? "bg-raised" : "hover:bg-field-fill-hover",
      )}
    >
      <AgentAvatar
        size="sm"
        color={automation.agent?.color}
        name={automation.agent?.name ?? ""}
        iconKey={automation.agent?.iconKey}
        avatarDataUrl={automation.agent?.avatarDataUrl}
        className={cn("shrink-0", phone ? "size-9" : "h-7 w-7")}
      />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span
          className={cn(
            "truncate font-semibold text-foreground",
            phone ? "text-sm" : "text-xs",
          )}
        >
          {automation.name || t("automation.untitled")}
        </span>
        <span
          className={cn(
            "truncate text-muted-foreground",
            phone ? "text-xs" : "font-mono text-3xs",
          )}
        >
          {subtitle}
        </span>
      </span>
      {!automation.enabled ? (
        <span className="shrink-0 font-mono text-3xs font-bold text-muted-foreground/70">
          {t("automation.status.disabled")}
        </span>
      ) : (
        <span
          role="img"
          title={dotLabel}
          aria-label={dotLabel}
          className={cn(
            "h-[7px] w-[7px] shrink-0 rounded-full",
            lastMeta ? lastMeta.dotClass : "bg-muted-foreground/40",
          )}
        />
      )}
      {dirty ? (
        <span
          role="img"
          title={t("automation.list.unsaved")}
          aria-label={t("automation.list.unsaved")}
          className="h-1.5 w-1.5 shrink-0 rounded-full bg-primary"
        />
      ) : null}
    </button>
  );
}
