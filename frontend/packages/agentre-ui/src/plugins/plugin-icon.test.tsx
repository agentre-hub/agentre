import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { PluginIcon } from "./plugin-icon";

describe("PluginIcon (plugins)", () => {
  it("rejects external http/https URLs and unsafe data URIs instead of rendering <img>", () => {
    for (const icon of [
      "https://tracker.evil/pixel.png",
      "http://127.0.0.1:8080/internal",
      "javascript:alert(1)",
      "data:text/html;base64,PHNjcmlwdD4=",
      "data:image/x-unknown;base64,AAAA",
    ]) {
      const { container, unmount } = render(
        <PluginIcon name="Demo Plugin" icon={icon} />,
      );
      expect(container.querySelector("img")).toBeNull();
      unmount();
    }
  });

  it("renders valid image data URIs with trimmed src", () => {
    const pngDataUri =
      "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=";
    const { container } = render(
      <PluginIcon name="Demo Plugin" icon={`  ${pngDataUri}  `} />,
    );
    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    expect(img).toHaveAttribute("src", pngDataUri);
  });
});
