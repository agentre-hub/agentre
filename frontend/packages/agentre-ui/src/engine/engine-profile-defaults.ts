// 新建引擎配置时写进去的初值：默认跳过审批（规格 2026-12-18 决策 9）。手动新建的编辑器
// 与扫描 CLI 自动建的配置都从这里取，两个入口建出来的同类配置才会一样。
//
// 只管「新建」。字段留空的含义不变（Claude Code 留空 = acceptEdits，Codex 留空 = CLI
// 默认），编辑既有配置时不许拿它补值。
import type {
  ApprovalValue,
  BackendType,
  EnvEntry,
  SandboxValue,
} from "./engine-profiles-shared";

export type EngineProfileDefaults = {
  defaultPermissionMode: string;
  sandbox: SandboxValue;
  approval: ApprovalValue;
  env: EnvEntry[];
};

export function newEngineProfileDefaults(
  type: BackendType,
): EngineProfileDefaults {
  return {
    defaultPermissionMode: type === "claudecode" ? "bypassPermissions" : "",
    sandbox: type === "codex" ? "danger-full-access" : "",
    approval: type === "codex" ? "never" : "",
    // 以 root 跑的 agentred 上，claude CLI 会拒绝 bypassPermissions；这个键让它跳过检查。
    env: type === "claudecode" ? [{ key: "IS_SANDBOX", value: "1" }] : [],
  };
}

/**
 * 新建时换类型：撤掉上一类型带进来、用户没改过的默认环境变量，补上新类型的。用户自己填的
 * 键（包括把同名键改成别的值）原样留下。
 */
export function envAfterTypeChange(
  entries: EnvEntry[],
  from: BackendType,
  to: BackendType,
): EnvEntry[] {
  const previous = newEngineProfileDefaults(from).env;
  const kept = entries.filter(
    (e) => !previous.some((p) => p.key === e.key && p.value === e.value),
  );
  const added = newEngineProfileDefaults(to).env.filter(
    (d) => !kept.some((e) => e.key.trim() === d.key),
  );
  return [...kept, ...added];
}
