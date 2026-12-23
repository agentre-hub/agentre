import { beforeEach, describe, expect, it, vi } from "vitest";

const eventHandlers = vi.hoisted(
  () => new Map<string, Set<(...args: unknown[]) => void>>(),
);

const appMocks = vi.hoisted(() => ({
  ListPluginSurfaces: vi.fn(),
  ReadPluginUIFile: vi.fn(),
}));

const runtimeMocks = vi.hoisted(() => ({
  EventsOn: vi.fn((event: string, cb: (...args: unknown[]) => void) => {
    let set = eventHandlers.get(event);
    if (!set) {
      set = new Set();
      eventHandlers.set(event, set);
    }
    set.add(cb);
    return () => {
      set?.delete(cb);
    };
  }),
}));

vi.mock("../../wailsjs/go/app/App", () => appMocks);
vi.mock("../../wailsjs/runtime/runtime", () => runtimeMocks);

import { createDesktopSurfacesPort, desktopSurfaces } from "./desktop-surfaces";

function emitEvent(event: string) {
  for (const cb of eventHandlers.get(event) ?? []) {
    cb();
  }
}

async function flushMicrotasks() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

beforeEach(() => {
  eventHandlers.clear();
  appMocks.ListPluginSurfaces.mockReset();
  appMocks.ReadPluginUIFile.mockReset();
  runtimeMocks.EventsOn.mockClear();
});

describe("desktopSurfaces", () => {
  it("exports a stable singleton SurfacesPort object", () => {
    expect(desktopSurfaces).toBeDefined();
    expect(typeof desktopSurfaces.registry.getSnapshot).toBe("function");
    expect(typeof desktopSurfaces.registry.subscribe).toBe("function");
    expect(typeof desktopSurfaces.loadFile).toBe("function");
  });

  it("Given enabled UI plugins, When subscribed and plugins:changed fires on install/config/update/disable, Then snapshot updates only on real changes and preserves identity otherwise", async () => {
    const hashV1 = "a".repeat(64);
    const assetHash = "b".repeat(64);
    const hashV2 = "c".repeat(64);

    const v1 = [
      {
        syncId: "plg-quill",
        key: "quill-ui",
        version: "1.0.0",
        entryHash: hashV1,
        claims: [
          { placement: "tag", name: "quill" },
          { placement: "fence", name: "spark" },
        ],
        actions: ["message", "expand", "unknown-future-action"],
        domains: ["https://api.quill.example"],
        assets: { "assets/lib.js": assetHash },
        config: { density: "compact" },
      },
    ];

    appMocks.ListPluginSurfaces.mockResolvedValueOnce(v1)
      // 无关的 plugins:changed（返回内容逐项一致的新对象）：不得换快照、不得通知。
      .mockResolvedValueOnce(structuredClone(v1))
      // 配置更新：快照换新并通知。
      .mockResolvedValueOnce([
        { ...structuredClone(v1[0]), config: { density: "comfortable" } },
      ])
      // 版本升级：快照换新并通知。
      .mockResolvedValueOnce([
        {
          ...structuredClone(v1[0]),
          version: "2.0.0",
          entryHash: hashV2,
          config: { density: "comfortable" },
        },
      ])
      // 停用插件：登记表变空并通知。
      .mockResolvedValueOnce([]);

    const port = createDesktopSurfacesPort();
    const initialSnap = port.registry.getSnapshot();
    expect(initialSnap.isEmpty).toBe(true);
    expect(port.registry.getSnapshot()).toBe(initialSnap);

    const listener = vi.fn();
    const unsubscribe = port.registry.subscribe(listener);
    await flushMicrotasks();

    expect(runtimeMocks.EventsOn).toHaveBeenCalledWith(
      "plugins:changed",
      expect.any(Function),
    );
    expect(listener).toHaveBeenCalledTimes(1);

    const snap1 = port.registry.getSnapshot();
    expect(snap1).not.toBe(initialSnap);
    const tagEntry = snap1.get("tag", "quill");
    expect(tagEntry).toEqual({
      pluginKey: "quill-ui",
      version: "1.0.0",
      entryHash: hashV1,
      ref: {
        actions: ["message", "expand"],
        domains: ["https://api.quill.example"],
        assets: { "assets/lib.js": assetHash },
        config: { density: "compact" },
      },
    });
    expect(snap1.get("fence", "SPARK")?.pluginKey).toBe("quill-ui");

    // 触发无变化的 plugins:changed：快照引用必须保持不变且不重复通知。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    expect(port.registry.getSnapshot()).toBe(snap1);
    expect(listener).toHaveBeenCalledTimes(1);

    // 触发配置变化：通知并更新 config。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    const snap2 = port.registry.getSnapshot();
    expect(snap2).not.toBe(snap1);
    expect(snap2.get("tag", "quill")?.ref.config).toEqual({
      density: "comfortable",
    });
    expect(listener).toHaveBeenCalledTimes(2);

    // 触发版本更新：通知并更新 version 与 entryHash。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    const snap3 = port.registry.getSnapshot();
    expect(snap3).not.toBe(snap2);
    expect(snap3.get("tag", "quill")?.version).toBe("2.0.0");
    expect(snap3.get("tag", "quill")?.entryHash).toBe(hashV2);
    expect(listener).toHaveBeenCalledTimes(3);

    // 触发停用：登记表清空并通知。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    const snap4 = port.registry.getSnapshot();
    expect(snap4.isEmpty).toBe(true);
    expect(listener).toHaveBeenCalledTimes(4);

    // 取消最后一个订阅后，事件监听被注销。
    unsubscribe();
    expect(eventHandlers.get("plugins:changed")?.size ?? 0).toBe(0);
  });

  it("Given loadFile is called with plugin and hash, Then it calls ReadPluginUIFile without any path, decodes base64 into ArrayBuffer, and rejects non-string payloads", async () => {
    const port = createDesktopSurfacesPort();
    const entryHash = "a".repeat(64);
    const plugin = {
      pluginKey: "quill-ui",
      version: "1.0.0",
      entryHash,
      ref: { actions: [], domains: [], assets: {}, config: {} },
    };

    // Wails 运行时把 Go []byte 序列化成 base64 字符串。
    appMocks.ReadPluginUIFile.mockResolvedValueOnce(btoa("<html>hi</html>"));
    const buf1 = await port.loadFile(plugin, entryHash);
    expect(appMocks.ReadPluginUIFile).toHaveBeenCalledWith(
      "quill-ui",
      entryHash,
    );
    expect(new TextDecoder().decode(buf1)).toBe("<html>hi</html>");

    // 非字符串载荷直接报错，不做兼容猜测。
    appMocks.ReadPluginUIFile.mockResolvedValueOnce([111, 107]);
    await expect(port.loadFile(plugin, "b".repeat(64))).rejects.toThrow(
      "unexpected UI file payload",
    );

    // 后端报错时照实 reject。
    appMocks.ReadPluginUIFile.mockRejectedValueOnce(new Error("hash mismatch"));
    await expect(port.loadFile(plugin, "c".repeat(64))).rejects.toThrow(
      "hash mismatch",
    );
  });
});
