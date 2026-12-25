import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join, relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

/**
 * 抽包的**命门守卫**。
 *
 * 这个包要被 agentre-server 通过 git 依赖消费，那侧没有 Vite 的 `@` 别名、
 * 没有 `wailsjs/` 生成物、也没有桌面端的 zustand store。所以一旦有人把宿主
 * 耦合写进包里，编译期在桌面端**照样是绿的**（别名还在），要等 server 那边
 * 构建才炸——这条守卫把那个延迟暴露的失败拉回到本仓库的单测里。
 *
 * 扫源码文本而不是靠 tsc：tsc 只会告诉你「解析不到」，而桌面端解析得到。
 */

const HOST_COUPLING_RULES: { label: string; matches(spec: string): boolean }[] =
  [
    {
      // 先于通用的 `@/` 规则判定，报错信息才能指出真正的问题：
      // 全局状态属于宿主，包内组件只能靠 props / ports 拿到它。
      label: "宿主 zustand store（状态必须由宿主经 props/ports 注入）",
      matches: (spec) => spec === "@/stores" || spec.startsWith("@/stores/"),
    },
    {
      label: "宿主路径别名 @/（包在消费方没有这个别名）",
      matches: (spec) => spec === "@" || spec.startsWith("@/"),
    },
    {
      label: "Wails 绑定（桌面端独有，浏览器端不存在）",
      matches: (spec) => spec.includes("wailsjs"),
    },
  ];

/**
 * 两个入口都要能跑：宿主 vitest 的 cwd 是 `frontend/`，包自己的 `pnpm test`
 * 的 cwd 是 `frontend/packages/agentre-ui/`。用 package.json 的 name 判别，
 * 而不是赌某个目录存在。
 */
function locatePackageRoot(): string {
  const candidates = [
    resolve(process.cwd(), "packages/agentre-ui"),
    resolve(process.cwd()),
  ];

  for (const candidate of candidates) {
    const manifestPath = join(candidate, "package.json");
    if (!existsSync(manifestPath)) continue;

    const manifest = JSON.parse(readFileSync(manifestPath, "utf8")) as {
      name?: string;
    };
    if (manifest.name === "@agentre-hub/agentre-ui") return candidate;
  }

  throw new Error("@agentre-hub/agentre-ui package root not found");
}

const packageRoot = locatePackageRoot();
const sourceRoot = join(packageRoot, "src");

function walkSourceFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const fullPath = join(dir, entry.name);
    if (entry.isDirectory()) {
      walkSourceFiles(fullPath, out);
      continue;
    }
    if (/\.(ts|tsx)$/.test(entry.name)) out.push(fullPath);
  }
  return out;
}

type ImportSite = { file: string; line: number; specifier: string };

const SPECIFIER_PATTERNS = [
  /\bfrom\s+["']([^"']+)["']/,
  /^\s*import\s+["']([^"']+)["']/,
  /\bimport\(\s*["']([^"']+)["']/,
  /\brequire\(\s*["']([^"']+)["']/,
];

/**
 * 只认**模块说明符位置**的字符串——所以本文件自己把 `"@/"` 之类写成规则字面量
 * 不会自伤，守卫也就不需要给自己开豁免（开了豁免的守卫等于没有守卫）。
 */
function collectImportSites(): ImportSite[] {
  const sites: ImportSite[] = [];

  for (const file of walkSourceFiles(sourceRoot)) {
    const lines = readFileSync(file, "utf8").split("\n");
    lines.forEach((line, index) => {
      for (const pattern of SPECIFIER_PATTERNS) {
        const match = pattern.exec(line);
        if (!match) continue;
        sites.push({
          file: relative(packageRoot, file),
          line: index + 1,
          specifier: match[1],
        });
        break;
      }
    });
  }

  return sites;
}

function packageNameOf(specifier: string): string {
  const segments = specifier.split("/");
  return specifier.startsWith("@")
    ? segments.slice(0, 2).join("/")
    : segments[0];
}

describe("agentre-ui package boundary", () => {
  /**
   * 这个包被 agentre-server 通过 git 依赖消费,pnpm 只抽 `frontend/packages/agentre-ui`
   * **一个子目录** —— tarball 里没有兄弟包。所以对 `@agentre-hub/agentre-wire` 的任何
   * 一种声明都是死路:它没发布到 npm(装不上),`file:../agentre-wire` 在那侧根本不存在,
   * 而 packageExtensions / overrides / patch 全发生在抓取之后,消费方没有补救手段。
   *
   * 词表因此由 Go 生成器在本包里另写一份 `src/event-kinds.gen.ts`(与 agentre-wire 那份
   * 同源、由 TestGeneratedTSFresh 逐字节守住)。这条守卫钉的是结果:包里不许再有那个
   * 依赖 —— 桌面端是 workspace,重新加回去在本仓照样绿,要等 server 装依赖才炸。
   */
  it("Given agentre-ui is consumed from a Git subdirectory, When its manifest is read, Then no dependency field references the sibling wire package", () => {
    const manifest = JSON.parse(
      readFileSync(join(packageRoot, "package.json"), "utf8"),
    ) as Record<string, Record<string, string> | undefined>;

    const declaredIn = [
      "dependencies",
      "peerDependencies",
      "devDependencies",
      "optionalDependencies",
    ].filter((field) => manifest[field]?.["@agentre-hub/agentre-wire"]);

    expect(declaredIn).toEqual([]);
  });

  /**
   * 具体插件的组件库与代码语言属于插件自己的界面与依赖，不属于宿主和共享包。
   * 共享包一旦声明或导入它，桌面端靠提升/锁文件可能照样能跑，另一侧才炸；
   * 所以这里直接钉住清单与模块说明符两处。
   */
  it("Given the shared package, When its manifest and imports are inspected, Then neither the content library nor its renderer is declared or imported", () => {
    const forbidden = ["simple-intelligent-ui", "mermaid"];
    const manifest = JSON.parse(
      readFileSync(join(packageRoot, "package.json"), "utf8"),
    ) as Record<string, Record<string, string> | undefined>;

    const declaredIn = [
      "dependencies",
      "peerDependencies",
      "devDependencies",
      "optionalDependencies",
    ].flatMap((field) =>
      Object.entries(manifest[field] ?? {}).flatMap(([name, spec]) =>
        forbidden.some(
          (forbiddenName) =>
            packageNameOf(name) === forbiddenName ||
            spec.includes(forbiddenName),
        )
          ? [`${field}.${name}`]
          : [],
      ),
    );

    const importedIn = collectImportSites().flatMap(
      ({ file, line, specifier }) =>
        forbidden.includes(packageNameOf(specifier))
          ? [`${file}:${line} "${specifier}"`]
          : [],
    );

    expect(declaredIn).toEqual([]);
    expect(importedIn).toEqual([]);
  });

  /**
   * 这一条替掉了 65e8db67 那句 `existsSync("dist/index.js")`。那句钉错了对象:
   * 同一次提交把 files 从 dist 换成 src、把 exports 指向 ./src/*.ts,消费方拿到的
   * 目录里从此没有 dist,也没有任何解析路径会走到它;工作区里那份 dist 只是某次
   * build 的残留,有人跑过就恒绿,跟消费方拿到什么无关。
   *
   * 真正会伤到消费方的是 prepare:带 prepare 的 git 依赖会让 pnpm 在对方机器上
   * fork 一个 `npm install` 去「准备」这个包,把对方的 npm 和本包整张
   * devDependency 图拖上它的安装关键路径(2026-09 agentre-server 四个 job 全红,
   * 见 docs/frontend.md)。所以这里钉两件事:被消费的入口真的发得出去,且没有
   * prepare。
   */
  it("Given agentre-ui is consumed from a Git subdirectory, When the package is inspected, Then it ships its exported entry and no prepare script", () => {
    const manifest = JSON.parse(
      readFileSync(join(packageRoot, "package.json"), "utf8"),
    ) as {
      files: string[];
      scripts: Record<string, string | undefined>;
      exports: Record<string, { default: string }>;
    };
    const entry = manifest.exports["."].default;

    expect(entry).toBe("./src/index.ts");
    expect(existsSync(join(packageRoot, entry))).toBe(true);
    expect(manifest.files).toContain("src");
    expect(manifest.scripts.prepare).toBeUndefined();
  });

  it("Given the engine settings source, When shared-package imports are scanned, Then it is present and has no host-only dependency", () => {
    const engineSources = walkSourceFiles(join(sourceRoot, "engine"));

    expect(engineSources.length).toBeGreaterThan(0);
    const violations = collectImportSites()
      .filter(({ file }) => file.startsWith("src/engine/"))
      .flatMap(({ file, line, specifier }) => {
        const rule = HOST_COUPLING_RULES.find((candidate) =>
          candidate.matches(specifier),
        );
        return rule ? [`${file}:${line} "${specifier}" —— ${rule.label}`] : [];
      });
    expect(violations).toEqual([]);
  });

  it("Given the shared package sources, When imports are scanned, Then no host-only module is referenced", () => {
    const violations = collectImportSites().flatMap(
      ({ file, line, specifier }) => {
        const rule = HOST_COUPLING_RULES.find((candidate) =>
          candidate.matches(specifier),
        );
        return rule ? [`${file}:${line} "${specifier}" —— ${rule.label}`] : [];
      },
    );

    expect(violations).toEqual([]);
  });

  /**
   * peer 还是 dep，判据只有一条：**正确性是否依赖「和宿主是同一个实例」**。
   *
   *   - peer —— 跨实例会静默坏掉的：react/react-dom（hooks dispatcher）、
   *     i18next + react-i18next（宿主持有的实例与 I18nextProvider context）、
   *     radix-ui（`TooltipProvider` 挂在宿主的 chat-panel.tsx，第二份 radix 的
   *     `Tooltip.Root` 找不到它的 context）、sonner（`toast()` 写模块级
   *     ToastState，`<Toaster/>` 挂在宿主 App.tsx，第二份的 toast 谁也看不见）。
   *   - dep —— 纯渲染/纯函数，多一份只是体积：react-markdown / remark-gfm /
   *     rehype-highlight / lucide-react / @iconify/react（离线 IconifyIcon 对象，
   *     不碰共享 registry）/ clsx / tailwind-merge / cva / @xterm/*，以及
   *     @dnd-kit/core + @dnd-kit/sortable（设备排序的 DndContext 与 useSortable 同在包里的
   *     device-sortable-list，宿主从不把自己的 dnd-kit 上下文与它混用；版本范围与两个宿主
   *     自带的那份一致，正常会被去重成一份）。
   *
   * 刻意**不声明**的两个：zustand（全局状态属于宿主，包只收 props/ports）、
   * react-router-dom（跳转是外壳能力，该走 ports 而不是包内 `useNavigate`）。
   * 两者都会被这条守卫拦下——桌面端 hoisting 让它们「碰巧能解析」。
   */
  it("Given the shared package sources, When bare imports are scanned, Then every npm package is declared in package.json", () => {
    const manifest = JSON.parse(
      readFileSync(join(packageRoot, "package.json"), "utf8"),
    ) as Record<string, Record<string, string> | undefined>;
    const declared = new Set([
      ...Object.keys(manifest.dependencies ?? {}),
      ...Object.keys(manifest.peerDependencies ?? {}),
      ...Object.keys(manifest.devDependencies ?? {}),
    ]);

    const violations = collectImportSites().flatMap(
      ({ file, line, specifier }) => {
        if (/^[./]/.test(specifier) || specifier.startsWith("node:")) return [];
        // 宿主耦合由上一条守卫报告，这里不重复计数。
        if (HOST_COUPLING_RULES.some((rule) => rule.matches(specifier)))
          return [];

        const name = packageNameOf(specifier);
        if (declared.has(name)) return [];
        // 未声明的裸依赖在桌面端能解析（提升到 frontend/node_modules 了），
        // 到了 agentre-server 那侧却是 MODULE_NOT_FOUND。
        return [
          `${file}:${line} "${specifier}" —— ${name} 未在 package.json 声明`,
        ];
      },
    );

    expect(violations).toEqual([]);
  });

  it("Given @pierre/diffs is pinned in agentre-ui, When manifest and imports are inspected, Then it is exact 1.7.3 in dependencies and only imported from the lazy pierre-diff module", () => {
    const manifest = JSON.parse(
      readFileSync(join(packageRoot, "package.json"), "utf8"),
    ) as Record<string, Record<string, string> | undefined>;

    expect(manifest.dependencies?.["@pierre/diffs"]).toBe("1.7.3");
    expect(manifest.peerDependencies?.["@pierre/diffs"]).toBeUndefined();

    const pierreImports = collectImportSites().filter(
      ({ specifier }) =>
        specifier === "@pierre/diffs" || specifier.startsWith("@pierre/diffs/"),
    );

    expect(pierreImports.length).toBeGreaterThan(0);
    const nonLazySites = pierreImports.filter(
      ({ file }) =>
        file !== "src/review/pierre-diff.tsx" &&
        !file.endsWith(".test.ts") &&
        !file.endsWith(".test.tsx"),
    );
    expect(nonLazySites).toEqual([]);
  });
});
