import "@testing-library/jest-dom/vitest";

import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";

import { useSettingsDialogStore } from "@/stores/settings-dialog-store";

vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: () => () => {},
}));

import { SettingsPage } from "../page";
import type { SettingsPageId } from "../pages";

describe("设置页的页头", () => {
  it.each<[SettingsPageId, string]>([
    ["notifications", "Notifications"],
    ["files", "Files"],
    ["memory", "Memory"],
  ])(
    "Given the %s page, Then it opens with a page title like the others",
    (page, title) => {
      useSettingsDialogStore.setState({ open: true, page });
      render(
        <MemoryRouter>
          <SettingsPage
            effectiveTheme="light"
            onThemePreferenceChange={() => {}}
            themePreference="system"
          />
        </MemoryRouter>,
      );
      expect(
        screen.getByRole("heading", { level: 1, name: title }),
      ).toBeInTheDocument();
      // 页标题说过的话，卡片不再重复一遍。
      expect(
        screen.queryByRole("heading", { level: 2, name: title }),
      ).toBeNull();
    },
  );
});
