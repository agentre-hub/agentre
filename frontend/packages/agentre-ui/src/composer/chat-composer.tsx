import {
  ArrowUp,
  Check,
  CornerDownLeft,
  EyeOff,
  ImageOff,
  ImagePlus,
  LoaderCircle,
  Pencil,
  SendHorizontal,
  Square,
  SquareTerminal,
  X,
} from "lucide-react";
import * as React from "react";

import { MaxAttachmentBytes } from "../limits.gen";
import { AIChatInput } from "../chat-input";
import type { AIChatInputProps } from "../chat-input";
import { resolveDroppedPaths, type DroppedImageItem } from "../chat-input/drop";
import { LOCAL_COMMAND_HISTORY_CLEAR_SELECTOR } from "../chat-input/local-command-history/history-popover";
import type { AIChatInputHandle } from "../chat-input/types";
import {
  useFileDropZone,
  type DropZoneRegistrar,
} from "../chat-input/use-file-drop";
import { useUiTranslation } from "../i18n";
import { ImageViewer } from "../image-viewer/image-viewer";
import {
  COMPOSER_FIT_CONTROLS,
  COMPOSER_ICON_CONTROLS,
} from "../lib/composer-icon-controls";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { PromptSuggestionChip } from "./prompt-suggestion-chip";

export type ChatImageAttachment = {
  dataUrl: string;
  mediaType: string;
  name: string;
};

/** 输入框此刻的草稿：文字与 `onSubmit` 同一份序列化（未 trim），附件与提交时同一份。 */
export type ChatComposerDraft = {
  text: string;
  images: ChatImageAttachment[];
};

export type ChatComposerSubmit = {
  images?: ChatImageAttachment[];
  text: string;
};

export type ChatComposerInsertOptions = {
  /** 填入来源（插件名），非空时在输入框顶部显示「<插件> 的页面填的」可关闭提示。 */
  source?: string;
};

/**
 * 命令式句柄。发送失败时宿主用 `restoreDraft` 把刚提交的正文与图片原样放回；
 * `clearDraft` 丢弃草稿。富文本内容住在编辑器里而不是 React state，宿主在外面
 * 拼字符串是够不着的。
 */
export type ChatComposerHandle = {
  restoreDraft: (text: string, images: ChatImageAttachment[]) => void;
  clearDraft: () => void;
  /**
   * 把一段字接到现有草稿后面（排队消息撤回、轮末未发出的恢复为草稿）：空则直接填入，
   * 否则空一行再接，附件不动，光标停在末尾。
   *
   * `images` 接在现有附件后面；加起来超过一条消息能带的上限时照样全部放回（丢图比超限
   * 更糟），并在输入框下说明。
   *
   * 编辑历史消息期间输入框里是那条消息，接进去会被当成对它的修改——先暂存，退出编辑
   * （输入框被清空）之后再按顺序接上，一个字都不丢。
   */
  appendDraft: (text: string, images?: ChatImageAttachment[]) => void;
  /**
   * 撤销最近一次 `appendDraft`（轮末放回输入框的插话被用户点了「清掉」）：只有输入框
   * 自那次追加后一个字都没被改过才生效，返回 true；用户已动过（宿主经 `onAppendEdited`
   * 得知）、没有可撤的追加、或追加还在编辑期暂存里时都不动作，返回 false。随它放回的
   * 图片一并拿掉。
   */
  removeLastAppend: () => boolean;
  /**
   * 把插件页面等来源的文本填入输入框（永不自动发送）：已有内容时另起一行（单换行）追加；
   * 带 `source` 时显示可关闭的「<插件> 的页面填的」提示，清空或发送后自动消失。
   */
  insertText: (text: string, options?: ChatComposerInsertOptions) => void;
};

/** 宿主注入的原生拖入通道。浏览器里拿不到落盘绝对路径，所以这是可选的。 */
export type ChatComposerDropZone = {
  /** 把元素登记成原生 drop 目标（桌面端是 Wails 的 OnFileDrop）。 */
  registerDropZone: DropZoneRegistrar;
  /** 把落盘路径读成图片附件。宿主的文件读取能力。 */
  readImages: (paths: string[]) => Promise<DroppedImageItem[]>;
};

export type ChatComposerProps = Omit<
  AIChatInputProps,
  | "onSubmit"
  | "onEmptyChange"
  | "onCommandModeChange"
  | "onEscape"
  | "keepFocusOnSubmit"
  | "submitBlocked"
> & {
  onSubmit: (message: ChatComposerSubmit) => void;
  /**
   * 文字或附件每次变化后回调当前草稿，供宿主持久化；`restoreDraft(text, images)` 用
   * 最近一次的值可原样还原。提交时先 `onSubmit`，随后才回调清空后的草稿（不会把刚发出
   * 的内容再报一遍）；编辑既有消息期间不回调，退出编辑时补报一次。
   */
  onDraftChange?: (draft: ChatComposerDraft) => void;
  supportsImageInput?: boolean;
  /** 当前模型标为仅文本时给出其展示名；挂图且非编辑态时在缩略图下方提示，不拦发送。 */
  textOnlyModelName?: string;
  inputHandleRef?: React.RefObject<AIChatInputHandle | null>;
  sendButtonTestId?: string;
  /** 底栏弹性空档**左侧**的宿主内容（例：permission mode / 模型 pill）。 */
  leadingControls?: React.ReactNode;
  /** 底栏弹性空档**右侧**、紧挨提交键的宿主内容（例：用量计量器）。 */
  trailingControls?: React.ReactNode;
  /**
   * 卡片里、文字上方的一行宿主内容（新建对话页的 Agent / 项目 / 设备）。与底栏的宿主
   * 内容同进退：命令模式与编辑既有消息时收起。
   */
  contextControls?: React.ReactNode;
  /** 输入框上方、卡片内的插槽（例：排队消息条）。 */
  topSlot?: React.ReactNode;
  /**
   * 快捷键提示。省略时只有编辑态摆内置那句（「↵ 保存 · Esc 取消」），平时不摆；
   * 显式传 `null` 整条不摆；传节点则替换 —— agentre-server 在发不出去时用它说明原因。
   */
  shortcutsHint?: React.ReactNode;
  /** 编辑既有消息。true 时挂提示条、提交键变「保存」、附件与宿主槽位全部收起。 */
  editing?: boolean;
  /** 进入编辑模式时载入输入框的初始草稿。换编辑目标会重新载入。 */
  editDraft?: string;
  /** 用户在提示条上取消编辑，或在编辑态按下 Esc。 */
  onCancelEdit?: () => void;
  /**
   * 现在不能发送（没有设备能跑、还没选定 Agent……），但输入框照常可写：发送键置灰，回车
   * 不提交，草稿与图片原样留着。`disabled` 则连字都不能写。
   */
  sendBlocked?: boolean;
  /** 发送 RPC 在途。true 时提交键转 spinner 并禁用。 */
  sending?: boolean;
  /**
   * 宿主会话有一轮正在跑。与 `onStop` 同时给出时提交位让给停止键（有草稿时与发送键
   * 并排），输入框为空时 Esc 也会停止。只给 `running` 不给 `onStop` 等于没给。
   */
  running?: boolean;
  /**
   * 运行中发出的消息会怎么送达：`"insert"` 插入当前轮（省略时），`"after_turn"` 完成后
   * 发送。只决定发送键的提示。
   */
  runningDelivery?: "insert" | "after_turn";
  /** 停止当前这一轮。 */
  onStop?: () => void;
  /** 停止已发出、这一轮还没结束。true 时停止键转 spinner 并禁用。 */
  stopping?: boolean;
  /** 焦点在 composer 内按下 Shift+Tab（桌面端用来循环切换 permission mode）。 */
  onShiftTab?: () => void;
  /** 挂载即聚焦输入框。新建会话场景下让用户一打开就能打字。 */
  autoFocusOnMount?: boolean;
  /** 进出 `!` 命令模式时通知宿主（用于重新解析执行作用域）。 */
  onCommandModeChange?: (active: boolean) => void;
  dropZone?: ChatComposerDropZone;
  onPasteCapture?: (event: React.ClipboardEvent<HTMLFormElement>) => void;
  className?: string;
  /**
   * 触屏档。`"touch"` 时：软键盘的回车键标成「发送」，按下就发，换行用底栏那颗 ↵ 键；
   * 发出后放开焦点，软键盘收起；提示文案不带快捷键；运行中提交位恒为 ■ 与 ↑ 两格（无字时 ↑ 置灰）、各 44px 命中区；草稿为空时
   * 外壳是胶囊、有内容时是卡片（`data-shape`），两种形态间编辑器不重挂载。物理键盘的
   * Esc 停止照旧。省略时与桌面端一致。
   */
  inputMode?: "touch";
  /**
   * 底层 CLI 异步预测的下一条用户输入（A2 轻胶囊挂在输入框上方）。
   * 仅在空闲且草稿为空、非编辑/命令模式下显示；Tab 或点击填入编辑框，不直接发送。
   */
  promptSuggestion?: string | null;
  /** 用户采纳、关闭（× / Esc）或开始打字时通知宿主清除本轮建议。 */
  onDismissPromptSuggestion?: () => void;
  /**
   * 输入区的最大高度（px）。省略 = 沿用编辑器默认的 25vh。软键盘升起时可视区只剩一小块，
   * 宿主按可视视口算出约 1/3 传进来，长草稿就不会把转录挤没。
   */
  maxHeight?: number;
};

const IMAGE_ACCEPT = "image/png,image/jpeg,image/webp";
const MAX_IMAGE_COUNT = 4;
const MAX_IMAGE_BYTES = 5 * 1024 * 1024;
/**
 * 一条消息里全部附件的**原始字节**总量上限。
 *
 * 与上面两个不是同一件事:那两个卡的是单张与张数,而 runtime.run 把一条消息的所有图
 * 装在**同一个请求**里 —— 四张各 5 MB 都合法,加起来 base64 之后 26 MB,而链路载荷
 * 上限是 10 MB。超限的后果不是「这一次发送失败了」,是整条物理连接被拆掉、那台机器上
 * 所有会话一起重连(见 limits.gen.ts 上 MaxPayloadBytes 的说明)。
 *
 * 取的是生成常量而不是自己算:它由同一个 Go 生成器从 pkg/wire/wirelimits 写出,
 * 而那个数正是「三处曾经不同源」栽过跟头的那一个。
 */
const MAX_ATTACHMENT_TOTAL_BYTES = MaxAttachmentBytes;

function readImage(file: File): Promise<ChatImageAttachment> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(reader.error ?? new Error("read failed"));
    reader.onload = () => {
      if (typeof reader.result !== "string") {
        reject(new Error("read failed"));
        return;
      }
      resolve({
        dataUrl: reader.result,
        mediaType: file.type,
        name: file.name,
      });
    };
    reader.readAsDataURL(file);
  });
}

/**
 * 一张已经贴上的图占多少**原始**字节。
 *
 * dataUrl 是 `data:<mime>;base64,<载荷>`,base64 每 4 个字符编 3 个字节,结尾的
 * `=` 是补位不计入。总量预算量的是原始字节,所以这里要把它折回去 —— 拿 dataUrl 的
 * 长度当量会把每一张都高估三分之一,预算于是悄悄紧了一档。
 */
function imageBytes(image: { dataUrl: string }): number {
  const payload = image.dataUrl.split(",", 2)[1] ?? "";
  const padding = payload.endsWith("==") ? 2 : payload.endsWith("=") ? 1 : 0;
  return Math.max(0, Math.floor((payload.length * 3) / 4) - padding);
}

/** 已经贴上的这些图一共占多少原始字节。 */
function totalImageBytes(images: readonly { dataUrl: string }[]): number {
  return images.reduce((sum, image) => sum + imageBytes(image), 0);
}

/**
 * 再添 `adding` 个原始字节会不会撑破总量预算。
 *
 * 两条入口共用这一处:一处是贴/粘(`addFiles`),一处是拖入(`handleDroppedPaths`)。
 * 拖入那条此前只经过 `resolveDroppedPaths` 的**张数**配额,而宿主拒的是字节总量 ——
 * 四张各 4 MB 拖得进来、贴得上,按下发送时整轮被 `chat_svc.blocksFromSendImages`
 * 拒掉,回的是一个笼统的参数错误,用户写的那句话连同图一起没了。
 */
function overAttachmentBudget(
  current: readonly { dataUrl: string }[],
  adding: number,
): boolean {
  return totalImageBytes(current) + adding > MAX_ATTACHMENT_TOTAL_BYTES;
}

/** 总量那句话里的 {{total}}。两条入口说的是同一句 —— 处置本来就相同。 */
const TOO_LARGE_ARGS = {
  total: Math.floor(MAX_ATTACHMENT_TOTAL_BYTES / (1024 * 1024)),
};

function imageFilesFromClipboard(data: DataTransfer): File[] {
  const itemFiles = Array.from(data.items ?? [])
    .filter((item) => item.kind === "file" && item.type.startsWith("image/"))
    .map((item) => item.getAsFile())
    .filter((file): file is File => !!file);
  if (itemFiles.length > 0) return itemFiles;
  return Array.from(data.files ?? []).filter((file) =>
    file.type.startsWith("image/"),
  );
}

/**
 * 两端唯一那份输入框外壳：卡片 + 图片附件 + 编辑/命令两种模式的提示条 + 一条恒为
 * 单行的底栏。
 *
 * **两条硬约束**（改这个组件时先读这里）：
 *   1. 底栏恒为单行 —— 内部文字不许折行把行高顶高；
 *   2. 底栏不得横向溢出 —— 提交键不许被裁出可视区。
 * 溢出优先级由类名承载：提交键与宿主的 `leadingControls` 保持 `shrink-0` 不参与
 * 收缩，宿主注入的计量器（`trailingControls`）是唯一带 `min-w-0` 的让位者；
 * 快捷键提示这类一次性教学文案在窄档整条隐藏。
 *
 * 分档读的是 **composer 自身宽度**（`@container/composer`），不是视口：面板实际
 * 宽度取决于宿主的侧栏 / 右侧面板开合，视口宽度读不到它。
 */
export const ChatComposer = React.forwardRef<
  ChatComposerHandle,
  ChatComposerProps
>(function ChatComposer(
  {
    className,
    disabled = false,
    leadingControls,
    trailingControls,
    contextControls,
    topSlot,
    shortcutsHint,
    onSubmit,
    onDraftChange,
    supportsImageInput = true,
    textOnlyModelName,
    sendButtonTestId,
    inputHandleRef,
    editing = false,
    editDraft,
    onCancelEdit,
    sendBlocked = false,
    sending = false,
    running = false,
    runningDelivery = "insert",
    onStop,
    stopping = false,
    onShiftTab,
    autoFocusOnMount = false,
    onCommandModeChange,
    dropZone,
    onPasteCapture,
    inputMode,
    maxHeight,
    promptSuggestion,
    onDismissPromptSuggestion,
    ...inputProps
  },
  ref,
) {
  const { t } = useUiTranslation();
  const ownInputRef = React.useRef<AIChatInputHandle>(null);
  const inputRef = inputHandleRef ?? ownInputRef;
  const fileRef = React.useRef<HTMLInputElement>(null);
  const formRef = React.useRef<HTMLFormElement>(null);
  const [empty, setEmpty] = React.useState(true);
  const [images, setImages] = React.useState<ChatImageAttachment[]>([]);
  // 草稿上报：文字来自编辑器、附件来自 state，两份各存一个 ref，任何一边变了都按
  // 两者此刻的值上报一次；与上次上报相同的不重复报。命令式入口（clear / restore /
  // submit）要在触发编辑器更新**之前**先把附件 ref 改好，否则会报出文字新、附件旧的中间态。
  const draftTextRef = React.useRef("");
  const draftImagesRef = React.useRef<ChatImageAttachment[]>([]);
  const reportedDraftRef = React.useRef<ChatComposerDraft>({
    text: "",
    images: [],
  });
  const onDraftChangeRef = React.useRef(onDraftChange);
  React.useEffect(() => {
    onDraftChangeRef.current = onDraftChange;
  }, [onDraftChange]);
  // 从哪张附件点开的查看器（null = 没开）。按附件本身记而不是按下标：遮罩挡住了输入框，
  // 但宿主仍可能换掉附件（clearDraft / restoreDraft / 换成不收图的 agent），那张附件
  // 不在了查看器就跟着关，之后再加进来的附件也不会让它自己弹开。
  const [viewing, setViewing] = React.useState<ChatImageAttachment | null>(
    null,
  );
  const viewingIndex = viewing ? images.indexOf(viewing) : -1;
  if (viewing && viewingIndex < 0) setViewing(null);
  // 关掉查看器后焦点回到点开它的那张缩略图。
  const viewerReturnFocusRef = React.useRef<HTMLElement | null>(null);
  const [imageError, setImageError] = React.useState("");
  const [commandMode, setCommandMode] = React.useState(false);
  const [insertSource, setInsertSource] = React.useState<string | null>(null);
  const [tabNudged, setTabNudged] = React.useState(false);
  const tabNudgeTimerRef = React.useRef<ReturnType<typeof setTimeout> | null>(
    null,
  );
  React.useEffect(() => {
    return () => {
      if (tabNudgeTimerRef.current) clearTimeout(tabNudgeTimerRef.current);
    };
  }, []);
  // 停止只在宿主真的接了 onStop 时出现 —— agentre-server 不接，行为与从前一样。
  const stopAvailable = running && !!onStop && !editing;
  const touch = inputMode === "touch";

  // appendDraft 是命令式调用，读的是此刻的编辑态，不能等下一次渲染闭包更新。
  // 进入编辑在 layout 阶段就算数（下面的被动 effect 会把编辑目标载进来盖掉输入框）；
  // 退出编辑要等那个 effect 清空输入框、补上暂存的追加之后才算——两者之间回来的追加
  // 若直接落进输入框，紧接着就会被清空抹掉。
  const editingRef = React.useRef(editing);
  React.useLayoutEffect(() => {
    if (editing) editingRef.current = true;
  }, [editing]);
  const deferredAppendsRef = React.useRef<
    { text: string; images: ChatImageAttachment[] }[]
  >([]);
  /** 最近一次追加放回的图片；`text` 记它有没有文字（文字那一半由编辑器记着）。 */
  const lastAppendRef = React.useRef<{
    text: boolean;
    images: ChatImageAttachment[];
  } | null>(null);
  const deferredInsertsRef = React.useRef<
    { text: string; options?: ChatComposerInsertOptions }[]
  >([]);

  const reportDraft = React.useCallback(() => {
    const report = onDraftChangeRef.current;
    if (!report || editingRef.current) return;
    const text = draftTextRef.current;
    const current = draftImagesRef.current;
    const prev = reportedDraftRef.current;
    if (
      prev.text === text &&
      prev.images.length === current.length &&
      prev.images.every((image, i) => image === current[i])
    ) {
      return;
    }
    reportedDraftRef.current = { text, images: current };
    report({ text, images: current });
  }, []);
  const handleTextChange = React.useCallback(
    (text: string) => {
      draftTextRef.current = text;
      if (text.length === 0) setInsertSource(null);
      reportDraft();
    },
    [reportDraft],
  );
  React.useEffect(() => {
    draftImagesRef.current = images;
    reportDraft();
  }, [images, reportDraft]);

  // appendNow 是下面编辑态 effect 的依赖：直接依赖 t 的话，编辑到一半切换语言会重跑它，
  // 把原文重新载进来、盖掉用户改到一半的字。
  const tRef = React.useRef(t);
  React.useLayoutEffect(() => {
    tRef.current = t;
  }, [t]);
  const appendNow = React.useCallback(
    (text: string, added: ChatImageAttachment[]) => {
      // 附件先记上，编辑器那次更新报出的草稿才是文字图片齐全的一份。
      const all = [...draftImagesRef.current, ...added];
      draftImagesRef.current = all;
      lastAppendRef.current = { text: text !== "", images: added };
      if (text || added.length === 0) inputRef.current?.appendDraft(text);
      if (added.length === 0) return;
      setImages(all);
      setImageError(
        all.length > MAX_IMAGE_COUNT
          ? tRef.current("chatComposer.images.tooMany", {
              count: MAX_IMAGE_COUNT,
            })
          : overAttachmentBudget(all, 0)
            ? tRef.current("chatComposer.images.tooLargeToSend", TOO_LARGE_ARGS)
            : "",
      );
    },
    [inputRef],
  );

  React.useImperativeHandle(
    ref,
    () => ({
      clearDraft: () => {
        draftTextRef.current = "";
        draftImagesRef.current = [];
        inputRef.current?.clear();
        setImages([]);
        setImageError("");
        setInsertSource(null);
      },
      restoreDraft: (text: string, restoreImages: ChatImageAttachment[]) => {
        draftTextRef.current = text;
        draftImagesRef.current = restoreImages;
        inputRef.current?.loadDraft(text);
        setImages(restoreImages);
        setImageError("");
        if (!text) setInsertSource(null);
      },
      appendDraft: (text: string, added: ChatImageAttachment[] = []) => {
        if (editingRef.current) {
          deferredAppendsRef.current.push({ text, images: added });
          return;
        }
        appendNow(text, added);
      },
      // 文字的记录与比对归编辑器那一层（它握着文档）；编辑期暂存里的追加还没落进
      // 编辑器，这里自然撤不到。
      removeLastAppend: () => {
        const last = lastAppendRef.current;
        if (!last) return false;
        const current = draftImagesRef.current;
        const rest = current.filter((image) => !last.images.includes(image));
        draftImagesRef.current = rest;
        const removed =
          last.text || last.images.length === 0
            ? (inputRef.current?.removeLastAppend() ?? false)
            : rest.length < current.length;
        if (!removed) {
          draftImagesRef.current = current;
          return false;
        }
        lastAppendRef.current = null;
        if (rest.length < current.length) {
          setImages(rest);
          setImageError("");
        }
        return true;
      },
      insertText: (text: string, options?: ChatComposerInsertOptions) => {
        if (!text) return;
        if (editingRef.current) {
          deferredInsertsRef.current.push({ text, options });
          return;
        }
        const current = draftTextRef.current;
        const next = current.length > 0 ? `${current}\n${text}` : text;
        draftTextRef.current = next;
        inputRef.current?.loadDraft(next);
        const src = options?.source?.trim();
        if (src) setInsertSource(src);
      },
    }),
    [appendNow, inputRef],
  );

  // 切进编辑模式（或换了编辑目标）时把目标文本载进编辑器并抓回焦点；退出时清空，
  // 免得上一次的编辑残留干扰下一条新消息。
  const wasEditingRef = React.useRef(false);
  React.useEffect(() => {
    if (editing) {
      if (editDraft !== undefined) inputRef.current?.loadDraft(editDraft);
      inputRef.current?.focus();
      setImages([]);
      setImageError("");
    } else if (wasEditingRef.current) {
      inputRef.current?.clear();
      draftTextRef.current = "";
      const deferred = deferredAppendsRef.current;
      deferredAppendsRef.current = [];
      for (const entry of deferred) appendNow(entry.text, entry.images);
      const deferredInserts = deferredInsertsRef.current;
      deferredInsertsRef.current = [];
      for (const entry of deferredInserts) {
        const current = draftTextRef.current;
        const next =
          current.length > 0 ? `${current}\n${entry.text}` : entry.text;
        draftTextRef.current = next;
        inputRef.current?.loadDraft(next);
        const src = entry.options?.source?.trim();
        if (src) setInsertSource(src);
      }
      editingRef.current = false;
      reportDraft();
    }
    wasEditingRef.current = editing;
  }, [appendNow, editing, editDraft, inputRef, reportDraft]);

  const wasAutoFocusRef = React.useRef(autoFocusOnMount);
  React.useEffect(() => {
    const was = wasAutoFocusRef.current;
    wasAutoFocusRef.current = autoFocusOnMount;
    if (!autoFocusOnMount || was) return;
    inputRef.current?.focus();
  }, [autoFocusOnMount, inputRef]);

  React.useEffect(() => {
    if (supportsImageInput) return;
    setImages([]);
    setImageError("");
    if (fileRef.current) fileRef.current.value = "";
  }, [supportsImageInput]);

  const addFiles = React.useCallback(
    async (files: FileList | readonly File[] | null) => {
      try {
        if (disabled || !files || files.length === 0) return;
        const next = Array.from(files);
        if (images.length + next.length > MAX_IMAGE_COUNT) {
          setImageError(
            t("chatComposer.images.tooMany", { count: MAX_IMAGE_COUNT }),
          );
          return;
        }
        const bad = next.find(
          (file) =>
            !IMAGE_ACCEPT.split(",").includes(file.type) ||
            file.size > MAX_IMAGE_BYTES,
        );
        if (bad) {
          setImageError(t("chatComposer.images.unsupported"));
          return;
        }
        // 总量是**第三件事**,与张数、单张各有各的处置,所以文案也不复用它们的。
        // 量的是原始字节,不是 base64 之后的量 —— 后者是传输形态,用户手里的是前者。
        const adding = next.reduce((sum, file) => sum + file.size, 0);
        if (overAttachmentBudget(images, adding)) {
          setImageError(t("chatComposer.images.tooLarge", TOO_LARGE_ARGS));
          return;
        }
        const attachments = await Promise.all(next.map(readImage));
        setImages((current) => [...current, ...attachments]);
        setImageError("");
      } catch {
        setImageError(t("chatComposer.images.readFailed"));
      } finally {
        if (fileRef.current) fileRef.current.value = "";
      }
    },
    // 依赖是 images 而不是 images.length:总量校验读的是**内容**(每张多少字节),
    // 只跟长度走的话,换掉一张但张数不变时闭包里还是旧的那批,预算就按旧的算。
    [disabled, images, t],
  );

  // 拖入永不死路：所有没能收编成附件的项都降级为路径文本插进编辑器。
  const handleDroppedPaths = React.useCallback(
    (paths: string[]) => {
      if (disabled || !dropZone) return;
      void (async () => {
        const { attachments, text } = await resolveDroppedPaths(paths, {
          allowImages: !editing && supportsImageInput,
          readImages: dropZone.readImages,
          remainingImageSlots: MAX_IMAGE_COUNT - images.length,
        });
        if (attachments.length > 0) {
          // 总量与贴/粘那条路同一道闸、同一句话:`resolveDroppedPaths` 只卡张数,
          // 不在这里卡字节的话超量的那几张照样贴得上,直到按下发送才被宿主整轮拒掉。
          if (overAttachmentBudget(images, totalImageBytes(attachments))) {
            setImageError(t("chatComposer.images.tooLarge", TOO_LARGE_ARGS));
          } else {
            setImages((current) => [...current, ...attachments]);
            setImageError("");
          }
        }
        if (text) inputRef.current?.insertText(text);
      })();
    },
    // 依赖是 images 而不是 images.length:总量校验读的是**内容**(每张多少字节)。
    [disabled, dropZone, editing, images, inputRef, supportsImageInput, t],
  );

  const { isDragOver } = useFileDropZone({
    enabled: !disabled && !!dropZone,
    onPaths: handleDroppedPaths,
    ref: formRef,
    // 没有宿主通道时给一个空注册器：包里不知道任何一端的原生 drop 怎么接。
    registerDropZone: dropZone?.registerDropZone ?? noopRegistrar,
  });

  // 递给 AIChatInput 的回调必须身份稳定：它是 memo 的，一个内联箭头就让外壳每次
  // 重渲染都连带重渲染编辑器。宿主的回调经 ref 读最新值。
  const onCommandModeChangeRef = React.useRef(onCommandModeChange);
  React.useEffect(() => {
    onCommandModeChangeRef.current = onCommandModeChange;
  }, [onCommandModeChange]);
  const handleCommandModeChange = React.useCallback((active: boolean) => {
    setCommandMode(active);
    onCommandModeChangeRef.current?.(active);
  }, []);

  const submit = React.useCallback(
    (text: string) => {
      if (disabled || sendBlocked) return;
      const body = text.trim();
      if (!body && images.length === 0) return;
      onSubmit(images.length ? { images, text: body } : { text: body });
      draftTextRef.current = "";
      draftImagesRef.current = [];
      setImages([]);
      setImageError("");
      setInsertSource(null);
    },
    [disabled, images, onSubmit, sendBlocked],
  );

  function handleFormSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled) return;
    if (empty && images.length > 0) {
      submit("");
      return;
    }
    inputRef.current?.submit();
  }

  function handlePasteCapture(event: React.ClipboardEvent<HTMLFormElement>) {
    onPasteCapture?.(event);
    if (event.defaultPrevented || disabled || editing || !supportsImageInput) {
      return;
    }
    const pasted = imageFilesFromClipboard(event.clipboardData);
    if (pasted.length === 0) return;
    event.preventDefault();
    void addFiles(pasted);
  }

  const normalizedSuggestion = React.useMemo(
    () => (promptSuggestion ?? "").trim(),
    [promptSuggestion],
  );
  const showPromptSuggestion =
    normalizedSuggestion.length > 0 &&
    empty &&
    images.length === 0 &&
    !editing &&
    !commandMode &&
    !disabled &&
    !sending &&
    !running;

  const dismissPromptSuggestionRef = React.useRef(onDismissPromptSuggestion);
  React.useLayoutEffect(() => {
    dismissPromptSuggestionRef.current = onDismissPromptSuggestion;
  });
  const dismissedSuggestionRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (dismissedSuggestionRef.current !== normalizedSuggestion) {
      dismissedSuggestionRef.current = null;
    }
  }, [normalizedSuggestion]);

  const dismissPromptSuggestionOnce = React.useCallback(() => {
    if (!normalizedSuggestion) return;
    if (dismissedSuggestionRef.current === normalizedSuggestion) return;
    dismissedSuggestionRef.current = normalizedSuggestion;
    dismissPromptSuggestionRef.current?.();
  }, [normalizedSuggestion]);

  const acceptPromptSuggestion = React.useCallback(() => {
    if (!normalizedSuggestion) return;
    dismissPromptSuggestionOnce();
    inputRef.current?.loadDraft(normalizedSuggestion);
    inputRef.current?.focus();
  }, [dismissPromptSuggestionOnce, inputRef, normalizedSuggestion]);

  const triggerTabNudge = React.useCallback(() => {
    setTabNudged(true);
    if (tabNudgeTimerRef.current) clearTimeout(tabNudgeTimerRef.current);
    tabNudgeTimerRef.current = setTimeout(() => {
      setTabNudged(false);
      tabNudgeTimerRef.current = null;
    }, 320);
  }, []);

  const handleTextChangeWithSuggestion = React.useCallback(
    (text: string) => {
      if (text.length > 0 && normalizedSuggestion) {
        dismissPromptSuggestionOnce();
      }
      handleTextChange(text);
    },
    [dismissPromptSuggestionOnce, handleTextChange, normalizedSuggestion],
  );

  // 编辑器里的 Esc：编辑态取消编辑；否则若有可见的下一轮提示先收起提示；否则一轮在跑、草稿为空时停止这一轮。
  function editorEscape(): boolean {
    if (editing) {
      onCancelEdit?.();
      return true;
    }
    if (showPromptSuggestion) {
      dismissPromptSuggestionOnce();
      return true;
    }
    if (!stopAvailable || stopping || !empty || images.length > 0) return false;
    onStop?.();
    return true;
  }
  // 传给 AIChatInput 的引用要稳定，否则它的 memo 在每次流式更新时都失效；按 Esc 时
  // 读到的仍是最新一次渲染的判断。
  const editorEscapeRef = React.useRef(editorEscape);
  React.useLayoutEffect(() => {
    editorEscapeRef.current = editorEscape;
  });
  const handleEditorEscape = React.useCallback(
    () => editorEscapeRef.current(),
    [],
  );

  // 编辑态里焦点不在编辑器（例如横幅上的按钮）时的 Esc 也取消编辑；编辑器里来的 Esc
  // 已经在上面处理过（或被弹层吃掉），都带着 defaultPrevented，这里不再重复。
  //
  // Shift+Tab 交给宿主（桌面端拿它循环切换 permission mode）。本地命令历史的清除
  // 控件保留原生反向焦点；编辑模式也不消费。
  function handleFormKeyDown(event: React.KeyboardEvent<HTMLFormElement>) {
    // 只有图片的草稿按回车直接发出去。
    if (
      !editing &&
      empty &&
      images.length > 0 &&
      event.key === "Enter" &&
      !event.shiftKey &&
      !event.metaKey &&
      !event.ctrlKey &&
      !event.altKey &&
      !event.nativeEvent.isComposing
    ) {
      event.preventDefault();
      submit("");
      return;
    }
    if (
      editing &&
      event.key === "Escape" &&
      !event.defaultPrevented &&
      !event.nativeEvent.isComposing
    ) {
      event.preventDefault();
      onCancelEdit?.();
      return;
    }
    if (
      !touch &&
      showPromptSuggestion &&
      !event.defaultPrevented &&
      !event.nativeEvent.isComposing &&
      !event.metaKey &&
      !event.ctrlKey &&
      !event.altKey
    ) {
      if (event.key === "Tab" && !event.shiftKey) {
        event.preventDefault();
        acceptPromptSuggestion();
        return;
      }
      if (event.key === "Enter" && !event.shiftKey) {
        event.preventDefault();
        triggerTabNudge();
        return;
      }
      if (event.key === "Escape") {
        event.preventDefault();
        dismissPromptSuggestionOnce();
        return;
      }
    }
    if (
      !event.defaultPrevented &&
      !editing &&
      onShiftTab &&
      event.key === "Tab" &&
      event.shiftKey &&
      !event.metaKey &&
      !event.ctrlKey &&
      !event.altKey
    ) {
      if (
        event.target instanceof Element &&
        event.target.closest(LOCAL_COMMAND_HISTORY_CLEAR_SELECTOR)
      ) {
        return;
      }
      event.preventDefault();
      onShiftTab();
    }
  }

  const hasDraft = !empty || images.length > 0;
  // 触屏档的外壳：草稿为空是一行胶囊（＋ · 输入框 · 提交位），有内容长成卡片。两种
  // 形态只换类名、不换树 —— 编辑器挂在同一个位置上，切换时不重挂载、焦点不丢。
  // 附件报错或来源提示要占一行，摆不进胶囊，按卡片画。
  const pill = touch && !hasDraft && !editing && !imageError && !insertSource;
  const showImageEntry = supportsImageInput && !editing;
  const showHostControls = !editing && !commandMode && !pill;
  // 发送 / 换行人人都会，平时不摆常驻教学文案；编辑态的保存 / 取消不显然，留着。
  // 触屏档没有键盘可教，内置那句整条不摆。
  const hint =
    shortcutsHint !== undefined ? (
      shortcutsHint
    ) : editing && !touch ? (
      <span
        data-slot="composer-shortcuts"
        className="shrink-0 font-mono text-meta leading-none whitespace-nowrap text-muted-foreground @max-[1000px]/composer:hidden"
      >
        {t("chatComposer.shortcuts.edit")}
      </span>
    ) : null;

  const input = (
    <AIChatInput
      {...inputProps}
      // 触屏占位是短句：一行宽度有限，长的能力提示（@ / ! 教学）会被截断。宿主显式传的照旧。
      placeholder={
        inputProps.placeholder ??
        (touch ? t("chatComposer.touch.placeholder") : undefined)
      }
      ref={inputRef}
      // 上限走 CSS 变量（Tailwind 看不到运行时拼出来的数值类）；类名放在编辑器本体上，
      // 与它默认的 max-h-[25vh] 冲突时后者让位。
      className={
        maxHeight !== undefined
          ? "max-h-[var(--chat-composer-max-h)]"
          : undefined
      }
      // 挂载即聚焦走 TipTap 自己的 autofocus:它会等 view 附加到 DOM 之后再
      // focus,绕开 mount 时 view 还没挂上的时序问题。下面那个 effect 只管
      // 「挂载之后才被打开」这一档(宿主从 false 翻成 true),两条路都要有。
      autoFocus={inputProps.autoFocus || autoFocusOnMount}
      disabled={disabled}
      submitBlocked={sendBlocked}
      enterKeyHint={inputProps.enterKeyHint ?? (touch ? "send" : undefined)}
      keepFocusOnSubmit={!touch}
      onEmptyChange={setEmpty}
      onTextChange={handleTextChangeWithSuggestion}
      onEscape={handleEditorEscape}
      onCommandModeChange={handleCommandModeChange}
      onSubmit={submit}
    />
  );

  return (
    <div className="flex w-full flex-col gap-1.5">
      {showPromptSuggestion ? (
        <PromptSuggestionChip
          suggestion={normalizedSuggestion}
          touch={touch}
          nudged={tabNudged}
          onAccept={acceptPromptSuggestion}
          onDismiss={dismissPromptSuggestionOnce}
        />
      ) : null}
      <form
        ref={formRef}
        className={cn(
          // @container/composer：底栏按 composer 自身宽度分档降级 —— 面板实际宽度
          // 取决于宿主的侧栏 / 右侧面板开合，视口宽度读不到它。
          // 无边填充字段：静止态相对前景色填充、圆角比普通字段大一档；聚焦时底色回到
          // 内容页色、只出焦点环（与字段一族同一写法）。编辑态靠顶部的横幅说明。
          // 悬停加深只在未聚焦时生效：打字时鼠标常停在输入框上，hover 的变体排在
          // focus-within 之后，不加 not-focus-within 会把内容页色盖回填充色。
          "@container/composer relative flex w-full flex-col overflow-hidden rounded-xl bg-field-fill transition-colors not-focus-within:hover:bg-field-fill-hover",
          "focus-within:bg-sheet focus-within:focus-outline",
          touch && (pill ? "rounded-[25px]" : "rounded-[22px]"),
          className,
        )}
        data-shape={touch ? (pill ? "pill" : "card") : undefined}
        style={
          maxHeight !== undefined
            ? ({
                "--chat-composer-max-h": `${maxHeight}px`,
              } as React.CSSProperties)
            : undefined
        }
        onSubmit={handleFormSubmit}
        onKeyDown={handleFormKeyDown}
        onPasteCapture={handlePasteCapture}
      >
        {isDragOver ? (
          <div
            className="pointer-events-none absolute inset-2 z-10 flex items-center justify-center rounded-md border-2 border-dashed border-ring bg-background/85 text-sm font-medium text-foreground"
            aria-hidden="true"
          >
            {t("chatComposer.dropHint")}
          </div>
        ) : null}
        {topSlot}
        {editing ? (
          <div
            role="status"
            aria-label={t("chatComposer.editing.aria")}
            className="flex items-center gap-2 bg-primary-soft px-3 py-1.5 text-meta"
          >
            <Pencil
              className="size-3 shrink-0 text-primary-text"
              aria-hidden="true"
            />
            <span className="font-semibold text-primary-text">
              {t("chatComposer.editing.title")}
            </span>
            <span className="text-muted-foreground">·</span>
            <span className="min-w-0 flex-1 truncate text-muted-foreground">
              {t("chatComposer.editing.description")}
            </span>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="size-5 shrink-0"
              aria-label={t("chatComposer.editing.cancel")}
              title={
                touch
                  ? t("chatComposer.editing.cancel")
                  : t("chatComposer.editing.cancelTitle")
              }
              onClick={() => onCancelEdit?.()}
            >
              <X className="size-3" aria-hidden="true" />
            </Button>
          </div>
        ) : null}
        {!editing && commandMode ? (
          <div
            role="status"
            className="flex items-center gap-2 bg-primary-soft px-3 py-1.5 text-meta"
          >
            <SquareTerminal
              className="size-3 shrink-0 text-primary-text"
              aria-hidden="true"
            />
            <span className="min-w-0 flex-1 truncate font-medium text-primary-text">
              {touch
                ? t("chatComposer.touch.commandBanner")
                : t("chatComposer.command.banner")}
            </span>
            <span className="inline-flex items-center gap-1 text-muted-foreground">
              <EyeOff className="size-3" aria-hidden="true" />
              {t("localCommand.notSharedWithAI")}
            </span>
          </div>
        ) : null}
        {!editing && !commandMode && insertSource ? (
          <div
            role="status"
            data-testid="composer-insert-source"
            className="flex items-center gap-1.5 px-3.5 pt-2 text-2xs text-muted-foreground"
          >
            <span className="min-w-0 flex-1 truncate">
              {t("chatComposer.insertedFrom", { source: insertSource })}
            </span>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="size-4 shrink-0"
              aria-label={t("chatComposer.dismissInsertedFrom")}
              onClick={() => setInsertSource(null)}
            >
              <X className="size-3" aria-hidden="true" />
            </Button>
          </div>
        ) : null}
        {showHostControls && contextControls ? (
          <div
            data-slot="composer-context"
            className="flex min-w-0 items-center px-1.5 pt-1.5"
          >
            {contextControls}
          </div>
        ) : null}
        <div
          className={
            pill
              ? "flex flex-row items-center gap-1 py-0.5 pr-3.5 pl-0.5"
              : touch
                ? "flex flex-col gap-1 px-3.5 pt-2.5 pb-0"
                : "flex flex-col gap-1 px-3.5 pt-2.5 pb-1"
          }
        >
          {!editing && images.length ? (
            <div className="flex flex-wrap gap-2 pb-1">
              {images.map((image, index) => (
                <div
                  key={`${image.name}-${index}`}
                  className="group relative h-16 w-20 overflow-hidden rounded-md bg-muted"
                >
                  <button
                    type="button"
                    aria-label={
                      image.name
                        ? t("imageViewer.openWithName", { name: image.name })
                        : t("imageViewer.open")
                    }
                    onClick={(event) => {
                      viewerReturnFocusRef.current = event.currentTarget;
                      setViewing(image);
                    }}
                    className="block h-full w-full cursor-zoom-in focus-visible:focus-outline-inset"
                  >
                    <img
                      src={image.dataUrl}
                      alt={image.name || t("chatComposer.images.attachmentAlt")}
                      className="h-full w-full object-cover"
                    />
                  </button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    className={cn(
                      "absolute top-1 right-1 bg-background/90",
                      // 触屏没有悬停：移除键常驻，热区用伪元素撑到 44px（缩略图只有
                      // 64px 高，键本身放大会盖住半张图）。
                      touch
                        ? "size-6 after:absolute after:-inset-2.5 after:content-['']"
                        : "size-5 opacity-0 group-hover:opacity-100 focus-visible:opacity-100",
                    )}
                    aria-label={t("chatComposer.images.remove", {
                      name: image.name || index + 1,
                    })}
                    onClick={() =>
                      setImages((current) =>
                        current.filter((_, i) => i !== index),
                      )
                    }
                  >
                    <X aria-hidden="true" className="size-3" />
                  </Button>
                </div>
              ))}
            </div>
          ) : null}
          {!editing && images.length > 0 && textOnlyModelName ? (
            <p
              role="status"
              className="flex items-center gap-1.5 pb-1 text-xs text-status-waiting-text"
            >
              <ImageOff aria-hidden="true" className="size-3.5 shrink-0" />
              <span className="min-w-0">
                {t("chatComposer.images.modelUnsupported", {
                  model: textOnlyModelName,
                })}
              </span>
            </p>
          ) : null}
          <ImageViewer
            images={images}
            startIndex={Math.max(viewingIndex, 0)}
            open={viewingIndex >= 0}
            onOpenChange={(open) => {
              if (!open) setViewing(null);
            }}
            returnFocusTo={viewerReturnFocusRef}
          />
          {touch ? (
            <div
              data-slot="composer-editor"
              className={pill ? "min-w-0 flex-1" : undefined}
            >
              {input}
            </div>
          ) : (
            input
          )}
          {/* 底栏恒为单行（Hard invariant 1），且不得横向溢出（Hard invariant 2）。 */}
          {/* 胶囊里底栏拆进同一行（contents）：＋ 排到输入框前，提交位留在最右。 */}
          <div
            data-slot="composer-bar"
            // 宿主控件按这个祖先标记退成图标：触屏卡片恒为图标，桌面随输入框宽度
            // （见 lib/composer-icon-controls.ts）。
            data-controls={
              pill
                ? undefined
                : touch
                  ? COMPOSER_ICON_CONTROLS
                  : COMPOSER_FIT_CONTROLS
            }
            className={
              pill
                ? "contents"
                : touch
                  ? // 底距 2px，与胶囊里 44px 键在 48px 里居中的底距一致，翻形态时 ■/↑ 纵向不动。
                    "flex flex-nowrap items-center gap-2 pt-1 pb-0.5"
                  : "flex flex-nowrap items-center gap-2 py-1 @max-[420px]/composer:gap-1"
            }
          >
            {showImageEntry ? (
              <>
                <input
                  ref={fileRef}
                  type="file"
                  accept={IMAGE_ACCEPT}
                  multiple
                  className="hidden"
                  aria-label={t("chatComposer.images.add")}
                  onChange={(event) => void addFiles(event.target.files)}
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  className={cn(
                    "shrink-0",
                    touch && "size-11",
                    pill && "-order-1",
                  )}
                  aria-label={t("chatComposer.images.add")}
                  disabled={disabled || images.length >= MAX_IMAGE_COUNT}
                  onClick={() => fileRef.current?.click()}
                >
                  <ImagePlus aria-hidden="true" className="size-4" />
                </Button>
              </>
            ) : null}
            {hint}
            {showHostControls ? leadingControls : null}
            <div
              data-slot="composer-gap"
              className={pill ? "hidden" : "min-w-0 flex-1"}
            />
            {showHostControls ? trailingControls : null}
            {touch && !pill && !commandMode ? (
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                className="size-11 shrink-0 text-muted-foreground"
                aria-label={t("chatComposer.touch.newline")}
                disabled={disabled}
                // 按下的默认动作会把焦点从编辑器挪走，软键盘跟着收起。
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => inputRef.current?.insertNewline()}
              >
                <CornerDownLeft aria-hidden="true" className="size-5" />
              </Button>
            ) : null}
            <SubmitControl
              commandMode={commandMode}
              disabled={disabled || sendBlocked}
              editing={editing}
              empty={empty}
              hasImages={images.length > 0}
              sending={sending}
              onStop={stopAvailable ? onStop : undefined}
              runningDelivery={runningDelivery}
              stopping={stopping}
              testId={sendButtonTestId}
              touch={touch}
            />
          </div>
          {imageError ? (
            // 触屏卡片的外层底内边距是 0（让给提交位对齐），报错是最后一行时自己补回 4px，
            // 不贴着 22px 圆角的底边。
            <p
              role="alert"
              className={cn("text-xs text-destructive-text", touch && "pb-1")}
            >
              {imageError}
            </p>
          ) : null}
        </div>
      </form>
    </div>
  );
});

/**
 * 提交位。命令模式与编辑模式各换一副样子 —— 同一个按钮在这三种情形下做的
 * 是三件不同的事，长得一样会让人按错。
 *
 * 一轮在跑（`onStop` 给出）时提交位让出停止键：草稿为空只有停止键；有草稿时停止键
 * 与发送键并排，发送键的提示说明这条会怎么送达；已点停止则停止键转 spinner 并禁用。
 *
 * 触屏档：两格收进一组（间距 8px、各 44px 命中区），运行中发送键常驻、无字时置灰 ——
 * 插话发出、草稿清空的那一刻两格都不挪，手指不会落到挪过来的停止键上。
 */
function SubmitControl({
  commandMode,
  disabled,
  editing,
  empty,
  hasImages,
  sending,
  onStop,
  runningDelivery,
  stopping,
  testId,
  touch,
}: {
  commandMode: boolean;
  disabled: boolean;
  editing: boolean;
  empty: boolean;
  hasImages: boolean;
  sending: boolean;
  onStop?: () => void;
  runningDelivery: "insert" | "after_turn";
  stopping: boolean;
  testId?: string;
  touch: boolean;
}) {
  const { t } = useUiTranslation();
  const cell = touch ? "size-11 shrink-0 rounded-full" : "shrink-0";

  if (editing) {
    return (
      <Button
        type="submit"
        data-testid={testId}
        size="xs"
        className="shrink-0"
        disabled={empty}
        aria-label={t("common.save")}
      >
        <Check className="size-3.5" aria-hidden="true" />
        {t("common.save")}
      </Button>
    );
  }

  const stop = onStop ? (
    <StopButton onStop={onStop} stopping={stopping} touch={touch} />
  ) : null;

  let send: React.ReactNode;
  if (commandMode) {
    send = (
      <Button
        type="submit"
        data-testid={testId}
        size="icon-sm"
        className={cell}
        disabled={disabled}
        aria-label={t("chatComposer.command.run")}
      >
        <SquareTerminal className="size-4" aria-hidden="true" />
      </Button>
    );
  } else {
    const hasDraft = !empty || hasImages;
    if (onStop && !hasDraft && !touch) return stop;
    let title = touch ? t("chatComposer.send") : t("chatComposer.sendTitle");
    if (onStop && runningDelivery === "insert") {
      title = touch
        ? t("chatComposer.touch.sendInsertTitle")
        : t("chatComposer.sendInsertTitle");
    } else if (onStop) {
      title = touch
        ? t("chatComposer.touch.sendAfterTurnTitle")
        : t("chatComposer.sendAfterTurnTitle");
    }
    send = (
      <Button
        type="submit"
        data-testid={testId}
        size="icon-sm"
        className={cell}
        disabled={disabled || sending || !hasDraft}
        aria-label={
          sending ? t("chatComposer.sending") : t("chatComposer.send")
        }
        title={title}
      >
        {sending ? (
          <LoaderCircle className="size-4 animate-spin" aria-hidden="true" />
        ) : touch ? (
          <ArrowUp aria-hidden="true" className="size-5" />
        ) : (
          <SendHorizontal aria-hidden="true" className="size-4" />
        )}
      </Button>
    );
  }

  if (touch) {
    return (
      <div
        data-slot="composer-submit"
        className="flex shrink-0 items-center gap-2"
      >
        {stop}
        {send}
      </div>
    );
  }
  return (
    <>
      {stop}
      {send}
    </>
  );
}

/**
 * 提交位上的停止键。前景色实底，与 primary 的发送键一眼区分；点下后转 spinner 并
 * 禁用到这一轮结束 —— 用按钮状态说「已经在停了」，不另挂横幅。
 */
function StopButton({
  onStop,
  stopping,
  touch,
}: {
  onStop: () => void;
  stopping: boolean;
  touch: boolean;
}) {
  const { t } = useUiTranslation();
  return (
    <Button
      type="button"
      size="icon-sm"
      className={cn(
        "shrink-0 bg-foreground text-background hover:bg-foreground/85",
        touch && "size-11 rounded-full",
      )}
      disabled={stopping}
      aria-label={
        stopping ? t("chatComposer.stopping") : t("chatComposer.stop")
      }
      title={
        touch ? t("chatComposer.touch.stopTitle") : t("chatComposer.stopTitle")
      }
      onClick={onStop}
    >
      {stopping ? (
        <LoaderCircle className="size-4 animate-spin" aria-hidden="true" />
      ) : (
        <Square className="size-3 fill-current" aria-hidden="true" />
      )}
    </Button>
  );
}

const noopRegistrar: DropZoneRegistrar = () => () => {};
