import type { TFunction } from "i18next";

import type { workspace_fs_svc } from "@/../wailsjs/go/models";

import { collapseDirChain } from "./derive";

export type Change = workspace_fs_svc.ChangeView;

/**
 * GitRow 是「变更」里一个文件的显示模型，树与列表两种视图共用。`dir` 在列表里是
 * 名字右侧灰色的目录后缀（根目录下的文件为空串），在树里决定它挂在哪个目录下。
 */
export type GitRow = {
  /** 完整相对路径，行的 key 与「打开文件」的入参。 */
  path: string;
  name: string;
  dir: string;
  /** 后端的五类状态之一：modified / added / deleted / renamed / untracked。 */
  status: string;
  /** 仅 status==="renamed" 时非空。 */
  oldPath: string;
  added: number;
  deleted: number;
  binary: boolean;
};

/**
 * deriveGitRows 把后端的变动清单拆成行模型，并按完整路径重排一次，让新建文件与
 * 同目录的兄弟文件挨在一起。后端已经按路径排过（截断也在排序之后），这里重排只
 * 是不把行序寄托在传输顺序上，顺带走 localeCompare 与其它列表一致。
 */
export function deriveGitRows(changes: Change[] | null | undefined): GitRow[] {
  if (!changes) return [];
  return changes
    .map((change) => {
      // git 把未跟踪的嵌套仓库报成一条以 / 结尾的路径（`tools/nested/`），按原样拆
      // 会得到一个没有名字的行。
      const path = change.path.replace(/\/$/, "");
      const cut = path.lastIndexOf("/");
      return {
        path: change.path,
        name: path.slice(cut + 1),
        dir: cut < 0 ? "" : path.slice(0, cut),
        status: change.status,
        oldPath: change.oldPath ?? "",
        added: change.added ?? 0,
        deleted: change.deleted ?? 0,
        binary: Boolean(change.binary),
      };
    })
    .sort((a, b) => a.path.localeCompare(b.path));
}

export type GitTreeDir = {
  /** 链首的路径：这一行的稳定身份，收起状态与键盘落点按它记。 */
  key: string;
  /** 链尾的路径：这一行指向的目录。 */
  path: string;
  /** 合并进这一行的各段目录名；没有合并时只有一段。 */
  names: string[];
  /** 子树里的变动文件数。 */
  count: number;
  level: GitTreeLevel;
};

/** 树的一层：目录在前、文件在后。 */
export type GitTreeLevel = { dirs: GitTreeDir[]; files: GitRow[] };

type RawDir = { path: string; dirs: Map<string, RawDir>; files: GitRow[] };

/**
 * deriveGitTree 把文件行按目录组织成树。单子目录链的合并与「目录」工具窗是同一条
 * 规则（collapseDirChain）：两棵树默认上下并排，同一条路径不能合并成两种样子。
 *
 * 目录按名字排；同一层的文件沿用 rows 的顺序——deriveGitRows 已按完整路径排过。
 */
export function deriveGitTree(rows: GitRow[]): GitTreeLevel {
  const root: RawDir = { path: "", dirs: new Map(), files: [] };
  for (const row of rows) {
    let dir = root;
    for (const name of row.dir === "" ? [] : row.dir.split("/")) {
      let next = dir.dirs.get(name);
      if (next === undefined) {
        next = {
          path: dir.path === "" ? name : `${dir.path}/${name}`,
          dirs: new Map(),
          files: [],
        };
        dir.dirs.set(name, next);
      }
      dir = next;
    }
    dir.files.push(row);
  }
  return toLevel(root);
}

function toLevel(raw: RawDir): GitTreeLevel {
  const dirs = [...raw.dirs]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([name, dir]) => {
      const chain = collapseDirChain(name, dir, rawChildren);
      const level = toLevel(chain.cursor);
      return {
        key: dir.path,
        path: chain.cursor.path,
        names: chain.names,
        count: level.dirs.reduce((n, d) => n + d.count, level.files.length),
        level,
      };
    });
  return { dirs, files: raw.files };
}

function rawChildren(raw: RawDir) {
  return [
    ...[...raw.dirs].map(([name, cursor]) => ({ name, isDir: true, cursor })),
    ...raw.files.map(({ name }) => ({ name, isDir: false, cursor: raw })),
  ];
}

export type GitStatusMeta = { letter: string; className: string };

/**
 * GIT_STATUS_META 是五类状态各自的字母与配色，Git 页与目录模式的状态叠加共用
 * 这一份映射（served requirement 明确要求复用，不重复定义颜色语义）。字母对
 * 读屏隐藏，另有 gitStatusLabel 给出文字标签（无障碍约定）。
 */
export const GIT_STATUS_META: Record<string, GitStatusMeta> = {
  modified: { letter: "M", className: "text-status-waiting-text" },
  added: { letter: "A", className: "text-status-running-text" },
  deleted: { letter: "D", className: "text-destructive-text" },
  renamed: { letter: "R", className: "text-primary-text" },
  untracked: { letter: "?", className: "text-muted-foreground" },
};

/**
 * gitStatusLabel 逐个写死 key 而不是拼 `chatContext.git.status.${status}` —— 动态
 * key 会从 i18n 的静态 key 覆盖检查里溜掉，漏翻译不会被测出来。
 */
export function gitStatusLabel(t: TFunction, status: string): string {
  switch (status) {
    case "added":
      return t("chatContext.git.status.added");
    case "deleted":
      return t("chatContext.git.status.deleted");
    case "renamed":
      return t("chatContext.git.status.renamed");
    case "untracked":
      return t("chatContext.git.status.untracked");
    default:
      return t("chatContext.git.status.modified");
  }
}

/**
 * countSubtreeChanges 数出 dirRelPath 子树内有多少条变动路径落在其中（不含
 * dirRelPath 自身——一个目录不会是它自己的变动行）。dirRelPath === "" 代表
 * 会话工作目录本身（目录模式的树根），此时子树就是整份变动清单。
 *
 * 压缩链的行要传**链首**：collapseDirChain 判「中间段只有一个子目录、不含文件」
 * 用的是 listDir 的结果，也就是磁盘上还在的条目，而 git 会报已删除的文件——被链
 * 吸收掉的那几段里因此可能有变动，它们在整棵树上没有任何一行。按链首统计既覆盖
 * 得到它们，在中间段确实干净时也与按链尾统计等值。
 */
export function countSubtreeChanges(
  paths: readonly string[],
  dirRelPath: string,
): number {
  if (dirRelPath === "") return paths.length;
  const prefix = `${dirRelPath}/`;
  let count = 0;
  for (const p of paths) {
    if (p.startsWith(prefix)) count++;
  }
  return count;
}
