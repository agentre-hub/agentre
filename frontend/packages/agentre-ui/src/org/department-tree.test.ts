import { describe, expect, it } from "vitest";

import {
  buildDepartmentTree,
  departmentChainReaches,
  departmentPath,
} from "./department-tree";

type Dept = { id: number; name: string; parentId: number };

function dept(id: number, parentId = 0, name = `d${id}`): Dept {
  return { id, name, parentId };
}

function ids(nodes: { id: number }[]): number[] {
  return nodes.map((n) => n.id);
}

describe("buildDepartmentTree 部门循环引用", () => {
  it("A→B→A：环上的两个部门都当根，谁都不会丢，也都不会重复", () => {
    const all = [dept(1, 2), dept(2, 1)];

    const tree = buildDepartmentTree(all);

    expect(ids(tree.roots).sort()).toEqual([1, 2]);
    expect(tree.parentOf.get(1)).toBe(0);
    expect(tree.parentOf.get(2)).toBe(0);
  });

  it("自己是自己的上级：当场当根", () => {
    const tree = buildDepartmentTree([dept(1, 1), dept(2, 0)]);

    expect(ids(tree.roots).sort()).toEqual([1, 2]);
  });

  it("接在环上的尾巴留在原来的上级下，环里的部门仍然是根", () => {
    const tree = buildDepartmentTree([dept(1, 2), dept(2, 1), dept(3, 1)]);

    expect(ids(tree.roots).sort()).toEqual([1, 2]);
    expect(ids(tree.childrenOf.get(1) ?? [])).toEqual([3]);
  });

  it("两个互不相干的环各自当根，环外的层级照旧", () => {
    const tree = buildDepartmentTree([
      dept(1, 2),
      dept(2, 1),
      dept(5, 6),
      dept(6, 5),
      dept(9, 0),
      dept(10, 9),
    ]);

    expect(ids(tree.roots).sort()).toEqual([1, 2, 5, 6, 9]);
    expect(ids(tree.childrenOf.get(9) ?? [])).toEqual([10]);
  });

  it("同一份数据换个顺序给，根与父子关系一样", () => {
    const forward = [
      dept(1, 2),
      dept(2, 1),
      dept(3, 1),
      dept(4, 0),
      dept(5, 4),
    ];
    const backward = [...forward].reverse();

    const a = buildDepartmentTree(forward);
    const b = buildDepartmentTree(backward);

    expect([...a.parentOf.entries()].sort()).toEqual(
      [...b.parentOf.entries()].sort(),
    );
    expect(ids(a.roots).sort()).toEqual(ids(b.roots).sort());
  });

  it("上级不存在的部门当根，不丢行", () => {
    const tree = buildDepartmentTree([dept(1, 99)]);

    expect(ids(tree.roots)).toEqual([1]);
  });
});

describe("departmentPath / departmentChainReaches", () => {
  it("路径从根走到自己；环上的部门路径就是它自己，不会绕不完", () => {
    const all = [dept(1, 2), dept(2, 1), dept(3, 1)];
    const tree = buildDepartmentTree(all);

    expect(ids(departmentPath(tree, all[0]))).toEqual([1]);
    expect(ids(departmentPath(tree, all[1]))).toEqual([2]);
    expect(ids(departmentPath(tree, all[2]))).toEqual([1, 3]);
  });

  it("选上级时的成环判据走原始父链：环里的另一个部门也在拒绝之列", () => {
    const all = [dept(1, 2), dept(2, 1), dept(3, 1), dept(4, 0)];

    expect(departmentChainReaches(all, 2, 1)).toBe(true);
    expect(departmentChainReaches(all, 3, 1)).toBe(true);
    expect(departmentChainReaches(all, 1, 2)).toBe(true);
    expect(departmentChainReaches(all, 4, 1)).toBe(false);
    expect(departmentChainReaches(all, 3, 4)).toBe(false);
  });

  it("原始父链自己成环时判据也结束（不会原地打转）", () => {
    const all = [dept(1, 2), dept(2, 3), dept(3, 1)];

    expect(departmentChainReaches(all, 1, 99)).toBe(false);
    expect(departmentChainReaches(all, 1, 2)).toBe(true);
  });
});
