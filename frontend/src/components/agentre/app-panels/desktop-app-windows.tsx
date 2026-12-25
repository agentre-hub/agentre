import * as React from "react";
import { useNavigate } from "react-router-dom";

import {
  AppPanel,
  AppPanelAddButton,
  AppPanelPicker,
  useAppPanelWindows,
  type AppPanelDevice,
  type AppPanelProps,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";

import { appDetailPath, appMarketPath } from "@/lib/app-routing";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import type { chat_svc } from "../../../../wailsjs/go/models";

import type { AppsPageLinkState } from "../apps-page/apps-page-link";

import { desktopAppPanels } from "./desktop-app-panels";

function DesktopAppPanel(props: Omit<AppPanelProps, "onOpenSettings">) {
  const navigate = useNavigate();
  return (
    <AppPanel
      {...props}
      onOpenSettings={(app) =>
        navigate(appDetailPath(app.id), {
          state: { appTab: "settings" } satisfies AppsPageLinkState,
        })
      }
    />
  );
}

const renderPanel = (props: Omit<AppPanelProps, "onOpenSettings">) => (
  <DesktopAppPanel {...props} />
);

function DesktopAppPicker(props: {
  scope: string;
  sessionDevice: AppPanelDevice;
  close: () => void;
}) {
  const navigate = useNavigate();
  return (
    <AppPanelPicker
      panels={desktopAppPanels}
      scope={props.scope}
      sessionDevice={props.sessionDevice}
      onPick={(id) => {
        const { show, requestFocus } = useToolWindowLayout.getState();
        show(id);
        requestFocus(id);
        props.close();
      }}
      onOpenMarket={() => navigate(appMarketPath)}
    />
  );
}

/** 这条对话右侧的应用窗口，与图标条末尾的「添加应用」。会话还没载入时两样都没有。 */
export function useDesktopAppWindows(
  session: chat_svc.ChatSessionDetail | null | undefined,
): { windows: ToolWindowDefinition[]; addButton: React.ReactNode } {
  const scope = session
    ? session.projectId
      ? `project:${session.projectId}`
      : "free"
    : null;
  const fingerprint = session?.deviceID ?? "";
  const name = session?.deviceName ?? "";
  const sessionDevice = React.useMemo(
    () => ({ fingerprint, name }),
    [fingerprint, name],
  );
  const windows = useAppPanelWindows({
    panels: desktopAppPanels,
    scope,
    sessionDevice,
    layout: useToolWindowLayout,
    renderPanel,
  });
  return {
    windows,
    addButton:
      scope === null ? null : (
        <AppPanelAddButton>
          {(close) => (
            <DesktopAppPicker
              scope={scope}
              sessionDevice={sessionDevice}
              close={close}
            />
          )}
        </AppPanelAddButton>
      ),
  };
}
