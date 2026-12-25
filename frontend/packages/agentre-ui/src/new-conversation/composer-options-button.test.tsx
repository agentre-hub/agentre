import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18n from "i18next";
import { useEffect, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { ComposerOptionsButton } from "./index";

beforeEach(async () => {
  if (i18n.language !== "en") await i18n.changeLanguage("en");
});

function NestedPicker({ onPick }: { onPick?: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button type="button">Pick model</button>
      </PopoverTrigger>
      <PopoverContent>
        <button
          type="button"
          onClick={() => {
            onPick?.();
            setOpen(false);
          }}
        >
          Nested option
        </button>
      </PopoverContent>
    </Popover>
  );
}

function ModelControl() {
  const [value, setValue] = useState("X");
  useEffect(() => {}, [value]);
  return (
    <button type="button" onClick={() => setValue("Y")}>
      {value}
    </button>
  );
}

function items(changed = true) {
  return [
    {
      id: "model",
      label: "Model",
      value: "X",
      changed,
      control: <ModelControl />,
    },
    {
      id: "effort",
      label: "Effort",
      value: "High",
      changed: false,
      control: <NestedPicker />,
    },
  ];
}

describe("ComposerOptionsButton", () => {
  it("Given zero items, Then it renders nothing", () => {
    const { container } = render(<ComposerOptionsButton items={[]} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("Given options, Then the icon button opens a popover listing each label on the left with its control", async () => {
    const user = userEvent.setup();
    render(<ComposerOptionsButton items={items(false)} />);
    const button = screen.getByRole("button", {
      name: "Model and permissions",
    });
    expect(button).not.toHaveAttribute("data-changed");
    await user.click(button);

    expect(screen.getByText("Model")).toBeInTheDocument();
    expect(screen.getByText("Effort")).toBeInTheDocument();
    const modelControl = screen.getByRole("button", { name: "X" });
    await user.click(modelControl);
    expect(screen.getByRole("button", { name: "Y" })).toBeInTheDocument();
  });

  it("Given changed items, Then a visible mark appears and the aria-label lists exactly what changed", async () => {
    const changedItems = [
      {
        id: "model",
        label: "Model",
        value: "X",
        changed: true,
        control: <button type="button">X</button>,
      },
      {
        id: "effort",
        label: "Effort",
        value: "High",
        changed: true,
        control: <button type="button">High</button>,
      },
      {
        id: "permission",
        label: "Permission",
        value: "Default",
        changed: false,
        control: <button type="button">Default</button>,
      },
    ];
    const { container } = render(
      <ComposerOptionsButton items={changedItems} />,
    );
    const button = screen.getByRole("button", {
      name: "Model and permissions, changed: Model X, Effort High",
    });
    expect(button).toHaveAttribute("data-changed", "true");
    expect(
      container.querySelector('[data-testid="composer-options-changed-mark"]'),
    ).not.toBeNull();
    expect(container.querySelectorAll(".animate-pulse")).toHaveLength(0);
  });

  it("Given zh-CN and one changed item, Then the aria-label reads the specified Chinese sentence", async () => {
    await i18n.changeLanguage("zh-CN");
    render(
      <ComposerOptionsButton
        items={[
          {
            id: "model",
            label: "模型",
            value: "X",
            changed: true,
            control: <button type="button">X</button>,
          },
        ]}
      />,
    );
    const button = screen.getByRole("button", {
      name: "模型与权限，已改：模型 X",
    });
    expect(button).toHaveTextContent("");
  });

  it("Given a nested popover control, Then opening and picking inside it does not close the outer popover", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <ComposerOptionsButton
        items={[
          {
            id: "effort",
            label: "Effort",
            value: "High",
            changed: false,
            control: <NestedPicker onPick={onPick} />,
          },
        ]}
      />,
    );
    await user.click(
      screen.getByRole("button", { name: "Model and permissions" }),
    );
    expect(screen.getByText("Effort")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Pick model" }));
    expect(
      await screen.findByRole("button", { name: "Nested option" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Effort")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Nested option" }));
    expect(onPick).toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Nested option" })).toBeNull();
    expect(screen.getByText("Effort")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Pick model" }));
    await screen.findByRole("button", { name: "Nested option" });
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("button", { name: "Nested option" })).toBeNull();
    expect(screen.getByText("Effort")).toBeInTheDocument();
  });

  it("Given a touch variant, Then the icon button reaches a 44px tap target", () => {
    render(
      <ComposerOptionsButton
        touch
        items={[
          {
            id: "model",
            label: "Model",
            value: "X",
            changed: false,
            control: <button type="button">X</button>,
          },
        ]}
      />,
    );
    const button = screen.getByRole("button", {
      name: "Model and permissions",
    });
    expect(button).toHaveClass("size-11");
  });
});
