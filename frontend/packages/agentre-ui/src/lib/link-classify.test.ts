import { describe, expect, it } from "vitest";

import { classifyLink, relativeLinkProbe } from "./link-classify";

const CWD = "/Users/me/proj";

describe("classifyLink", () => {
  describe("URL forms", () => {
    it("when https://… then kind=url, url=original", () => {
      expect(classifyLink("https://example.com/a/b", CWD)).toEqual({
        kind: "url",
        url: "https://example.com/a/b",
      });
    });

    it("when http://… then kind=url", () => {
      expect(classifyLink("http://example.com", CWD)).toMatchObject({
        kind: "url",
        url: "http://example.com",
      });
    });

    it("when www.… then kind=url with http:// prefix added", () => {
      expect(classifyLink("www.example.com", CWD)).toEqual({
        kind: "url",
        url: "http://www.example.com",
      });
    });

    it("when mailto: then kind=url", () => {
      expect(classifyLink("mailto:a@b.com", CWD)).toEqual({
        kind: "url",
        url: "mailto:a@b.com",
      });
    });

    it("when tel: then kind=url", () => {
      expect(classifyLink("tel:+1234", CWD)).toEqual({
        kind: "url",
        url: "tel:+1234",
      });
    });
  });

  describe("Local absolute paths", () => {
    it("Given an encoded non-ASCII absolute path, when classified, then OpenPath receives the decoded filesystem path", () => {
      expect(
        classifyLink("/Users/me/proj/docs/%E6%9C%AC%E5%9C%B0%20E2E.md", CWD),
      ).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/docs/本地 E2E.md",
        pathKind: "file",
        relPath: "docs/本地 E2E.md",
      });
    });

    it("Given a malformed percent escape, when classified, then it remains usable instead of throwing", () => {
      expect(classifyLink("/Users/me/proj/docs/100%.md", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/docs/100%.md",
        pathKind: "file",
        relPath: "docs/100%.md",
      });
    });

    it("when POSIX absolute path inside cwd then kind=local-internal with relPath", () => {
      expect(classifyLink("/Users/me/proj/src/foo.go", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/src/foo.go",
        pathKind: "file",
        relPath: "src/foo.go",
      });
    });

    it("when POSIX absolute path with :line then line is parsed", () => {
      expect(classifyLink("/Users/me/proj/src/foo.go:42", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/src/foo.go",
        pathKind: "file",
        relPath: "src/foo.go",
        line: 42,
      });
    });

    it("when POSIX absolute path with :line:col then both parsed", () => {
      expect(classifyLink("/Users/me/proj/src/foo.go:42:7", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/src/foo.go",
        pathKind: "file",
        relPath: "src/foo.go",
        line: 42,
        col: 7,
      });
    });

    it("when POSIX absolute path outside cwd then kind=local-external", () => {
      expect(classifyLink("/usr/local/bin/agentred", CWD)).toEqual({
        kind: "local-external",
        fullPath: "/usr/local/bin/agentred",
        pathKind: "file",
      });
    });

    it("when POSIX absolute path ends with slash then pathKind=folder", () => {
      expect(classifyLink("/Users/me/proj/docs/", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/docs/",
        pathKind: "folder",
        relPath: "docs/",
      });
    });

    it("when cwd is empty/undefined then absolute path is local-external", () => {
      expect(classifyLink("/Users/me/proj/foo.go", undefined)).toEqual({
        kind: "local-external",
        fullPath: "/Users/me/proj/foo.go",
        pathKind: "file",
      });
    });

    it("when Windows absolute path then kind=local-external (no cwd match)", () => {
      const got = classifyLink("C:\\Users\\x\\foo.go:10", CWD);
      expect(got).toEqual({
        kind: "local-external",
        fullPath: "C:\\Users\\x\\foo.go",
        pathKind: "file",
        line: 10,
      });
    });

    it("Given a Windows absolute path inside a Windows cwd, when classified, then it remains internal with a slash-normalized relPath", () => {
      expect(
        classifyLink("C:\\work\\proj\\src\\foo.go", "C:\\work\\proj"),
      ).toEqual({
        kind: "local-internal",
        fullPath: "C:\\work\\proj\\src\\foo.go",
        pathKind: "file",
        relPath: "src/foo.go",
      });
    });

    it("when href is exactly cwd then relPath is empty", () => {
      expect(classifyLink(CWD, CWD)).toEqual({
        kind: "local-internal",
        fullPath: CWD,
        pathKind: "folder",
        relPath: "",
      });
    });
  });

  describe("file:// protocol", () => {
    it("when file:///path then treated as POSIX absolute", () => {
      expect(classifyLink("file:///Users/me/proj/foo.go", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/foo.go",
        pathKind: "file",
        relPath: "foo.go",
      });
    });

    it("when file:// with URL-encoded chars then decoded", () => {
      expect(classifyLink("file:///Users/me/proj/a%20b.go", CWD)).toMatchObject(
        {
          kind: "local-internal",
          fullPath: "/Users/me/proj/a b.go",
          pathKind: "file",
        },
      );
    });

    it("Given a localhost file URL, when classified, then it resolves as a local absolute path", () => {
      expect(classifyLink("file://localhost/Users/me/proj/a.go", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/a.go",
        pathKind: "file",
        relPath: "a.go",
      });
    });

    it("Given a file URL with a remote authority, when classified, then it is rejected instead of opening a process-relative path", () => {
      expect(classifyLink("file://server/share/a.go", CWD)).toEqual({
        kind: "unknown",
        href: "file://server/share/a.go",
      });
    });
  });

  describe("Relative paths", () => {
    it("Given a cwd, when a relative file carries line and column, then it resolves to an internal absolute target", () => {
      expect(classifyLink("frontend/src/chat.tsx:42:7", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/frontend/src/chat.tsx",
        pathKind: "file",
        relPath: "frontend/src/chat.tsx",
        line: 42,
        col: 7,
      });
    });

    it("Given a relative file with a start-end line range, when classified, then both ends of the range are parsed off the path", () => {
      expect(classifyLink("frontend/src/chat.tsx:311-330", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/frontend/src/chat.tsx",
        pathKind: "file",
        relPath: "frontend/src/chat.tsx",
        line: 311,
        endLine: 330,
      });
    });

    it("Given a relative file with a plain line and column, when classified, then no range end is invented", () => {
      expect(classifyLink("frontend/src/chat.tsx:42:7", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/frontend/src/chat.tsx",
        pathKind: "file",
        relPath: "frontend/src/chat.tsx",
        line: 42,
        col: 7,
      });
    });

    it("Given a colon suffix whose range end is not numeric, when classified, then nothing is split off", () => {
      expect(classifyLink("frontend/src/chat.tsx:311-end", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/frontend/src/chat.tsx:311-end",
        pathKind: "file",
        relPath: "frontend/src/chat.tsx:311-end",
      });
    });

    it("Given a cwd, when a trusted filename is classified, then it resolves from that cwd", () => {
      expect(classifyLink("README.md", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/README.md",
        pathKind: "file",
        relPath: "README.md",
      });
    });

    it("Given a multi-segment relative directory, when classified, then it resolves as an internal folder", () => {
      expect(classifyLink("frontend/src/components", CWD)).toEqual({
        kind: "local-internal",
        fullPath: "/Users/me/proj/frontend/src/components",
        pathKind: "folder",
        relPath: "frontend/src/components",
      });
    });

    it("Given parent traversal, when the resolved target leaves cwd, then it is classified as external", () => {
      expect(classifyLink("../README.md:8", CWD)).toEqual({
        kind: "local-external",
        fullPath: "/Users/me/README.md",
        pathKind: "file",
        line: 8,
      });
    });

    it("Given a Windows cwd, when a slash-separated relative path is classified, then it preserves the native absolute target", () => {
      expect(classifyLink("src/main.go:9", "C:\\work\\proj")).toEqual({
        kind: "local-internal",
        fullPath: "C:\\work\\proj\\src\\main.go",
        pathKind: "file",
        relPath: "src/main.go",
        line: 9,
      });
    });

    it("Given no cwd, when a relative path is classified, then it remains unknown", () => {
      expect(classifyLink("internal/foo.go", undefined)).toEqual({
        kind: "unknown",
        href: "internal/foo.go",
      });
    });
  });

  describe("Home-anchored paths", () => {
    it("Given a ~/ path, when classified, then it stays home-anchored instead of being joined onto cwd", () => {
      expect(classifyLink("~/Code/agentre/foo.ts", CWD)).toEqual({
        kind: "local-external",
        fullPath: "~/Code/agentre/foo.ts",
        pathKind: "file",
      });
    });

    it("Given a ~/ path with a line suffix, when classified, then the suffix is split off the home-anchored path", () => {
      expect(classifyLink("~/foo.go:42:7", CWD)).toEqual({
        kind: "local-external",
        fullPath: "~/foo.go",
        pathKind: "file",
        line: 42,
        col: 7,
      });
    });

    it("Given the home directory itself, when classified, then it is a folder target", () => {
      expect(classifyLink("~/Downloads/", CWD)).toMatchObject({
        kind: "local-external",
        fullPath: "~/Downloads/",
        pathKind: "folder",
      });
      expect(classifyLink("~", CWD)).toMatchObject({
        kind: "local-external",
        fullPath: "~",
        pathKind: "folder",
      });
    });

    it("Given no cwd, when a ~/ path is classified, then it is still a local target", () => {
      expect(classifyLink("~/foo.go", undefined)).toEqual({
        kind: "local-external",
        fullPath: "~/foo.go",
        pathKind: "file",
      });
    });

    it("Given another user's home form, when classified, then it is not treated as home-anchored", () => {
      expect(classifyLink("~alice/notes.md", CWD)).toMatchObject({
        kind: "local-internal",
      });
    });
  });

  describe("Unknown forms", () => {
    it("when href is empty then kind=unknown", () => {
      expect(classifyLink(undefined, CWD)).toEqual({
        kind: "unknown",
        href: "",
      });
    });

    it("when javascript: scheme then kind=unknown", () => {
      // 即使是 well-formed URL prefix，但安全考虑只白名单 http/https/mailto/tel/www
      expect(classifyLink("javascript:alert(1)", CWD)).toEqual({
        kind: "unknown",
        href: "javascript:alert(1)",
      });
    });
  });
});

describe("classifyLink with work roots", () => {
  const PRIMARY = { path: "/repo", name: "repo", primary: true };
  const NESTED = { path: "/repo/.claude/worktrees/x", name: "x" };
  const SIBLING = { path: "/repo-wt", name: "repo-wt" };
  const ROOTS = [PRIMARY, NESTED, SIBLING];

  it("Given a relative path and the AI's directory, When classified, Then it joins onto that directory and belongs to the root containing it", () => {
    expect(
      classifyLink("src/a.ts:3", { cwd: "/repo-wt/pkg", roots: ROOTS }),
    ).toEqual({
      kind: "local-internal",
      fullPath: "/repo-wt/pkg/src/a.ts",
      pathKind: "file",
      relPath: "pkg/src/a.ts",
      root: SIBLING,
      line: 3,
    });
  });

  it("Given an absolute path inside a nested worktree, When classified, Then the deepest root owns it", () => {
    expect(
      classifyLink("/repo/.claude/worktrees/x/a.ts", {
        cwd: "/repo",
        roots: ROOTS,
      }),
    ).toMatchObject({ kind: "local-internal", relPath: "a.ts", root: NESTED });
  });

  it("Given an absolute path outside every root, When classified, Then it is external", () => {
    expect(
      classifyLink("/repo-other/a.ts", { cwd: "/repo", roots: ROOTS }),
    ).toMatchObject({ kind: "local-external", fullPath: "/repo-other/a.ts" });
  });

  it("Given a root itself, When classified, Then it is that root's folder", () => {
    expect(
      classifyLink("/repo-wt", { cwd: "/repo", roots: ROOTS }),
    ).toMatchObject({
      kind: "local-internal",
      relPath: "",
      pathKind: "folder",
      root: SIBLING,
    });
  });

  it("Given a home-anchored path, When classified with roots, Then it stays external", () => {
    expect(
      classifyLink("~/repo/a.ts", { cwd: "/repo", roots: ROOTS }),
    ).toMatchObject({ kind: "local-external", fullPath: "~/repo/a.ts" });
  });

  it("Given Windows roots, When the agent writes a different drive-letter case, Then the root still owns it", () => {
    const root = { path: "C:\\work\\repo-wt", name: "repo-wt" };
    expect(
      classifyLink("c:/work/repo-wt/a.ts", { roots: [root] }),
    ).toMatchObject({ kind: "local-internal", relPath: "a.ts", root });
  });

  it("Given the options form without roots, When classified, Then it equals the plain cwd form", () => {
    for (const href of ["src/a.ts:3", "/Users/me/proj/a.ts", "/elsewhere/a"]) {
      expect(classifyLink(href, { cwd: CWD })).toEqual(classifyLink(href, CWD));
    }
  });
});

describe("relativeLinkProbe", () => {
  const PRIMARY = { path: "/repo", name: "repo", primary: true };
  const WT = { path: "/repo-wt", name: "repo-wt" };
  const ROOTS = [PRIMARY, WT];

  it("Given a relative link when AI cwd is a subdirectory of a root, Then it produces [itemCwd-relative, owningRoot-relative] candidates in order", () => {
    const plan = relativeLinkProbe(".dev-kit/mockups/shots/", {
      cwd: "/repo/.dev-kit/mockups",
      roots: ROOTS,
    });
    expect(plan).not.toBeNull();
    expect(plan?.root).toEqual(PRIMARY);
    expect(plan?.candidates.map((c) => c.relPath)).toEqual([
      ".dev-kit/mockups/.dev-kit/mockups/shots/",
      ".dev-kit/mockups/shots/",
    ]);
    expect(plan?.candidates.map((c) => c.fullPath)).toEqual([
      "/repo/.dev-kit/mockups/.dev-kit/mockups/shots/",
      "/repo/.dev-kit/mockups/shots/",
    ]);
  });

  it("Given a relative link with line suffix inside a worktree subdirectory, Then both candidates stay inside that worktree and keep line info", () => {
    const plan = relativeLinkProbe("docs/spec.md:12-20", {
      cwd: "/repo-wt/frontend",
      roots: ROOTS,
    });
    expect(plan?.root).toEqual(WT);
    expect(plan?.candidates).toEqual([
      expect.objectContaining({
        relPath: "frontend/docs/spec.md",
        fullPath: "/repo-wt/frontend/docs/spec.md",
        line: 12,
        endLine: 20,
      }),
      expect.objectContaining({
        relPath: "docs/spec.md",
        fullPath: "/repo-wt/docs/spec.md",
        line: 12,
        endLine: 20,
      }),
    ]);
  });

  it("Given AI cwd equals the root itself, Then no probe is needed", () => {
    expect(
      relativeLinkProbe("docs/spec.md", { cwd: "/repo", roots: ROOTS }),
    ).toBeNull();
  });

  it("Given an absolute path, URL, or home-anchored link, Then no probe is needed", () => {
    for (const href of [
      "/repo/docs/spec.md",
      "https://example.com",
      "~/notes.md",
      "#section",
    ]) {
      expect(
        relativeLinkProbe(href, { cwd: "/repo/frontend", roots: ROOTS }),
      ).toBeNull();
    }
  });

  it("Given relative path with .. that escapes root from owningRoot, Then no probe is produced", () => {
    expect(
      relativeLinkProbe("../backend/main.go", {
        cwd: "/repo/frontend",
        roots: ROOTS,
      }),
    ).toBeNull();
  });
});
