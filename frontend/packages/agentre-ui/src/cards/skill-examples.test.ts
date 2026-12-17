import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { parseReply, validateCard } from "simple-intelligent-ui";
import { describe, expect, it } from "vitest";

const MAX_SKILL_BYTES = 6 * 1024;

function locateSkillMd(): string {
  const candidates = [
    resolve(
      process.cwd(),
      "../../../internal/pkg/ctlskill/assets/plugin/skills/agentre-visualize/SKILL.md",
    ),
    resolve(
      process.cwd(),
      "../internal/pkg/ctlskill/assets/plugin/skills/agentre-visualize/SKILL.md",
    ),
    resolve(
      process.cwd(),
      "internal/pkg/ctlskill/assets/plugin/skills/agentre-visualize/SKILL.md",
    ),
  ];
  const found = candidates.find((p) => existsSync(p));
  if (!found) {
    throw new Error("agentre-visualize/SKILL.md not found from workspace root");
  }
  return found;
}

describe("agentre-visualize SKILL.md — 卡片示例校验", () => {
  it("stays within 6 KB and every <card> example parses and passes formula audit with zero issues", () => {
    const content = readFileSync(locateSkillMd(), "utf8");
    expect(Buffer.byteLength(content, "utf8")).toBeLessThanOrEqual(
      MAX_SKILL_BYTES,
    );

    // 只抽取围栏代码示例中的 <card>…</card>（跳过正文行内反引号里的语法占位模板）。
    const fencedBlocks =
      content
        .match(/```[a-z]*\n([\s\S]*?)\n```/g)
        ?.map((block) =>
          block.replace(/^```[a-z]*\n/, "").replace(/\n```$/, ""),
        ) ?? [];
    const examples = fencedBlocks.filter((block) =>
      /<card[\s\S]*?<\/card>/.test(block),
    );
    expect(examples.length).toBeGreaterThanOrEqual(3);

    for (const [idx, example] of examples.entries()) {
      const parsed = parseReply(example);
      expect(parsed.issues, `example #${idx + 1} parse issues`).toEqual([]);
      const cards = parsed.segments.filter((seg) => seg.type === "card");
      expect(cards, `example #${idx + 1} card segment count`).toHaveLength(1);
      const cardSeg = cards[0]!;
      expect(cardSeg.closed, `example #${idx + 1} closed`).toBe(true);
      expect(
        cardSeg.interactionBroken,
        `example #${idx + 1} interactionBroken`,
      ).toBeFalsy();
      const validation = validateCard(cardSeg.card);
      expect(
        validation.ok ? [] : [validation.error],
        `example #${idx + 1} validateCard`,
      ).toEqual([]);
    }
  });
});
