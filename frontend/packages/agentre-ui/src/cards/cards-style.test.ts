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
      "--siu-surface",
      "--siu-field",
      "--siu-track",
      "--siu-sel",
      "--siu-line",
      "--siu-border",
      "--siu-divider",
      "--siu-text",
      "--siu-text2",
      "--siu-text3",
      "--siu-user",
      "--siu-utext",
      "--siu-accent",
      "--siu-control",
      "--siu-focus",
      "--siu-ok",
      "--siu-warn",
      "--siu-danger",
      "--siu-r-card",
      "--siu-fs-base",
      "--siu-z-menu",
      "--siu-z-sheet",
      "--siu-z-lightbox",
      "--siu-z-tooltip",
      "--siu-chart-0",
      "--siu-chart-7",
    ]) {
      expect(css).toContain(token);
    }

    // 四个 portal 浮层与暗色模式均接入同一套 --siu-* 令牌。
    for (const portal of [
      ".hc-card-menu",
      ".hc-sheet-mask",
      ".hc-lightbox",
      ".hc-chart-tip",
    ]) {
      expect(css).toContain(portal);
    }

    // 亮暗双态均映射到 design tokens（含 agent 调色板）。
    expect(css).toMatch(/\.dark/);
    expect(css).toMatch(/var\(--background\)/);
    expect(css).toMatch(/var\(--card\)/);
    expect(css).toMatch(/var\(--ring\)/);
    expect(css).toMatch(/var\(--agent-1\)/);
  });

  it("uses documented tokens without fighting library focus or stale touch-target overrides", () => {
    const css = declarationsOf("src/cards/cards.css");

    expect(css).toMatch(/container-type:\s*inline-size/);
    expect(css).toMatch(/@container\s*\(max-width:\s*479px\)/);

    // 焦点环改由 --siu-focus 控制，触屏 44px 与行内 Markdown 由 0.2.1 样式表原生提供，不再保留旧绕行。
    expect(css).not.toContain(":focus-visible");
    expect(css).not.toContain("markdown-inline");
    expect(css).not.toContain("hc-stepper-tab");
    expect(css).not.toContain("hc-slider-range");
    expect(css).not.toContain("hc-thumb-gate");
    expect(css).not.toContain("hc-img-load-btn");
  });

  it("only defines --siu-* variables that simple-intelligent-ui 0.2.1 actually reads and aligns primary controls with --primary", () => {
    const css = declarationsOf("src/cards/cards.css");
    const upstreamCss = readFileSync(
      locate("node_modules/simple-intelligent-ui/styles.css"),
      "utf8",
    );

    const definedVars = [
      ...new Set(css.match(/--siu-[a-z0-9-]+(?=\s*:)/g) ?? []),
    ];
    expect(definedVars.length).toBeGreaterThan(0);

    const deadVars = definedVars.filter((v) => {
      const internal = v.replace("--siu-", "--_siu-");
      const directReads = upstreamCss
        .split("\n")
        .filter(
          (line) =>
            line.includes(`var(${v}`) &&
            !line.trim().startsWith(`${internal}:`),
        ).length;
      const internalReads = (
        upstreamCss.match(new RegExp(`var\\(${internal}[,)]`, "g")) ?? []
      ).length;
      return directReads === 0 && internalReads === 0;
    });
    expect(deadVars).toEqual([]);

    // 主按钮、滑块、步骤底线沿用 --primary / --primary-foreground，焦点环保留 --ring。
    expect(css).toMatch(/--siu-user:\s*var\(--primary\)/);
    expect(css).toMatch(/--siu-utext:\s*var\(--primary-foreground\)/);
    expect(css).toMatch(/--siu-control:\s*var\(--primary\)/);
    expect(css).toMatch(/--siu-focus:\s*var\(--ring\)/);
  });

  it("card-message.tsx imports layered library stylesheet, local cards.css, and uses CardThemeProvider", () => {
    const source = readFileSync(locate("src/cards/card-message.tsx"), "utf8");

    expect(source).toMatch(
      /import\s+["']simple-intelligent-ui\/styles\.layer\.css["']/,
    );
    expect(source).toMatch(/import\s+["']\.\/cards\.css["']/);
    expect(source).toContain("CardThemeProvider");
  });

  it("Given a host that loads the card before its own Tailwind sheet, Then the layer order is declared ahead of the library so base resets stay below card styles", () => {
    // 层的先后由第一次出现决定：库样式先到时 siu 会排在 base 前面，按钮的底色与边框
    // 就被 base 的重置盖掉（桌面端的入口正是先引组件、后引 globals.css）。
    const source = readFileSync(locate("src/cards/card-message.tsx"), "utf8");
    const order = source.indexOf('import "./layer-order.css"');
    expect(order).toBeGreaterThan(-1);
    expect(order).toBeLessThan(
      source.indexOf('import "simple-intelligent-ui/styles.layer.css"'),
    );

    const layers = declarationsOf("src/cards/layer-order.css")
      .match(/@layer\s+([^;{]+);/)?.[1]
      .split(",")
      .map((name) => name.trim());
    // properties 是 Tailwind 的变量兜底层：漏写它会让它排到最后、盖过所有工具类。
    expect(layers).toEqual([
      "properties",
      "theme",
      "base",
      "components",
      "siu",
      "utilities",
    ]);
  });
});
