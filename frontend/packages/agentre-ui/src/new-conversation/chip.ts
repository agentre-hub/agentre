import { cn } from "../lib/utils";

/** 新建对话页三颗选择按钮（Agent / 项目 / 设备）共用的 chip 外观。 */
export function newConversationChipClass(touch: boolean): string {
  return cn(
    "inline-flex min-w-0 shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-2 text-xs text-foreground outline-none transition-colors hover:bg-button-fill focus-visible:focus-outline data-[state=open]:bg-button-fill disabled:cursor-not-allowed disabled:opacity-60 [&>svg]:size-3.5 [&>svg]:shrink-0",
    touch ? "min-h-11 bg-button-fill px-3 text-sm" : "h-8",
  );
}
