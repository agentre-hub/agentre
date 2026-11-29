import * as React from "react";
import { Cpu } from "lucide-react";

import { AgentBackendLogo } from "../engine/ai-brand-logo";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";

import { usePickerOpen } from "./use-picker-open";

/** 引擎配置那一颗的一个候选：宿主从自己的引擎配置清单换算出来。 */
export interface BoardEngineOption {
  /** 宿主的引擎配置标识（桌面端是本地 id 的字符串，控制台是同步标识）。 */
  id: string;
  name: string;
  /** 运行时类型，决定图标。 */
  type: string;
  /** 模型来源是供应商时它的名字；原生登录时不填。 */
  providerName?: string;
}

export interface BoardEnginePillProps {
  /** 共享 pill 形状（`TASK_PILL_CLASS` 经 `ExecPillContext.className` 递给宿主）。 */
  className: string;
  profiles: readonly BoardEngineOption[];
  /** 清单真的读到了：只有这时才能断定任务上的那份已经删了。 */
  loaded: boolean;
  /** 选中的引擎配置标识；空串 = 跟随成员生效的那份。 */
  value: string;
  onChange: (id: string) => void;
  disabled?: boolean;
  /** 宿主要自己管弹层开合时传（如挂到系统返回上）；不传由组件自己管。 */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}

const ROW_CLASS =
  "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-2 text-left text-xs transition-colors hover:bg-accent focus-visible:focus-outline";

/**
 * 任务表单执行段的**引擎配置**那一颗（规格 2026-11-25「看板任务」）：可选，不选 = 跟随
 * 成员；从任务开会话时它就是本会话换用的那份。
 *
 * 任务上的那份被删了就退回「跟随成员」—— 带着它开会话只会换来「引擎配置不存在」，保存时
 * 也会被按引用拒掉。只在清单**真的读到过**之后才判：还没读到时清单同样是空的，此刻清掉
 * 等于悄悄换掉用户的选择。
 */
export function BoardEnginePill({
  className,
  profiles,
  loaded,
  value,
  onChange,
  disabled,
  open: openProp,
  onOpenChange,
}: BoardEnginePillProps) {
  const { t } = useUiTranslation();
  const [open, setOpen] = usePickerOpen(openProp, onOpenChange);
  const selected = value ? profiles.find((p) => p.id === value) : undefined;

  React.useEffect(() => {
    if (loaded && value && !selected) onChange("");
  }, [loaded, value, selected, onChange]);

  const pick = (id: string) => {
    onChange(id);
    setOpen(false);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="board-engine-pill"
          disabled={disabled}
          className={className}
          aria-label={t("board.exec.engineAria")}
        >
          {selected ? (
            <span aria-hidden="true" className="inline-flex shrink-0">
              <AgentBackendLogo
                backendType={selected.type}
                className="size-3 rounded-sm"
              />
            </span>
          ) : (
            <Cpu className="size-3 shrink-0" aria-hidden="true" />
          )}
          <span
            className={cn("truncate", !selected && "text-muted-foreground")}
          >
            {selected
              ? selected.name || selected.id
              : t("board.exec.followMember")}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-0">
        <div className="px-3 pt-2 pb-1 text-2xs font-semibold">
          {t("board.exec.enginePickerTitle")}
        </div>
        <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto p-1">
          <button
            type="button"
            data-testid="board-engine-row-follow"
            onClick={() => pick("")}
            className={cn(ROW_CLASS, !value && "bg-button-fill")}
          >
            {t("board.exec.followMember")}
          </button>
          {profiles.map((p) => (
            <button
              key={p.id}
              type="button"
              data-testid={`board-engine-row-${p.id}`}
              onClick={() => pick(p.id)}
              className={cn(ROW_CLASS, p.id === value && "bg-button-fill")}
            >
              <span aria-hidden="true" className="inline-flex shrink-0">
                <AgentBackendLogo
                  backendType={p.type}
                  className="size-3.5 rounded-sm"
                />
              </span>
              <span className="min-w-0 truncate font-semibold">
                {p.name || p.id}
              </span>
              {p.providerName ? (
                <span className="ml-auto min-w-0 truncate text-2xs text-muted-foreground">
                  {p.providerName}
                </span>
              ) : null}
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}
