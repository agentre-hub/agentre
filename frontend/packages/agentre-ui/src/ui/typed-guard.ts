/**
 * 弹窗里「打过字」的识别，DialogContent 与 DialogShell 共用：填过的内容不能因为误点
 * 遮罩丢掉，而每个弹窗各自算一遍「有没有填」总会漏。
 *
 * 只认打字：任何一格的现值和它第一次被改之前不同就算；改回原值不算。搜索框与
 * combobox（命令面板、选择器的过滤框）不算——里面的字丢了无所谓。附件、多步表单、
 * 换选项这类不是打字的草稿，由调用方用 `dirty` 明说。
 */
import * as React from "react";

type TextField = HTMLInputElement | HTMLTextAreaElement;

const NOT_TYPED = new Set([
  "button",
  "checkbox",
  "color",
  "file",
  "hidden",
  "image",
  "radio",
  "range",
  "reset",
  "search",
  "submit",
]);

function typedField(target: EventTarget | null): HTMLElement | null {
  if (!(target instanceof HTMLElement)) return null;
  if (target.getAttribute("role") === "combobox") return null;
  if (target instanceof HTMLTextAreaElement) return target;
  if (target instanceof HTMLInputElement) {
    return NOT_TYPED.has(target.type) ? null : target;
  }
  return target.closest<HTMLElement>('[contenteditable="true"]');
}

function valueOf(field: HTMLElement): string {
  return field instanceof HTMLInputElement ||
    field instanceof HTMLTextAreaElement
    ? (field as TextField).value
    : (field.textContent ?? "");
}

/** 输入法正在选字：这一下 Esc 是取消候选，不是关窗。WebKit 在候选结束后才发，只能认 229。 */
function isImeKey(event: KeyboardEvent): boolean {
  return event.isComposing || event.keyCode === 229;
}

export function useTypedGuard(dirty: boolean | undefined) {
  const originalsRef = React.useRef(new Map<HTMLElement, string>());

  return React.useMemo(() => {
    // React 事件会从弹窗里再开的浮层冒泡上来，那些输入框不归这个弹窗管。
    const own = (event: React.SyntheticEvent<HTMLElement>) => {
      const field = typedField(event.target);
      return field && event.currentTarget.contains(field) ? field : null;
    };
    const typed = () => {
      for (const [field, original] of originalsRef.current) {
        if (!field.isConnected) originalsRef.current.delete(field);
        else if (valueOf(field) !== original) return true;
      }
      return false;
    };
    return {
      onFocusCapture: (event: React.FocusEvent<HTMLElement>) => {
        const field = own(event);
        if (field && !originalsRef.current.has(field)) {
          originalsRef.current.set(field, valueOf(field));
        }
      },
      onInputCapture: (event: React.FormEvent<HTMLElement>) => {
        // 没经过聚焦就变了（脚本填入）：原值已经看不到，按原来是空的算。
        const field = own(event);
        if (field && !originalsRef.current.has(field)) {
          originalsRef.current.set(field, "");
        }
      },
      blockOutside: (event: Event) => {
        if (dirty ?? typed()) event.preventDefault();
      },
      blockImeEscape: (event: KeyboardEvent) => {
        if (isImeKey(event)) event.preventDefault();
      },
    };
  }, [dirty]);
}
