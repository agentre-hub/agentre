/**
 * 关闭主页面的默认右键菜单；调试构建里 Wails 不看这个标志，菜单照常出现。
 *
 * 不用 Wails 自己的选项：它在 macOS 上会把同一行脚本注入每个 iframe，而隔离框里没有
 * `window.wails`，脚本报错会让界面插件的内容显示失败。见 `internal/desktop/desktop.go`。
 */
export function disableDefaultContextMenu(): void {
  const { wails } = window as {
    wails?: { flags?: { disableDefaultContextMenu?: boolean } };
  };
  if (wails?.flags) wails.flags.disableDefaultContextMenu = true;
}
