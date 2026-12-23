import * as React from "react";

import type { SurfaceReply } from "./history";
import type { SurfaceIdentity } from "./identity";
import type { SurfacePlugin } from "./port";
import { MAX_SURFACE_TEXT_BYTES, type SurfaceValues } from "./protocol";
import type { SurfacePluginEntry, SurfaceRegistry } from "./registry";

type Entry = SurfacePluginEntry<SurfacePlugin>;

export interface SurfaceTextEntry {
  digest: string;
  pluginKey: string;
  version: string;
  entryHash: string;
  text: string;
}

interface SlotMemory {
  /** `登记位置:名称`，与 `SurfaceIdentity.surface` 相同。 */
  surface: string;
  height?: number;
  opened?: Entry;
  unrecognized?: string;
  replied?: { reply: SurfaceReply; queued: boolean };
  draft?: { digest: string; values: SurfaceValues };
  text?: SurfaceTextEntry;
}

function fitsTextLimit(text: string): boolean {
  if (text.length > MAX_SURFACE_TEXT_BYTES) return false;
  return new TextEncoder().encode(text).length <= MAX_SURFACE_TEXT_BYTES;
}

/**
 * 一个打开着的对话对每段内容记住的东西。行会被虚拟列表卸下再挂回，这些要比行活得久；
 * 对话关掉即丢弃，所以下次打开用的是插件的新版本。
 */
export class SurfaceConversation {
  private readonly slots = new Map<string, SlotMemory>();
  private registry: SurfaceRegistry<SurfacePlugin> | null = null;

  private slot(key: string, surface: string): SlotMemory {
    let memory = this.slots.get(key);
    if (!memory) {
      memory = { surface };
      this.slots.set(key, memory);
    }
    return memory;
  }

  heightOf(key: string): number | undefined {
    return this.slots.get(key)?.height;
  }

  rememberHeight(key: string, surface: string, height: number) {
    this.slot(key, surface).height = height;
  }

  /** 这段内容用哪一版插件：第一次显示时的那一版，之后插件更新也不换。 */
  open(key: string, surface: string, current: Entry): Entry {
    const memory = this.slot(key, surface);
    if (memory.opened?.pluginKey !== current.pluginKey) {
      memory.opened = current;
    }
    return memory.opened!;
  }

  isUnrecognized(key: string, attempt: string): boolean {
    return this.slots.get(key)?.unrecognized === attempt;
  }

  markUnrecognized(key: string, surface: string, attempt: string) {
    const memory = this.slot(key, surface);
    memory.unrecognized = attempt;
    memory.text = undefined;
  }

  /** 这里发出去、还没在对话里看到的回话；`queued` 是它曾经排着队。 */
  repliedOf(
    key: string,
    digest: string,
  ): { reply: SurfaceReply; queued: boolean } | undefined {
    const replied = this.slots.get(key)?.replied;
    return replied?.reply.digest === digest ? replied : undefined;
  }

  rememberReplied(
    key: string,
    surface: string,
    reply: SurfaceReply,
    queued: boolean,
  ) {
    this.slot(key, surface).replied = { reply, queued };
  }

  forgetReplied(key: string) {
    const memory = this.slots.get(key);
    if (memory) memory.replied = undefined;
  }

  /** 对话内的内存草稿兜底：存储不可用或宿主未接持久化端口时，滚动回收仍可恢复。 */
  draftOf(key: string, digest: string): SurfaceValues | undefined {
    const draft = this.slots.get(key)?.draft;
    return draft?.digest === digest ? { ...draft.values } : undefined;
  }

  rememberDraft(
    key: string,
    surface: string,
    digest: string,
    values: SurfaceValues,
  ) {
    this.slot(key, surface).draft = { digest, values: { ...values } };
  }

  forgetDraft(key: string) {
    const memory = this.slots.get(key);
    if (memory) memory.draft = undefined;
  }

  /** 记住插件为这段内容提供的纯文本版本（隔离框回收后仍保留在内存）。 */
  rememberText(key: string, surface: string, entry: SurfaceTextEntry) {
    if (!fitsTextLimit(entry.text)) return;
    this.slot(key, surface).text = entry;
  }

  /**
   * 取这段内容对应的纯文本版本；仅当内容摘要与插件入口版本完全匹配、且未被标为无法识别时
   * 才返回，否则返回 undefined 让调用方退回原文。
   */
  textOf(
    key: string,
    identity: Pick<SurfaceIdentity, "digest">,
    plugin: Pick<Entry, "pluginKey" | "version" | "entryHash">,
  ): string | undefined {
    const memory = this.slots.get(key);
    if (!memory?.text) return undefined;
    if (memory.unrecognized === identity.digest) return undefined;
    const entry = memory.text;
    if (
      entry.digest !== identity.digest ||
      entry.pluginKey !== plugin.pluginKey ||
      entry.version !== plugin.version ||
      entry.entryHash !== plugin.entryHash
    ) {
      return undefined;
    }
    return entry.text;
  }

  /** 接管它的插件被停用、卸载或替换过的内容不再沿用旧记录，重新启用时按当时的版本显示。 */
  forgetReleased(registry: SurfaceRegistry<SurfacePlugin>) {
    if (registry === this.registry) return;
    this.registry = registry;
    const owners = new Map(
      registry.entries().map((r) => [`${r.placement}:${r.name}`, r.plugin]),
    );
    for (const memory of this.slots.values()) {
      const current = owners.get(memory.surface);
      if (memory.opened && memory.opened.pluginKey !== current?.pluginKey) {
        memory.opened = undefined;
        memory.unrecognized = undefined;
      }
      if (
        memory.text &&
        (!current ||
          memory.text.pluginKey !== current.pluginKey ||
          memory.text.version !== current.version ||
          memory.text.entryHash !== current.entryHash)
      ) {
        memory.text = undefined;
      }
    }
  }
}

const SurfaceConversationContext =
  React.createContext<SurfaceConversation | null>(null);

export function SurfaceConversationProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  const [conversation] = React.useState(() => new SurfaceConversation());
  return (
    <SurfaceConversationContext.Provider value={conversation}>
      {children}
    </SurfaceConversationContext.Provider>
  );
}

/** 转录之外单独渲染一行时没有对话可依附，记录就跟着这一行。 */
export function useSurfaceConversation(): SurfaceConversation {
  const shared = React.useContext(SurfaceConversationContext);
  const [own] = React.useState(() => new SurfaceConversation());
  return shared ?? own;
}
