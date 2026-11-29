import * as React from "react";

/**
 * 弹层开合：宿主没接 `open` 时自己管；接了就听宿主的（控制台要把它挂到「系统返回先关
 * 弹层」上），开合意图一律经 `onOpenChange` 报给宿主。
 */
export function usePickerOpen(
  open: boolean | undefined,
  onOpenChange: ((open: boolean) => void) | undefined,
): [boolean, (open: boolean) => void] {
  const [inner, setInner] = React.useState(false);
  const setOpen = React.useCallback(
    (next: boolean) => {
      setInner(next);
      onOpenChange?.(next);
    },
    [onOpenChange],
  );
  return [open ?? inner, setOpen];
}
