import { spawn } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync } from "node:fs";
import { rm } from "node:fs/promises";
import { createRequire } from "node:module";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import {
  ProcessSupervisor,
  REPO_ROOT,
  spawnLogged,
  waitForURL,
} from "../lib/run-context.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const require = createRequire(import.meta.url);
const playwrightCli = require.resolve("@playwright/test/cli");

function childResult(child) {
  return new Promise((resolveExit) => {
    child.once("error", (error) => resolveExit({ code: 1, signal: null, error }));
    child.once("exit", (code, signal) => resolveExit({ code: code ?? 1, signal, error: null }));
  });
}

function reservePort() {
  return new Promise((resolvePort, reject) => {
    const server = createServer();
    server.unref();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      const port = typeof address === "object" && address ? address.port : 0;
      server.close((error) => (error ? reject(error) : resolvePort(port)));
    });
  });
}

export async function runIsolationSuite({ logsDir, outputDir, extraArgs = [] } = {}) {
  let ownTempRoot = null;
  if (!logsDir || !outputDir) {
    ownTempRoot = mkdtempSync(join(tmpdir(), "agentre-isolation-"));
    if (process.platform !== "win32") chmodSync(ownTempRoot, 0o700);
    logsDir ??= join(ownTempRoot, "logs");
    outputDir ??= join(ownTempRoot, "playwright-isolation");
  }
  mkdirSync(logsDir, { recursive: true, mode: 0o700 });
  mkdirSync(outputDir, { recursive: true, mode: 0o700 });

  const port = await reservePort();
  const baseURL = `http://127.0.0.1:${port}`;
  const supervisor = new ProcessSupervisor();
  let failure;

  try {
    const vite = supervisor.track(
      spawnLogged(
        "pnpm",
        [
          "--dir",
          "frontend",
          "exec",
          "vite",
          "--config",
          join(here, "vite.config.mjs"),
          "--host",
          "127.0.0.1",
          "--port",
          String(port),
          "--strictPort",
        ],
        {
          cwd: REPO_ROOT,
          env: process.env,
          logPath: join(logsDir, "isolation-vite.log"),
        },
      ),
    );
    const viteExit = childResult(vite);
    await Promise.race([
      waitForURL(baseURL),
      viteExit.then((result) => {
        throw new Error(`isolation Vite exited before readiness (code ${result.code})`);
      }),
    ]);

    const pw = supervisor.track(
      spawn(
        process.execPath,
        [playwrightCli, "test", "--config", join(here, "playwright.config.ts"), ...extraArgs],
        {
          cwd: here,
          stdio: "inherit",
          env: {
            ...process.env,
            AGENTRE_ISOLATION_BASE_URL: baseURL,
            AGENTRE_ISOLATION_OUTPUT_DIR: outputDir,
          },
          detached: process.platform !== "win32",
        },
      ),
    );
    const result = await childResult(pw);
    if (result.code !== 0) {
      throw new Error(
        result.signal
          ? `isolation Playwright terminated by ${result.signal}`
          : `isolation Playwright failed with exit ${result.code}`,
      );
    }
  } catch (error) {
    failure = error;
  } finally {
    await supervisor.stopAll();
    if (ownTempRoot && !failure) {
      await rm(ownTempRoot, { recursive: true, force: true });
    }
  }

  if (failure) throw failure;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  runIsolationSuite({ extraArgs: process.argv.slice(2) }).catch((error) => {
    console.error(error?.message ?? error);
    process.exit(1);
  });
}
