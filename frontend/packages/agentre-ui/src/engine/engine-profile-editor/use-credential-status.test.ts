import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { useEngineProfileCredentialStatus } from "./use-credential-status";

describe("useEngineProfileCredentialStatus", () => {
  it("Given an OpenClaw backend with a saved sync_id, When the gate is clear, Then it queries once by type/syncId", async () => {
    const engineProfileCredentialStatus = vi.fn().mockResolvedValue({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
    });

    const { result } = renderHook(() =>
      useEngineProfileCredentialStatus({
        type: "openclaw",
        syncId: "sync-1",
        hermesQueryUrl: "",
        gate: "",
        engineProfileCredentialStatus,
      }),
    );

    await waitFor(() => expect(result.current).not.toBeNull());
    expect(engineProfileCredentialStatus).toHaveBeenCalledTimes(1);
    expect(engineProfileCredentialStatus).toHaveBeenCalledWith({
      type: "openclaw",
      syncId: "sync-1",
      hermesUrl: undefined,
    });
    expect(result.current).toEqual({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
    });
  });

  it("Given a host without a local machine (gated), When rendering, Then it sends no request", () => {
    const engineProfileCredentialStatus = vi.fn().mockResolvedValue({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
    });

    const { result } = renderHook(() =>
      useEngineProfileCredentialStatus({
        type: "openclaw",
        syncId: "sync-1",
        hermesQueryUrl: "",
        gate: "localOnly",
        engineProfileCredentialStatus,
      }),
    );

    expect(engineProfileCredentialStatus).not.toHaveBeenCalled();
    expect(result.current).toBeNull();
  });

  it("Given a claudecode backend (no credential concept), When rendering, Then it sends no request", () => {
    const engineProfileCredentialStatus = vi.fn().mockResolvedValue({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
    });

    renderHook(() =>
      useEngineProfileCredentialStatus({
        type: "claudecode",
        syncId: "sync-1",
        hermesQueryUrl: "",
        gate: "",
        engineProfileCredentialStatus,
      }),
    );

    expect(engineProfileCredentialStatus).not.toHaveBeenCalled();
  });

  it("Given the Hermes URL changes, When it re-renders with the new URL, Then it queries again", async () => {
    const engineProfileCredentialStatus = vi
      .fn()
      .mockResolvedValueOnce({
        openClawTokenSaved: false,
        hermesLoggedIn: true,
      })
      .mockResolvedValueOnce({
        openClawTokenSaved: false,
        hermesLoggedIn: false,
      });

    const { result, rerender } = renderHook(
      (props: { url: string }) =>
        useEngineProfileCredentialStatus({
          type: "hermes",
          syncId: "",
          hermesQueryUrl: props.url,
          gate: "",
          engineProfileCredentialStatus,
        }),
      { initialProps: { url: "http://10.0.0.8:9119" } },
    );

    await waitFor(() =>
      expect(result.current).toEqual({
        openClawTokenSaved: false,
        hermesLoggedIn: true,
      }),
    );

    rerender({ url: "http://10.0.0.9:9119" });

    await waitFor(() =>
      expect(result.current).toEqual({
        openClawTokenSaved: false,
        hermesLoggedIn: false,
      }),
    );
    expect(engineProfileCredentialStatus).toHaveBeenCalledTimes(2);
  });

  it("Given the port rejects, When it resolves, Then the status stays null rather than throwing", async () => {
    const engineProfileCredentialStatus = vi
      .fn()
      .mockRejectedValue(new Error("boom"));

    const { result } = renderHook(() =>
      useEngineProfileCredentialStatus({
        type: "hermes",
        syncId: "",
        hermesQueryUrl: "http://10.0.0.8:9119",
        gate: "",
        engineProfileCredentialStatus,
      }),
    );

    await waitFor(() =>
      expect(engineProfileCredentialStatus).toHaveBeenCalledTimes(1),
    );
    expect(result.current).toBeNull();
  });
});
