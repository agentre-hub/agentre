import * as React from "react";
import {
  useCLIModels,
  type CliModelCatalog,
  type CliModelChoice,
  type CliModelPickerState,
} from "@agentre-hub/agentre-ui";
import { SetChatSessionCLIModel } from "../../../../wailsjs/go/app/App";

import { engineProfileCLIModelsOn } from "../cli-models-port";

const EMPTY_CLI_CATALOG: CliModelCatalog = { models: [] };

export function useChatCLIModel({
  engineProfileId,
  device = "",
  enabled,
  sessionId = 0,
  persistedMode = "",
  persistedValue = "",
  onChosen,
  onSwitched,
  onFailed,
}: {
  /** 会话钉住的引擎配置（新会话：这次要用的那份）；没有时不取目录。 */
  engineProfileId?: number;
  /** 执行这份配置的设备指纹（会话所在的设备）；空 = 本机。 */
  device?: string;
  enabled: boolean;
  sessionId?: number;
  persistedMode?: string;
  persistedValue?: string;
  onChosen: () => void;
  onSwitched?: () => void;
  /**
   * 持久化切换被拒（spec 2026-11-10 A2）：值本来就没动，宿主负责告知——toast 说
   * 「仍是 <原值>」、原话进详情、弹层列表下方一行本地化事实。原话不回到弹层里。
   */
  onFailed?: (cause: unknown) => void;
}) {
  const [mode, setMode] = React.useState(persistedMode);
  const [value, setValue] = React.useState(persistedValue);
  const generation = React.useRef(0);
  // 目录按「这份引擎配置 × 这台设备」取：换设备就是换一个端口身份，共享目录随之重取。
  const listCLIModels = React.useMemo(
    () => engineProfileCLIModelsOn(device),
    [device],
  );
  const directory = useCLIModels({
    backendId: engineProfileId,
    enabled,
    listCLIModels,
  });
  React.useEffect(() => {
    generation.current++;
    setMode(persistedMode);
    setValue(persistedValue);
  }, [sessionId, engineProfileId, persistedMode, persistedValue]);
  const choose = React.useCallback(
    async (choice?: CliModelChoice) => {
      const current = ++generation.current;
      const nextMode = choice?.mode ?? "",
        nextValue = choice?.mode === "fixed" ? choice.value : "";
      try {
        if (sessionId > 0)
          await SetChatSessionCLIModel({
            sessionId,
            mode: nextMode,
            value: nextValue,
          });
        if (current !== generation.current) return false;
        setMode(nextMode);
        setValue(nextValue);
        onChosen();
        if (sessionId > 0) onSwitched?.();
        return true;
      } catch (err) {
        if (current === generation.current) onFailed?.(err);
        return false;
      }
    },
    [sessionId, onChosen, onSwitched, onFailed],
  );
  const clear = React.useCallback(() => {
    generation.current++;
    setMode("");
    setValue("");
  }, []);
  // 下面几样都会经 useProviderPill 递进 memo 的 composer 底栏:输入不变时身份必须
  // 不变,否则宿主每重渲染一次(流式输出期间是每个文字 delta)底栏就跟着重渲染。
  const choice = React.useMemo<CliModelChoice | undefined>(
    () =>
      mode === "fixed"
        ? { mode: "fixed", value }
        : mode === "cli-default"
          ? { mode: "cli-default" }
          : undefined,
    [mode, value],
  );
  // 未启用时共享包每次渲染都现拼一份空目录;这一侧收成同一个常量。
  const catalog = enabled ? directory.catalog : EMPTY_CLI_CATALOG;
  const cliModels = React.useMemo<CliModelPickerState | undefined>(
    () =>
      enabled
        ? {
            ...directory.catalog,
            loading: directory.loading,
            choice,
            onChange: choose,
            onRefresh: directory.refresh,
          }
        : undefined,
    [
      enabled,
      directory.catalog,
      directory.loading,
      directory.refresh,
      choice,
      choose,
    ],
  );
  const inherit = React.useCallback(() => choose(), [choose]);
  return React.useMemo(
    () => ({
      mode,
      value,
      choice,
      cliModels,
      clear,
      inherit,
      catalog,
      loading: directory.loading,
    }),
    [
      mode,
      value,
      choice,
      cliModels,
      clear,
      inherit,
      catalog,
      directory.loading,
    ],
  );
}
