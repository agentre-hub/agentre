import { ArrowDown, ArrowUp, GitBranch, Pencil } from "lucide-react";
import type * as React from "react";

import { useUiTranslation } from "../i18n";

import type { WorkspaceGitState } from "./ports";

export type GitStatusBarProps = {
  state: WorkspaceGitState | null;
};

export function GitStatusBar({ state }: GitStatusBarProps) {
  const { t } = useUiTranslation();
  if (state === null || state.notARepo) return null;
  const branch = state.branch ?? "";
  const ahead = state.ahead ?? 0;
  const behind = state.behind ?? 0;
  const dirty = state.dirty ?? 0;
  if (branch === "" && ahead === 0 && behind === 0 && dirty === 0) return null;

  return (
    <div
      data-testid="git-status-bar"
      className="flex min-w-0 flex-1 items-center gap-1 text-3xs text-muted-foreground"
    >
      <GitBranch className="size-3 shrink-0" aria-hidden="true" />
      {branch !== "" ? (
        <span
          data-testid="git-status-branch"
          title={branch}
          className="min-w-0 truncate"
        >
          {branch}
        </span>
      ) : null}
      {ahead > 0 ? (
        <Metric
          testId="git-status-ahead"
          label={t("workspace.gitStatus.ahead", { count: ahead })}
          value={ahead}
          icon={<ArrowUp className="size-2.5" aria-hidden="true" />}
        />
      ) : null}
      {behind > 0 ? (
        <Metric
          testId="git-status-behind"
          label={t("workspace.gitStatus.behind", { count: behind })}
          value={behind}
          icon={<ArrowDown className="size-2.5" aria-hidden="true" />}
        />
      ) : null}
      {dirty > 0 ? (
        <Metric
          testId="git-status-dirty"
          label={t("workspace.gitStatus.dirty", { count: dirty })}
          value={dirty}
          icon={<Pencil className="size-2.5" aria-hidden="true" />}
        />
      ) : null}
    </div>
  );
}

function Metric({
  testId,
  label,
  value,
  icon,
}: {
  testId: string;
  label: string;
  value: number;
  icon: React.ReactNode;
}) {
  return (
    <span
      data-testid={testId}
      title={label}
      className="inline-flex shrink-0 items-center gap-0.5 font-mono"
    >
      {icon}
      {value}
    </span>
  );
}
