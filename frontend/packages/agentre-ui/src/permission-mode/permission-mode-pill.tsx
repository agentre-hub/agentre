import * as React from "react";
import {
  ChevronDown,
  CircleHelp,
  ClipboardList,
  ShieldCheck,
  ShieldOff,
} from "lucide-react";

import { useUiTranslation as useTranslation } from "../i18n";
import {
  ICON_CONTROL_CELL,
  ICON_CONTROL_DROP,
} from "../lib/composer-icon-controls";
import { cn } from "../lib/utils";
import { stripChipClass } from "../new-conversation/chip";
import { BottomSheet } from "../ui/bottom-sheet";
import { StatusMark } from "../ui/status-mark";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";

import {
  PERMISSION_MODE_DISABLED_REASON_KEY,
  PERMISSION_MODE_META_UI,
  fallbackPermissionModeMetaUI,
  isPermissionModeDisabled,
  type PermissionMode,
  type PermissionModeDisableCtx,
} from "./types";

const ICON_MAP = {
  "circle-question": CircleHelp,
  "shield-check": ShieldCheck,
  "clipboard-list": ClipboardList,
  "shield-off": ShieldOff,
} as const;

export interface PermissionModePillProps {
  mode: PermissionMode;
  onSelect: (mode: PermissionMode) => void;
  /**
   * 当前 runtime 允许的 mode 集合,按 cycle 顺序传入(对应
   * caps.permissionModeMeta.order)。空数组 = runtime 不支持 permission mode 切换,
   * pill 会渲染但 popover 为空。
   */
  modes: readonly PermissionMode[];
  /** 切换被后端拒绝时显示的提示;null = 没有错误。 */
  errorMessage?: string | null;
  disabled?: boolean;
  /**
   * 禁用的**原因**，覆盖默认的「生成中不可切换」。
   *
   * 禁用有不止一个来路：轮次进行中不能切（默认那句），以及「这台机器此刻列不出
   * 档位」（能力问不到）。后者若沿用默认文案，界面就会对着一台答不上来的机器说
   * 「生成中不可切换」——一句与事实无关的话。给不出具体原因时留空即可。
   */
  disabledReason?: string;
  /**
   * runtime key(claudecode/codex/builtin/remote)。仅供
   * isPermissionModeDisabled 判定 claudecode bypass-lockout 规则使用。
   * 留空时所有 mode 均可选(不触发 lockout)。
   */
  runtimeKey?: string | null;
  /**
   * 当前会话 spawn 时下发的 permission mode。bypass-lockout 判定输入。
   * 空串/undefined/null = 这条会话还没 spawn 过 CLI(那一刻才落下这个快照),
   * 视作非 bypass 启动。
   */
  permissionModeAtLaunch?: PermissionMode | null;
  /** 当前会话是否已经启动(spawn 过 CLI 子进程;典型判定 messages.length > 0)。 */
  hasActiveSession?: boolean;
  /** `"chip"` = 新建对话页手机按钮行里的一颗，列表从屏幕底部弹出。 */
  appearance?: "chip";
}

export function PermissionModePill({
  mode,
  onSelect,
  modes,
  errorMessage,
  disabled,
  disabledReason,
  runtimeKey,
  permissionModeAtLaunch,
  hasActiveSession,
  appearance,
}: PermissionModePillProps) {
  const { t } = useTranslation();
  const [open, setOpen] = React.useState(false);
  const meta =
    PERMISSION_MODE_META_UI[mode] ?? fallbackPermissionModeMetaUI(mode);
  const Icon = ICON_MAP[meta.iconName];

  function handleSelect(next: PermissionMode) {
    setOpen(false);
    onSelect(next);
  }

  const chip = appearance === "chip";
  // 按钮行平时是一色的灰底：只有「先给计划」与「跳过审批」这两档要一眼看见。
  const warned = mode === "plan" || mode === "bypassPermissions";
  const trigger = (
    <button
      type="button"
      disabled={disabled}
      aria-label={t("permissionMode.aria", { label: meta.label })}
      title={
        disabled
          ? (disabledReason ??
            t("permissionMode.titleDisabled", { label: meta.label }))
          : t("permissionMode.title", { label: meta.label })
      }
      className={
        chip
          ? cn(stripChipClass(), warned && meta.pillClass)
          : cn(
              "inline-flex h-6 cursor-pointer items-center gap-1 rounded-md px-2 text-2xs font-medium leading-none transition-colors",
              "focus-visible:focus-outline",
              "disabled:cursor-not-allowed disabled:opacity-60",
              meta.pillClass,
              ICON_CONTROL_CELL,
            )
      }
    >
      <Icon
        className={cn(
          "size-3",
          chip && !warned ? "text-muted-foreground" : meta.iconClass,
        )}
        aria-hidden="true"
      />
      {/* 极窄的 composer(侧栏 + 右侧面板同开)退成纯图标:模式语义由图标配色、
              aria-label 与 title 承载,标签是最后一档才让位的。 */}
      <span className={chip ? undefined : "@max-[620px]/composer:hidden"}>
        {meta.label}
      </span>
      {chip ? null : (
        <ChevronDown
          className={cn("size-2.5", meta.iconClass, ICON_CONTROL_DROP)}
          aria-hidden="true"
        />
      )}
    </button>
  );
  const list = (
    <>
      <ul className="flex flex-col gap-0.5 p-1.5" role="listbox">
        {modes.map((m) => {
          const itemMeta =
            PERMISSION_MODE_META_UI[m] ?? fallbackPermissionModeMetaUI(m);
          const ItemIcon = ICON_MAP[itemMeta.iconName];
          const active = m === mode;
          const ctx: PermissionModeDisableCtx = {
            hasActiveSession,
            permissionModeAtLaunch,
          };
          const isDisabled = isPermissionModeDisabled(m, runtimeKey, ctx);
          // 原因文案在**渲染期**取:元数据表里只有 key,语言切换后跟着变。
          const disabledReason = isDisabled
            ? t(PERMISSION_MODE_DISABLED_REASON_KEY)
            : undefined;
          return (
            <li key={m}>
              <button
                type="button"
                role="option"
                aria-selected={active}
                aria-disabled={isDisabled || undefined}
                disabled={isDisabled}
                onClick={() => {
                  if (isDisabled) return;
                  handleSelect(m);
                }}
                title={disabledReason}
                className={cn(
                  "flex w-full items-start gap-2.5 rounded-md px-2.5 py-2 text-left transition-colors",
                  chip && "min-h-11",
                  isDisabled
                    ? "cursor-not-allowed opacity-50"
                    : "cursor-pointer",
                  active && !isDisabled ? "bg-accent" : "",
                  !active && !isDisabled
                    ? "hover:bg-accent/60 hover:on-accent"
                    : "",
                )}
              >
                <span className="mt-px inline-flex size-5 shrink-0 items-center justify-center">
                  <ItemIcon
                    className={cn("size-3.5", itemMeta.iconClass)}
                    aria-hidden="true"
                  />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5">
                    <span className="text-xs font-semibold text-foreground">
                      {itemMeta.label}
                    </span>
                    <span className="font-mono text-2xs text-muted-foreground">
                      {itemMeta.key}
                    </span>
                    {active ? (
                      <StatusMark state="current" className="ml-auto" />
                    ) : null}
                  </span>
                  {itemMeta.descKey ? (
                    <span className="mt-0.5 block text-2xs leading-snug text-muted-foreground">
                      {t(itemMeta.descKey)}
                    </span>
                  ) : null}
                  {isDisabled ? (
                    <span className="mt-1 block text-2xs leading-snug text-destructive-text">
                      {disabledReason}
                    </span>
                  ) : null}
                </span>
              </button>
            </li>
          );
        })}
      </ul>
      {chip ? null : (
        <div className="px-3.5 pt-1 pb-2.5 text-2xs text-muted-foreground">
          {t("permissionMode.footer")}
        </div>
      )}
      {errorMessage ? (
        <div className="bg-destructive-soft px-3.5 py-1.5 text-2xs text-destructive-text">
          {errorMessage}
        </div>
      ) : null}
    </>
  );

  if (chip) {
    return (
      <BottomSheet
        open={open}
        onOpenChange={setOpen}
        trigger={trigger}
        title={t("permissionMode.heading")}
      >
        <div className="min-h-0 overflow-y-auto pb-2">{list}</div>
      </BottomSheet>
    );
  }

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent
        align="start"
        side="top"
        sideOffset={8}
        className="w-[320px] p-0"
      >
        <div className="flex items-center justify-between px-3.5 pt-2.5 pb-1">
          <div className="flex items-center gap-1.5">
            <ShieldCheck
              className="size-3.5 text-foreground"
              aria-hidden="true"
            />
            <span className="text-xs font-semibold text-foreground">
              {t("permissionMode.heading")}
            </span>
          </div>
          <kbd className="inline-flex items-center gap-1 rounded-sm bg-button-fill px-1.5 py-0.5 font-mono text-2xs text-foreground">
            Shift<span className="text-decorative-foreground">+</span>Tab
          </kbd>
        </div>
        {list}
      </PopoverContent>
    </Popover>
  );
}
