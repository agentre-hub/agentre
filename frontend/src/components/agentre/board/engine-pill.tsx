import * as React from "react";

import {
  BoardEnginePill as SharedBoardEnginePill,
  type BoardEngineOption,
} from "@agentre-hub/agentre-ui";

/** 引擎配置那一颗要的字段。 */
export type BoardEngineProfile = {
  id: number;
  name: string;
  type: string;
  llmProviderName?: string;
};

export type BoardEnginePillProps = {
  /** 共享包递过来的 pill 形状；一排触发器必须是同一串。 */
  className: string;
  profiles: readonly BoardEngineProfile[];
  /** 清单真的读到了：只有这时才能断定任务上的那份已经删了。 */
  loaded: boolean;
  /** `null` = 跟随成员生效的那份。 */
  value: number | null;
  onChange: (engineProfileId: number | null) => void;
  disabled?: boolean;
};

/**
 * 任务表单执行段的**引擎配置**那一颗（规格 2026-11-25「看板任务」）的桌面端接线：呈现与
 * 「任务上那份删了就退回跟随成员」在共享包，这里只把本地 id（数字）换成包要的字符串标识。
 */
export function BoardEnginePill({
  className,
  profiles,
  loaded,
  value,
  onChange,
  disabled,
}: BoardEnginePillProps) {
  const options = React.useMemo<BoardEngineOption[]>(
    () =>
      profiles.map((p) => ({
        id: String(p.id),
        name: p.name,
        type: p.type,
        providerName: p.llmProviderName || undefined,
      })),
    [profiles],
  );
  const handleChange = React.useCallback(
    (id: string) => onChange(id ? Number(id) : null),
    [onChange],
  );
  return (
    <SharedBoardEnginePill
      className={className}
      profiles={options}
      loaded={loaded}
      value={value ? String(value) : ""}
      onChange={handleChange}
      disabled={disabled}
    />
  );
}
