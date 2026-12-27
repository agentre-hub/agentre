import { ChevronDown } from "lucide-react";

import type { AppView } from "../apps/types";
import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { StatusMark } from "../ui/status-mark";

import type { AppPanelTarget } from "./panel-status";

const FOLLOW = "";

/** 标题栏里的设备名：看得出面板在看哪台，点开可以固定到一台或改回跟随会话。 */
export function AppPanelDeviceMenu({
  target,
  pinned,
  sessionDeviceName,
  copies,
  onChange,
}: {
  target: AppPanelTarget;
  /** 固定到的设备；没有就是跟随。 */
  pinned: string | undefined;
  sessionDeviceName: string;
  copies: readonly AppView[];
  onChange: (device: string | null) => void;
}) {
  const { t } = useUiTranslation();
  const choices = new Map(
    copies.map((c) => [c.deviceFingerprint ?? "", c.deviceName ?? ""]),
  );
  if (pinned) choices.set(pinned, target.name);
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          aria-label={t("appPanels.device", { device: target.name })}
          className="min-w-0 shrink gap-1 px-1.5 text-2xs font-normal text-muted-foreground"
        >
          {target.online ? null : <StatusMark state="offline" />}
          <span className="truncate">{target.name}</span>
          <ChevronDown className="size-3" aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent className="min-w-48">
        <DropdownMenuRadioGroup
          value={pinned ?? FOLLOW}
          onValueChange={(v) => onChange(v === FOLLOW ? null : v)}
        >
          <DropdownMenuRadioItem value={FOLLOW}>
            {t("appPanels.followSession")}
            <span className="ml-auto pl-4 text-2xs text-muted-foreground">
              {sessionDeviceName}
            </span>
          </DropdownMenuRadioItem>
          {[...choices].map(([fingerprint, name]) => (
            <DropdownMenuRadioItem key={fingerprint} value={fingerprint}>
              {name}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
