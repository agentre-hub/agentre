import { describe, expect, it } from "vitest";

import {
  countSubtreeChanges,
  deriveGitRows,
  deriveGitTree,
  type GitTreeLevel,
} from "../git-rows";

import type { workspace_fs_svc } from "@/../wailsjs/go/models";

type Change = workspace_fs_svc.ChangeView;

function change(partial: Partial<Change> & { path: string }): Change {
  return {
    oldPath: "",
    status: "modified",
    added: 0,
    deleted: 0,
    binary: false,
    ...partial,
  } as Change;
}

describe("deriveGitRows", () => {
  it("splits every path into a basename and a grey directory suffix", () => {
    const rows = deriveGitRows([
      change({ path: "internal/service/chat_svc/turn.go" }),
      change({ path: "go.mod" }),
    ]);

    expect(rows.map((r) => [r.name, r.dir])).toEqual([
      ["go.mod", ""],
      ["turn.go", "internal/service/chat_svc"],
    ]);
  });

  it("sorts by the full path so untracked files interleave instead of clumping", () => {
    const rows = deriveGitRows([
      change({ path: "internal/app/workspace_fs.go", status: "added" }),
      change({ path: "docs/spec.md", status: "untracked" }),
      change({ path: "frontend/src/legacy/old-tree.tsx", status: "deleted" }),
      change({ path: "go.mod" }),
    ]);

    expect(rows.map((r) => r.path)).toEqual([
      "docs/spec.md",
      "frontend/src/legacy/old-tree.tsx",
      "go.mod",
      "internal/app/workspace_fs.go",
    ]);
  });

  it("carries the status, diff counts, binary flag and the rename source", () => {
    const rows = deriveGitRows([
      change({
        path: "internal/pkg/workspacefs/git.go",
        oldPath: "internal/pkg/gitfs/git.go",
        status: "renamed",
        added: 42,
        deleted: 7,
      }),
      change({ path: "assets/logo.png", status: "untracked", binary: true }),
    ]);

    expect(rows[1]).toEqual({
      path: "internal/pkg/workspacefs/git.go",
      name: "git.go",
      dir: "internal/pkg/workspacefs",
      oldPath: "internal/pkg/gitfs/git.go",
      status: "renamed",
      added: 42,
      deleted: 7,
      binary: false,
    });
    expect(rows[0].binary).toBe(true);
    expect(rows[0].status).toBe("untracked");
  });

  it("tolerates a missing change list", () => {
    expect(deriveGitRows(null)).toEqual([]);
    expect(deriveGitRows(undefined)).toEqual([]);
  });
});

describe("countSubtreeChanges", () => {
  it("counts only paths nested under the directory, not the directory's own path or a sibling with a shared prefix", () => {
    const paths = [
      "internal/service/chat_svc/turn.go",
      "internal/service/chat_svc/cwd.go",
      "internal/app/system.go",
      "internal/service", // 目录自身恰好出现在变动清单里(理论不该发生,但不应计入自己的子树)
      "internal/service-legacy/old.go", // 前缀相同但不是子目录,不该被当成子树的一部分
      "go.mod",
    ];

    expect(countSubtreeChanges(paths, "internal/service/chat_svc")).toBe(2);
    expect(countSubtreeChanges(paths, "internal/service")).toBe(2);
    // "internal" 前缀下还多两条：不属于 chat_svc 子树的 internal/app/system.go，
    // 以及本身就以 "internal/" 开头的 "internal/service" 与
    // "internal/service-legacy/old.go"（后两条各自被上面两个断言排除在外，说明
    // 排除逻辑是针对更深前缀的，不是全局黑名单）。
    expect(countSubtreeChanges(paths, "internal")).toBe(5);
  });

  it("treats an empty directory path as the tree root, counting the entire change list", () => {
    const paths = ["a.go", "dir/b.go", "dir/sub/c.go"];
    expect(countSubtreeChanges(paths, "")).toBe(3);
  });

  it("returns zero for a directory with no changes in its subtree", () => {
    expect(countSubtreeChanges(["internal/a.go"], "assets")).toBe(0);
    expect(countSubtreeChanges([], "internal")).toBe(0);
  });

  it("gives a compacted chain's frontier the same count as the whole chain, since a chain's intermediate segments never hold files directly", () => {
    // internal -> service -> chat_svc 被压缩成一行时,链尾(chat_svc)本身就是唯一
    // 持有文件的目录,对链尾调用一次即得到整条链的统计,调用方不需要特殊处理。
    const paths = [
      "internal/service/chat_svc/turn.go",
      "internal/service/chat_svc/cwd.go",
    ];
    expect(countSubtreeChanges(paths, "internal/service/chat_svc")).toBe(2);
  });
});

describe("deriveGitRows · 未跟踪的嵌套仓库", () => {
  it("Given git 把嵌套仓库报成以 / 结尾的一条, When 拆行, Then 名字是那个目录名而不是空串，路径原样保留", () => {
    const [row] = deriveGitRows([
      change({ path: "tools/nested/", status: "untracked" }),
    ]);

    expect([row.name, row.dir, row.path]).toEqual([
      "nested",
      "tools",
      "tools/nested/",
    ]);
  });
});

/** 把树压成「缩进 + 名字 (文件数)」的行，按渲染顺序断言。 */
function outline(level: GitTreeLevel, depth = 0): string[] {
  const pad = "  ".repeat(depth);
  return [
    ...level.dirs.flatMap((dir) => [
      `${pad}${dir.names.join("/")} (${dir.count})`,
      ...outline(dir.level, depth + 1),
    ]),
    ...level.files.map((file) => `${pad}${file.name}`),
  ];
}

const treeOf = (...paths: string[]) =>
  deriveGitTree(deriveGitRows(paths.map((path) => change({ path }))));

describe("deriveGitTree", () => {
  it("Given 没有变动, When 建树, Then 是空的一层", () => {
    expect(deriveGitTree([])).toEqual({ dirs: [], files: [] });
  });

  it("Given 跨目录的变动与根文件, When 建树, Then 目录在前、文件在后、各自按名字排，目录带子树文件数", () => {
    expect(
      outline(
        treeOf(
          "README.md",
          "src/main.ts",
          "src/hooks/b.ts",
          "src/hooks/a.ts",
          "docs/guide.md",
          "app.ts",
        ),
      ),
    ).toEqual([
      "docs (1)",
      "  guide.md",
      "src (3)",
      "  hooks (2)",
      "    a.ts",
      "    b.ts",
      "  main.ts",
      "app.ts",
      "README.md",
    ]);
  });

  it("Given 一串只有单个子目录的目录, When 建树, Then 合并成一行，含文件或有多个子目录处断开", () => {
    expect(
      outline(
        treeOf(
          "internal/service/theme/theme.go",
          "internal/service/theme/mock/mock.go",
          "web/a/x.ts",
          "web/b/y.ts",
        ),
      ),
    ).toEqual([
      "internal/service/theme (2)",
      "  mock (1)",
      "    mock.go",
      "  theme.go",
      "web (2)",
      "  a (1)",
      "    x.ts",
      "  b (1)",
      "    y.ts",
    ]);
  });

  it("Given 合并成一行的目录链, When 取它的两个路径, Then 身份是链首、指向的目录是链尾", () => {
    const [dir] = treeOf("internal/service/theme/theme.go").dirs;

    expect([dir.key, dir.path]).toEqual(["internal", "internal/service/theme"]);
  });
});
