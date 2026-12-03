import * as React from "react";

import { LlmProvidersPanel as SharedLlmProvidersPanel } from "@agentre-hub/agentre-ui";

import { createDesktopEngineSettingsPorts } from "./engine-ports-desktop";
import { useRefreshSignal } from "./use-refresh-signal";

/** Desktop composition root: rendering lives in @agentre-hub/agentre-ui. */
export function LlmProvidersPanel(props: {
  onOpenEngineProfiles?: () => void;
  renderHeader?: (actions: React.ReactNode) => React.ReactNode;
}) {
  // config:changed（本机写入）/ sync:applied（多端同步落地）到达时就地重拉，走面板
  // 既有的 refreshSignal 端口——不显示提示条或 loading 横幅（「Real-time refresh」）。
  const refreshSignal = useRefreshSignal();
  // 端口对象的身份要稳定：「谁能连到」的读取以端口为依赖。
  const ports = React.useMemo(() => createDesktopEngineSettingsPorts(), []);
  return (
    <SharedLlmProvidersPanel
      ports={ports}
      refreshSignal={refreshSignal}
      {...props}
    />
  );
}
