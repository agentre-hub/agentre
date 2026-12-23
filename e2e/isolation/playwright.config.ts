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
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "chromium", use: { ...devices["Desktop Chrome"] } },
    { name: "webkit", use: { ...devices["Desktop Safari"] } },
  ],
});
