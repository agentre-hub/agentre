import * as React from "react";

import { EngineProfilesPanel as SharedEngineProfilesPanel } from "@agentre-hub/agentre-ui";

import { useEngineAutoAddStore } from "./engine-auto-add/engine-auto-add-store";
import { createDesktopEngineSettingsPorts } from "./engine-ports-desktop";
import { openDeviceInSettings } from "./settings/device-focus";
import { useEngineProfileCreateStore } from "./settings/engine-profile-create";
import { useRefreshSignal } from "./use-refresh-signal";

/** Desktop composition root: rendering lives in @agentre-hub/agentre-ui. */
export function EngineProfilesPanel(props: {
  onOpenLlmProviders?: () => void;
  onOpenProxySettings?: () => void;
  renderHeader?: (actions: React.ReactNode) => React.ReactNode;
}) {
  // config:changed（本机写入）/ sync:applied（多端同步落地）到达时就地重拉，走面板
  // 既有的 refreshSignal 端口——不显示提示条或 loading 横幅（「Real-time refresh」）。
  const refreshSignal = useRefreshSignal();
  // 端口对象的身份要稳定：「各设备上」「删除确认」的读取以端口函数为依赖，
  // 宿主每次重渲都换一份会让它们反复重取。
  const ports = React.useMemo(() => createDesktopEngineSettingsPorts(), []);
  // 别处的「新建引擎配置」：取走一次请求交给面板开新建框（挂载时已在等的也算）。
  const createPending = useEngineProfileCreateStore((s) => s.pending);
  const [createRequest, setCreateRequest] = React.useState<number>();
  React.useEffect(() => {
    if (createPending === null) return;
    const request = useEngineProfileCreateStore.getState().consume();
    if (request !== null) setCreateRequest(request);
  }, [createPending]);
  const autoAddResult = useEngineAutoAddStore((s) => s.result);
  const dismissAutoAdd = useEngineAutoAddStore((s) => s.dismiss);
  return (
    <SharedEngineProfilesPanel
      // 自动添加在启动时就做了（EngineAutoAddHost），面板只负责把结果说一声。
      autoAddResult={autoAddResult}
      onAutoAddDismiss={dismissAutoAdd}
      // 点「各设备上」的一行：打开设置 › 设备并展开那台设备。
      onOpenDevice={openDeviceInSettings}
      createRequest={createRequest}
      ports={ports}
      refreshSignal={refreshSignal}
      // 桌面端开启草稿保护：编辑窗里填过内容后点遮罩不关（Esc 与 × 照常）。
      {...props}
    />
  );
}
