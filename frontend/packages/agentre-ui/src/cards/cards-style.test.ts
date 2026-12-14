import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

function locate(relative: string): string {
  const found = [
    resolve(process.cwd(), "packages/agentre-ui", relative),
    resolve(process.cwd(), relative),
  ].find((candidate) => existsSync(candidate));

  if (!found) {
    throw new Error(`${relative} not found from either workspace root`);
  }
  return found;
}

const declarationsOf = (relative: string) =>
  readFileSync(locate(relative), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

describe("cards.css — 卡片库样式接入与主题映射", () => {
  it("is pure CSS without @apply and maps light + dark --siu-* tokens and agent chart palette", () => {
    const css = declarationsOf("src/cards/cards.css");

    expect(css).not.toMatch(/@apply/);
    for (const token of [
      "--siu-bg",
      "--siu-panel",
      "--siu-card",
      "--siu-field",
      "--siu-sel",
      "--siu-line",
      "--siu-text",
      "--siu-text2",
      "--siu-text3",
      "--siu-user",
      "--siu-utext",
      "--siu-accent",
      "--siu-ok",
      "--siu-warn",
      "--siu-danger",
      "--siu-r-card",
      "--siu-fs-base",
      "--siu-chart-0",
      "--siu-chart-7",
    ]) {
      expect(css).toContain(token);
    }

    // 亮暗双态均映射到 design tokens（含 agent 调色板）。
    expect(css).toMatch(/\.dark/);
    expect(css).toMatch(/var\(--background\)/);
    expect(css).toMatch(/var\(--card\)/);
    expect(css).toMatch(/var\(--ring\)/);
    expect(css).toMatch(/var\(--agent-1\)/);
  });

  it("enforces narrow container single-column (< 480px) and coarse pointer >= 44px touch targets", () => {
    const css = declarationsOf("src/cards/cards.css");

    expect(css).toMatch(/container-type:\s*inline-size/);
    expect(css).toMatch(/@container\s*\(max-width:\s*479px\)/);
    expect(css).toMatch(/@media\s*\(pointer:\s*coarse\)/);
    expect(css).toMatch(/44px/);
  });

  it("card-message.tsx imports both library styles.css and local cards.css", () => {
    const source = readFileSync(locate("src/cards/card-message.tsx"), "utf8");

    expect(source).toMatch(
      /import\s+["']simple-intelligent-ui\/styles\.css["']/,
    );
    expect(source).toMatch(/import\s+["']\.\/cards\.css["']/);
  });
});
