import * as React from "react";
import { Unlink } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import { removedMachineLabel } from "./removed-machine-label";
import { StatusBanner } from "./status-banner";

/**
 * 「这条对话钉住的那台机器已被移除」。
 *
 * 与 `MachineOfflineBanner` 是两档，不是同一档换了个词：离线是等它回来，移除是回不来了
 * ——会话的上下文留在那台机器上，不会换到别处继续；能做的只有重新配对，或用同样的开头
 * 新建一条。所以这里**一个字都不提**「离线」「等它上线」，tone 取 `settled`（既成事实，
 * 不是要去处理的警报），正文按 spec 2026-11-30「会话所在设备已移除」逐字给。
 *
 * 宿主给后端答出的最后名称与指纹，怎么称呼由 `removedMachineLabel` 决定。
 * 本包不猜「移除」——那是后端的结论。
 *
 * 出口仍是唯一的那一个「新建一个会话」：文案与形态两端一致，宿主只给「按下去往哪走」。
 */
export type MachineRemovedBannerProps = {
  /** 那台机器最后的名称；没有时标题改用指纹前 12 位，悬停可看完整指纹。 */
  machineName?: string;
  fingerprint: string;
  /** 按下「新建一个会话」时宿主要做的事（两端路由不同，包只回调、不导航）。 */
  onStartNew: () => void;
  sticky?: boolean;
  /** 其余属性透传给外壳（见 `StatusBanner`）。 */
} & Omit<
  React.ComponentPropsWithoutRef<"div">,
  "title" | "className" | "action"
>;

export function MachineRemovedBanner({
  machineName,
  fingerprint,
  onStartNew,
  sticky,
  ...rest
}: MachineRemovedBannerProps) {
  const { t } = useUiTranslation();
  const label = removedMachineLabel(machineName, fingerprint);
  return (
    <StatusBanner
      {...rest}
      tone="settled"
      sticky={sticky}
      icon={<Unlink className="size-4" aria-hidden />}
      title={
        <span title={label.title}>
          {t("sessionStatus.machineRemoved.title", { machine: label.text })}
        </span>
      }
      body={t("sessionStatus.machineRemoved.body")}
      action={
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="w-full @md:w-auto"
          onClick={onStartNew}
        >
          {t("sessionStatus.machineRemoved.startNew")}
        </Button>
      }
    />
  );
}
