// 单行展示标题（Tab / 侧栏 / 面板顶栏）的字符上限。
// 历史会话标题可能长达数千上万字；仅靠 CSS truncate 不会缩减 DOM 文本节点长度，
// 在 macOS WKWebView 下会被 WebKit 的 PositionIterator 逐字符回扫，导致拖拽卡顿。
export const MAX_SESSION_DISPLAY_TITLE_CHARS = 200;

export function clampSessionTitle(
  raw: string,
  maxChars = MAX_SESSION_DISPLAY_TITLE_CHARS,
): string {
  if (raw.length <= maxChars) return raw;
  // 避免在代理对（如 emoji）中间截断产出孤立高代理码元。
  const code = raw.charCodeAt(maxChars - 1);
  const cut = code >= 0xd800 && code <= 0xdbff ? maxChars - 1 : maxChars;
  return `${raw.slice(0, cut)}…`;
}
