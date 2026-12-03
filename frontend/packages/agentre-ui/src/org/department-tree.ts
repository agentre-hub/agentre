// 部门树唯一的走法。同步下来的部门父链可以成环（A→B→A、自己是自己的上级、接在环上
// 的尾巴），递归或沿父链直接爬都会转不完，而且环里的部门会整枝消失。
//
// 规则只有一条：**父链走回自己的部门当场当根**（它的上级记成 0），其余部门照旧挂在
// 上级下 —— 于是从根往下一定走得到每个部门一次，环里的部门也以根的样子露出来，用户
// 才有机会把它挪走。成环判据只看数据本身（不看到达顺序），所以同一份数据换个顺序读，
// 根与父子关系都一样；索引、详情路径、记忆目录都从这里取，不各自再写一遍。
//
// 它只管怎么显示。级联删除会带走环上的每个部门，删除确认按原始父链统计，不用这棵树。

export type DepartmentNode = { id: number; parentId?: number };

export type DepartmentTree<T extends DepartmentNode> = {
  /** 修好环之后的上级；0 = 根。 */
  parentOf: Map<number, number>;
  /** 按修好后的上级分组，保持入参顺序（调用方自己排序）。 */
  childrenOf: Map<number, T[]>;
  roots: T[];
  byId: Map<number, T>;
};

function parentIdOf(node: DepartmentNode): number {
  return node.parentId ?? 0;
}

/** 沿原始父链往上爬会不会走回自己 —— 是则该部门在环上。 */
function onCycle(byId: Map<number, DepartmentNode>, id: number): boolean {
  const seen = new Set<number>();
  let cur = byId.get(id)?.parentId ?? 0;
  while (cur > 0 && !seen.has(cur)) {
    if (cur === id) return true;
    seen.add(cur);
    cur = byId.get(cur)?.parentId ?? 0;
  }
  return false;
}

export function buildDepartmentTree<T extends DepartmentNode>(
  departments: readonly T[],
): DepartmentTree<T> {
  // 同 id 只认第一条：脏数据里重复的行不会让某个部门出现两次。
  const byId = new Map<number, T>();
  for (const department of departments) {
    if (!byId.has(department.id)) byId.set(department.id, department);
  }

  const parentOf = new Map<number, number>();
  const childrenOf = new Map<number, T[]>();
  const roots: T[] = [];
  for (const department of byId.values()) {
    const parent = parentIdOf(department);
    const effective =
      parent > 0 && byId.has(parent) && !onCycle(byId, department.id)
        ? parent
        : 0;
    parentOf.set(department.id, effective);
    if (effective === 0) {
      roots.push(department);
      continue;
    }
    const siblings = childrenOf.get(effective) ?? [];
    siblings.push(department);
    childrenOf.set(effective, siblings);
  }
  return { parentOf, childrenOf, roots, byId };
}

/** 从根到自己的路径（含自己）；环上的部门路径就是它自己。 */
export function departmentPath<T extends DepartmentNode>(
  tree: DepartmentTree<T>,
  department: T,
): T[] {
  const out: T[] = [department];
  let parent = tree.parentOf.get(department.id) ?? 0;
  while (parent > 0) {
    const node = tree.byId.get(parent);
    if (!node) break;
    out.unshift(node);
    parent = tree.parentOf.get(node.id) ?? 0;
  }
  return out;
}

/**
 * 把候选上级选上去会不会成环：沿**原始**父链从 `candidateId` 爬到 `ancestorId` 就算。
 * 这里故意不修理环 —— 要挡的正是「数据已经在环里，再选一次还是环」，所以环里的另一个
 * 部门也在拒绝之列。
 */
export function departmentChainReaches(
  departments: readonly DepartmentNode[],
  candidateId: number,
  ancestorId: number,
): boolean {
  const byId = new Map(departments.map((d) => [d.id, d]));
  const seen = new Set<number>();
  let cur = candidateId;
  while (cur > 0 && !seen.has(cur)) {
    if (cur === ancestorId) return true;
    seen.add(cur);
    cur = byId.get(cur)?.parentId ?? 0;
  }
  return false;
}
