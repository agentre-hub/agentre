import { scoreSuggestion } from "@agentre-hub/agentre-ui";

import type { CommandGroup, RankedCommandGroup } from "./types";

export type RankedCommandsResult = {
  groups: RankedCommandGroup[];
  selectableKeys: string[];
  preferredKey: string | undefined;
};

/**
 * 按查询词过滤并排序命令分组：
 *   - 保持分组的固定顺序（当前对话 → 跳转 → 对话列表 → 新建 → 外观），跳过空分组；
 *   - 有查询词时按 scoreSuggestion（含拼音）过滤，组内按分数降序（同分保原序）；
 *   - preferredKey 始终指向得分最高的可用（非 disabled）条目，使回车一定执行最佳匹配。
 */
export function rankCommandGroups(
  groups: readonly CommandGroup[],
  query: string,
): RankedCommandsResult {
  const q = query.trim();
  const rankedGroups: RankedCommandGroup[] = [];
  const selectableKeys: string[] = [];
  let preferredKey: string | undefined;
  let bestScore = -1;

  for (const group of groups) {
    if (group.items.length === 0) continue;

    if (!q) {
      rankedGroups.push({
        id: group.id,
        heading: group.heading,
        items: group.items,
      });
      for (const item of group.items) {
        if (item.disabled) continue;
        selectableKeys.push(item.key);
        if (preferredKey === undefined) {
          preferredKey = item.key;
        }
      }
      continue;
    }

    const scored = group.items
      .map((item, idx) => ({
        item,
        idx,
        score: scoreSuggestion({ query: q, title: item.label }),
      }))
      .filter((entry) => entry.score > 0);

    if (scored.length === 0) continue;

    scored.sort((a, b) => b.score - a.score || a.idx - b.idx);
    rankedGroups.push({
      id: group.id,
      heading: group.heading,
      items: scored.map((entry) => entry.item),
    });

    for (const entry of scored) {
      if (entry.item.disabled) continue;
      selectableKeys.push(entry.item.key);
      if (entry.score > bestScore) {
        bestScore = entry.score;
        preferredKey = entry.item.key;
      }
    }
  }

  return { groups: rankedGroups, selectableKeys, preferredKey };
}
