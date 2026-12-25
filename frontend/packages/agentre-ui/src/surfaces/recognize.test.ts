import { describe, expect, it } from "vitest";

import {
  SurfaceRegistry,
  recognizeSurfaces,
  type SurfacePluginInput,
  type SurfaceSegment,
} from "./registry";

interface DemoRef {
  readonly label: string;
}

function reconstruct(segments: ReadonlyArray<SurfaceSegment<unknown>>): string {
  return segments
    .map((seg) => (seg.kind === "text" ? seg.text : seg.source))
    .join("");
}

function makeRegistry(
  plugins: ReadonlyArray<SurfacePluginInput<DemoRef>>,
): SurfaceRegistry<DemoRef> {
  return SurfaceRegistry.fromPlugins(plugins);
}

const DEMO_TAG_PLUGIN: SurfacePluginInput<DemoRef> = {
  pluginKey: "plugin.demo-tag",
  version: "1.0.0",
  entryHash: "sha256:demo-tag",
  enabled: true,
  claims: [{ placement: "tag", name: "demo" }],
  ref: { label: "Demo Tag" },
};

const CHART_FENCE_PLUGIN: SurfacePluginInput<DemoRef> = {
  pluginKey: "plugin.chart-x",
  version: "2.1.0",
  entryHash: "sha256:chart-x",
  enabled: true,
  claims: [{ placement: "fence", name: "Chart-X" }],
  ref: { label: "Chart X" },
};

const SECOND_TAG_PLUGIN: SurfacePluginInput<DemoRef> = {
  pluginKey: "plugin.widget-a",
  version: "1.2.0",
  entryHash: "sha256:widget-a",
  enabled: true,
  claims: [{ placement: "tag", name: "chart-x" }],
  ref: { label: "Widget A" },
};

describe("SurfaceRegistry", () => {
  it("Given enabled and disabled plugins, When building a registry, Then only enabled plugins are registered with opaque refs", () => {
    const disabled: SurfacePluginInput<DemoRef> = {
      pluginKey: "plugin.disabled",
      version: "0.1.0",
      entryHash: "sha256:disabled",
      enabled: false,
      claims: [
        { placement: "tag", name: "hidden" },
        { placement: "fence", name: "hidden-lang" },
      ],
      ref: { label: "Disabled" },
    };

    const registry = makeRegistry([
      DEMO_TAG_PLUGIN,
      CHART_FENCE_PLUGIN,
      disabled,
    ]);

    expect(registry.isEmpty).toBe(false);
    expect(registry.size).toBe(2);
    expect(registry.get("tag", "demo")).toEqual({
      pluginKey: "plugin.demo-tag",
      version: "1.0.0",
      entryHash: "sha256:demo-tag",
      ref: { label: "Demo Tag" },
    });
    expect(registry.get("fence", "chart-x")).toEqual({
      pluginKey: "plugin.chart-x",
      version: "2.1.0",
      entryHash: "sha256:chart-x",
      ref: { label: "Chart X" },
    });
    expect(registry.get("fence", "CHART-X")?.pluginKey).toBe("plugin.chart-x");
    expect(registry.get("fence", "Chart-X")?.pluginKey).toBe("plugin.chart-x");
    expect(registry.get("tag", "DEMO")).toBeUndefined();
    expect(registry.get("tag", "hidden")).toBeUndefined();
    expect(registry.get("fence", "hidden-lang")).toBeUndefined();
  });

  it("Given tag names at and outside [a-z][a-z0-9-]{0,31}, When building a registry, Then only valid lowercase tag names are accepted", () => {
    const maxLenTag = "a" + "b0-".repeat(10) + "z"; // 32 chars
    const tooLongTag = maxLenTag + "x"; // 33 chars

    const registry = makeRegistry([
      {
        pluginKey: "plugin.names",
        version: "1.0.0",
        entryHash: "sha256:names",
        enabled: true,
        claims: [
          { placement: "tag", name: "a" },
          { placement: "tag", name: maxLenTag },
          { placement: "tag", name: tooLongTag },
          { placement: "tag", name: "Upper" },
          { placement: "tag", name: "1digit" },
          { placement: "tag", name: "has_underscore" },
          { placement: "tag", name: "-leading-dash" },
          { placement: "tag", name: "" },
          { placement: "fence", name: "   " },
          { placement: "fence", name: "has space" },
        ],
        ref: { label: "Names" },
      },
    ]);

    expect(registry.has("tag", "a")).toBe(true);
    expect(registry.has("tag", maxLenTag)).toBe(true);
    expect(registry.has("tag", tooLongTag)).toBe(false);
    expect(registry.has("tag", "Upper")).toBe(false);
    expect(registry.has("tag", "1digit")).toBe(false);
    expect(registry.has("tag", "has_underscore")).toBe(false);
    expect(registry.has("tag", "-leading-dash")).toBe(false);
    expect(registry.size).toBe(2);
  });

  it("Given an empty registry, When recognizeSurfaces runs, Then the text is returned untouched as one text segment", () => {
    const empty = SurfaceRegistry.empty();
    const text = "Hello\n<demo>body</demo>\n```chart-x\nA -> B\n```";

    const segments = recognizeSurfaces(text, empty, { streaming: false });
    expect(segments).toEqual([{ kind: "text", text }]);
    expect(reconstruct(segments)).toBe(text);

    expect(recognizeSurfaces("", empty, { streaming: false })).toEqual([]);
  });

  it("Given duplicate claims or unknown placements, When building a registry, Then first enabled plugin wins and unknown placements are ignored", () => {
    const second: SurfacePluginInput<DemoRef> = {
      pluginKey: "plugin.demo-second",
      version: "2.0.0",
      entryHash: "sha256:second",
      enabled: true,
      claims: [
        { placement: "tag", name: "demo" },
        { placement: "unknown" as "tag", name: "ignored" },
      ],
      ref: { label: "Second" },
    };

    const registry = makeRegistry([DEMO_TAG_PLUGIN, second]);
    expect(registry.size).toBe(1);
    expect(registry.get("tag", "demo")?.pluginKey).toBe("plugin.demo-tag");
    expect(registry.entries()).toHaveLength(1);
  });
});

describe("recognizeSurfaces — tags", () => {
  const registry = makeRegistry([DEMO_TAG_PLUGIN]);

  it("Given a basic line-start tag with surrounding prose, When recognized, Then segments preserve exact bytes and source equals content", () => {
    const text = 'Before\n\n<demo title="hi">\nbody\n</demo>\n\nAfter';
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(segments).toEqual([
      { kind: "text", text: "Before\n\n" },
      {
        kind: "surface",
        placement: "tag",
        name: "demo",
        index: 0,
        source: '<demo title="hi">\nbody\n</demo>',
        content: '<demo title="hi">\nbody\n</demo>',
        complete: true,
        plugin: registry.get("tag", "demo"),
      },
      { kind: "text", text: "\n\nAfter" },
    ]);
    expect(reconstruct(segments)).toBe(text);
  });

  it("Given CRLF line endings, When tags and fences are recognized, Then exact CRLF bytes are preserved in source", () => {
    const dual = makeRegistry([DEMO_TAG_PLUGIN, CHART_FENCE_PLUGIN]);
    const text =
      "Intro\r\n\r\n<demo>\r\nline1\r\nline2\r\n</demo>\r\n\r\n```chart-x\r\nA -> B\r\nC -> D\r\n```\r\nOutro";
    const segments = recognizeSurfaces(text, dual, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces).toHaveLength(2);
    expect(surfaces[0]).toMatchObject({
      placement: "tag",
      name: "demo",
      index: 0,
      source: "<demo>\r\nline1\r\nline2\r\n</demo>",
      content: "<demo>\r\nline1\r\nline2\r\n</demo>",
      complete: true,
    });
    expect(surfaces[1]).toMatchObject({
      placement: "fence",
      name: "chart-x",
      index: 0,
      source: "```chart-x\r\nA -> B\r\nC -> D\r\n```",
      content: "A -> B\nC -> D",
      complete: true,
    });
  });

  it("Given tags inside fenced code, inline code (single and multi-backtick), or indented code, When recognized, Then none of them are recognised", () => {
    const text = [
      "Fenced backtick:",
      "```html",
      "<demo>in backtick fence</demo>",
      "```",
      "",
      "Fenced tilde:",
      "~~~xml",
      "<demo>in tilde fence</demo>",
      "~~~",
      "",
      "Single inline: `<demo>inline</demo>` and multi: `` `<demo>multi</demo>` `` and triple: ```<demo>triple</demo>```.",
      "",
      "Indented with 4 spaces:",
      "",
      "    <demo>indented spaces</demo>",
      "",
      "Indented with tab:",
      "",
      "\t<demo>indented tab</demo>",
      "",
      "Multi-line indented:",
      "",
      "    first line",
      "    <demo>second indented line</demo>",
    ].join("\n");

    const segments = recognizeSurfaces(text, registry, { streaming: false });
    expect(segments).toEqual([{ kind: "text", text }]);
    expect(reconstruct(segments)).toBe(text);
  });

  it("Given stray unmatched backticks in separate paragraphs or right before a fence, When a real tag appears, Then the tag is still recognised while multi-line inline code still hides tags", () => {
    const text = [
      "Stray ` backtick.",
      "",
      "<demo>real-1</demo>",
      "",
      "Another ` stray and <demo>real-2</demo>",
      "```html",
      "stray ` inside fence",
      "```",
      "",
      "See ``multi-line",
      "<demo>inside multi-line code</demo>",
      "inline code`` here.",
    ].join("\n");
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces.map((s) => s.source)).toEqual([
      "<demo>real-1</demo>",
      "<demo>real-2</demo>",
    ]);
  });

  it("Given multi-line opening attributes, closing tag whitespace, and a second tag on the closing line, When recognized, Then all tags are recognised in order", () => {
    const text = [
      "<demo",
      '  title="Hello"',
      '  expr="a > b"',
      ">",
      "body",
      "</demo > <demo>second</demo>",
      "",
      "-     <demo>indented code in list item</demo>",
    ].join("\n");
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces).toHaveLength(2);
    expect(surfaces[0]).toMatchObject({
      index: 0,
      source: '<demo\n  title="Hello"\n  expr="a > b"\n>\nbody\n</demo >',
      complete: true,
    });
    expect(surfaces[1]).toMatchObject({
      index: 1,
      source: "<demo>second</demo>",
      complete: true,
    });
  });

  it("Given an opening tag at line start with optional leading spaces (0-3), When unclosed, Then it is recognised with complete=false", () => {
    for (const streaming of [true, false]) {
      const text = 'Before\n  <demo title="x">\nstill writing';
      const segments = recognizeSurfaces(text, registry, { streaming });

      expect(reconstruct(segments)).toBe(text);
      expect(segments).toEqual([
        { kind: "text", text: "Before\n  " },
        {
          kind: "surface",
          placement: "tag",
          name: "demo",
          index: 0,
          source: '<demo title="x">\nstill writing',
          content: '<demo title="x">\nstill writing',
          complete: false,
          plugin: registry.get("tag", "demo"),
        },
      ]);
    }
  });

  it("Given an opening tag mid-line, When a matching close follows outside code, Then it is recognised", () => {
    const text = "See <demo>inline body</demo> and <demo>\nmulti\n</demo> end.";
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces).toHaveLength(2);
    expect(surfaces[0]).toMatchObject({
      name: "demo",
      index: 0,
      source: "<demo>inline body</demo>",
      complete: true,
    });
    expect(surfaces[1]).toMatchObject({
      name: "demo",
      index: 1,
      source: "<demo>\nmulti\n</demo>",
      complete: true,
    });
  });

  it("Given a mid-line opening tag whose only closing tag is inside code or missing, When recognized, Then it never swallows following text", () => {
    const cases = [
      "Mention <demo> in prose.\nFollowing paragraph stays text.",
      "Mention <demo> and close in inline code `</demo>`.\nAfter.",
      "Mention <demo> and close in fence:\n\n```html\n</demo>\n```\nAfter.",
      "Mention <demo> and close in indented code:\n\n    </demo>\n\nAfter.",
    ];

    for (const text of cases) {
      const segments = recognizeSurfaces(text, registry, { streaming: false });
      expect(segments).toEqual([{ kind: "text", text }]);
      expect(reconstruct(segments)).toBe(text);
    }
  });

  it("Given a prose mention of <demo> before a real line-start <demo> block, When recognized, Then prose is preserved and only the real block is a surface", () => {
    const text =
      'Use <demo> to render a widget:\n\n<demo title="real">\nhello\n</demo>';
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    expect(segments).toEqual([
      { kind: "text", text: "Use <demo> to render a widget:\n\n" },
      {
        kind: "surface",
        placement: "tag",
        name: "demo",
        index: 0,
        source: '<demo title="real">\nhello\n</demo>',
        content: '<demo title="real">\nhello\n</demo>',
        complete: true,
        plugin: registry.get("tag", "demo"),
      },
    ]);
  });

  it("Given tag names with extra identifier chars like <demos> or <demo-2>, When recognized, Then they do not match <demo>", () => {
    const text =
      "<demos>a</demos>\n<demo2>b</demo2>\n<demo-extra>c</demo-extra>\n<Demo>d</Demo>";
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(segments).toEqual([{ kind: "text", text }]);
  });

  it("Given a half-written opening tag at the end of streaming text, When streaming is true, Then it is treated as streaming surface and not flashed as text", () => {
    const cases = [
      "Before\n<demo ti",
      'Before\n<demo title="partial',
      "Before\n<demo",
      "Before\n<demo /",
      "Before\n<demo/",
    ];

    for (const text of cases) {
      const segments = recognizeSurfaces(text, registry, { streaming: true });
      expect(reconstruct(segments)).toBe(text);
      expect(segments).toEqual([
        { kind: "text", text: "Before\n" },
        {
          kind: "surface",
          placement: "tag",
          name: "demo",
          index: 0,
          source: text.slice("Before\n".length),
          content: text.slice("Before\n".length),
          complete: false,
          plugin: registry.get("tag", "demo"),
        },
      ]);
    }

    // Bare "<demo" at EOF without delimiter is NOT matched when streaming=false.
    const bareDone = "Before\n<demo";
    expect(recognizeSurfaces(bareDone, registry, { streaming: false })).toEqual(
      [{ kind: "text", text: bareDone }],
    );
  });

  it("Given an unmatched backtick run in the last still-open paragraph while streaming, When a tag follows it, Then it stays text until the run closes, the paragraph ends, or streaming ends", () => {
    // 单反引号与双反引号（含内部单反引号）未闭合时，行内标签不得先闪现再消失。
    const streamingSuppressed = [
      "use `<demo />",
      "use `<demo>hi</demo>",
      "use ``<demo />",
      "use `` `<demo />` ",
      "use `a` and ``<demo>hi</demo>",
      "use `<demo />\n",
      "use `<demo />\r\n",
      "use `\n<demo>hi</demo>",
      "use `\r\n<demo />",
      'use ``\r\n<demo title="x">',
    ];

    for (const text of streamingSuppressed) {
      const segs = recognizeSurfaces(text, registry, { streaming: true });
      expect(segs, `streaming=true for ${JSON.stringify(text)}`).toEqual([
        { kind: "text", text },
      ]);
      expect(reconstruct(segs)).toBe(text);
    }

    // 补上闭合反引号后仍是普通代码文本，全程无闪现。
    for (const closed of ["use `<demo />`", "use ``<demo />``"]) {
      const segs = recognizeSurfaces(closed, registry, { streaming: true });
      expect(segs).toEqual([{ kind: "text", text: closed }]);
    }

    // 段落被空行（LF / CRLF）结束或 streaming=false 后，未配对反引号退回字面量，标签照常识别。
    const resolvedByParagraphEnd = [
      "use `<demo />\n\n",
      "use `<demo />\n\nnext",
      "use ``<demo />\n\nnext",
      "use `<demo />\r\n\r\n",
      "use `\n<demo>hi</demo>\n\n",
    ];
    for (const text of resolvedByParagraphEnd) {
      const segs = recognizeSurfaces(text, registry, { streaming: true });
      expect(reconstruct(segs)).toBe(text);
      expect(segs.filter((s) => s.kind === "surface")).toHaveLength(1);
    }

    const resolvedWhenDone = [
      "use `<demo />",
      "use `<demo>hi</demo>",
      "use ``<demo />",
      "use `\r\n<demo />",
      "use ``\r\n<demo>hi</demo>",
    ];
    for (const text of resolvedWhenDone) {
      const segs = recognizeSurfaces(text, registry, { streaming: false });
      expect(reconstruct(segs)).toBe(text);
      expect(segs.filter((s) => s.kind === "surface")).toHaveLength(1);
    }

    // 行首标签若未处于同一段落早先的未闭合反引号之后，保持原有行为：
    // (1) 前一段的孤立反引号不影响新段落的行首标签；
    const afterPrevPara = "stray `\n\n<demo>hi";
    const afterPrevSegs = recognizeSurfaces(afterPrevPara, registry, {
      streaming: true,
    });
    expect(reconstruct(afterPrevSegs)).toBe(afterPrevPara);
    expect(afterPrevSegs.filter((s) => s.kind === "surface")).toMatchObject([
      { source: "<demo>hi", complete: false },
    ]);

    // (2) 行首标签自身正文里的未闭合反引号不影响该标签的识别；
    const tickInsideTag = "<demo>\nit's a `test";
    const tickInsideSegs = recognizeSurfaces(tickInsideTag, registry, {
      streaming: true,
    });
    expect(reconstruct(tickInsideSegs)).toBe(tickInsideTag);
    expect(tickInsideSegs).toMatchObject([
      { kind: "surface", source: tickInsideTag, complete: false },
    ]);

    // (3) 已闭合标签内部的孤立反引号不泄漏到紧随其后的下一个标签。
    const afterClosedTag = "<demo>\na ` b\n</demo>\n<demo>second";
    const afterClosedSegs = recognizeSurfaces(afterClosedTag, registry, {
      streaming: true,
    });
    expect(reconstruct(afterClosedSegs)).toBe(afterClosedTag);
    expect(afterClosedSegs.filter((s) => s.kind === "surface")).toMatchObject([
      { index: 0, source: "<demo>\na ` b\n</demo>", complete: true },
      { index: 1, source: "<demo>second", complete: false },
    ]);
  });

  it("Given self-closing tags at line start and mid-line including quoted slashes/angles, When recognized, Then they complete cleanly", () => {
    const text = '<demo />\nInline <demo title="a/b > c"/> after\n<demo/>';
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces).toHaveLength(3);
    expect(surfaces[0]).toMatchObject({
      index: 0,
      source: "<demo />",
      content: "<demo />",
      complete: true,
    });
    expect(surfaces[1]).toMatchObject({
      index: 1,
      source: '<demo title="a/b > c"/>',
      content: '<demo title="a/b > c"/>',
      complete: true,
    });
    expect(surfaces[2]).toMatchObject({
      index: 2,
      source: "<demo/>",
      content: "<demo/>",
      complete: true,
    });
  });
});

describe("recognizeSurfaces — fences", () => {
  const registry = makeRegistry([CHART_FENCE_PLUGIN]);

  it("Given tilde fences and fences longer than three backticks, When recognized, Then both produce complete fence surfaces with inner code as content", () => {
    const text = [
      "~~~chart-x",
      "A -> B",
      "~~~",
      "",
      "````CHART-X",
      "```inner",
      "not closing",
      "```",
      "````",
    ].join("\n");

    const segments = recognizeSurfaces(text, registry, { streaming: false });
    expect(reconstruct(segments)).toBe(text);
    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces).toHaveLength(2);
    expect(surfaces[0]).toMatchObject({
      placement: "fence",
      name: "chart-x",
      index: 0,
      content: "A -> B",
      complete: true,
    });
    expect(surfaces[1]).toMatchObject({
      placement: "fence",
      name: "chart-x",
      index: 1,
      content: "```inner\nnot closing\n```",
      complete: true,
    });
  });

  it("Given a fence whose closing marker is shorter or mismatched or has trailing words, When recognized, Then it does not close early", () => {
    const unclosed = "````chart-x\nA -> B\n```\nC -> D";
    const segsUnclosed = recognizeSurfaces(unclosed, registry, {
      streaming: true,
    });
    expect(reconstruct(segsUnclosed)).toBe(unclosed);
    expect(segsUnclosed).toHaveLength(1);
    expect(segsUnclosed[0]).toMatchObject({
      kind: "surface",
      placement: "fence",
      name: "chart-x",
      content: "A -> B\n```\nC -> D",
      complete: false,
    });

    const trailingText =
      "```chart-x\nA -> B\n``` still inside\n~~~\nC -> D\n```   \t";
    const segsClosed = recognizeSurfaces(trailingText, registry, {
      streaming: false,
    });
    expect(reconstruct(segsClosed)).toBe(trailingText);
    expect(segsClosed).toHaveLength(1);
    expect(segsClosed[0]).toMatchObject({
      kind: "surface",
      placement: "fence",
      name: "chart-x",
      content: "A -> B\n``` still inside\n~~~\nC -> D",
      complete: true,
    });
  });

  it("Given a fence info string with extra words after the language, When recognized, Then the first word matches case-insensitively", () => {
    const text = '```  Chart-X title="Flow" linenos\nA -> B\n```';
    const segments = recognizeSurfaces(text, registry, { streaming: false });

    expect(reconstruct(segments)).toBe(text);
    expect(segments).toHaveLength(1);
    expect(segments[0]).toMatchObject({
      kind: "surface",
      placement: "fence",
      name: "chart-x",
      content: "A -> B",
      complete: true,
    });

    // CommonMark §4.5: backtick fence info string cannot contain backticks.
    const inlineTicks = "```chart-x `not-a-fence`";
    expect(
      recognizeSurfaces(inlineTicks, registry, { streaming: false }),
    ).toEqual([{ kind: "text", text: inlineTicks }]);
  });

  it("Given fences inside list items (bullet, 4-space ordered, nested, and same-line), When recognized, Then they keep normal fence behaviour", () => {
    const dual = makeRegistry([DEMO_TAG_PLUGIN, CHART_FENCE_PLUGIN]);
    const text = [
      "- Bullet item:",
      "  ```chart-x",
      "  A -> B",
      "    B -> C",
      "  ```",
      "",
      "10. Ordered item with 4-space indent:",
      "    ```chart-x",
      "    X -> Y",
      "    ```",
      "",
      "- Outer",
      "  - Inner:",
      "    ```html",
      "    <demo>shielded inside list fence</demo>",
      "    ```",
      "",
      "- ```chart-x",
      "  P -> Q",
      "  ```",
    ].join("\n");

    const segments = recognizeSurfaces(text, dual, { streaming: false });
    expect(reconstruct(segments)).toBe(text);

    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(surfaces).toHaveLength(3);
    expect(surfaces[0]).toMatchObject({
      placement: "fence",
      name: "chart-x",
      index: 0,
      content: "A -> B\n  B -> C",
      complete: true,
    });
    expect(surfaces[1]).toMatchObject({
      placement: "fence",
      name: "chart-x",
      index: 1,
      content: "X -> Y",
      complete: true,
    });
    expect(surfaces[2]).toMatchObject({
      placement: "fence",
      name: "chart-x",
      index: 2,
      content: "P -> Q",
      complete: true,
    });
  });
});

describe("recognizeSurfaces — multiple & interleaved plugins", () => {
  it("Given two plugins interleaved across tags and fences (including same name in different placements), When recognized, Then indices are tracked per placement+name and fences inside tags stay inside the tag", () => {
    const registry = makeRegistry([
      DEMO_TAG_PLUGIN,
      CHART_FENCE_PLUGIN,
      SECOND_TAG_PLUGIN,
    ]);

    const text = [
      "<demo>",
      "```chart-x",
      "inside demo tag",
      "```",
      "</demo>",
      "",
      "```chart-x",
      "outer 0",
      "```",
      "",
      "<chart-x>tag 0</chart-x>",
      "",
      "<demo>second demo</demo>",
      "",
      "```CHART-X",
      "outer 1",
      "```",
      "",
      "<chart-x />",
    ].join("\n");

    const segments = recognizeSurfaces(text, registry, { streaming: false });
    expect(reconstruct(segments)).toBe(text);

    const surfaces = segments.filter((s) => s.kind === "surface");
    expect(
      surfaces.map((s) => ({
        placement: s.placement,
        name: s.name,
        index: s.index,
        pluginKey: s.plugin.pluginKey,
        complete: s.complete,
      })),
    ).toEqual([
      {
        placement: "tag",
        name: "demo",
        index: 0,
        pluginKey: "plugin.demo-tag",
        complete: true,
      },
      {
        placement: "fence",
        name: "chart-x",
        index: 0,
        pluginKey: "plugin.chart-x",
        complete: true,
      },
      {
        placement: "tag",
        name: "chart-x",
        index: 0,
        pluginKey: "plugin.widget-a",
        complete: true,
      },
      {
        placement: "tag",
        name: "demo",
        index: 1,
        pluginKey: "plugin.demo-tag",
        complete: true,
      },
      {
        placement: "fence",
        name: "chart-x",
        index: 1,
        pluginKey: "plugin.chart-x",
        complete: true,
      },
      {
        placement: "tag",
        name: "chart-x",
        index: 1,
        pluginKey: "plugin.widget-a",
        complete: true,
      },
    ]);
  });
});

describe("recognizeSurfaces — linear time on 200 KB inputs", () => {
  const registry = makeRegistry([DEMO_TAG_PLUGIN, CHART_FENCE_PLUGIN]);

  it("Given a 200 KB mixed document, When recognized, Then total work scales linearly within a generous bound", () => {
    const chunk =
      "Prose with `<demo>code</demo>` and mention <demo>.\n<demo>item</demo>\n```chart-x\nA -> B\n```\n";
    const small = chunk.repeat(Math.ceil(20_000 / chunk.length));
    const large = chunk.repeat(Math.ceil(200_000 / chunk.length));
    expect(large.length).toBeGreaterThanOrEqual(200_000);

    const smallStats = { steps: 0 };
    const largeStats = { steps: 0 };
    const smallSegs = recognizeSurfaces(small, registry, {
      streaming: false,
      stats: smallStats,
    });
    const largeSegs = recognizeSurfaces(large, registry, {
      streaming: false,
      stats: largeStats,
    });

    expect(reconstruct(smallSegs)).toBe(small);
    expect(reconstruct(largeSegs)).toBe(large);
    expect(largeStats.steps).toBeGreaterThan(0);
    expect(largeStats.steps).toBeLessThan(large.length * 20);
    // 10x input should stay well below 15x work (quadratic would be ~100x).
    expect(largeStats.steps / smallStats.steps).toBeLessThan(15);
  });

  it("Given a 200 KB adversarial input with unclosed mid-line tags, unmatched backticks, and quotes, When recognized, Then work remains strictly linear", () => {
    const buildAdversarial = (targetBytes: number): string => {
      const parts: string[] = [];
      let len = 0;
      let i = 0;
      while (len < targetBytes) {
        const ticks = "`".repeat((i % 7) + 1);
        const piece = `prose <demo attr="${i} ${ticks} mid <demo x `;
        parts.push(piece);
        len += piece.length;
        i += 1;
      }
      return parts.join("");
    };

    const small = buildAdversarial(20_000);
    const large = buildAdversarial(200_000);
    expect(large.length).toBeGreaterThanOrEqual(200_000);

    const smallStats = { steps: 0 };
    const largeStats = { steps: 0 };

    const smallSegs = recognizeSurfaces(small, registry, {
      streaming: true,
      stats: smallStats,
    });
    const largeSegs = recognizeSurfaces(large, registry, {
      streaming: true,
      stats: largeStats,
    });

    expect(reconstruct(smallSegs)).toBe(small);
    expect(reconstruct(largeSegs)).toBe(large);
    expect(largeSegs).toEqual([{ kind: "text", text: large }]);
    expect(largeStats.steps).toBeGreaterThan(0);
    expect(largeStats.steps).toBeLessThan(large.length * 20);
    expect(largeStats.steps / smallStats.steps).toBeLessThan(15);
  });
});
