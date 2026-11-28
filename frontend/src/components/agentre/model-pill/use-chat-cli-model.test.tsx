import {
  act,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  ModelTargetPicker,
  ProviderPillTrigger,
  resolveCLIPillState,
} from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useChatCLIModel } from "./use-chat-cli-model";

const api = vi.hoisted(() => ({ list: vi.fn(), set: vi.fn() }));
vi.mock("../../../../wailsjs/go/app/App", () => ({
  ListEngineProfileCLIModels: api.list,
  SetChatSessionCLIModel: api.set,
}));

beforeEach(() => {
  vi.clearAllMocks();
  api.list.mockResolvedValue({
    models: [{ value: "sonnet", label: "Sonnet", modelId: "claude-sonnet" }],
    effectiveModelId: "catalog-only",
  });
  api.set.mockResolvedValue({ mode: "fixed", value: "sonnet" });
});
describe("session CLI models by engine profile and device", () => {
  it("Given a session pinned to engine profile 7 on a remote device, When the catalog loads, Then it asks that profile's CLI on that device", async () => {
    const { result } = renderHook(() =>
      useChatCLIModel({
        engineProfileId: 7,
        device: "sha256:build-box",
        enabled: true,
        sessionId: 42,
        onChosen: vi.fn(),
      }),
    );
    await waitFor(() =>
      expect(result.current.cliModels?.models).toHaveLength(1),
    );
    expect(api.list).toHaveBeenCalledWith(
      expect.objectContaining({
        engineProfileId: 7,
        device: "sha256:build-box",
        refresh: false,
      }),
    );
  });
  it("Given a local session, When the catalog loads, Then it asks the profile's CLI on this machine", async () => {
    renderHook(() =>
      useChatCLIModel({
        engineProfileId: 7,
        enabled: true,
        sessionId: 42,
        onChosen: vi.fn(),
      }),
    );
    await waitFor(() =>
      expect(api.list).toHaveBeenCalledWith(
        expect.objectContaining({ engineProfileId: 7, device: "" }),
      ),
    );
  });
  it("Given no engine profile, When rendered, Then no catalog is requested", async () => {
    const { result } = renderHook(() =>
      useChatCLIModel({
        engineProfileId: 0,
        enabled: true,
        sessionId: 42,
        onChosen: vi.fn(),
      }),
    );
    await Promise.resolve();
    expect(api.list).not.toHaveBeenCalled();
    expect(result.current.cliModels?.models).toEqual([]);
  });
});
describe("local session CLI models", () => {
  it("Given a session's previous model, When the CLI rejects a switch, Then the rejection goes to the host's onFailed instead of the popover and the pill and notice callback stay unchanged", async () => {
    const originalError = "Model 'denied' not found";
    api.list.mockResolvedValue({
      models: [
        { value: "opus", displayName: "Opus", modelId: "claude-opus" },
        { value: "denied", displayName: "Denied model", modelId: "denied" },
      ],
    });
    api.set.mockRejectedValue(new Error(originalError));
    const onChosen = vi.fn();
    const onSwitched = vi.fn();
    const onFailed = vi.fn();
    function SessionModelPill() {
      const model = useChatCLIModel({
        engineProfileId: 7,
        enabled: true,
        sessionId: 42,
        persistedMode: "fixed",
        persistedValue: "opus",
        onChosen,
        onSwitched,
        onFailed,
      });
      return (
        <ModelTargetPicker
          scenario="chat"
          backendType="claudecode"
          selected={null}
          onChange={vi.fn()}
          catalog={[]}
          cliModels={model.cliModels}
          data-testid="session-model-pill"
          triggerLabel={
            <ProviderPillTrigger
              state={resolveCLIPillState({
                catalog: model.catalog,
                choice: model.choice,
                backendType: "claudecode",
                actualModelId: "claude-opus",
              })}
            />
          }
        />
      );
    }
    const user = userEvent.setup();
    render(<SessionModelPill />);
    const pill = screen.getByTestId("session-model-pill");
    await user.click(pill);
    await user.click(
      await screen.findByRole("option", { name: /Denied model/ }),
    );
    const popover = screen.getByTestId("model-target-popover");
    await waitFor(() =>
      expect(onFailed).toHaveBeenCalledWith(new Error(originalError)),
    );
    // 原话只进宿主 toast 的折叠详情（A2），不当弹层正文。
    expect(within(popover).queryByText(/not found/)).toBeNull();
    expect(pill).toHaveTextContent("Opus");
    expect(pill).not.toHaveTextContent("Denied model");
    expect(
      within(popover).getByRole("option", { name: /Opus/ }),
    ).toHaveAttribute("aria-selected", "true");
    expect(onChosen).not.toHaveBeenCalled();
    expect(onSwitched).not.toHaveBeenCalled();
    expect(api.set).toHaveBeenCalledWith({
      sessionId: 42,
      mode: "fixed",
      value: "denied",
    });
  });
  it("Given a saved local native backend, When a draft chooses a CLI model, Then it stays transient and exposes first-send fields, not the catalog default as actual", async () => {
    const clear = vi.fn();
    const { result } = renderHook(() =>
      useChatCLIModel({
        engineProfileId: 7,
        enabled: true,
        sessionId: 0,
        onChosen: clear,
      }),
    );
    await waitFor(() =>
      expect(result.current.cliModels?.models).toHaveLength(1),
    );
    await act(async () => {
      await result.current.cliModels?.onChange({
        mode: "fixed",
        value: "sonnet",
      });
    });
    expect(api.set).not.toHaveBeenCalled();
    expect(result.current.mode).toBe("fixed");
    expect(result.current.value).toBe("sonnet");
    expect(clear).toHaveBeenCalled();
  });
  it("Given an idle session, When its CLI rejects a choice, Then the choice remains unchanged and the original error is handed to the host", async () => {
    api.set.mockRejectedValue(new Error("Model denied by CLI"));
    const clear = vi.fn();
    const onFailed = vi.fn();
    const { result } = renderHook(() =>
      useChatCLIModel({
        engineProfileId: 7,
        enabled: true,
        sessionId: 42,
        onChosen: clear,
        onFailed,
      }),
    );
    await act(async () => {
      expect(
        await result.current.cliModels?.onChange({
          mode: "fixed",
          value: "bad",
        }),
      ).toBe(false);
    });
    expect(result.current.mode).toBe("");
    expect(clear).not.toHaveBeenCalled();
    expect(onFailed).toHaveBeenCalledWith(new Error("Model denied by CLI"));
    expect(result.current.cliModels?.switchError).toBeUndefined();
  });
  it("Given unchanged inputs, When the host re-renders, Then the hook hands back the same object, inherit callback and picker state; When the persisted choice changes, Then those follow", async () => {
    const onChosen = vi.fn();
    const { result, rerender } = renderHook(
      ({ mode, value }: { mode: string; value: string }) =>
        useChatCLIModel({
          engineProfileId: 7,
          enabled: true,
          sessionId: 42,
          persistedMode: mode,
          persistedValue: value,
          onChosen,
        }),
      { initialProps: { mode: "fixed", value: "opus" } },
    );
    await waitFor(() =>
      expect(result.current.cliModels?.models).toHaveLength(1),
    );
    const settled = result.current;
    rerender({ mode: "fixed", value: "opus" });
    expect(result.current).toBe(settled);
    expect(result.current.inherit).toBe(settled.inherit);
    expect(result.current.cliModels).toBe(settled.cliModels);
    expect(result.current.choice).toBe(settled.choice);

    rerender({ mode: "fixed", value: "sonnet" });
    await waitFor(() =>
      expect(result.current.choice).toEqual({ mode: "fixed", value: "sonnet" }),
    );
    expect(result.current).not.toBe(settled);
    expect(result.current.cliModels).not.toBe(settled.cliModels);
    expect(result.current.cliModels?.choice).toEqual({
      mode: "fixed",
      value: "sonnet",
    });
  });
});
