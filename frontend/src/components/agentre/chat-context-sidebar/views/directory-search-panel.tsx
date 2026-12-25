import {
  DirectorySearchPanel as SharedDirectorySearchPanel,
  type DirectorySearch,
} from "@agentre-hub/agentre-ui";

import { useSessionRootArg } from "@/stores/session-root-store";

import { useDesktopFileActions } from "./desktop-workspace-port";

type Props = {
  sessionId: number;
  cwd: string;
  remote: boolean;
  search: DirectorySearch;
};

export function DirectorySearchPanel({
  sessionId,
  cwd,
  remote,
  search,
}: Props) {
  const root = useSessionRootArg(sessionId);
  const fileActions = useDesktopFileActions(sessionId, cwd, remote);
  return (
    <SharedDirectorySearchPanel
      cwd={cwd}
      root={root}
      search={search}
      fileActions={fileActions}
    />
  );
}
