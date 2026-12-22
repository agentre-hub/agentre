import { renderHook, act } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  installClipboard,
  installCopyCommandModel,
  removeClipboard,
  restoreClipboardEnv,
} from "../../lib/__testing__/clipboard";
import type { FlashState } from "../engine-profiles-shared";
import type { Provider } from ".";
import { useProviderActions } from "./use-provider-actions";

/**
 * 「复制 providerKey」这一手。
 *
 * 面板自己有就地反馈（flash 那一行），所以复制走的是不带 toast 的那一层；
 * 但**能不能复制成**不该由这里各判一遍——非安全上下文（宿主部署在
 * `http://<局域网 IP>:port` 上）没有 Clipboard API，共享的复制层有 execCommand
 * 兜底，直接摸 `navigator.clipboard` 会既复制不成、又把「复制失败」说成定局。
 */
describe("useProviderActions · handleCopyProviderKey", () => {
  afterEach(() => {
    restoreClipboardEnv();
  });

  function mountActions() {
    const setFlash = vi.fn<(flash: FlashState) => void>();
    const { result } = renderHook(() =>
      useProviderActions({
        bridge: {
          SetLLMModelEnabled: vi.fn(),
          SetLLMProviderEnabled: vi.fn(),
          TestLLMProvider: vi.fn(),
        } as unknown as Parameters<typeof useProviderActions>[0]["bridge"],
        selectedProvider: null,
        setFlash,
        refreshProviders: vi.fn().mockResolvedValue(undefined),
        refreshModels: vi.fn().mockResolvedValue(undefined),
      }),
    );
    return { result, setFlash };
  }

  const provider = { providerKey: "prov-key-42" } as Provider;

  it("Given a writable clipboard, When the provider key is copied, Then the flash says it landed", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    installClipboard(writeText);
    const { result, setFlash } = mountActions();

    await act(async () => {
      await result.current.handleCopyProviderKey(provider);
    });

    expect(writeText).toHaveBeenCalledWith("prov-key-42");
    expect(setFlash).toHaveBeenCalledWith({
      kind: "ok",
      text: "Provider Key copied",
    });
  });

  it("Given no Clipboard API, When the provider key is copied, Then the shared fallback copies it and the flash still says it landed", async () => {
    removeClipboard();
    const selectedAtCopy = installCopyCommandModel();
    const { result, setFlash } = mountActions();

    await act(async () => {
      await result.current.handleCopyProviderKey(provider);
    });

    expect(selectedAtCopy).toEqual(["prov-key-42"]);
    expect(setFlash).toHaveBeenCalledWith({
      kind: "ok",
      text: "Provider Key copied",
    });
  });

  it("Given no copy channel at all, When the provider key is copied, Then the flash says it failed instead of claiming success", async () => {
    removeClipboard();
    Object.defineProperty(document, "execCommand", {
      configurable: true,
      value: vi.fn().mockReturnValue(false),
    });
    const { result, setFlash } = mountActions();

    await act(async () => {
      await result.current.handleCopyProviderKey(provider);
    });

    expect(setFlash).toHaveBeenCalledWith({
      kind: "err",
      text: "Failed to copy Provider Key",
    });
  });
});

describe("useProviderActions · 测试连接失败怎么说", () => {
  async function flashOf(test: () => Promise<unknown>) {
    const setFlash = vi.fn<(flash: FlashState) => void>();
    const { result } = renderHook(() =>
      useProviderActions({
        bridge: {
          SetLLMModelEnabled: vi.fn(),
          SetLLMProviderEnabled: vi.fn(),
          TestLLMProvider: vi.fn(test),
        } as unknown as Parameters<typeof useProviderActions>[0]["bridge"],
        selectedProvider: null,
        setFlash,
        refreshProviders: vi.fn().mockResolvedValue(undefined),
        refreshModels: vi.fn().mockResolvedValue(undefined),
      }),
    );
    await act(async () => {
      await result.current.handleTestProvider({
        id: 1,
        name: "Gateway",
      } as Provider);
    });
    return setFlash.mock.lastCall![0]!;
  }

  it.each([
    ["dial tcp 10.0.0.1:443: connect: connection refused", /Cannot reach/],
    ["upstream request failed: HTTP status 401", /401/],
  ])(
    "Given 上游说「%s」 Then 正文是事实句，原文只在详情里",
    async (raw, fact) => {
      const flash = await flashOf(async () => ({ ok: false, message: raw }));
      expect(flash).toMatchObject({ kind: "err", detail: raw });
      expect(flash.text).toMatch(fact);
      expect(flash.text).not.toContain(raw);
    },
  );

  it("Given 认不出原因或请求本身失败 Then 也不贴原文", async () => {
    const raw = "weird: 0x7f";
    for (const test of [
      async () => ({ ok: false, message: raw }),
      async () => {
        throw new Error(raw);
      },
    ]) {
      const flash = await flashOf(test);
      expect(flash).toMatchObject({ kind: "err", detail: raw });
      expect(flash.text).not.toContain(raw);
    }
  });
});
