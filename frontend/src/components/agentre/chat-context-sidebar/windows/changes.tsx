import { ChangesPanel } from "../views/changes-panel";
import { useChatContextData } from "./context";

/** 「变更」工具窗：工作区未提交的文件。 */
export function ChangesToolWindow() {
  const d = useChatContextData();
  return (
    <ChangesPanel
      sessionId={d.sessionId}
      cwd={d.workRoot}
      remote={d.remote}
      projectId={d.projectId}
      branch={d.gitState?.branch}
      onOpenReview={d.onOpenReview}
      onOpenSideReview={d.onOpenSideReview}
      gitAvailable={d.gitAvailable}
      git={d.git.state}
      onRetry={d.git.reload}
    />
  );
}
