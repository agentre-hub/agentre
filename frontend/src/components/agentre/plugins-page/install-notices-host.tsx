import * as React from "react";
import { useNavigate } from "react-router-dom";
import { InstallNotices } from "@agentre-hub/agentre-ui";

import { pluginSettingsPath } from "@/lib/app-routing";

/** 市场安装的结果通知：安装弹窗关了、离开了插件页之后，也在任何页面告诉用户装好没有。 */
export function InstallNoticesHost(): React.ReactElement {
  const navigate = useNavigate();
  return (
    <InstallNotices
      onOpen={({ appId, syncId }) => {
        if (appId) navigate(`/apps/${encodeURIComponent(appId)}`);
        else if (syncId) navigate(pluginSettingsPath(syncId));
      }}
    />
  );
}
