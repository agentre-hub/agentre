import { defineConfig, devices } from "@playwright/test";

const baseURL = process.env.AGENTRE_ISOLATION_BASE_URL;
const outputDir = process.env.AGENTRE_ISOLATION_OUTPUT_DIR;

if (!baseURL || !outputDir) {
  throw new Error("Isolation Playwright suite must be started by e2e/isolation/run-isolation.mjs");
}

export default defineConfig({
  testDir: ".",
  testMatch: ["sandbox-isolation.spec.ts", "surface-isolation.spec.ts"],
  timeout: 45_000,
  expect: { timeout: 10_000 },
  fullyParallel: false,
  workers: 1,
  outputDir,
  reporter: [["list"]],
  use: {
    baseURL,
    headless: true,
    // Without DOM snapshots: they evaluate in every frame, which in WebKit counts as a user gesture
    // and would grant the activation these specs prove is missing.
    trace: { mode: "retain-on-failure", snapshots: false },
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "chromium", use: { ...devices["Desktop Chrome"] } },
    { name: "webkit", use: { ...devices["Desktop Safari"] } },
  ],
});
