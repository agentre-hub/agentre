import * as React from "react";
import { SlidersHorizontal } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { useTouch } from "../ui/touch";

type OptionItem = {
  id: string;
  label: string;
  value: string;
  changed: boolean;
  control: React.ReactNode;
};

function nestedTarget(event: unknown): EventTarget | null {
  if (!event || typeof event !== "object") return null;
  const detail = (event as { detail?: { originalEvent?: Event } }).detail;
  if (detail?.originalEvent?.target) return detail.originalEvent.target;
  const target = (event as { target?: EventTarget | null }).target;
  return target ?? null;
}

function isNestedPopperTarget(
  event: unknown,
  content: HTMLElement | null,
): boolean {
  const target = nestedTarget(event);
  if (!(target instanceof Element)) return false;
  if (content?.contains(target)) return false;
  return Boolean(target.closest("[data-radix-popper-content-wrapper]"));
}

export function ComposerOptionsButton(props: {
  items: readonly OptionItem[];
  touch?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(props.touch);
  const contentRef = React.useRef<HTMLDivElement>(null);
  const [open, setOpen] = React.useState(false);

  if (props.items.length === 0) return null;

  const changedItems = props.items.filter((item) => item.changed);
  const changedText = changedItems
    .map((item) =>
      t("newConversation.options.changedItem", {
        label: item.label,
        value: item.value,
      }),
    )
    .join(t("newConversation.options.changedSeparator"));
  const ariaLabel =
    changedItems.length > 0
      ? t("newConversation.options.ariaChanged", { changed: changedText })
      : t("newConversation.options.aria");

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={ariaLabel}
          title={ariaLabel}
          data-changed={changedItems.length > 0 ? "true" : undefined}
          className={cn(
            "relative inline-flex shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:focus-outline",
            isTouch ? "size-11" : "size-8",
          )}
        >
          <SlidersHorizontal className="size-4" aria-hidden="true" />
          {changedItems.length > 0 ? (
            <span
              data-testid="composer-options-changed-mark"
              aria-hidden="true"
              className="absolute top-1 right-1 size-1.5 rounded-full bg-primary"
            />
          ) : null}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="w-60 p-1.5"
        onPointerDownOutside={(event) => {
          if (isNestedPopperTarget(event, contentRef.current)) {
            event.preventDefault();
          }
        }}
        onFocusOutside={(event) => {
          if (isNestedPopperTarget(event, contentRef.current)) {
            event.preventDefault();
          }
        }}
        onInteractOutside={(event) => {
          if (isNestedPopperTarget(event, contentRef.current)) {
            event.preventDefault();
          }
        }}
      >
        <div ref={contentRef} className="flex flex-col gap-0.5">
          {props.items.map((item) => (
            <div
              key={item.id}
              data-testid={`new-conversation-option-${item.id}`}
              className={cn(
                "flex items-center gap-2 rounded-md px-2",
                isTouch ? "min-h-11" : "min-h-9",
              )}
            >
              <span className="flex-1 text-left text-sm">{item.label}</span>
              <div className="shrink-0">{item.control}</div>
            </div>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}
