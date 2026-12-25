import { act } from "@testing-library/react";
import { vi } from "vitest";

import type { SurfacePlugin, SurfacesPort } from "../../surfaces/port";
import { SURFACE_PROTOCOL_VERSION } from "../../surfaces/protocol";
import {
  SurfaceRegistry,
  type SurfaceClaim,
  type SurfacePluginInput,
} from "../../surfaces/registry";

type Json = Record<string, unknown>;

export function surfacePlugin(
  key: string,
  claims: SurfaceClaim[],
  options: {
    version?: string;
    entryHash?: string;
    enabled?: boolean;
    ref?: Partial<SurfacePlugin>;
  } = {},
): SurfacePluginInput<SurfacePlugin> {
  const { version = "1.0.0", enabled, ref } = options;
  return {
    pluginKey: key,
    version,
    entryHash: options.entryHash ?? `${key}@${version}`,
    enabled,
    claims,
    ref: { actions: [], domains: [], assets: {}, config: {}, ...ref },
  };
}

/** 宿主那一侧的替身：登记表可以中途换，文件内容默认就是它的哈希。 */
export function fakeSurfaces(
  plugins: SurfacePluginInput<SurfacePlugin>[],
  overrides: Partial<SurfacesPort> = {},
) {
  let registry = new SurfaceRegistry(plugins);
  const listeners = new Set<() => void>();
  const loadFile = vi.fn(
    async (_plugin: unknown, hash: string): Promise<ArrayBuffer> =>
      new TextEncoder().encode(`<p>${hash}</p>`).buffer as ArrayBuffer,
  );
  const port: SurfacesPort = {
    registry: {
      getSnapshot: () => registry,
      subscribe: (listener) => {
        listeners.add(listener);
        return () => listeners.delete(listener);
      },
    },
    loadFile,
    ...overrides,
  };
  return {
    port,
    loadFile,
    get registry() {
      return registry;
    },
    setPlugins(next: SurfacePluginInput<SurfacePlugin>[]) {
      act(() => {
        registry = new SurfaceRegistry(next);
        listeners.forEach((listener) => listener());
      });
    },
  };
}

/** 由测试决定元素是否靠近可视区；默认一出现就算靠近。 */
export class FakeIntersectionObserver {
  static nearByDefault = true;
  private static live = new Set<FakeIntersectionObserver>();
  private targets = new Set<Element>();

  constructor(private callback: IntersectionObserverCallback) {
    FakeIntersectionObserver.live.add(this);
  }

  static install(nearByDefault = true) {
    this.nearByDefault = nearByDefault;
    this.live.clear();
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
  }

  static move(element: Element, near: boolean) {
    act(() => {
      for (const observer of this.live) {
        for (const target of observer.targets) {
          if (target.contains(element)) observer.report(target, near);
        }
      }
    });
  }

  private report(target: Element, isIntersecting: boolean) {
    this.callback(
      [{ target, isIntersecting } as IntersectionObserverEntry],
      this as unknown as IntersectionObserver,
    );
  }

  observe(target: Element) {
    this.targets.add(target);
    if (FakeIntersectionObserver.nearByDefault) this.report(target, true);
  }

  unobserve(target: Element) {
    this.targets.delete(target);
  }

  disconnect() {
    this.targets.clear();
    FakeIntersectionObserver.live.delete(this);
  }

  takeRecords() {
    return [];
  }
}

/** 扮演 iframe 里的插件页面。 */
export function connectPage(iframe: HTMLIFrameElement) {
  const received: Json[] = [];
  const page = { postMessage: (message: Json) => received.push(message) };
  Object.defineProperty(iframe, "contentWindow", {
    configurable: true,
    value: page,
  });
  let nextId = 0;
  const post = (method: string, params: Json = {}) =>
    act(async () => {
      nextId += 1;
      window.dispatchEvent(
        new MessageEvent("message", {
          data: {
            jsonrpc: "2.0",
            id: `p${nextId}`,
            method,
            params,
            userActivated: true,
          },
          source: page as unknown as MessageEventSource,
        }),
      );
    });
  /** 页面此刻知道的一项状态：初始状态叠加之后的增量。 */
  const known = (key: string) => {
    let value: unknown;
    for (const message of received) {
      const state = (message.result as Json | undefined)?.state as
        | Json
        | undefined;
      const patch =
        message.method === "surface/state"
          ? (message.params as Json)
          : undefined;
      if (state) value = state[key];
      if (patch && key in patch) value = patch[key];
    }
    return value;
  };

  return {
    post,
    lastMessage: () => received.at(-1),
    /** 就绪，并交回宿主给的初始状态。 */
    async ready() {
      await post("surface/ready", {
        protocolVersion: SURFACE_PROTOCOL_VERSION,
      });
      return (received.at(-1)?.result as Json).state as Json;
    },
    content: () => known("content"),
    reply: () => known("reply"),
    interaction: () => known("interaction"),
    /** 模拟一次点击发出消息；交回宿主的答复：`"ok"`、拒绝原因，还没答复是 undefined。 */
    async send(text: string, values: Json = {}) {
      await post("surface/send", { text, values });
      const id = `p${nextId}`;
      return () => {
        const answer = received.find((message) => message.id === id);
        if (!answer) return undefined;
        const error = answer.error as
          | { data?: { reason?: string } }
          | undefined;
        return error ? error.data?.reason : "ok";
      };
    },
    resultOf: (index: number) => received.at(index)?.result as Json | undefined,
  };
}
