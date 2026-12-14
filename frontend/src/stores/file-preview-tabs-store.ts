import { toast } from "sonner";
import { create } from "zustand";
import { persist } from "zustand/middleware";

import {
  anchoredOpenSegment,
  type PreviewAnchor,
  type PreviewRevealTarget,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

/** 预览面板按文件类型提供的视图档位（spec 决策 7）；diff 已随需求修订去掉，仅 markdown 有意义。 */
export type FilePreviewSegment = "render" | "text" | "split";

/**
 * 打开预览的行来自哪里：目录页 / 「未提交」档 / 侧边审阅代码文件。首视图由它决定（spec 决策 9）。
 */
export type PreviewSourceMode = "directory" | "git" | "review";

/** 审阅代码文件 diff 标签在 preview-tabs store 里的工作根前缀（避免与普通目录/git 标签冲突）。 */
export const REVIEW_TAB_ROOT_PREFIX = "review:";

export function reviewTabRoot(reviewId: string): string {
  return `${REVIEW_TAB_ROOT_PREFIX}${reviewId}`;
}

export function reviewIdFromTabRoot(root: string): string | null {
  if (!root.startsWith(REVIEW_TAB_ROOT_PREFIX)) return null;
  const id = root.slice(REVIEW_TAB_ROOT_PREFIX.length);
  return id || null;
}

/**
 * 一个预览标签。path 是会话级 relPath，也是标签在会话内的唯一键（同一文件至多一个
 * 标签，重复打开只激活既有标签）；语义照抄 chat-tabs-store 的 ChatTab：isPreview =
 * 临时标签（任一时刻至多一个、被下一次单击原地替换），isPinned = 固定标签（不参与
 * 上限淘汰）。activatedAt 是最近一次被激活的时刻，上限淘汰与会话淘汰都按它排序。
 */
export type FilePreviewTab = {
  /**
   * 标签所属的工作根：`""` = 会话主根（会话 cwd，后端把空串解释成它），否则是某个
   * 非主根（如 worktree）的绝对路径。标签一旦建立就绑定这个根，会话「当前工作根」
   * 之后怎么切都不改变它——取数、路径行与 Diff 归属全部按这个根走。
   */
  root: string;
  path: string;
  segment: FilePreviewSegment | null;
  sourceMode: PreviewSourceMode;
  /** 仅 sourceMode === "review" 时存在，指向该标签归属的审阅 syncId。 */
  reviewId?: string;
  isPreview: boolean;
  isPinned: boolean;
  activatedAt: number;
  /**
   * 这个标签要定位到的那一段：转录里点了一条带行号的链接（`script.ts:311-330`）
   * 才有，其余情况恒为 null。
   *
   * **不跨重启存活**：它是一次导航而不是标签的属性，持久化会让重启后第一次渲染
   * 无缘无故跳一次。写出去的那份由 sanitizeTab 在读回来时一律置 null（规格
   * 决策 3）——注意它只是不被采信，并不会连累整条标签被丢弃。
   */
  reveal: PreviewRevealTarget | null;
};

// 每记一次定位目标自增一次。同一条链接被重复点击时 path 与行号都不变，nonce 是
// 唯一会变的东西，也是「再滚一次」在数据上的全部表达（规格决策 2）。
let revealNonce = 0;

function mintReveal(
  anchor: PreviewAnchor | undefined,
): PreviewRevealTarget | null {
  if (!anchor) return null;
  revealNonce += 1;
  return { ...anchor, nonce: revealNonce };
}

// 带行号新开的标签落在哪一档由共享包判（渲染档没有「行」的类型落文本档，与控制台
// 同一条）；已经开着的标签不动它自己选定的档位（规格决策 4）。
function initialSegment(
  path: string,
  anchor: PreviewAnchor | undefined,
  inherited: FilePreviewSegment | null,
): FilePreviewSegment | null {
  return (anchor && anchoredOpenSegment(path)) ?? inherited;
}

/**
 * 一个预览标签的身份：工作根 + 相对路径。同一相对路径在两个根下是两个标签。
 * `root` 缺省 = 会话主根（`""`）：尚未显式传根的调用方（侧栏行、转录链接）回落到
 * 这个口径，由后续任务逐个改成显式传入。
 */
export type PreviewTarget = { root?: string; path: string };
/** 裸字符串 = 主根下的相对路径（转录里的相对链接就这样传）。 */
export type PreviewTargetInput = string | PreviewTarget;

type TabRef = { root: string; path: string };

function toRef(target: PreviewTargetInput): TabRef {
  return typeof target === "string"
    ? { root: "", path: target }
    : { root: target.root ?? "", path: target.path };
}

function isTab(tab: TabRef, ref: TabRef): boolean {
  return tab.root === ref.root && tab.path === ref.path;
}

/** 一个会话打开的整组预览标签与当前活动标签（activeRoot + activePath 合起来是活动标签的身份）。 */
export type SessionPreviewTabs = {
  tabs: FilePreviewTab[];
  activePath: string | null;
  activeRoot: string;
};

/** 每会话最多 8 个标签；再开就淘汰最久未被激活的未固定标签（spec「上限与淘汰」）。 */
export const MAX_PREVIEW_TABS = 8;
/** 全局只留最近 20 个会话的标签表，按「该会话标签最后一次被激活的时间」淘汰整条。 */
export const MAX_PREVIEW_SESSIONS = 20;

type FilePreviewTabsState = {
  /** 每个会话打开的预览标签组，跨重启存活（spec「多标签预览 · 持久化」）。 */
  previewTabsBySession: Record<number, SessionPreviewTabs>;
  /**
   * 单击语义：打开成临时标签，原地替换上一个临时标签；文件已打开则激活既有标签。
   * 返回这次原地替换掉的那个临时标签（没有替换任何东西时为 null）——行的双击手势
   * 要用它在双击结束后把被吞掉的标签补回来，见 sidebar-row.tsx。
   */
  openPreview: (
    sessionId: number,
    target: PreviewTargetInput,
    sourceMode: PreviewSourceMode,
    anchor?: PreviewAnchor,
  ) => FilePreviewTab | null;
  /** 双击 / 右键「在新标签页预览」：直接开常驻标签；文件已打开则激活并转常驻。 */
  openPreviewInNewTab: (
    sessionId: number,
    target: PreviewTargetInput,
    sourceMode: PreviewSourceMode,
  ) => void;
  /** 在对话编辑区打开某份审阅里单个代码文件的 diff 标签（带行评论）。 */
  openReviewPreview: (
    sessionId: number,
    reviewId: string,
    path: string,
  ) => FilePreviewTab | null;
  /**
   * 补回一个被单击「原地替换」吞掉的临时标签；只供行的双击手势自我修复用，见
   * sidebar-row.tsx。已经存在同路径标签时是 no-op（不覆盖双击自己已经建立的状态）。
   */
  restoreClobberedPreviewTab: (sessionId: number, tab: FilePreviewTab) => void;
  /** 双击当前标签：把活动的临时标签转成常驻标签。 */
  promoteActivePreviewTab: (sessionId: number) => void;
  /** 切换到某个已打开的标签。 */
  activatePreviewTab: (sessionId: number, target: PreviewTargetInput) => void;
  /** 更新活动标签的视图档位；档位是标签自身的状态，切换标签时各自保留。 */
  setPreviewSegment: (sessionId: number, segment: FilePreviewSegment) => void;
  /** 固定 / 取消固定；固定同时把临时标签转常驻（与 chat-tabs 的 togglePin 一致）。 */
  togglePreviewTabPin: (sessionId: number, target: PreviewTargetInput) => void;
  /** 关闭一个标签：关掉活动标签后激活右邻居，没有右邻居则激活左邻居。 */
  closePreviewTab: (sessionId: number, target: PreviewTargetInput) => void;
  /** 关闭其他标签（固定的留下）。 */
  closeOtherPreviewTabs: (
    sessionId: number,
    target: PreviewTargetInput,
  ) => void;
  /**
   * 全部关闭：整组关掉，固定标签也不例外——「要留下某几个」的语义已经由「关闭
   * 其他」承担，菜单项就叫「全部关闭」。关光之后整条会话条目消失，预览面板收起。
   */
  closeAllPreviewTabs: (sessionId: number) => void;
};

function activeIndex(entry: SessionPreviewTabs): number {
  return entry.tabs.findIndex(
    (tab) => tab.path === entry.activePath && tab.root === entry.activeRoot,
  );
}

/** 取某会话的活动标签；没有打开任何标签时返回 null（预览面板据此收起）。 */
export function selectActivePreviewTab(
  state: Pick<FilePreviewTabsState, "previewTabsBySession">,
  sessionId: number,
): FilePreviewTab | null {
  const entry = state.previewTabsBySession[sessionId];
  if (!entry) return null;
  return (
    entry.tabs.find(
      (tab) => tab.path === entry.activePath && tab.root === entry.activeRoot,
    ) ?? null
  );
}

const VALID_PREVIEW_SEGMENTS: ReadonlySet<FilePreviewSegment> = new Set([
  "render",
  "text",
  "split",
]);

const VALID_SOURCE_MODES: ReadonlySet<PreviewSourceMode> = new Set([
  "directory",
  "git",
  "review",
]);

// sanitizeTab 校验单个持久化标签：任一字段非法或缺失就返回 null，调用方据此丢弃它所在
// 的整个会话条目（spec「持久化值非法、缺失…时整条丢弃」）。segment 也必须显式存在
// （null 或合法档位）——本 store 写出去的每个标签都带这个字段，缺了就说明数据被改坏了。
function sanitizeTab(value: unknown): FilePreviewTab | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const tab = value as Record<string, unknown>;
  if (typeof tab.path !== "string" || tab.path === "") return null;
  // root 必须显式存在（主根是空串）：缺了就说明数据被改坏了，不能当成主根。
  if (typeof tab.root !== "string") return null;
  const sourceMode =
    typeof tab.sourceMode === "string"
      ? (tab.sourceMode as PreviewSourceMode)
      : null;
  if (sourceMode === null || !VALID_SOURCE_MODES.has(sourceMode)) return null;
  if (
    tab.segment !== null &&
    !VALID_PREVIEW_SEGMENTS.has(tab.segment as FilePreviewSegment)
  ) {
    return null;
  }
  if (typeof tab.isPreview !== "boolean" || typeof tab.isPinned !== "boolean") {
    return null;
  }
  if (
    typeof tab.activatedAt !== "number" ||
    !Number.isFinite(tab.activatedAt)
  ) {
    return null;
  }
  const reviewId =
    sourceMode === "review"
      ? typeof tab.reviewId === "string" && tab.reviewId !== ""
        ? tab.reviewId
        : reviewIdFromTabRoot(tab.root)
      : null;
  if (sourceMode === "review" && !reviewId) return null;
  return {
    root: tab.root,
    path: tab.path,
    segment: tab.segment as FilePreviewSegment | null,
    sourceMode,
    ...(reviewId ? { reviewId } : {}),
    isPreview: tab.isPreview,
    isPinned: tab.isPinned,
    activatedAt: tab.activatedAt,
    // 持久化里带没带这个字段都不采信：定位是一次导航，重启后不该再发生一次。
    reveal: null,
  };
}

// sanitizeSessionTabs 校验一个会话条目：标签集合非空且不超过上限、路径不重复、至多一个
// 临时标签、活动标签必须在集合内。任一条不成立就整条丢弃。
function sanitizeSessionTabs(value: unknown): SessionPreviewTabs | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const entry = value as Record<string, unknown>;
  if (!Array.isArray(entry.tabs)) return null;
  if (entry.tabs.length === 0 || entry.tabs.length > MAX_PREVIEW_TABS) {
    return null;
  }
  const tabs: FilePreviewTab[] = [];
  for (const raw of entry.tabs) {
    const tab = sanitizeTab(raw);
    if (!tab) return null;
    if (tabs.some((kept) => isTab(kept, tab))) return null;
    tabs.push(tab);
  }
  if (tabs.filter((tab) => tab.isPreview).length > 1) return null;
  if (typeof entry.activePath !== "string") return null;
  if (typeof entry.activeRoot !== "string") return null;
  const active: TabRef = { root: entry.activeRoot, path: entry.activePath };
  if (!tabs.some((tab) => isTab(tab, active))) return null;
  return { tabs, activePath: active.path, activeRoot: active.root };
}

// sanitizePreviewTabs 只保留「正整数会话 id → 合法标签组」的条目，并把会话数压到全局
// 上限（超出时先淘汰最久未被激活的会话）。JSON 往返后键必然是字符串。
//
// 它恒定返回重建后的表，从不把传入的对象原样放回去：sanitizeTab 不只是判合法，
// 还会归一（清掉 reveal、只留认得的字段），原样返回会把归一的结果丢掉。
function sanitizePreviewTabs(
  value: unknown,
): Record<number, SessionPreviewTabs> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  const kept: [number, SessionPreviewTabs][] = [];
  for (const [key, raw] of Object.entries(value as Record<string, unknown>)) {
    const sessionId = Number(key);
    const entry =
      Number.isInteger(sessionId) && sessionId > 0
        ? sanitizeSessionTabs(raw)
        : null;
    if (!entry) continue;
    kept.push([sessionId, entry]);
  }
  return Object.fromEntries(capSessions(kept)) as Record<
    number,
    SessionPreviewTabs
  >;
}

/** 一个会话条目的「最后一次被激活时间」= 组内标签 activatedAt 的最大值。 */
function lastActivatedAt(entry: SessionPreviewTabs): number {
  return entry.tabs.reduce((max, tab) => Math.max(max, tab.activatedAt), 0);
}

// capSessions 把会话数压到 MAX_PREVIEW_SESSIONS：超出时按 lastActivatedAt 从旧到新
// 整条淘汰。返回的顺序保持传入顺序，只是删掉了被淘汰的条目。
function capSessions(
  entries: [number, SessionPreviewTabs][],
): [number, SessionPreviewTabs][] {
  if (entries.length <= MAX_PREVIEW_SESSIONS) return entries;
  const doomed = new Set(
    [...entries]
      .sort((a, b) => lastActivatedAt(a[1]) - lastActivatedAt(b[1]))
      .slice(0, entries.length - MAX_PREVIEW_SESSIONS)
      .map(([sessionId]) => sessionId),
  );
  return entries.filter(([sessionId]) => !doomed.has(sessionId));
}

// stamp 是激活时刻的单调时钟：同一毫秒内连续激活多个标签时 Date.now() 会打平，
// 「最久未被激活」的排序就失去意义，这里保证严格递增。
let lastStamp = 0;
function stamp(): number {
  const nowMs = Date.now();
  lastStamp = nowMs > lastStamp ? nowMs : lastStamp + 1;
  return lastStamp;
}

/** 把一个会话条目写回整张表，并顺带压到全局会话上限；条目为空则整条删除。 */
function commitSession(
  table: Record<number, SessionPreviewTabs>,
  sessionId: number,
  entry: SessionPreviewTabs | null,
): Record<number, SessionPreviewTabs> {
  const next: [number, SessionPreviewTabs][] = [];
  for (const [key, value] of Object.entries(table)) {
    const id = Number(key);
    if (id === sessionId) continue;
    next.push([id, value]);
  }
  if (entry) next.push([sessionId, entry]);
  return Object.fromEntries(capSessions(next)) as Record<
    number,
    SessionPreviewTabs
  >;
}

// retarget 把既有标签的入口模式改成这次打开用的模式：首视图由入口模式决定（决策 9），
// 从另一个模式重新点开同一个文件要重设首视图与档位；同模式则原样保留。
function retarget(
  entry: SessionPreviewTabs,
  index: number,
  sourceMode: PreviewSourceMode,
): SessionPreviewTabs {
  if (entry.tabs[index].sourceMode === sourceMode) return entry;
  const tabs = [...entry.tabs];
  tabs[index] = { ...tabs[index], sourceMode, segment: null };
  return { ...entry, tabs };
}

/** 激活一个已存在的标签：刷新它的 activatedAt 并设为活动标签。 */
function activate(
  entry: SessionPreviewTabs,
  index: number,
): SessionPreviewTabs {
  const tabs = [...entry.tabs];
  tabs[index] = { ...tabs[index], activatedAt: stamp() };
  return { tabs, activePath: tabs[index].path, activeRoot: tabs[index].root };
}

// insertTab 在标签集合末尾追加一个新标签。已达上限时先淘汰最久未被激活的未固定
// 标签；全部已固定则不新开，返回 null 让调用方提示用户先关掉一个。
function insertTab(
  entry: SessionPreviewTabs,
  tab: FilePreviewTab,
): SessionPreviewTabs | null {
  let tabs = entry.tabs;
  if (tabs.length >= MAX_PREVIEW_TABS) {
    let victim = -1;
    for (let i = 0; i < tabs.length; i++) {
      if (tabs[i].isPinned) continue;
      if (victim < 0 || tabs[i].activatedAt < tabs[victim].activatedAt) {
        victim = i;
      }
    }
    if (victim < 0) return null;
    tabs = tabs.filter((_, i) => i !== victim);
  }
  return { tabs: [...tabs, tab], activePath: tab.path, activeRoot: tab.root };
}

const EMPTY_ENTRY: SessionPreviewTabs = {
  tabs: [],
  activePath: null,
  activeRoot: "",
};

/** 打开预览的入参门槛：会话 id 必须是正整数、路径非空、入口模式合法。 */
function isOpenable(
  sessionId: number,
  path: string,
  sourceMode: PreviewSourceMode,
): boolean {
  if (!Number.isInteger(sessionId) || sessionId <= 0 || path === "") {
    return false;
  }
  return VALID_SOURCE_MODES.has(sourceMode);
}

function commit(
  state: FilePreviewTabsState,
  sessionId: number,
  entry: SessionPreviewTabs | null,
): Partial<FilePreviewTabsState> {
  return {
    previewTabsBySession: commitSession(
      state.previewTabsBySession,
      sessionId,
      entry,
    ),
  };
}

// commitOrWarn：entry 为 null 表示已达上限且 8 个标签全部固定 —— 此时不新开标签，
// 只提示用户先关掉一个（spec「上限与淘汰」）。
function commitOrWarn(
  state: FilePreviewTabsState,
  sessionId: number,
  entry: SessionPreviewTabs | null,
): Partial<FilePreviewTabsState> {
  if (!entry) {
    toast.warning(
      i18n.t("chatContext.filePreview.tabLimit", { limit: MAX_PREVIEW_TABS }),
    );
    return state;
  }
  return commit(state, sessionId, entry);
}

// closeMany 关掉一批标签：keep 为真的标签留下，固定标签一律留下（与 chat-tabs 的
// closeOthers 一致）。活动标签被关掉时落到操作目标身上。
function closeMany(
  state: FilePreviewTabsState,
  sessionId: number,
  target: TabRef,
  keep: (tab: FilePreviewTab) => boolean,
): Partial<FilePreviewTabsState> {
  const entry = state.previewTabsBySession[sessionId];
  if (!entry) return state;
  if (!entry.tabs.some((tab) => isTab(tab, target))) return state;
  const tabs = entry.tabs.filter((tab) => keep(tab) || tab.isPinned);
  if (tabs.length === entry.tabs.length) return state;
  const active: TabRef = {
    root: entry.activeRoot,
    path: entry.activePath ?? "",
  };
  const next =
    entry.activePath !== null && tabs.some((tab) => isTab(tab, active))
      ? active
      : target;
  return commit(state, sessionId, {
    tabs,
    activePath: next.path,
    activeRoot: next.root,
  });
}

/** 关闭若干标签后重新挑活动标签：右邻居优先，没有右邻居取左邻居。 */
function reselectActive(
  tabs: FilePreviewTab[],
  previousTabs: FilePreviewTab[],
  active: TabRef | null,
): TabRef | null {
  if (tabs.length === 0) return null;
  if (active !== null && tabs.some((tab) => isTab(tab, active))) return active;
  const removedAt =
    active === null ? -1 : previousTabs.findIndex((tab) => isTab(tab, active));
  const picked =
    removedAt >= 0 && removedAt < tabs.length
      ? tabs[removedAt]
      : tabs[tabs.length - 1];
  return { root: picked.root, path: picked.path };
}

export const useFilePreviewTabsStore = create<FilePreviewTabsState>()(
  persist(
    (set) => ({
      previewTabsBySession: {},
      openPreview: (sessionId, target, sourceMode, anchor) => {
        const { root, path } = toRef(target);
        if (!isOpenable(sessionId, path, sourceMode)) return null;
        let clobbered: FilePreviewTab | null = null;
        set((state) => {
          const entry = state.previewTabsBySession[sessionId] ?? EMPTY_ENTRY;
          const existing = entry.tabs.findIndex((tab) =>
            isTab(tab, { root, path }),
          );
          if (existing >= 0) {
            // 已打开的文件被再次单击：激活既有标签，不新建、也不降级成临时标签；
            // 但入口模式仍决定首视图（决策 9），从另一个模式点进来要重设。什么也
            // 没被替换掉，返回 null。定位目标每次重记（没带行号就清空，否则上一
            // 次跳过的位置会挂在标签上一直生效）。
            const retargeted = retarget(
              activate(entry, existing),
              existing,
              sourceMode,
            );
            const tabs = [...retargeted.tabs];
            tabs[existing] = { ...tabs[existing], reveal: mintReveal(anchor) };
            return commit(state, sessionId, { ...retargeted, tabs });
          }
          const previewIdx = entry.tabs.findIndex((tab) => tab.isPreview);
          const replaced = previewIdx >= 0 ? entry.tabs[previewIdx] : null;
          clobbered = replaced;
          const tab: FilePreviewTab = {
            root,
            path,
            // 入口模式决定首视图：临时标签被同模式的下一个文件原地替换时保留
            // markdown 档位，换模式则回默认档（spec 决策 9 / 12）。
            segment: initialSegment(
              path,
              anchor,
              replaced && replaced.sourceMode === sourceMode
                ? replaced.segment
                : null,
            ),
            sourceMode,
            isPreview: true,
            isPinned: false,
            activatedAt: stamp(),
            reveal: mintReveal(anchor),
          };
          if (replaced) {
            const tabs = [...entry.tabs];
            tabs[previewIdx] = tab;
            return commit(state, sessionId, {
              tabs,
              activePath: path,
              activeRoot: root,
            });
          }
          return commitOrWarn(state, sessionId, insertTab(entry, tab));
        });
        return clobbered;
      },
      openPreviewInNewTab: (sessionId, target, sourceMode) => {
        const { root, path } = toRef(target);
        if (!isOpenable(sessionId, path, sourceMode)) return;
        set((state) => {
          const entry = state.previewTabsBySession[sessionId] ?? EMPTY_ENTRY;
          const existing = entry.tabs.findIndex((tab) =>
            isTab(tab, { root, path }),
          );
          if (existing >= 0) {
            // 已经开着的文件：激活它，并且转成常驻——否则「在新标签页预览」对当前
            // 临时标签等于什么都没做，下一次单击又会把它替换掉。
            const activated = retarget(
              activate(entry, existing),
              existing,
              sourceMode,
            );
            const tabs = [...activated.tabs];
            tabs[existing] = { ...tabs[existing], isPreview: false };
            return commit(state, sessionId, { ...activated, tabs });
          }
          const tab: FilePreviewTab = {
            root,
            path,
            segment: null,
            sourceMode,
            isPreview: false,
            isPinned: false,
            activatedAt: stamp(),
            reveal: null,
          };
          return commitOrWarn(state, sessionId, insertTab(entry, tab));
        });
      },
      openReviewPreview: (sessionId, reviewId, path) => {
        const trimmedReviewId = reviewId.trim();
        if (
          !Number.isInteger(sessionId) ||
          sessionId <= 0 ||
          trimmedReviewId === "" ||
          path === ""
        ) {
          return null;
        }
        const root = reviewTabRoot(trimmedReviewId);
        let clobbered: FilePreviewTab | null = null;
        set((state) => {
          const entry = state.previewTabsBySession[sessionId] ?? EMPTY_ENTRY;
          const existing = entry.tabs.findIndex((tab) =>
            isTab(tab, { root, path }),
          );
          if (existing >= 0) {
            const activated = activate(entry, existing);
            const tabs = [...activated.tabs];
            tabs[existing] = {
              ...tabs[existing],
              sourceMode: "review",
              reviewId: trimmedReviewId,
              reveal: null,
            };
            return commit(state, sessionId, { ...activated, tabs });
          }
          const previewIdx = entry.tabs.findIndex((tab) => tab.isPreview);
          const replaced = previewIdx >= 0 ? entry.tabs[previewIdx] : null;
          clobbered = replaced;
          const tab: FilePreviewTab = {
            root,
            path,
            segment: null,
            sourceMode: "review",
            reviewId: trimmedReviewId,
            isPreview: true,
            isPinned: false,
            activatedAt: stamp(),
            reveal: null,
          };
          if (replaced) {
            const tabs = [...entry.tabs];
            tabs[previewIdx] = tab;
            return commit(state, sessionId, {
              tabs,
              activePath: path,
              activeRoot: root,
            });
          }
          return commitOrWarn(state, sessionId, insertTab(entry, tab));
        });
        return clobbered;
      },
      restoreClobberedPreviewTab: (sessionId, tab) =>
        set((state) => {
          const entry = state.previewTabsBySession[sessionId];
          if (!entry) return state;
          // 双击自己已经把这个路径建立成了某种标签（比如恰好把它双击回来）：不
          // 覆盖双击刚建立的状态。
          if (entry.tabs.some((t) => isTab(t, tab))) return state;
          // 补回是尽力而为：标签组已经满了就放弃。此时 insertTab 会淘汰「最久未被
          // 激活的未固定标签」，而那恰恰是双击刚刚转常驻的那一个（它是这一刻唯一
          // 可能未固定的标签，却也是用户明确要留下的）——顶掉它还会让下面强行写回
          // 的 activePath 指向一个已经不存在的标签，整个预览面板随之消失。
          if (entry.tabs.length >= MAX_PREVIEW_TABS) return state;
          const inserted = insertTab(entry, tab);
          if (!inserted) return state;
          // insertTab 会把新标签设成活动标签，但这里活动标签应该仍是双击刚转常
          // 驻的那一个——补回来的只是「一个之前存在过的标签」，不该抢走焦点。
          return commit(state, sessionId, {
            ...inserted,
            activePath: entry.activePath,
            activeRoot: entry.activeRoot,
          });
        }),
      promoteActivePreviewTab: (sessionId) =>
        set((state) => {
          const entry = state.previewTabsBySession[sessionId];
          if (!entry) return state;
          const idx = activeIndex(entry);
          if (idx < 0 || !entry.tabs[idx].isPreview) return state;
          const tabs = [...entry.tabs];
          tabs[idx] = { ...tabs[idx], isPreview: false };
          return commit(state, sessionId, { ...entry, tabs });
        }),
      activatePreviewTab: (sessionId, target) =>
        set((state) => {
          const entry = state.previewTabsBySession[sessionId];
          if (!entry) return state;
          const ref = toRef(target);
          const idx = entry.tabs.findIndex((tab) => isTab(tab, ref));
          if (idx < 0) return state;
          return commit(state, sessionId, activate(entry, idx));
        }),
      setPreviewSegment: (sessionId, segment) => {
        if (!VALID_PREVIEW_SEGMENTS.has(segment)) return;
        set((state) => {
          const entry = state.previewTabsBySession[sessionId];
          if (!entry) return state;
          const idx = activeIndex(entry);
          if (idx < 0) return state;
          const tabs = [...entry.tabs];
          tabs[idx] = { ...tabs[idx], segment };
          return commit(state, sessionId, { ...entry, tabs });
        });
      },
      togglePreviewTabPin: (sessionId, target) =>
        set((state) => {
          const entry = state.previewTabsBySession[sessionId];
          if (!entry) return state;
          const ref = toRef(target);
          const idx = entry.tabs.findIndex((tab) => isTab(tab, ref));
          if (idx < 0) return state;
          const cur = entry.tabs[idx];
          const tabs = [...entry.tabs];
          // 固定顺带转常驻（与 chat-tabs 的 togglePin 一致）；取消固定不动位置。
          tabs[idx] = cur.isPinned
            ? { ...cur, isPinned: false }
            : { ...cur, isPinned: true, isPreview: false };
          return commit(state, sessionId, { ...entry, tabs });
        }),
      closePreviewTab: (sessionId, target) =>
        set((state) => {
          const entry = state.previewTabsBySession[sessionId];
          if (!entry) return state;
          const ref = toRef(target);
          if (!entry.tabs.some((tab) => isTab(tab, ref))) return state;
          const tabs = entry.tabs.filter((tab) => !isTab(tab, ref));
          if (tabs.length === 0) return commit(state, sessionId, null);
          const next = reselectActive(
            tabs,
            entry.tabs,
            entry.activePath === null
              ? null
              : { root: entry.activeRoot, path: entry.activePath },
          );
          return commit(state, sessionId, {
            tabs,
            activePath: next?.path ?? null,
            activeRoot: next?.root ?? "",
          });
        }),
      closeOtherPreviewTabs: (sessionId, target) =>
        set((state) => {
          const ref = toRef(target);
          return closeMany(state, sessionId, ref, (tab) => isTab(tab, ref));
        }),
      closeAllPreviewTabs: (sessionId) =>
        set((state) => {
          if (!state.previewTabsBySession[sessionId]) return state;
          return commit(state, sessionId, null);
        }),
    }),
    {
      name: "file-preview-tabs-state",
      // 只从持久化数据里取本 store 认得的字段；取回来的值仍要过 sanitize——
      // localStorage 里的值可能坏了或被手改过。
      merge: (persisted, current) => {
        const saved = (persisted ?? {}) as Partial<FilePreviewTabsState>;
        return {
          ...current,
          previewTabsBySession: sanitizePreviewTabs(saved.previewTabsBySession),
        };
      },
    },
  ),
);
