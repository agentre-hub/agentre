import * as React from "react";
import { useTranslation } from "react-i18next";

import {
  AgentBackendLogo,
  Popover,
  PopoverContent,
  PopoverTrigger,
  cn,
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
 * 任务表单执行段的**引擎配置**那一颗（规格 2026-11-25「看板任务」）：可选，不选 = 跟随
 * 成员；从任务开会话时它就是本会话换用的那份。任务上的那份被删了就丢掉 —— 带着它开会话
 * 只会换来「引擎配置不存在」。
 */
export function BoardEnginePill({
  className,
  profiles,
  loaded,
  value,
  onChange,
  disabled,
}: BoardEnginePillProps) {
  const { t } = useTranslation();
  const [open, setOpen] = React.useState(false);
  const selected = value ? profiles.find((p) => p.id === value) : undefined;

  React.useEffect(() => {
    if (loaded && value && !selected) onChange(null);
  }, [loaded, value, selected, onChange]);

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="board-engine-pill"
          disabled={disabled}
          className={className}
          aria-label={t("issues.exec.engineAria")}
        >
          {selected ? (
            <span aria-hidden="true" className="inline-flex shrink-0">
              <AgentBackendLogo
                backendType={selected.type}
                className="size-3 rounded-sm"
              />
            </span>
          ) : null}
          <span
            className={cn("truncate", !selected && "text-muted-foreground")}
          >
            {selected ? selected.name : t("issues.exec.followMember")}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-64 p-0">
        <div className="px-3 py-2 text-2xs font-semibold">
          {t("issues.exec.enginePickerTitle")}
        </div>
        <div className="max-h-64 overflow-y-auto">
          <button
            type="button"
            data-testid="board-engine-row-follow"
            onClick={() => {
              onChange(null);
              setOpen(false);
            }}
            className="flex w-full cursor-pointer items-center gap-2 px-3 py-2 text-left text-xs transition-colors hover:bg-accent"
          >
            {t("issues.exec.followMember")}
          </button>
          {profiles.map((p) => (
            <button
              key={p.id}
              type="button"
              data-testid={`board-engine-row-${p.id}`}
              onClick={() => {
                onChange(p.id);
                setOpen(false);
              }}
              className={cn(
                "flex w-full cursor-pointer items-center gap-2 px-3 py-2 text-left text-xs transition-colors hover:bg-accent",
                p.id === value && "bg-button-fill",
              )}
            >
              <span aria-hidden="true" className="inline-flex shrink-0">
                <AgentBackendLogo
                  backendType={p.type}
                  className="size-3.5 rounded-sm"
                />
              </span>
              <span className="min-w-0 truncate font-medium">{p.name}</span>
              {p.llmProviderName ? (
                <span className="ml-auto min-w-0 truncate text-2xs text-muted-foreground">
                  {p.llmProviderName}
                </span>
              ) : null}
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}
