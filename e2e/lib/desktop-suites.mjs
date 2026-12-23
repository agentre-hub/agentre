import { basename } from "node:path";

// Each suite gets its own app process and fresh storage. Whether the desktop starts signed in is
// fixed at its first launch: bundled plugins are only created there while signed out, and a
// signed-in desktop takes them from its account instead.
export const DESKTOP_SUITES = [
  {
    name: "signed-in",
    signedIn: true,
    specs: [
      "desktop.spec.ts",
      "review.spec.ts",
      "sync-client.spec.ts",
      "remote-peer.spec.ts",
      "plugins.spec.ts",
      "apps.spec.ts",
    ],
  },
  { name: "signed-out", signedIn: false, specs: ["surfaces.spec.ts"] },
];

/** The suites that own the specs named in the Playwright arguments; all of them when none is named. */
export function selectDesktopSuites(playwrightArgs) {
  const named = playwrightArgs
    .map((arg) => basename(arg).match(/^[\w-]+\.spec\.ts(?=$|:)/)?.[0])
    .filter(Boolean);
  if (named.length === 0) return DESKTOP_SUITES;
  for (const spec of named) {
    if (!DESKTOP_SUITES.some((suite) => suite.specs.includes(spec))) {
      throw new Error(`${spec} belongs to no desktop suite; see e2e/lib/desktop-suites.mjs`);
    }
  }
  return DESKTOP_SUITES.filter((suite) => suite.specs.some((spec) => named.includes(spec)));
}
