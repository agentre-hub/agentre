/** 引擎配置标识：桌面是本地数字 id，server 是同步字符串 id；0 / "" / null / undefined 都是「没有」。 */
export type EngineKey = number | string | null | undefined;

function isNone(key: EngineKey): boolean {
  return key == null || key === 0 || key === "";
}

/**
 * 成员的模型 / 力度覆盖是否轮得到这一个任务或草稿（规格 2026-12-10 决策 4）：只有它用的正是
 * 成员生效的那份引擎配置时才跟随；换用另一份就完全按那份配置。与 Go
 * `pkg/syncwire/dispatch.SessionUsesMemberEngine` 同判据——实际配置取「选中的，否则成员的」，
 * 非空且等于成员生效的那份；任一方没有引擎配置都不算。
 */
export function followsMemberEngine(
  chosen: EngineKey,
  memberEffective: EngineKey,
): boolean {
  const used = isNone(chosen) ? memberEffective : chosen;
  return !isNone(used) && used === memberEffective;
}
