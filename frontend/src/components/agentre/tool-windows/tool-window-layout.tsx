import * as React from "react";

import {
  ToolWindowLayout as SharedToolWindowLayout,
  type ToolWindowLayoutProps,
  type ToolWindowShortcuts,
} from "@agentre-hub/agentre-ui";
import { detectBrowserPlatform } from "@/lib/platform";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import { usePanelShown } from "../chat-panel/panel-shown";
import { useOptionalShortcutsContext } from "../shortcuts/shortcuts-provider";
import {
  formatFocusedToolWindowShortcut,
  formatToolWindowToggle,
  matchFocusedToolWindowShortcut,
} from "../shortcuts/tool-window-shortcuts";

export { rightWidthCss } from "@agentre-hub/agentre-ui";

type Props = Pick<
  ToolWindowLayoutProps,
  "windows" | "hidden" | "stripEnd" | "children"
>;

/** 共享的工具窗骨架接上桌面端的布局存储、快捷键与面板可见性。 */
export function ToolWindowLayout(props: Props) {
  return (
    <SharedToolWindowLayout
      {...props}
      store={useToolWindowLayout}
      shortcuts={useDesktopToolWindowShortcuts()}
      active={usePanelShown()}
    />
  );
}

/** 不在 ShortcutsProvider 里时按键仍然认，只是没有按键文案。 */
function useDesktopToolWindowShortcuts(): ToolWindowShortcuts {
  const platform = useOptionalShortcutsContext()?.platform;
  return React.useMemo(
    () => ({
      matchFocused: (event) =>
        matchFocusedToolWindowShortcut(
          event,
          platform ?? detectBrowserPlatform(),
        ),
      toggleLabel: (id) =>
        platform ? formatToolWindowToggle(id, platform) : "",
      actionLabel: (action) =>
        platform ? formatFocusedToolWindowShortcut(action, platform) : "",
    }),
    [platform],
  );
}
