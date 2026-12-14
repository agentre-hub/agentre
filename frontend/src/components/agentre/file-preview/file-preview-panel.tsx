import * as React from "react";

import { X } from "lucide-react";

import {
  FilePreviewPanel as SharedFilePreviewPanel,
  PreviewTabStrip,
  SingleFileReview,
  cn,
  pathBasename,
  previewNeedsMonaco,
  useTheme,
  useUiTranslation,
  type FilePreviewFailure,
  type FilePreviewFailureKind,
  type FilePreviewTab as SharedPreviewTab,
  type FilePreviewPorts,
  type ReviewPorts,
} from "@agentre-hub/agentre-ui";

import {
  WorkspaceFsGitFileContent,
  WorkspaceFsReadFile,
} from "@/../wailsjs/go/app/App";
import { parseCodedError } from "@/lib/app-error";
import {
  selectActivePreviewTab,
  useFilePreviewTabsStore,
} from "@/stores/file-preview-tabs-store";
import { useSessionRoot } from "@/stores/session-root-store";
import { useSessionStatus } from "@/stores/session-status-store";

import { useOpenFile } from "../chat-context-sidebar/views/use-open-file";
import { FileTypeIcon } from "../file-type-icon";
import { getDesktopReviewPorts } from "../reviews/review-ports-desktop";

import { useMonaco } from "./use-monaco";

/** internal/pkg/code/code.go 中的 code.ReviewNotFound 数值码。 */
const CODE_REVIEW_NOT_FOUND = 21318;

function isReviewNotFoundError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err ?? "");
  return parseCodedError(msg)?.code === CODE_REVIEW_NOT_FOUND;
}

function parentDir(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx > 0 ? path.slice(0, idx) : "";
}

type Props = {
  sessionId: number;
  /**
   * 会话工作目录（主根的绝对路径）。标签自己绑定工作根（`tab.root`，空串 = 这个
   * 主根），**不**跟随侧栏当前选中的根。
   */
  cwd?: string;
  /**
   * 面板第一行右端的宿主动作（编辑区分屏的「占满 / 还原」「关闭全部」）。共享面板
   * 没有动作槽，这几颗按钮叠在它第一行的右端——两个以上标签时是标签条（34px），
   * 只有一个标签时标签条不画、第一行是 header（40px）——第一行为它们让出右侧空间。
   */
  actions?: React.ReactNode;
};

/** 文件身份图标是宿主的资产（扩展名目录 + 色调 token），经 props 交给包里那份面板。 */
function renderFileIcon(path: string, slot: "tab" | "overflow" | "header") {
  const testId =
    slot === "tab"
      ? "preview-tab-file-icon"
      : slot === "overflow"
        ? "preview-overflow-file-icon"
        : "file-preview-header-icon";
  return <FileTypeIcon path={path} testId={testId} />;
}

/**
 * 桌面端预览面板的**装配根**：面板本身（标签条、header、七个态的渲染）那一份在
 * `@agentre-hub/agentre-ui`（跨端共享），这里只做四件宿主自己的事 ——
 *
 *   1. 把 Wails 绑定接成取数端口（`WorkspaceFsReadFile` / `WorkspaceFsGitFileContent`
 *      的会话 + 工作根实参在闭包里带着，包那侧只认 relPath）；
 *   2. 把 `file-preview-tabs-store` 的这一会话的标签与动作映射成 props；
 *   3. 装载 Monaco（装载器用 Vite 的 `?worker`，进不了纯 tsc 构建的包）并注进去；
 *   4. **给它一个容器**：桌面端是编辑区分屏的文件一侧（editor-split，宽度与
 *      比例由分屏决定），关掉最后一个标签时先播 200ms 出场动画再收起。
 *      「开在哪、多宽、能不能拖」是宿主的布局问题（spec 决策 3），控制台那侧的
 *      容器是详情列里一条定宽 420、不可拖的分栏。
 *
 * 每个标签绑定自己的工作根（`tab.root`，空串 = 会话主根，后端把空串解释成会话
 * cwd），取数、Diff 归属与路径行都按活动标签的根走，侧栏当前选中的根与它无关。
 * 根已不在会话认领集合里的标签标「已移除」：「文件」给文件不存在态，「Diff」仍按
 * 对话记录显示。轮次结束（doneTick）是「文件可能变了」的唯一强信号，接成包那侧的
 * `refreshToken`。
 */
function ReviewSingleFileBody({
  reviewId,
  path,
  ports,
}: {
  reviewId: string;
  path: string;
  ports: ReviewPorts;
}) {
  const { effectiveTheme } = useTheme();
  return (
    <SingleFileReview
      reviewId={reviewId}
      path={path}
      ports={ports}
      theme={effectiveTheme}
    />
  );
}

export function FilePreviewPanel({ sessionId, cwd = "", actions }: Props) {
  const { t: uiT } = useUiTranslation();
  const entry = useFilePreviewTabsStore(
    (s) => s.previewTabsBySession[sessionId],
  );
  const activeTab = useFilePreviewTabsStore((s) =>
    selectActivePreviewTab(s, sessionId),
  );
  const setPreviewSegment = useFilePreviewTabsStore((s) => s.setPreviewSegment);
  const activatePreviewTab = useFilePreviewTabsStore(
    (s) => s.activatePreviewTab,
  );
  const promoteActivePreviewTab = useFilePreviewTabsStore(
    (s) => s.promoteActivePreviewTab,
  );
  const togglePreviewTabPin = useFilePreviewTabsStore(
    (s) => s.togglePreviewTabPin,
  );
  const closePreviewTab = useFilePreviewTabsStore((s) => s.closePreviewTab);
  const closeOtherPreviewTabs = useFilePreviewTabsStore(
    (s) => s.closeOtherPreviewTabs,
  );
  const closeAllPreviewTabs = useFilePreviewTabsStore(
    (s) => s.closeAllPreviewTabs,
  );

  const doneTick = useSessionStatus(sessionId)?.doneTick ?? 0;
  // 认领集合只有一份：会话根 store（对话页挂着它的取数与 chat:workroots 推送，点链接
  // 认领也落在那里）。空集合是「还没取到 / 取不到」，不据此判任何标签已移除。
  const workRoots = useSessionRoot(sessionId).roots;

  // 活动标签自己的根——不看侧栏当前选的是哪个根。
  // 侧栏打开的标签绑的是绝对路径形式的主根：后端约定主根传空串，在这一个边界
  // 归一，其余一律照标签自己的根。
  const tabRoot = activeTab?.root ?? "";
  const rootArg = tabRoot === cwd ? "" : tabRoot;
  const root = rootArg === "" ? cwd : rootArg;

  // 标签条要的根信息：非主根显示根名；根集合已知且不含它 = 已移除。空集合是「还没
  // 取到 / 取不到」，不当作移除。
  const sharedTabs = React.useMemo((): SharedPreviewTab[] => {
    const known = workRoots.length > 0;
    return (entry?.tabs ?? []).map((tab) => {
      if (tab.sourceMode === "review") return tab;
      if (tab.root === "" || tab.root === cwd) return tab;
      const claimed = workRoots.find((r) => r.path === tab.root);
      if (claimed?.isPrimary) return tab;
      return {
        ...tab,
        rootLabel: claimed?.name || pathBasename(tab.root),
        removed: known && !claimed,
      };
    });
  }, [entry?.tabs, workRoots, cwd]);
  const activeRemoved =
    sharedTabs.find(
      (tab) => tab.root === tabRoot && tab.path === activeTab?.path,
    )?.removed === true;

  // 图片与审阅 diff（由 pierre 渲染）不碰 Monaco，不为它把懒加载 chunk 拉下来。
  const isReviewTab =
    activeTab?.sourceMode === "review" && Boolean(activeTab.reviewId);
  const monaco = useMonaco(!isReviewTab && previewNeedsMonaco(activeTab));

  const onReviewMissingRef = React.useRef<((reviewId: string) => void) | null>(
    null,
  );
  React.useEffect(() => {
    onReviewMissingRef.current = (missingReviewId: string) => {
      const current =
        useFilePreviewTabsStore.getState().previewTabsBySession[sessionId];
      if (!current) return;
      for (const tab of current.tabs) {
        if (tab.sourceMode === "review" && tab.reviewId === missingReviewId) {
          closePreviewTab(sessionId, { root: tab.root, path: tab.path });
        }
      }
    };
  }, [closePreviewTab, sessionId]);

  // 重启恢复的审阅 diff 标签若对应审阅已不存在，安静关掉，不留报错卡片。
  const reviewTabPorts = React.useMemo<ReviewPorts>(() => {
    const base = getDesktopReviewPorts();
    return {
      ...base,
      get: async (id: string) => {
        try {
          return await base.get(id);
        } catch (err) {
          if (isReviewNotFoundError(err)) {
            onReviewMissingRef.current?.(id);
          }
          throw err;
        }
      },
    };
  }, []);

  // 与侧栏行菜单「用系统默认应用打开」同一份路径解析与失败提示。远端会话同样
  // 给：文件不在本机时由 OpenPath 判出「本机没有」，提示说事实（spec 决策 10）。
  const openFile = useOpenFile(root);
  const canOpenLocally = root !== "";

  const ports: FilePreviewPorts = React.useMemo(
    () => ({
      readFile: async (path) => {
        // 根已被移除：目录不在了，不去问后端（它会把空/未知根当会话 cwd 读）。
        if (activeRemoved) {
          throw Object.assign(new Error(), {
            kind: "notFound",
          } satisfies FilePreviewFailure);
        }
        const view = await WorkspaceFsReadFile(sessionId, rootArg, path);
        // 归类的**产出点**就在这里：服务层把能判的失败作为结构化原因随应答带回
        // （Wails 边界只过 Error() 字符串，没有别的通道），宿主在这里把它翻成包
        // 里那套失败标记，面板才分得出「文件不存在」（终态、不给动作）与「对端
        // 离线」（可重试）。翻不过来的失败照旧原样 reject，落包里的未归类兜底。
        if (view.unavailable) {
          // 只认服务层今天真的会给的那两个取值,认不出来的就**不贴标记**——照
          // 直 reject 落包里的未归类兜底,而不是默认当成「离线」贴上重试按钮
          // (同 cwdUnavailableReason 的读法:逐个已知取值判等,其余走兜底)。
          const kind: FilePreviewFailureKind | undefined =
            view.unavailable === "not-found"
              ? "notFound"
              : view.unavailable === "offline"
                ? "offline"
                : undefined;
          if (!kind) {
            // 未归类那档由面板**如实显示 reject 自带的那句话**——那条约定的前提
            // 是宿主给得出一句已本地化的人话。这里给不出:`unavailable` 是个机器
            // token,没有译文。所以留空文案,让面板回落到它自己那句通用提示,而
            // 不是把 token 原样端到用户面前。
            throw new Error();
          }
          throw Object.assign(new Error(view.unavailable), {
            kind,
          } satisfies FilePreviewFailure);
        }
        return view;
      },
      gitFileContent: (path) => {
        if (activeRemoved) {
          return Promise.reject(
            Object.assign(new Error(), {
              kind: "notFound",
            } satisfies FilePreviewFailure),
          );
        }
        return WorkspaceFsGitFileContent(sessionId, rootArg, path);
      },
      ...(canOpenLocally ? { openPath: openFile } : {}),
    }),
    [sessionId, rootArg, canOpenLocally, openFile, activeRemoved],
  );

  // 关掉最后一个标签时整栏要先播 200ms 出场动画再消失：动画期间标签还留在 store
  // 里，面板照常渲染。关闭按路径下发——出场动画期间用户可能已打开另一个文件
  // （临时标签被原地替换），那一刻旧文件已经不在标签里就是 no-op，用户的新选择
  // 不会被旧 timer 清掉。
  const [closing, setClosing] = React.useState(false);
  const closeTimerRef = React.useRef<number | null>(null);
  React.useEffect(
    () => () => {
      if (closeTimerRef.current != null)
        window.clearTimeout(closeTimerRef.current);
    },
    [],
  );
  const tabCount = entry?.tabs.length ?? 0;
  const handleClose = React.useCallback(
    (path: string, tabRoot = "") => {
      if (closing) return;
      if (tabCount > 1) {
        closePreviewTab(sessionId, { root: tabRoot, path });
        return;
      }
      setClosing(true);
      closeTimerRef.current = window.setTimeout(() => {
        closePreviewTab(sessionId, { root: tabRoot, path });
        setClosing(false);
      }, 200);
    },
    [closePreviewTab, closing, sessionId, tabCount],
  );

  if (!activeTab) return null;

  const activeReviewId =
    activeTab.sourceMode === "review" ? activeTab.reviewId : undefined;

  return (
    <aside
      aria-label={uiT("filePreview.panelAria")}
      className={cn(
        "content-sheet relative flex min-h-0 min-w-0 flex-1 flex-col",
        closing
          ? "animate-out slide-out-to-right-6 duration-200 ease-out motion-reduce:animate-none"
          : "animate-in slide-in-from-right-6 duration-200 ease-out motion-reduce:animate-none",
      )}
    >
      {activeReviewId ? (
        <div
          data-testid="file-preview-panel"
          className={cn(
            "flex min-h-0 flex-1 flex-col overflow-hidden",
            actions ? "[&>:first-child]:pr-14" : undefined,
          )}
          onKeyDown={(event) => {
            if (event.key !== "Escape" || event.defaultPrevented) return;
            event.preventDefault();
            handleClose(activeTab.path, activeTab.root);
          }}
        >
          <PreviewTabStrip
            tabs={sharedTabs}
            activePath={activeTab.path}
            activeRoot={activeTab.root}
            onActivate={(path, tRoot = "") =>
              activatePreviewTab(sessionId, { root: tRoot, path })
            }
            onPromote={(path, tRoot = "") => {
              activatePreviewTab(sessionId, { root: tRoot, path });
              promoteActivePreviewTab(sessionId);
            }}
            onPin={(path, tRoot = "") =>
              togglePreviewTabPin(sessionId, { root: tRoot, path })
            }
            onClose={handleClose}
            onCloseOthers={(path, tRoot = "") =>
              closeOtherPreviewTabs(sessionId, { root: tRoot, path })
            }
            onCloseAll={() => closeAllPreviewTabs(sessionId)}
            renderFileIcon={renderFileIcon}
          />
          <header
            className="flex h-10 shrink-0 items-center gap-1.5 pl-3 pr-2"
            data-testid="file-preview-header"
          >
            {renderFileIcon(activeTab.path, "header")}
            <span
              className="shrink truncate font-mono text-xs font-semibold"
              title={activeTab.path}
            >
              {pathBasename(activeTab.path)}
            </span>
            {parentDir(activeTab.path) ? (
              <span
                className="min-w-0 flex-1 truncate font-mono text-3xs text-muted-foreground"
                title={parentDir(activeTab.path)}
              >
                {parentDir(activeTab.path)}
              </span>
            ) : (
              <span className="flex-1" />
            )}
            <button
              type="button"
              aria-label={uiT("filePreview.close")}
              title={uiT("filePreview.close")}
              onClick={() => handleClose(activeTab.path, activeTab.root)}
              className="ml-0.5 shrink-0 cursor-pointer rounded-md p-1.5 text-muted-foreground transition-colors hover:text-foreground"
            >
              <X className="size-4" aria-hidden="true" />
            </button>
          </header>
          <ReviewSingleFileBody
            key={`${activeReviewId}:${activeTab.path}`}
            reviewId={activeReviewId}
            path={activeTab.path}
            ports={reviewTabPorts}
          />
        </div>
      ) : (
        <SharedFilePreviewPanel
          tabs={sharedTabs}
          activePath={activeTab.path}
          activeRoot={activeTab.root}
          segment={activeTab.segment}
          sourceMode={activeTab.sourceMode === "git" ? "git" : "directory"}
          revealTarget={activeTab.reveal ?? undefined}
          ports={ports}
          // 取数目标的身份：哪个会话的哪个工作根（见包那侧 sourceKey 的注释）。
          sourceKey={`${sessionId}\n${rootArg}\n${activeRemoved}`}
          refreshToken={doneTick}
          monaco={monaco}
          renderFileIcon={renderFileIcon}
          onSegmentChange={(segment) => setPreviewSegment(sessionId, segment)}
          onActivate={(path, tRoot = "") =>
            activatePreviewTab(sessionId, { root: tRoot, path })
          }
          // 「双击转常驻」在 store 里是「先切过去，再把活动的临时标签转常驻」两步。
          onPromote={(path, tRoot = "") => {
            activatePreviewTab(sessionId, { root: tRoot, path });
            promoteActivePreviewTab(sessionId);
          }}
          onPin={(path, tRoot = "") =>
            togglePreviewTabPin(sessionId, { root: tRoot, path })
          }
          onClose={handleClose}
          onCloseOthers={(path, tRoot = "") =>
            closeOtherPreviewTabs(sessionId, { root: tRoot, path })
          }
          onCloseAll={() => closeAllPreviewTabs(sessionId)}
          className={actions ? "[&>:first-child]:pr-14" : undefined}
        />
      )}
      {actions ? (
        <div
          className={cn(
            "absolute top-0 right-0 flex items-center gap-0.5 px-1",
            tabCount > 1 ? "h-[34px]" : "h-10",
          )}
        >
          {actions}
        </div>
      ) : null}
    </aside>
  );
}
