import assert from "node:assert/strict";
import { readdirSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";

import { DESKTOP_SUITES, selectDesktopSuites } from "./desktop-suites.mjs";
import { REPO_ROOT } from "./run-context.mjs";

const names = (args) => selectDesktopSuites(args).map((suite) => suite.name);

test("Given the desktop suites, when their specs are compared with tests/ on disk, then every spec file belongs to exactly one suite", () => {
  const onDisk = readdirSync(join(REPO_ROOT, "e2e", "tests")).filter((name) => name.endsWith(".spec.ts"));
  assert.deepEqual(DESKTOP_SUITES.flatMap((suite) => suite.specs).sort(), onDisk.sort());
});

test("Given Playwright arguments, when suites are selected, then a named spec starts only its own app and anything else starts all of them", () => {
  assert.deepEqual(names([]), ["signed-in", "signed-out"]);
  assert.deepEqual(names(["tests/surfaces.spec.ts"]), ["signed-out"]);
  assert.deepEqual(names(["tests/plugins.spec.ts:59", "--headed"]), ["signed-in"]);
  assert.deepEqual(names(["tests/apps.spec.ts", "tests/surfaces.spec.ts"]), ["signed-in", "signed-out"]);
  assert.deepEqual(names(["--grep", "sandbox"]), ["signed-in", "signed-out"]);
});

test("Given a spec name no suite owns, when suites are selected, then it is refused before any app starts", () => {
  assert.throws(() => selectDesktopSuites(["tests/typo.spec.ts"]), /typo\.spec\.ts/);
});
