/** 仅支持本地 CLI 启动命令的后端才暴露「复制启动命令」（菜单与 ⌘K 共用口径）。 */
function supportsCopyLaunchCommand(backendType?: string): boolean {
  return (
    backendType === "claudecode" ||
    backendType === "codex" ||
    backendType === "piagent"
  );
}

export { supportsCopyLaunchCommand };
