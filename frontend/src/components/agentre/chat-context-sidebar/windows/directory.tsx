import { DirectoryPanel } from "../views/directory-panel";
import { useChatContextData } from "./context";

/** 「目录」工具窗：带 git 状态叠加的目录树。 */
export function DirectoryToolWindow() {
  const d = useChatContextData();
  return (
    <DirectoryPanel
      sessionId={d.sessionId}
      cwd={d.workRoot}
      root={d.root}
      remote={d.remote}
      gitState={d.gitState}
      gitChanges={d.git.overlayChanges}
      cwdUnavailableReason={d.cwdUnavailableReason}
      projectId={d.projectId}
      onCwdSpecified={d.onCwdSpecified}
    />
  );
}
