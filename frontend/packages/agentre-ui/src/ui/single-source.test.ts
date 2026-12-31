import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

/**
 * 「只剩一份」的机械证明。
 *
 * 最容易倒退的不是代码写错，而是**又多出一份**：两份同时存在
 * 时一切正常，等有人改了其中一份才分叉，而那时谁都不知道该改哪份。所以这里不测
 * 行为，只测「engine/ 下没有第二份、引用都指向共用那份」。
 *
 * 判「引没引私有副本」必须**把相对路径解析成绝对路径再比**，不能看路径长相：
 * `../ui/dialog` 这同样的字面量，在 engine/ 顶层指共用那份，在更深一层的目录里指的是
 * engine/ui/。
 */
const packageRoot = [
  resolve(process.cwd(), "packages/agentre-ui"),
  resolve(process.cwd()),
].find((candidate) => existsSync(join(candidate, "src/ui")));

if (!packageRoot) {
  throw new Error("package root not found from either workspace root");
}

/**
 * 不许在 `src/engine/ui/` 下有第二份实现的全部原语。
 *
 * re-export 壳也算：「壳」和「下一份副本」在守卫眼里长得一样。
 */
const MERGED = [
  "alert",
  "badge",
  "button",
  "checkbox",
  "dialog",
  "dropdown-menu",
  "field",
  "input",
  "popover",
  "radio-group",
  "select",
  "switch",
  "table",
] as const;

/** 私有副本会落脚的绝对路径（无扩展名）。 */
const RETIRED = MERGED.map((name) => join(packageRoot, "src/engine/ui", name));

/** engine/ 下所有 .ts / .tsx 源文件。 */
function engineSources(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...engineSources(full));
      continue;
    }
    if (/\.tsx?$/.test(entry.name)) out.push(full);
  }
  return out;
}

// 刻意不写成带 from 的正则：boundary.test.ts 用文本扫描找模块说明符，那种形状
// 会让它把这里的正则本身当成一处 import 报出来（见 hooks 那份守卫里的同一条）。
const UI_SPECIFIER = /["']([^"']*\/ui\/[^"']*)["']/;

describe("引擎私拷只剩一份", () => {
  it("engine/ui/ 这个目录本身已经不存在", () => {
    // 逐个文件断言拦不住「换个名字再来一份」：目录在，下一份私拷就有地方落脚。
    expect(existsSync(join(packageRoot, "src/engine/ui"))).toBe(false);
  });

  it.each(MERGED)("engine/ui/%s.tsx 已经不存在", (name) => {
    expect(existsSync(join(packageRoot, `src/engine/ui/${name}.tsx`))).toBe(
      false,
    );
  });

  it("engine/ 下没有任何一处还引着那三个私有副本", () => {
    const stale = engineSources(join(packageRoot, "src/engine"))
      .flatMap((file) =>
        readFileSync(file, "utf8")
          .split("\n")
          .flatMap((line) => {
            const match = UI_SPECIFIER.exec(line);
            if (!match || !match[1].startsWith(".")) return [];
            const target = resolve(dirname(file), match[1]);
            return RETIRED.includes(target)
              ? [`${relative(packageRoot, file)} -> ${match[1]}`]
              : [];
          }),
      )
      .sort();

    expect(stale).toEqual([]);
  });

  it.each(MERGED)("共用那份从包的公开出口出得去（%s）", (name) => {
    // 宿主拿不到就只能自己留一份。
    // 折叠空白再找：有的是多行 export 块，按行匹配会漏判。
    const barrel = readFileSync(
      join(packageRoot, "src/index.ts"),
      "utf8",
    ).replace(/\s+/g, " ");

    expect(barrel).toContain(`} from "./ui/${name}";`);
  });
});
