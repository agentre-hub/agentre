import * as React from "react";
import { Check, Plus } from "lucide-react";

import type { AppView } from "../apps/types";
import { useUiTranslation } from "../i18n";
import { PluginIcon } from "../plugins/plugin-icon";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { SearchInput } from "../ui/search-input";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";
import { cn } from "../lib/utils";

import { resolveAppPanelTarget, type AppPanelDevice } from "./panel-status";
import {
  appPanelKey,
  useAppPanelsState,
  type AppPanelEntry,
  type AppPanels,
} from "./store";
import { appPanelWindowId } from "./use-app-panel-windows";

const NO_ENTRIES: readonly AppPanelEntry[] = [];

/** 图标条末尾的「+」。children 只在弹层开着时渲染。 */
export function AppPanelAddButton({
  children,
}: {
  children: (close: () => void) => React.ReactNode;
}) {
  const { t } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <TooltipProvider delayDuration={300}>
        <Tooltip>
          <TooltipTrigger asChild>
            <PopoverTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={t("appPanels.add")}
                className="size-[30px] rounded-[7px] text-sidebar-icon hover:bg-rail-accent data-[state=open]:bg-button-fill"
              >
                <Plus className="size-4" aria-hidden="true" />
              </Button>
            </PopoverTrigger>
          </TooltipTrigger>
          <TooltipContent side="left">{t("appPanels.add")}</TooltipContent>
        </Tooltip>
      </TooltipProvider>
      <PopoverContent
        side="left"
        align="start"
        aria-label={t("appPanels.add")}
        className="w-64 p-1.5"
      >
        {open ? children(() => setOpen(false)) : null}
      </PopoverContent>
    </Popover>
  );
}

/** 可以放到右侧的应用。选中就加到这个范围；已经加过的只是打开。 */
export function AppPanelPicker({
  panels,
  scope,
  sessionDevice,
  onPick,
  onOpenMarket,
}: {
  panels: AppPanels;
  scope: string;
  sessionDevice: AppPanelDevice;
  /** 已经加好，交给宿主打开这个窗口。 */
  onPick: (windowId: string) => void;
  onOpenMarket?: () => void;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  React.useEffect(() => panels.watch(), [panels]);
  const status = useAppPanelsState(panels, (s) => s.status);
  const apps = useAppPanelsState(panels, (s) => s.apps);
  const devices = useAppPanelsState(panels, (s) => s.devices);
  const entries = useAppPanelsState(
    panels,
    (s) => s.entries[scope] ?? NO_ENTRIES,
  );
  const [query, setQuery] = React.useState("");

  const groups = React.useMemo(() => {
    const byKey = new Map<string, AppView[]>();
    for (const app of apps) {
      const key = appPanelKey(app);
      byKey.set(key, [...(byKey.get(key) ?? []), app]);
    }
    return [...byKey];
  }, [apps]);
  const q = query.trim().toLowerCase();
  const matches = groups.filter(([, copies]) =>
    copies.some((c) => c.name.toLowerCase().includes(q)),
  );

  // 等新窗口连同它的位置进了布局再打开：早一步，显示会记到别的槽位上。
  const [picked, setPicked] = React.useState<string | null>(null);
  const latestOnPick = React.useRef(onPick);
  React.useLayoutEffect(() => {
    latestOnPick.current = onPick;
  });
  React.useEffect(() => {
    if (picked === null) return;
    setPicked(null);
    latestOnPick.current(picked);
  }, [picked]);

  const pick = (key: string, copies: AppView[]) => {
    panels.add(scope, {
      app: key,
      device: pinnedByDefault(copies, () =>
        resolveAppPanelTarget(copies, devices, sessionDevice),
      ),
    });
    setPicked(appPanelWindowId(key));
  };

  const where = (copies: AppView[]) =>
    copies[0].kind === "web"
      ? t("appPanels.webApp")
      : copies.length === 1
        ? copies[0].deviceName
        : t("appPanels.deviceCount", { count: copies.length });

  const rowClass = cn(
    "flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2 py-1.5 text-left text-xs outline-none hover:bg-accent focus-visible:bg-accent focus-visible:focus-outline-inset",
    touch && "min-h-11",
  );

  return (
    <div
      className="flex max-h-[min(420px,70vh)] min-h-0 flex-col gap-1"
      onKeyDown={moveFocus}
    >
      <SearchInput
        size="xs"
        value={query}
        onChange={setQuery}
        placeholder={t("apps.searchPlaceholder")}
        aria-label={t("apps.searchPlaceholder")}
        className="shrink-0"
      />
      <div className="min-h-0 flex-1 overflow-y-auto">
        {status === "loading" ? (
          <div aria-busy="true" className="flex flex-col gap-1 p-1">
            <Skeleton className="h-8 w-full" />
            <Skeleton className="h-8 w-full" />
          </div>
        ) : status === "error" ? (
          <div className="flex flex-col items-center gap-2 px-2 py-4 text-xs">
            <p role="alert" className="text-destructive-text">
              {t("apps.loadFailed")}
            </p>
            <Button
              type="button"
              size="xs"
              variant="outline"
              onClick={() => void panels.refresh()}
            >
              {t("apps.actions.retry")}
            </Button>
          </div>
        ) : matches.length === 0 ? (
          <p className="px-2 py-4 text-center text-xs text-muted-foreground">
            {q
              ? t("apps.emptySearch", { query: query.trim() })
              : t("apps.empty.title")}
          </p>
        ) : (
          matches.map(([key, copies]) => {
            const added = entries.some((e) => e.app === key);
            return (
              <button
                key={key}
                type="button"
                className={rowClass}
                onClick={() => pick(key, copies)}
              >
                <PluginIcon
                  name={copies[0].name}
                  seed={key}
                  icon={copies[0].icon}
                />
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-medium text-foreground">
                    {copies[0].name}
                  </span>{" "}
                  <span className="block truncate text-2xs text-muted-foreground">
                    {where(copies)}
                  </span>
                </span>
                {added ? (
                  <>
                    <Check
                      className="size-3.5 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <span className="sr-only">{t("appPanels.added")}</span>
                  </>
                ) : null}
              </button>
            );
          })
        )}
      </div>
      {onOpenMarket ? (
        <button
          type="button"
          className={cn(rowClass, "shrink-0 text-muted-foreground")}
          onClick={onOpenMarket}
        >
          {t("appPanels.findInMarket")}
        </button>
      ) : null}
    </div>
  );
}

/**
 * 应用声明默认不跟随时，加的那一刻就固定下来：会话所在设备上有就用它，否则用一台在线的。
 */
function pinnedByDefault(
  copies: readonly AppView[],
  onSession: () => { app: AppView | null },
): string | undefined {
  const [first] = copies;
  if (first.kind === "web" || first.panel?.follow !== false) return undefined;
  const chosen =
    onSession().app ?? copies.find((c) => c.deviceOnline !== false) ?? first;
  return chosen.deviceFingerprint;
}

/** ↑/↓ 在搜索框与各项之间走。 */
function moveFocus(event: React.KeyboardEvent<HTMLElement>) {
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
  const stops = Array.from(
    event.currentTarget.querySelectorAll<HTMLElement>("input, button"),
  );
  const at = stops.indexOf(document.activeElement as HTMLElement);
  const step = event.key === "ArrowDown" ? 1 : -1;
  event.preventDefault();
  stops[(at + step + stops.length) % stops.length]?.focus();
}
