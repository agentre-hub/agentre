import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { EmbeddedPage } from "../index";

beforeEach(() => {
  (
    window as unknown as {
      happyDOM: { settings: { disableIframePageLoading: boolean } };
    }
  ).happyDOM.settings.disableIframePageLoading = true;
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

const URL_A = "https://app.example/";
const frame = () => document.querySelector("iframe");
const button = (name: string) => screen.queryByRole("button", { name });
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms));

describe("EmbeddedPage", () => {
  it("Given a page that loads, Then the loading state goes away and the page stays", () => {
    render(<EmbeddedPage url={URL_A} title="Status on mac" timeoutMs={8000} />);
    expect(frame()).toHaveAttribute("title", "Status on mac");
    expect(frame()).toHaveAttribute("src", URL_A);
    expect(screen.getByRole("status")).toHaveTextContent("Loading");
    const el = frame()!;
    fireEvent.load(el);
    expect(screen.queryByRole("status")).toBeNull();
    wait(60_000);
    expect(frame()).toBe(el);
  });

  it("Given a page still loading after a moment, Then it can already be opened in a new tab", () => {
    const onOpenExternal = vi.fn();
    render(
      <EmbeddedPage
        url={URL_A}
        title="t"
        timeoutMs={8000}
        onOpenExternal={onOpenExternal}
      />,
    );
    expect(button("Open in new tab")).toBeNull();
    wait(3000);
    fireEvent.click(button("Open in new tab")!);
    expect(onOpenExternal).toHaveBeenCalledExactlyOnceWith(URL_A);
  });

  it("Given a page that never loads, When the timeout passes, Then the frame is replaced by retry and open in new tab; retry loads it afresh", () => {
    const onOpenExternal = vi.fn();
    render(
      <EmbeddedPage
        url={URL_A}
        title="t"
        timeoutMs={8000}
        onOpenExternal={onOpenExternal}
      />,
    );
    wait(7999);
    expect(frame()).not.toBeNull();
    wait(1);
    expect(frame()).toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent("did not load");
    fireEvent.click(button("Open in new tab")!);
    expect(onOpenExternal).toHaveBeenCalledExactlyOnceWith(URL_A);

    fireEvent.click(button("Retry")!);
    expect(frame()).not.toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    wait(8000);
    expect(frame()).toBeNull();
  });

  it.each(["javascript:alert(1)", "file:///etc/passwd", "not a url"])(
    "Given %s, Then it is never mounted nor offered to open",
    (url) => {
      render(<EmbeddedPage url={url} title="t" onOpenExternal={vi.fn()} />);
      expect(frame()).toBeNull();
      expect(screen.getByRole("alert")).toBeInTheDocument();
      expect(button("Open in new tab")).toBeNull();
      expect(button("Retry")).toBeNull();
    },
  );

  it("Given the address changes, Then the new page gets its own load and timeout", () => {
    const view = render(
      <EmbeddedPage url={URL_A} title="t" timeoutMs={8000} />,
    );
    fireEvent.load(frame()!);
    view.rerender(
      <EmbeddedPage url="https://b.example/" title="t" timeoutMs={8000} />,
    );
    expect(screen.getByRole("status")).toBeInTheDocument();
    wait(8000);
    expect(screen.getByRole("alert")).toBeInTheDocument();
  });

  it("Given a new callback on every render, Then the timeout is not restarted", () => {
    const page = () => (
      <EmbeddedPage
        url={URL_A}
        title="t"
        timeoutMs={8000}
        onOpenExternal={() => {}}
      />
    );
    const view = render(page());
    wait(5000);
    view.rerender(page());
    wait(3000);
    expect(screen.getByRole("alert")).toBeInTheDocument();
  });

  it("Given no declared permissions, Then none are given and top-level navigation is never allowed, even if asked for", () => {
    const view = render(<EmbeddedPage url={URL_A} title="t" />);
    expect(frame()).not.toHaveAttribute("allow");
    expect(frame()!.getAttribute("sandbox")).toContain("allow-scripts");
    expect(frame()!.getAttribute("sandbox")).not.toContain("top-navigation");

    view.rerender(
      <EmbeddedPage
        url={URL_A}
        title="t"
        allow="clipboard-read; fullscreen"
        sandbox="allow-scripts allow-top-navigation allow-top-navigation-by-user-activation allow-top-navigation-to-custom-protocols"
      />,
    );
    expect(frame()).toHaveAttribute("allow", "clipboard-read; fullscreen");
    expect(frame()).toHaveAttribute("sandbox", "allow-scripts");
  });

  it("Given a page given as HTML, Then it never gets Agentre's origin and has nothing to open elsewhere", () => {
    render(
      <EmbeddedPage
        html="<p>hi</p>"
        title="t"
        sandbox="allow-scripts allow-same-origin"
        timeoutMs={8000}
        onOpenExternal={vi.fn()}
      />,
    );
    expect(frame()).toHaveAttribute("srcdoc", "<p>hi</p>");
    expect(frame()).toHaveAttribute("sandbox", "allow-scripts");
    wait(8000);
    expect(button("Retry")).toBeInTheDocument();
    expect(button("Open in new tab")).toBeNull();
  });
});
