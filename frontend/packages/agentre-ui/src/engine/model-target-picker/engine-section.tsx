// 模型胶囊弹层顶部的「引擎配置」一节（规格 2026-11-25「会话」）：新会话默认用成员生效的那
// 份，可为本会话换一份；第一轮发出后会话已钉住，只读显示钉住的那份。哪些配置可选、哪份是
// 成员默认、是否已锁由宿主给出。
import * as React from "react";
import { Lock } from "lucide-react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { cn } from "../../lib/utils";
import { BackendLogo } from "../ai-brand-logo";

import type { PickerEngineSection } from "./types";

export function EngineProfileSection({
  section,
  touch = false,
}: {
  section: PickerEngineSection;
  /** 触屏的底部面板：可选的行不小于 44px。 */
  touch?: boolean;
}) {
  const { t } = useTranslation();
  const titleId = React.useId();
  const selected = section.options.find((o) => o.id === section.selectedId);

  return (
    <div data-testid="picker-engine-section" className="px-[5px] pt-[5px]">
      <div
        id={titleId}
        className="px-2.5 pb-1 pt-1.5 font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground"
      >
        {t("modelTargetPicker.engine.title")}
      </div>
      {section.locked ? (
        <div className="flex items-center gap-2 rounded-md px-2.5 py-1.5 text-xs">
          {selected ? (
            <>
              <span aria-hidden="true" className="inline-flex">
                <BackendLogo
                  backendType={selected.runtime}
                  className="size-3.5 rounded-sm"
                />
              </span>
              <span className="min-w-0 truncate font-medium">
                {selected.name}
              </span>
            </>
          ) : null}
          <span className="ml-auto flex shrink-0 items-center gap-1 text-2xs text-muted-foreground">
            <Lock className="size-3" aria-hidden="true" />
            {t("modelTargetPicker.engine.locked")}
          </span>
        </div>
      ) : (
        <div role="radiogroup" aria-labelledby={titleId}>
          {section.options.map((o) => {
            const checked = o.id === section.selectedId;
            return (
              <button
                key={o.id}
                type="button"
                role="radio"
                aria-checked={checked}
                onClick={() => section.onSelect?.(o.id)}
                className={cn(
                  "flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-accent focus-visible:focus-outline",
                  touch && "min-h-11",
                  checked && "bg-button-fill",
                )}
              >
                <span aria-hidden="true" className="inline-flex">
                  <BackendLogo
                    backendType={o.runtime}
                    className="size-3.5 rounded-sm"
                  />
                </span>
                <span className="min-w-0 truncate font-medium">{o.name}</span>
                {o.id === section.memberDefaultId ? (
                  <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 text-2xs text-primary-text">
                    {t("modelTargetPicker.engine.memberDefault")}
                  </span>
                ) : null}
                {o.detail ? (
                  <span className="ml-auto min-w-0 shrink truncate text-2xs text-muted-foreground">
                    {o.detail}
                  </span>
                ) : null}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
