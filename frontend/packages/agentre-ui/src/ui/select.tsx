import * as React from "react";
import { Select as SelectPrimitive } from "radix-ui";
import { Check, ChevronDown, ChevronUp } from "lucide-react";

import { cn } from "../lib/utils";
import { TOUCH_MENU_ROW, useTouch } from "./touch";

/**
 * 「空 / 无」那一项的值。
 *
 * 不能直接用空串：Radix 把 `""` 留给了「清空选中」，拿它当选项值会让这一项永远
 * 显示不出来。每个调用点都要在写回自己的契约之前换回空串，所以这个哨兵摆在原语
 * 旁边 —— 否则每处各造一个，迟早有人造成 `"none"` 而正好撞上一条真数据。
 */
export const SELECT_NONE = "__none__";

const Select = SelectPrimitive.Root;
const SelectGroup = SelectPrimitive.Group;
const SelectValue = SelectPrimitive.Value;

function SelectTrigger({
  className,
  children,
  size = "sm",
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Trigger> & {
  size?: "sm" | "md";
}) {
  const isTouch = useTouch();
  return (
    <SelectPrimitive.Trigger
      data-slot="select-trigger"
      data-size={size}
      className={cn(
        "group/select-trigger flex w-full min-w-0 items-center justify-between gap-2 rounded-md bg-field-fill text-left text-sm font-medium text-foreground outline-none transition-[color,box-shadow,background-color]",
        "data-[size=sm]:h-9 data-[size=sm]:px-3 data-[size=md]:h-10 data-[size=md]:px-3.5",
        "placeholder:text-muted-foreground data-[placeholder]:text-muted-foreground",
        "hover:bg-field-fill-hover",
        // 聚焦或展开：底色回到内容页色，只剩焦点环。
        "focus-visible:bg-sheet focus-visible:focus-outline",
        "data-[state=open]:bg-sheet data-[state=open]:focus-outline",
        "disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50",
        "aria-invalid:ring-2 aria-invalid:ring-destructive",
        "[&_svg]:pointer-events-none [&_svg]:shrink-0",
        className,
        isTouch && "min-h-11",
      )}
      {...props}
    >
      <span className="flex min-w-0 items-center gap-2 truncate">
        {children}
      </span>
      <SelectPrimitive.Icon asChild>
        <ChevronDown
          className="size-3.5 text-muted-foreground transition-transform duration-150 group-data-[state=open]/select-trigger:rotate-180 group-data-[state=open]/select-trigger:text-foreground"
          aria-hidden="true"
        />
      </SelectPrimitive.Icon>
    </SelectPrimitive.Trigger>
  );
}

function SelectScrollUpButton({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.ScrollUpButton>) {
  return (
    <SelectPrimitive.ScrollUpButton
      data-slot="select-scroll-up"
      className={cn(
        "flex cursor-default items-center justify-center py-1 text-muted-foreground",
        className,
      )}
      {...props}
    >
      <ChevronUp className="size-3.5" aria-hidden="true" />
    </SelectPrimitive.ScrollUpButton>
  );
}

function SelectScrollDownButton({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.ScrollDownButton>) {
  return (
    <SelectPrimitive.ScrollDownButton
      data-slot="select-scroll-down"
      className={cn(
        "flex cursor-default items-center justify-center py-1 text-muted-foreground",
        className,
      )}
      {...props}
    >
      <ChevronDown className="size-3.5" aria-hidden="true" />
    </SelectPrimitive.ScrollDownButton>
  );
}

function SelectContent({
  className,
  children,
  position = "popper",
  sideOffset = 6,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Content>) {
  return (
    <SelectPrimitive.Portal>
      <SelectPrimitive.Content
        data-slot="select-content"
        position={position}
        sideOffset={sideOffset}
        className={cn(
          // 注意：max-h 只用纯 Tailwind 任意值，不要再嵌套 `min(..., var(...))`。
          // var(--radix-select-content-available-height) 在 Radix 把 popper 定位前是
          // guaranteed-invalid，导致整条 `min(...)` 失效、max-height 落空，弹层不限高。
          "relative z-50 max-h-[280px] min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-lg bg-popover text-popover-foreground shadow-overlay outline-none",
          "motion-safe:data-[state=open]:animate-in motion-safe:data-[state=closed]:animate-out motion-safe:data-[state=closed]:fade-out-0 motion-safe:data-[state=open]:fade-in-0 motion-safe:data-[state=closed]:zoom-out-95 motion-safe:data-[state=open]:zoom-in-95",
          "motion-safe:data-[side=bottom]:slide-in-from-top-1 motion-safe:data-[side=top]:slide-in-from-bottom-1",
          className,
        )}
        {...props}
      >
        <SelectScrollUpButton />
        <SelectPrimitive.Viewport className="p-1">
          {children}
        </SelectPrimitive.Viewport>
        <SelectScrollDownButton />
      </SelectPrimitive.Content>
    </SelectPrimitive.Portal>
  );
}

function SelectLabel({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Label>) {
  return (
    <SelectPrimitive.Label
      data-slot="select-label"
      className={cn(
        "px-2 py-1.5 font-mono text-2xs uppercase tracking-[0.08em] text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}

function SelectItem({
  className,
  children,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Item>) {
  const isTouch = useTouch();
  return (
    <SelectPrimitive.Item
      data-slot="select-item"
      className={cn(
        "relative flex w-full cursor-pointer select-none items-center gap-2 rounded-md py-1.5 pl-2 pr-7 text-sm text-foreground outline-none",
        "focus:bg-accent focus:text-accent-foreground",
        "data-[state=checked]:bg-primary-soft data-[state=checked]:text-primary-text",
        "data-[disabled]:pointer-events-none data-[disabled]:opacity-50",
        className,
        isTouch && TOUCH_MENU_ROW,
      )}
      {...props}
    >
      <SelectPrimitive.ItemText asChild>
        <span className="flex min-w-0 flex-1 items-center gap-2 truncate">
          {children}
        </span>
      </SelectPrimitive.ItemText>
      <SelectPrimitive.ItemIndicator className="absolute right-2 inline-flex size-3.5 items-center justify-center">
        <Check className="size-3.5 text-primary-text" aria-hidden="true" />
      </SelectPrimitive.ItemIndicator>
    </SelectPrimitive.Item>
  );
}

function SelectSeparator({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Separator>) {
  return (
    <SelectPrimitive.Separator
      data-slot="select-separator"
      className={cn("mx-1 my-1 h-px bg-border", className)}
      {...props}
    />
  );
}

export {
  Select,
  SelectGroup,
  SelectValue,
  SelectTrigger,
  SelectContent,
  SelectLabel,
  SelectItem,
  SelectSeparator,
};
