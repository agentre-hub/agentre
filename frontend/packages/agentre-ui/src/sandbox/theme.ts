/**
 * 隔离框主题变量的白名单读取与序列化。
 *
 * 只把约定的 13 个设计令牌注入隔离框，避免暴露宿主其余样式细节；
 * 同时清洗值中的特殊字符，防止 CSS 注入。
 */

export const SANDBOX_THEME_TOKENS = [
  "foreground",
  "muted-foreground",
  "primary",
  "primary-soft",
  "field-fill",
  "status-running",
  "status-waiting",
  "status-error",
  "agent-1",
  "agent-4",
  "agent-10",
  "agent-12",
  "agent-16",
] as const;

export type SandboxThemeToken = (typeof SANDBOX_THEME_TOKENS)[number];

export type SandboxColorScheme = "light" | "dark";

export interface SandboxTheme {
  colorScheme: SandboxColorScheme;
  vars: Partial<Record<SandboxThemeToken, string>>;
}

const ALLOWED_TOKEN_SET: ReadonlySet<string> = new Set(SANDBOX_THEME_TOKENS);

// 仅允许合法的 CSS 颜色 / 函数值，拒绝分号、花括号、引号、url() 与控制字符。
const UNSAFE_CSS_VALUE = /[;{}<>'"\\\r\n]|url\s*\(|expression\s*\(/i;

function sanitizeCssValue(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > 160) return null;
  if (UNSAFE_CSS_VALUE.test(trimmed)) return null;
  return trimmed;
}

const DEFAULT_LIGHT_VARS: Record<SandboxThemeToken, string> = {
  foreground: "oklch(0.21 0.006 285.88)",
  "muted-foreground": "oklch(0.51 0.012 285.94)",
  primary: "oklch(0.51 0.088 244.5)",
  "primary-soft": "oklch(0.96 0.014 244.5)",
  "field-fill": "color-mix(in srgb, oklch(0.21 0.006 285.88) 5%, transparent)",
  "status-running": "oklch(0.59 0.13 163)",
  "status-waiting": "oklch(0.6 0.13 70)",
  "status-error": "oklch(0.58 0.22 27)",
  "agent-1": "oklch(0.55 0.21 262)",
  "agent-4": "oklch(0.59 0.23 14)",
  "agent-10": "oklch(0.56 0.17 45)",
  "agent-12": "oklch(0.54 0.11 182)",
  "agent-16": "oklch(0.55 0.23 302)",
};

const DEFAULT_DARK_VARS: Record<SandboxThemeToken, string> = {
  foreground: "oklch(0.96 0.003 286)",
  "muted-foreground": "oklch(0.71 0.01 286)",
  primary: "oklch(0.63 0.095 244.5)",
  "primary-soft": "oklch(0.26 0.032 248)",
  "field-fill": "color-mix(in srgb, oklch(0.96 0.003 286) 6%, transparent)",
  "status-running": "oklch(0.77 0.15 163)",
  "status-waiting": "oklch(0.83 0.16 84)",
  "status-error": "oklch(0.71 0.18 22)",
  "agent-1": "oklch(0.57 0.19 258)",
  "agent-4": "oklch(0.58 0.23 19)",
  "agent-10": "oklch(0.58 0.15 58)",
  "agent-12": "oklch(0.56 0.11 178)",
  "agent-16": "oklch(0.58 0.21 301)",
};

export function defaultSandboxTheme(
  scheme: SandboxColorScheme = "light",
): SandboxTheme {
  return {
    colorScheme: scheme,
    vars: { ...(scheme === "dark" ? DEFAULT_DARK_VARS : DEFAULT_LIGHT_VARS) },
  };
}

export function normalizeSandboxTheme(
  theme?: SandboxTheme | SandboxColorScheme,
): SandboxTheme {
  if (!theme) return defaultSandboxTheme("light");
  if (typeof theme === "string") return defaultSandboxTheme(theme);
  return theme;
}

/** 从宿主 `document.documentElement` 读取当前明暗主题与白名单变量。 */
export function readHostTheme(
  doc: Document | undefined = typeof document !== "undefined"
    ? document
    : undefined,
): SandboxTheme {
  if (!doc || typeof getComputedStyle !== "function") {
    return defaultSandboxTheme("light");
  }
  const root = doc.documentElement;
  const colorScheme: SandboxColorScheme = root.classList.contains("dark")
    ? "dark"
    : "light";
  const computed = getComputedStyle(root);
  const vars: Partial<Record<SandboxThemeToken, string>> = {
    ...defaultSandboxTheme(colorScheme).vars,
  };

  for (const token of SANDBOX_THEME_TOKENS) {
    let raw = computed.getPropertyValue(`--${token}`).trim();
    // `--field-fill` 在 Tailwind @theme 中以 `--color-field-fill` 定义
    if (!raw && token === "field-fill") {
      raw = computed.getPropertyValue("--color-field-fill").trim();
    }
    const clean = sanitizeCssValue(raw);
    if (clean) {
      vars[token] = clean;
    }
  }

  return { colorScheme, vars };
}

/** 宿主明暗类或主题变量变化时通知；返回取消监听的函数。 */
export function observeHostTheme(
  onChange: (theme: SandboxTheme) => void,
): () => void {
  if (
    typeof document === "undefined" ||
    typeof MutationObserver === "undefined"
  ) {
    return () => {};
  }
  let lastCss = buildThemeStyle(readHostTheme());
  const observer = new MutationObserver(() => {
    const next = readHostTheme();
    const nextCss = buildThemeStyle(next);
    if (nextCss === lastCss) return;
    lastCss = nextCss;
    onChange(next);
  });
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ["class", "style", "data-theme"],
  });
  return () => observer.disconnect();
}

/** 把白名单主题映射为 MCP Apps 2026-01-26 规格的标准 `styles.variables`。 */
export function buildHostStyleVariables(
  theme?: SandboxTheme | SandboxColorScheme,
): Record<string, string> {
  const resolved = normalizeSandboxTheme(theme);
  const vars = resolved.vars;
  const mapping: ReadonlyArray<readonly [string, SandboxThemeToken]> = [
    ["--color-text-primary", "foreground"],
    ["--color-text-secondary", "muted-foreground"],
    ["--color-text-info", "primary"],
    ["--color-text-success", "status-running"],
    ["--color-text-warning", "status-waiting"],
    ["--color-text-danger", "status-error"],
    ["--color-background-secondary", "field-fill"],
    ["--color-background-info", "primary-soft"],
    ["--color-ring-primary", "primary"],
  ];

  const result: Record<string, string> = {};
  for (const [specKey, token] of mapping) {
    const raw = vars[token];
    if (typeof raw !== "string") continue;
    const clean = sanitizeCssValue(raw);
    if (clean) {
      result[specKey] = clean;
    }
  }
  return result;
}

/** 把白名单主题序列化为可安全写入 `html` style 属性的 CSS 声明串。 */
export function buildThemeStyle(
  theme?: SandboxTheme | SandboxColorScheme,
): string {
  const resolved = normalizeSandboxTheme(theme);
  const parts: string[] = [
    `color-scheme:${resolved.colorScheme === "dark" ? "dark" : "light"}`,
  ];

  for (const [key, value] of Object.entries(resolved.vars)) {
    if (!ALLOWED_TOKEN_SET.has(key) || typeof value !== "string") continue;
    const clean = sanitizeCssValue(value);
    if (!clean) continue;
    parts.push(`--${key}:${clean}`);
  }

  return parts.join(";");
}
