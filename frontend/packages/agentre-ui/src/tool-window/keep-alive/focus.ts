const TABBABLE = [
  "a[href]",
  "button",
  "input",
  "select",
  "textarea",
  "iframe",
  "summary",
  "audio[controls]",
  "video[controls]",
  '[contenteditable]:not([contenteditable="false"])',
  "[tabindex]",
].join(",");

function isTabbable(el: HTMLElement): boolean {
  if (Number(el.getAttribute("tabindex") ?? 0) < 0) return false;
  if (
    el.matches(":disabled, [data-keep-alive-guard], [data-radix-focus-guard]")
  )
    return false;
  if (el.closest("[inert]") !== null) return false;
  return (
    el.getClientRects().length > 0 &&
    !["hidden", "collapse"].includes(getComputedStyle(el).visibility)
  );
}

/** root 里第一个 / 最后一个能用 Tab 到达的元素。 */
export function edgeTabbable(
  root: ParentNode,
  edge: "first" | "last",
): HTMLElement | null {
  const all = Array.from(root.querySelectorAll<HTMLElement>(TABBABLE));
  if (edge === "last") all.reverse();
  return all.find(isTabbable) ?? null;
}

/**
 * 从 from 继续往前 / 往后按 Tab 会落到的元素，跳过常驻层里的内容（它们只经自己的
 * 占位进入）。走到头就绕回另一端。withGuards 时占位的接缝也算一站。
 */
export function neighbourTabbable(
  from: Element,
  direction: "next" | "previous",
  withGuards = false,
): HTMLElement | null {
  const stops = (el: HTMLElement) =>
    isTabbable(el) || (withGuards && el.matches("[data-keep-alive-guard]"));
  const all = Array.from(
    from.ownerDocument.querySelectorAll<HTMLElement>(TABBABLE),
  ).filter((el) => el.closest("[data-keep-alive-item]") === null);
  if (direction === "previous") all.reverse();
  const side =
    direction === "next"
      ? Node.DOCUMENT_POSITION_FOLLOWING
      : Node.DOCUMENT_POSITION_PRECEDING;
  const ahead = all.filter(
    (el) => (from.compareDocumentPosition(el) & side) !== 0,
  );
  return ahead.find(stops) ?? all.find(stops) ?? null;
}
