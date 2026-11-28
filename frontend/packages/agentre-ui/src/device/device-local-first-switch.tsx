// 「在这台电脑上，本机始终排第一」：只有桌面端宿主有这个开关（控制台没有「这台电脑」），
// 放在设备列表上方。
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Switch } from "../ui/switch";

export function DeviceLocalFirstSwitch({
  checked,
  onCheckedChange,
  disabled,
}: {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
}) {
  const { t } = useUiTranslation();
  const id = React.useId();
  const hintId = `${id}-hint`;
  return (
    <div className="flex items-start justify-between gap-4 rounded-md bg-field-fill px-3 py-2.5">
      <div className="flex min-w-0 flex-col gap-0.5">
        <label htmlFor={id} className="text-sm font-medium">
          {t("devices.localFirst.label")}
        </label>
        <p id={hintId} className="text-xs text-muted-foreground">
          {t("devices.localFirst.hint")}
        </p>
      </div>
      <Switch
        id={id}
        checked={checked}
        disabled={disabled}
        aria-describedby={hintId}
        onCheckedChange={onCheckedChange}
      />
    </div>
  );
}
