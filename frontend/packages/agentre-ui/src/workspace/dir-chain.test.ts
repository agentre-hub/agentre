import { describe, expect, it } from "vitest";

import { collapseDirChain } from "./dir-chain";

describe("collapseDirChain", () => {
  type TreeChild = { name: string; isDir: boolean; children?: TreeChild[] };
  function treeChildrenOf(node: TreeChild) {
    if (!node.isDir || node.children === undefined) return null;
    return node.children.map((c) => ({
      name: c.name,
      isDir: c.isDir,
      cursor: c,
    }));
  }

  function levelsChildrenOf(
    levels: Record<string, Array<{ name: string; isDir: boolean }>>,
  ) {
    return (path: string) => {
      const entries = levels[path];
      if (entries === undefined) return null;
      return entries.map((e) => ({
        name: e.name,
        isDir: e.isDir,
        cursor: path ? `${path}/${e.name}` : e.name,
      }));
    };
  }

  it("folds a single-subdirectory, file-free chain into one row (tree data shape)", () => {
    const chatSvc: TreeChild = {
      name: "chat_svc",
      isDir: true,
      children: [{ name: "chat.go", isDir: false }],
    };
    const service: TreeChild = {
      name: "service",
      isDir: true,
      children: [chatSvc],
    };
    const internal: TreeChild = {
      name: "internal",
      isDir: true,
      children: [service],
    };

    const result = collapseDirChain("internal", internal, treeChildrenOf);

    expect(result.names).toEqual(["internal", "service", "chat_svc"]);
    expect(result.children).toEqual([
      {
        name: "chat.go",
        isDir: false,
        cursor: { name: "chat.go", isDir: false },
      },
    ]);
  });

  it("does not fold past a directory that directly contains a file", () => {
    const b: TreeChild = {
      name: "b",
      isDir: true,
      children: [{ name: "x.go", isDir: false }],
    };
    const a: TreeChild = {
      name: "a",
      isDir: true,
      children: [b, { name: "y.go", isDir: false }],
    };

    const result = collapseDirChain("a", a, treeChildrenOf);

    expect(result.names).toEqual(["a"]);
    expect(result.children).toHaveLength(2);
  });

  it("does not fold past a directory with multiple subdirectories", () => {
    const a: TreeChild = {
      name: "a",
      isDir: true,
      children: [
        { name: "b", isDir: true, children: [] },
        { name: "c", isDir: true, children: [] },
      ],
    };

    const result = collapseDirChain("a", a, treeChildrenOf);

    expect(result.names).toEqual(["a"]);
    expect(result.children?.map((c) => c.name)).toEqual(["b", "c"]);
  });

  it("folds a chain that starts at the tree root, not just nested ones", () => {
    const empty: TreeChild = { name: "b", isDir: true, children: [] };
    const a: TreeChild = { name: "a", isDir: true, children: [empty] };

    const result = collapseDirChain("a", a, treeChildrenOf);

    expect(result.names).toEqual(["a", "b"]);
    expect(result.children).toEqual([]);
  });

  it("lazily-loaded shape: folds only the portion already known, without needing an unopened level", () => {
    const levels = {
      internal: [{ name: "service", isDir: true }],
    };
    const childrenOf = levelsChildrenOf(levels);

    const result = collapseDirChain("internal", "internal", childrenOf);

    expect(result.names).toEqual(["internal", "service"]);
    expect(result.cursor).toBe("internal/service");
    expect(result.children).toBeNull();
  });

  it("lazily-loaded shape: extends correctly once a deeper level has arrived", () => {
    const levels = {
      internal: [{ name: "service", isDir: true }],
      "internal/service": [{ name: "chat_svc", isDir: true }],
      "internal/service/chat_svc": [{ name: "chat.go", isDir: false }],
    };
    const childrenOf = levelsChildrenOf(levels);

    const result = collapseDirChain("internal", "internal", childrenOf);

    expect(result.names).toEqual(["internal", "service", "chat_svc"]);
    expect(result.cursor).toBe("internal/service/chat_svc");
    expect(result.children).toEqual([
      {
        name: "chat.go",
        isDir: false,
        cursor: "internal/service/chat_svc/chat.go",
      },
    ]);
  });

  it("lazily-loaded shape: a start whose own level is unloaded folds to itself alone", () => {
    const childrenOf = levelsChildrenOf({});

    const result = collapseDirChain("internal", "internal", childrenOf);

    expect(result.names).toEqual(["internal"]);
    expect(result.cursor).toBe("internal");
    expect(result.children).toBeNull();
  });
});
