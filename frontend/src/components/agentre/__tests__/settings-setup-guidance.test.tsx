import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

// 后端编辑器订阅 remote.device.state 才能让刚收编的机器就地由灰变可选，而这里渲染的是
// 整个设置页，那条订阅会跟着挂上。不桩 Wails runtime，EventsOn 会去读 undefined 上的
// EventsOnMultiple —— 与被测行为无关的一声炸响。
vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: () => () => {},
}));

import { SettingsPage } from "../settings";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import {
  openSettings,
  useSettingsDialogStore,
} from "@/stores/settings-dialog-store";

function LocationProbe() {
  const location = useLocation();
  return <output data-testid="location">{location.pathname}</output>;
}

type SeedAgent = {
  id: number;
  name: string;
  chattable: boolean;
  blockReason?: string;
};

function seedAgents(agents: SeedAgent[]) {
  useChatAgentsStore.setState({
    agents: agents.map((a) => ({
      id: a.id,
      name: a.name,
      avatarColor: "agent-1",
      backendType: "builtin",
      chattable: a.chattable,
      blockReason: a.blockReason ?? "",
      pinned: false,
      sessions: [],
      attentionSessions: [],
      sessionIds: [],
    })) as never,
    loading: false,
    error: null,
  });
}

function renderSettings() {
  return render(
    <MemoryRouter initialEntries={["/settings"]}>
      <LocationProbe />
      <SettingsPage
        effectiveTheme="light"
        onThemePreferenceChange={() => {}}
        themePreference="system"
      />
    </MemoryRouter>,
  );
}

function settingsNav() {
  return screen.getByRole("complementary", { name: "Settings" });
}

describe("Settings setup guidance (task 7)", () => {
  beforeEach(() => {
    useSettingsDialogStore.setState({ open: false, page: "appearance" });
    useChatAgentsStore.getState().__reset();
    vi.spyOn(useChatAgentsStore.getState(), "load").mockResolvedValue();
  });

  describe("nav warning dots", () => {
    it("Agent 后端 shows a dot when some agent has no backend; LLM 供应商 shows none", async () => {
      seedAgents([
        { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      ]);
      renderSettings();

      await waitFor(() => {
        const nav = settingsNav();
        expect(
          nav.querySelector('[data-gap-dot="engine-profile"]'),
        ).not.toBeNull();
        expect(nav.querySelector('[data-gap-dot="llm-providers"]')).toBeNull();
      });
    });

    it("hides both dots when every agent is chattable", async () => {
      seedAgents([{ id: 1, name: "CEO", chattable: true }]);
      renderSettings();

      await waitFor(() => {
        const nav = settingsNav();
        expect(nav.querySelector('[data-gap-dot="engine-profile"]')).toBeNull();
        expect(nav.querySelector('[data-gap-dot="llm-providers"]')).toBeNull();
      });
    });
  });

  it("openSettings(page) lands the dialog on that sub-page", async () => {
    seedAgents([]);
    renderSettings();
    expect(
      await screen.findByRole("heading", { name: "Appearance" }),
    ).toBeInTheDocument();

    act(() => openSettings("llm-providers"));

    expect(
      await screen.findByRole("heading", { name: "LLM Providers" }),
    ).toBeInTheDocument();
  });

  describe("agent backend empty state", () => {
    it("renders the empty card with description and both action buttons", async () => {
      const user = userEvent.setup();
      seedAgents([]);
      renderSettings();

      await user.click(
        within(settingsNav()).getByRole("button", { name: "Engine Profiles" }),
      );

      expect(
        await screen.findByText("No engine profiles yet"),
      ).toBeInTheDocument();
      expect(
        screen.getByText(/Members and departments reference an engine profile/),
      ).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Add First Profile" }),
      ).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Configure LLM providers first" }),
      ).toBeInTheDocument();
    });

    it("primary button opens the create-backend dialog", async () => {
      const user = userEvent.setup();
      seedAgents([]);
      renderSettings();

      await user.click(
        within(settingsNav()).getByRole("button", { name: "Engine Profiles" }),
      );
      await user.click(
        await screen.findByRole("button", { name: "Add First Profile" }),
      );

      expect(
        await screen.findByRole("dialog", { name: "New Engine Profile" }),
      ).toBeInTheDocument();
    });

    it("secondary button navigates to the LLM providers page", async () => {
      const user = userEvent.setup();
      seedAgents([]);
      renderSettings();

      await user.click(
        within(settingsNav()).getByRole("button", { name: "Engine Profiles" }),
      );
      await user.click(
        await screen.findByRole("button", {
          name: "Configure LLM providers first",
        }),
      );

      expect(
        await screen.findByRole("heading", { name: "LLM Providers" }),
      ).toBeInTheDocument();
    });
  });

  describe("LLM provider empty state", () => {
    it("shows the chain hint and a Go to Agent backends link that navigates there", async () => {
      const user = userEvent.setup();
      seedAgents([]);
      renderSettings();

      await user.click(
        within(settingsNav()).getByRole("button", { name: "LLM Providers" }),
      );

      expect(
        await screen.findByText("No LLM providers configured"),
      ).toBeInTheDocument();
      expect(
        screen.getByText("LLM providers → Engine profiles → Agent chats"),
      ).toBeInTheDocument();

      await user.click(
        screen.getByRole("button", { name: "Go to engine profiles" }),
      );

      expect(
        await screen.findByRole("heading", { name: "Engine Profiles" }),
      ).toBeInTheDocument();
    });
  });
});
