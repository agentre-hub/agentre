import type * as React from "react";

import { useUiTranslation } from "../i18n";
import {
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
} from "../ui/dropdown-menu";

import { useLayoutState, useToolWindowLayoutContext } from "./layout-context";
import {
  SLOT_IDS,
  TOOL_WINDOW_MODES,
  modeOfWindow,
  slotOfWindow,
  type SlotId,
  type ToolWindowMode,
} from "./layout-model";
import { selectIsToolWindowShown } from "./layout-store";
import { SLOT_LABEL_KEYS } from "./slot-labels";
import type { ToolWindowDefinition } from "./types";

const MODE_LABEL_KEYS: Record<ToolWindowMode, string> = {
  pinned: "toolWindows.modes.pinned",
  autoHide: "toolWindows.modes.autoHide",
  float: "toolWindows.modes.float",
};

const isMode = (v: string): v is ToolWindowMode =>
  (TOOL_WINDOW_MODES as readonly string[]).includes(v);
const isSlot = (v: string): v is SlotId =>
  (SLOT_IDS as readonly string[]).includes(v);

type Props = {
  id: string;
  items?: ToolWindowDefinition["menuItems"];
} & Omit<React.ComponentProps<typeof DropdownMenuContent>, "children">;

/**
 * 工具窗的 ⋯ 菜单（spec「⋯ 菜单」），图标右键弹出的也是这一份：视图模式与移到
 * （当前项打勾）、最大化、隐藏、恢复默认布局。
 */
export function ToolWindowMenuContent({ id, items, ...contentProps }: Props) {
  // 内容单独一个组件：菜单关着时不渲染，也不订阅布局。
  return (
    <DropdownMenuContent className="min-w-52" {...contentProps}>
      <MenuItems id={id} items={items} />
    </DropdownMenuContent>
  );
}

function MenuItems({ id, items }: Pick<Props, "id" | "items">) {
  const { t } = useUiTranslation();
  const { shortcuts, moveWindow, restoreDefaults } =
    useToolWindowLayoutContext();
  const mode = useLayoutState((s) => modeOfWindow(s, id));
  const slot = useLayoutState((s) => slotOfWindow(s, id));
  const shown = useLayoutState(selectIsToolWindowShown(id));
  const maximized = useLayoutState((s) => s.maximized === id);
  const setMode = useLayoutState((s) => s.setMode);
  const hide = useLayoutState((s) => s.hide);
  const toggleMaximize = useLayoutState((s) => s.toggleMaximize);
  const requestFocus = useLayoutState((s) => s.requestFocus);

  return (
    <>
      <DropdownMenuLabel className="text-2xs font-medium text-muted-foreground">
        {t("toolWindows.menu.viewMode")}
      </DropdownMenuLabel>
      <DropdownMenuRadioGroup
        value={mode}
        onValueChange={(v) => {
          if (!isMode(v)) return;
          setMode(id, v);
          // 换模式可能把它挪到另一处渲染（停靠 ↔ 浮动），焦点跟过去。
          requestFocus(id);
        }}
      >
        {TOOL_WINDOW_MODES.map((m) => (
          <DropdownMenuRadioItem key={m} value={m}>
            {t(MODE_LABEL_KEYS[m])}
          </DropdownMenuRadioItem>
        ))}
      </DropdownMenuRadioGroup>
      <DropdownMenuSeparator />
      <DropdownMenuLabel className="text-2xs font-medium text-muted-foreground">
        {t("toolWindows.menu.moveTo")}
      </DropdownMenuLabel>
      <DropdownMenuRadioGroup
        value={slot}
        onValueChange={(v) => {
          if (isSlot(v)) moveWindow(id, v);
        }}
      >
        {SLOT_IDS.map((s) => (
          <DropdownMenuRadioItem key={s} value={s}>
            {t(SLOT_LABEL_KEYS[s])}
          </DropdownMenuRadioItem>
        ))}
      </DropdownMenuRadioGroup>
      <DropdownMenuSeparator />
      <DropdownMenuItem disabled={!shown} onSelect={() => toggleMaximize(id)}>
        {maximized
          ? t("toolWindows.menu.restore")
          : t("toolWindows.menu.maximize")}
        <MenuShortcut label={shortcuts?.actionLabel("maximize")} />
      </DropdownMenuItem>
      <DropdownMenuItem disabled={!shown} onSelect={() => hide(id)}>
        {t("toolWindows.hide")}
        <MenuShortcut label={shortcuts?.actionLabel("hide")} />
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={restoreDefaults}>
        {t("toolWindows.menu.restoreDefaults")}
      </DropdownMenuItem>
      {items && items.length > 0 ? (
        <>
          <DropdownMenuSeparator />
          <ToolWindowOwnMenuItems items={items} />
        </>
      ) : null}
    </>
  );
}

/** 窗口自己的菜单项（应用的「从右侧移除」等），图标条与手机弹层是同一份。 */
export function ToolWindowOwnMenuItems({
  items,
}: {
  items: NonNullable<ToolWindowDefinition["menuItems"]>;
}) {
  return items.map((item) => (
    <DropdownMenuItem key={item.label} onSelect={item.onSelect}>
      {item.label}
    </DropdownMenuItem>
  ));
}

function MenuShortcut({ label }: { label: string | undefined }) {
  if (!label) return null;
  return (
    <kbd className="ml-auto pl-4 font-sans text-xs text-muted-foreground">
      {label}
    </kbd>
  );
}
