import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { useTouch } from "../ui/touch";
import { formatShare, useDayFormat } from "./format";
import type { RankedRow } from "./overview";
import type { UsageRankIdentity } from "./types";

/** 先列前几项；超出的可以展开。 */
export const RANK_PREVIEW = 6;

/**
 * 排行：名称、数值、占比与条形。行的次序由调用方排好；占比按全部行的合计算，条形按第一名算。
 */
export function RankList<R extends UsageRankIdentity>({
  rows,
  textOf,
  nameOf,
  avatar = false,
  mono = false,
}: {
  rows: RankedRow<R>[];
  /** 数值的写法。 */
  textOf: (ranked: RankedRow<R>) => string;
  /** 显示的名字；已删除、未归属一类的文案由调用方给。 */
  nameOf: (row: R) => string;
  avatar?: boolean;
  /** 具名的行用等宽字，用于模型名。 */
  mono?: boolean;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const dayFormat = useDayFormat();
  const [expanded, setExpanded] = React.useState(false);
  const total = rows.reduce((sum, r) => sum + r.value, 0);
  const shown = expanded ? rows : rows.slice(0, RANK_PREVIEW);
  return (
    <div>
      <ul className="flex flex-col gap-3">
        {shown.map((ranked) => {
          const { row, value } = ranked;
          const name = nameOf(row);
          const named = row.kind === "";
          return (
            <li
              key={`${row.kind}:${row.key}`}
              className="flex items-center gap-2.5"
            >
              {avatar ? (
                // 名字就在旁边，头像不再报一遍。
                <span aria-hidden="true" className="flex shrink-0">
                  <AgentAvatar
                    name={name}
                    size="sm"
                    color={named ? row.avatarColor : "neutral"}
                    // 中性底色与卡片填充几乎同色，换成更深一档的填充。
                    className={named ? undefined : "bg-button-fill"}
                    iconKey={row.avatarIcon}
                    avatarDataUrl={row.avatarDataUrl}
                  />
                </span>
              ) : null}
              <div className="min-w-0 flex-1">
                <div className="flex items-baseline gap-2 text-xs">
                  <span
                    className={cn(
                      "min-w-0 flex-1 truncate",
                      mono && named && "font-mono",
                      !named && "text-muted-foreground",
                    )}
                    title={name}
                  >
                    {name}
                  </span>
                  <span className="tabular-nums">{textOf(ranked)}</span>
                  <span className="w-9 text-right text-muted-foreground tabular-nums">
                    {formatShare(value, total)}
                  </span>
                </div>
                <div
                  aria-hidden="true"
                  className="mt-1.5 h-1 rounded-full bg-button-fill"
                >
                  <div
                    className="h-full min-w-px rounded-full bg-primary"
                    style={{ width: `${(value / rows[0].value) * 100}%` }}
                  />
                </div>
                {row.device && !row.device.online ? (
                  <p className="mt-1 text-2xs text-muted-foreground">
                    {t("usage.rank.deviceOffline", {
                      date: dayFormat.medium(row.device.reportedThrough),
                    })}
                  </p>
                ) : null}
              </div>
            </li>
          );
        })}
      </ul>
      {rows.length > RANK_PREVIEW ? (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          aria-expanded={expanded}
          className={cn(
            "mt-3 w-full text-xs text-muted-foreground",
            touch && "h-11",
          )}
          onClick={() => setExpanded((v) => !v)}
        >
          {expanded
            ? t("usage.rank.showLess")
            : t("usage.rank.showAll", { count: rows.length })}
        </Button>
      ) : null}
    </div>
  );
}
