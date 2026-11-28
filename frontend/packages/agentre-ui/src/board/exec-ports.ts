import type * as React from "react";

/**
 * 执行归属那一排 pill 的**端口契约**。
 *
 * Agent 的候选是纯数据（名字 + 头像色 + 图标 key / 上传图片），包里画得出来；引擎配置、
 * 设备与模型不是 —— 引擎配置要宿主的清单，设备要宿主的派发函数（设备上下线时重算），
 * 模型要宿主自己的供应商目录与兼容判据。它们都留在宿主，包只把**同一形状的触发器类串**
 * 递过去，宿主把它并进自己触发器的 `cn()`：几颗 pill 摆在同一排，不能一颗是 tone 小
 * chip、一颗是 input 描边方框。
 */

export interface BoardAgentOption {
  id: number;
  name: string;
  /** 头像色 token，如 "agent-1"。 */
  color?: string;
  /** 完整身份：上传图片 ▸ 预设 ▸ 图标 ▸ 首字母。 */
  avatarIcon?: string;
  avatarDataUrl?: string;
}

export interface ExecPillContext {
  /** 共享 pill 形状；宿主并进自己触发器的 className。 */
  className: string;
  /** 已选中的 Agent；到这里一定不是 null（没选时那两颗 pill 是禁用态，端口不被调用）。 */
  agentId: number;
  /** 任务当前挂在哪个项目；`null` = 未归属。设备候选要靠它算「那台设备上的路径」。 */
  projectId: number | null;
  /** 提交在飞：其余字段一律可读不可改，这几颗也在「其余」里。 */
  disabled?: boolean;
}

/** 引擎配置那一颗：可选，不选 = 跟随成员生效的那份。 */
export type EngineProfilePort = (ctx: ExecPillContext) => React.ReactNode;

/**
 * 设备那一颗：可选，不选 = 按派发规则选。哪台设备能跑要看引擎配置（运行时、模型来源），
 * 所以把已选的引擎配置一并递过去。
 */
export type DevicePort = (
  ctx: ExecPillContext & { engineProfileId: number | null },
) => React.ReactNode;

/** 模型那一颗。兼容判据要看引擎配置的运行时，所以同样带上已选的引擎配置。 */
export type ModelTargetPort = (
  ctx: ExecPillContext & { engineProfileId: number | null },
) => React.ReactNode;
