/**
 * 「上下文窗口」留空时输入框里淡显的内容：此刻会用的长度；不知道时用 empty。
 * 与填好的值同一种写法（纯数字），用户照着改即可。
 */
export function contextWindowPlaceholder(
  tokens: number | undefined,
  empty = "—",
): string {
  return tokens && tokens > 0 ? String(tokens) : empty;
}
