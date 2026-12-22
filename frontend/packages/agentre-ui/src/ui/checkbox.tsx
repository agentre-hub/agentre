import * as React from "react";
import { Checkbox as CheckboxPrimitive } from "radix-ui";
import { Check } from "lucide-react";

import { cn } from "../lib/utils";
import { TOUCH_HIT_AREA, useTouch } from "./touch";

function Checkbox({
  className,
  ...props
}: React.ComponentProps<typeof CheckboxPrimitive.Root>) {
  const isTouch = useTouch();
  return (
    <CheckboxPrimitive.Root
      data-slot="checkbox"
      className={cn(
        // 未选中态没有填充,边框就是这个控件的全部可见信息,所以用
        // --control-border 而不是 --border(后者是安静的分隔线,对 bg-secondary
        // 只有 ~1.1:1,表头里的全选框会整个消失)。守卫见 checkbox.test.tsx。
        "peer size-4 shrink-0 rounded-sm border border-control-border shadow-xs transition-shadow outline-none focus-visible:focus-outline disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:border-primary data-[state=checked]:bg-primary data-[state=checked]:text-primary-foreground dark:data-[state=checked]:border-primary dark:data-[state=checked]:bg-primary",
        isTouch && TOUCH_HIT_AREA,
        className,
      )}
      {...props}
    >
      <CheckboxPrimitive.Indicator
        data-slot="checkbox-indicator"
        className="flex items-center justify-center text-current transition-none"
      >
        <Check className="size-3.5" />
      </CheckboxPrimitive.Indicator>
    </CheckboxPrimitive.Root>
  );
}

export { Checkbox };
