/**
 * 组织面（部门 + Agent）的**结构化契约**。
 *
 * 桌面端的这两张表来自 Wails 生成的 `department_svc.DepartmentItem` /
 * `AgentItem`，agentre-server 那侧来自 REST —— 两边字段名同源（同一套同步对象），
 * 但类型来源完全不同。所以包里只声明**呈现件真正读到的那些字段**，并且一律可选：
 * 宿主把自己那份更宽的类型直接传进来即可，不需要在调用处映射一层。
 *
 * 反过来说，这里多一个字段就是多一条对宿主的要求。加字段前先问：这一维是**画出来
 * 的**，还是宿主自己算的？后者应该留在宿主。
 */

export type OrgAgentModel = {
  id: number;
  name: string;
  description?: string;
  avatarColor?: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
  /** `"DEFAULT"` = 系统 Agent（唯一合法的 dept == 0 且 parent == 0）。 */
  systemBadge?: string;
  departmentId?: number;
  parentAgentId?: number;
  parentAgentName?: string;
  engineProfileId?: number;
  sortOrder?: number;
  /**
   * 成员生效的引擎配置（跟随部门 / 账号默认时同样给名字）；`null` / 不给 = 解析不到任何
   * 一份，行尾不写（规格 2026-11-25「组织索引」）。`model` 是成员生效的模型覆盖的人读名，
   * 只在覆盖适用时给，行尾写成「配置名 · 型号」（规格 2026-12-10「组织索引」）。
   * `modelSource` 是覆盖的来源：`"cli"` 且 `model` 为 `""`（跟随 CLI 默认，没有型号名）时
   * 行写「CLI 默认」；不给 `model` = 没有适用的覆盖，只写配置名。
   */
  engine?: {
    name: string;
    model?: string;
    modelSource?: "provider" | "cli";
  } | null;
};

export type OrgDepartmentModel = {
  id: number;
  name: string;
  description?: string;
  icon?: string;
  accentColor?: string;
  parentId?: number;
  leadAgentId?: number;
  leadAgentName?: string;
  sortOrder?: number;
  memberCount?: number;
};

/** 索引里选中的是谁；`null` = 没选。 */
export type OrgSelection =
  | { kind: "agent"; id: number }
  | { kind: "department"; id: number }
  | null;

/** 系统 Agent 的徽标值。判据只有这一处，两端同源。 */
export const ORG_SYSTEM_BADGE = "DEFAULT";

export function isOrgSystemAgent(agent: OrgAgentModel): boolean {
  return agent.systemBadge === ORG_SYSTEM_BADGE;
}
