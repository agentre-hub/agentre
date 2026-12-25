import type { TFunction } from "i18next";

import { collapseDirChain } from "./dir-chain";
import type { WorkspaceChange } from "./ports";

export type Change = WorkspaceChange;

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

export function deriveGitRows(
  changes: readonly Change[] | null | undefined,
): GitRow[] {
  if (!changes) return [];
  return changes
    .map((change) => {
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

export type GitTreeLevel = { dirs: GitTreeDir[]; files: GitRow[] };

type RawDir = { path: string; dirs: Map<string, RawDir>; files: GitRow[] };

export function deriveGitTree(rows: readonly GitRow[]): GitTreeLevel {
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

export const GIT_STATUS_META: Record<string, GitStatusMeta> = {
  modified: { letter: "M", className: "text-status-waiting-text" },
  added: { letter: "A", className: "text-status-running-text" },
  deleted: { letter: "D", className: "text-destructive-text" },
  renamed: { letter: "R", className: "text-primary-text" },
  untracked: { letter: "?", className: "text-muted-foreground" },
};

export function gitStatusLabel(t: TFunction, status: string): string {
  switch (status) {
    case "added":
      return t("workspace.git.status.added");
    case "deleted":
      return t("workspace.git.status.deleted");
    case "renamed":
      return t("workspace.git.status.renamed");
    case "untracked":
      return t("workspace.git.status.untracked");
    default:
      return t("workspace.git.status.modified");
  }
}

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
