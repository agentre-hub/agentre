import { Folder, Search, X } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Input } from "../ui/input";

import { FileTypeIcon } from "./file-type-icon";
import { PanelError, PanelNotice, PanelSkeleton } from "./panel-feedback";
import type { WorkspaceRowFileActions } from "./ports";
import { SidebarList } from "./sidebar-list";
import { SidebarRow } from "./sidebar-row";
import type { DirectorySearch, SearchHit } from "./use-directory-search";

type Props = {
  cwd?: string;
  root?: string;
  search: DirectorySearch;
  fileActions?: WorkspaceRowFileActions;
};

export function DirectorySearchPanel({
  cwd,
  root,
  search,
  fileActions,
}: Props) {
  const { t } = useUiTranslation();
  const trimmed = search.query.trim();
  const placeholder = t("workspace.search.placeholder");

  return (
    <>
      <div className="sticky top-0 z-10 flex h-8 shrink-0 items-center gap-1.5 bg-chrome px-2">
        <Search
          className="size-3.5 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
        <Input
          autoFocus
          value={search.query}
          onChange={(event) => search.setQuery(event.target.value)}
          placeholder={placeholder}
          aria-label={placeholder}
          className="h-6 flex-1 border-none bg-transparent px-1 text-xs shadow-none focus-visible:ring-0"
        />
        {search.state.status === "loaded" ? (
          <span
            data-testid="search-hit-count"
            className="shrink-0 font-mono text-3xs text-muted-foreground"
          >
            {t("workspace.search.hitCount", {
              count: search.state.hits.length,
            })}
          </span>
        ) : null}
        <button
          type="button"
          aria-label={t("workspace.search.clear")}
          className="flex size-5 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
          onClick={search.close}
        >
          <X className="size-3" aria-hidden="true" />
        </button>
      </div>
      <SearchBody
        cwd={cwd}
        root={root}
        query={search.query}
        trimmed={trimmed}
        state={search.state}
        onRetry={search.retry}
        fileActions={fileActions}
      />
    </>
  );
}

function SearchBody({
  cwd,
  root,
  query,
  trimmed,
  state,
  onRetry,
  fileActions,
}: {
  cwd?: string;
  root?: string;
  query: string;
  trimmed: string;
  state: DirectorySearch["state"];
  onRetry: () => void;
  fileActions?: WorkspaceRowFileActions;
}) {
  const { t } = useUiTranslation();

  if (trimmed === "") {
    return <PanelNotice text={t("workspace.search.hint")} />;
  }
  if (state.status === "loading" || state.status === "idle") {
    return <PanelSkeleton label={t("workspace.search.loading")} />;
  }
  if (state.status === "error") {
    return (
      <PanelError
        kind={state.kind}
        userMessage={state.userMessage}
        fallbackText={t("workspace.search.readFailed")}
        onRetry={onRetry}
      />
    );
  }

  const hits = state.hits;
  if (hits.length === 0) {
    return (
      <PanelNotice
        text={t("workspace.search.empty", { query })}
        hint={
          state.truncated
            ? t("workspace.search.truncatedEmptyHint")
            : t("workspace.search.emptyHint")
        }
      />
    );
  }

  return (
    <SidebarList
      variant="list"
      label={t("workspace.search.resultsAria")}
      className="flex flex-col gap-0.5 px-2 py-2.5"
    >
      {hits.map((hit) => (
        <SearchRow
          key={hit.path}
          hit={hit}
          query={query}
          cwd={cwd}
          root={root}
          fileActions={fileActions}
        />
      ))}
      {state.truncated ? (
        <div className="py-1.5 pr-2.5 pl-2 text-2xs text-muted-foreground">
          {t("workspace.search.truncated", { limit: hits.length })}
        </div>
      ) : null}
    </SidebarList>
  );
}

function splitBasename(path: string): { name: string; dir: string } {
  const cut = path.lastIndexOf("/");
  return {
    name: cut < 0 ? path : path.slice(cut + 1),
    dir: cut < 0 ? "" : path.slice(0, cut),
  };
}

function SearchRow({
  hit,
  query,
  cwd,
  root,
  fileActions,
}: {
  hit: SearchHit;
  query: string;
  cwd?: string;
  root?: string;
  fileActions?: WorkspaceRowFileActions;
}) {
  const { name, dir } = splitBasename(hit.path);
  return (
    <SidebarRow
      cwd={cwd}
      root={root}
      sourceMode="directory"
      kind="file"
      path={hit.path}
      name={name}
      nameChildren={<HighlightedText text={name} query={query} />}
      ariaLabel={name}
      depth={0}
      title={hit.path}
      fileActions={fileActions}
      lead={
        hit.isDir ? (
          <Folder className="size-3.5 shrink-0" aria-hidden="true" />
        ) : (
          <FileTypeIcon path={hit.path} />
        )
      }
      trailing={
        <span
          dir="rtl"
          className="min-w-0 flex-1 shrink-[9999] truncate text-left font-mono text-3xs opacity-55"
        >
          {dir}
        </span>
      }
      testId="search-row"
      rowData={{
        "data-path": hit.path,
        "data-is-dir": hit.isDir ? "true" : undefined,
      }}
    />
  );
}

function HighlightedText({
  text,
  query,
}: {
  text: string;
  query: string;
}): React.ReactElement {
  const needle = query.trim().toLowerCase();
  if (needle === "") return <>{text}</>;

  const lower = text.toLowerCase();
  const parts: React.ReactNode[] = [];
  let cursor = 0;
  let idx = lower.indexOf(needle, cursor);
  if (idx < 0) return <>{text}</>;

  let key = 0;
  while (idx >= 0) {
    if (idx > cursor) {
      parts.push(
        <React.Fragment key={key++}>{text.slice(cursor, idx)}</React.Fragment>,
      );
    }
    parts.push(
      <mark key={key++} className="rounded-sm bg-primary/25 text-inherit">
        {text.slice(idx, idx + needle.length)}
      </mark>,
    );
    cursor = idx + needle.length;
    idx = lower.indexOf(needle, cursor);
  }
  if (cursor < text.length) {
    parts.push(<React.Fragment key={key}>{text.slice(cursor)}</React.Fragment>);
  }
  return <>{parts}</>;
}
