/**
 * 引擎运行时清单里前端要用的部分。
 *
 * 本文件由 Go 测试生成,**不要手改**。真理源:pkg/syncwire/engineruntime/engineruntime.go
 *
 * 重新生成:
 *
 *   (cd pkg/syncwire && ENGINE_RUNTIMES_TS_WRITE=1 go test ./engineruntime -run TestWriteEngineRuntimesTS)
 */

/** 要在执行设备上装 CLI 的运行时,顺序即显示顺序。 */
export const CLI_RUNTIMES = [
  "claudecode",
  "codex",
  "piagent",
  "antigravity",
] as const;

/** CLI 有自己登录、设备会报登录态的运行时。 */
export const NATIVE_LOGIN_RUNTIMES = ["claudecode", "codex"] as const;

/** 找到 CLI 就能直接建出引擎配置的运行时 → 命令名,顺序即新建顺序。 */
export const AUTO_CREATE_CLIS = {
  claudecode: "claude",
  codex: "codex",
  piagent: "pi",
} as const;
