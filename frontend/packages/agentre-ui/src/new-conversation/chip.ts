import { cn } from "../lib/utils";

/** 新建对话页三颗选择按钮（Agent / 项目 / 设备）共用的 chip 外观。 */
export function newConversationChipClass(touch: boolean): string {
  return cn(
    "inline-flex min-w-0 shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-2 text-xs text-foreground outline-none transition-colors hover:bg-button-fill focus-visible:focus-outline data-[state=open]:bg-button-fill disabled:cursor-not-allowed disabled:opacity-60 [&>svg]:size-3.5 [&>svg]:shrink-0",
    touch ? "min-h-11 bg-button-fill px-3 text-sm" : "h-8",
  );
}

/**
 * 手机「新建对话」按钮行里的一颗：44px、按内容定宽不截短、没有下拉箭头（整行都是按钮，
 * 箭头只会让每颗更宽）。
 */
export function stripChipClass(): string {
  return "inline-flex h-11 shrink-0 cursor-pointer items-center gap-1.5 rounded-xl bg-button-fill px-3 text-sm whitespace-nowrap text-foreground outline-none transition-colors active:bg-button-fill-hover focus-visible:focus-outline-inset disabled:cursor-not-allowed disabled:opacity-60 [&>svg]:size-4 [&>svg]:shrink-0";
}
