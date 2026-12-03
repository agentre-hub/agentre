/**
 * 路径的最后一段（工作根没有登记名时的显示名）：去掉末尾分隔符，`/` 与 `\` 都认；
 * 没有可显示的一段（如 `/`）时原样交回。
 */
export function pathBasename(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, "");
  return trimmed.split(/[\\/]/).pop() || path;
}
