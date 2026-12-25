import { spawn } from "node:child_process";
import { createRequire } from "node:module";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { runIsolationSuite } from "./isolation/run-isolation.mjs";
import { createAppOverlay } from "./lib/app-overlay.mjs";
import { selectDesktopSuites } from "./lib/desktop-suites.mjs";
import { startFakeSyncServer } from "./lib/fake-sync-server.mjs";
import { runNodeGuards } from "./lib/guard-suite.mjs";
import { writeLocalAppFixture, writeLocalPluginFixture } from "./lib/plugin-fixtures.mjs";
import {
  ProcessSupervisor,
  REPO_ROOT,
  appEnvironment,
  assertRemoteDeviceCredentialPersisted,
  createRunContext,
  fakePeerEnvironment,
  generateWailsBindings,
  playwrightEnvironment,
  preserveFailureArtifacts,
  spawnLogged,
  waitForURL,
} from "./lib/run-context.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const require = createRequire(import.meta.url);
const playwrightCli = require.resolve("@playwright/test/cli");
const artifactRoot = join(here, "artifacts");

function childResult(child) {
  return new Promise((resolve) => {
    child.once("error", (error) => resolve({ code: 1, signal: null, error }));
    child.once("exit", (code, signal) => resolve({ code: code ?? 1, signal, error: null }));
  });
}

function viteCommand(run) {
  return [
    "--dir",
    "frontend",
    "exec",
    "vite",
    "--host",
    "127.0.0.1",
    "--port",
    String(run.vitePort),
  ];
}

function fakePeerCommand(run) {
  return ["run", "./e2e/cmd/fake-peer", "-ready-file", run.remoteReadyPath];
}

async function waitForFile(path, { timeoutMs = 120_000, intervalMs = 100 } = {}) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (existsSync(path)) return;
    await new Promise((resolveWait) => setTimeout(resolveWait, intervalMs));
  }
  throw new Error(`timed out waiting for ${path}`);
}

function accountPeerCommand() {
  return ["test", "-count=1", "./e2e/accountpeer"];
}

function appCommand(run) {
  return [
    "dev",
    "-m",
    "-nosyncgomod",
    "-skipbindings",
    "-nogorebuild",
    "-frontenddevserverurl",
    run.viteURL,
    "-devserver",
    `127.0.0.1:${run.port}`,
  ];
}

// A signed-out desktop must work without any network: every proxied (that is, non-loopback)
// request of the app and its git subprocesses goes to a port nothing listens on.
const NO_NETWORK_ENV = {
  HTTP_PROXY: "http://127.0.0.1:1",
  HTTPS_PROXY: "http://127.0.0.1:1",
  http_proxy: "http://127.0.0.1:1",
  https_proxy: "http://127.0.0.1:1",
  NO_PROXY: "127.0.0.1,localhost",
  no_proxy: "127.0.0.1,localhost",
};

/** Starts the fake account server and hands the app the identity of a finished login. */
async function startSignedInAccount(run) {
  const syncIdentity = {
    serverURL: "",
    userID: 7001,
    deviceID: 7101,
    // 「来源机器」在契约上是**指纹**，不是 server 的数值设备主键（规格
    // 2026-08-27-schema-overhaul 决策 14）。
    peerFingerprint: "sha256:e2e-peer-7202",
    deviceFingerprint: `sha256:${run.token}`,
    refreshToken: `e2e-refresh-${run.token.slice(16, 48)}`,
  };
  const fakeSync = await startFakeSyncServer({
    controlToken: run.controlToken,
    identity: {
      userId: syncIdentity.userID,
      deviceId: syncIdentity.deviceID,
      fingerprint: syncIdentity.deviceFingerprint,
      refreshToken: syncIdentity.refreshToken,
    },
  });
  syncIdentity.serverURL = fakeSync.url;
  run.syncIdentity = syncIdentity;
  run.env.AGENTRE_E2E_SERVER_URL = syncIdentity.serverURL;
  run.env.AGENTRE_E2E_SERVER_USER_ID = String(syncIdentity.userID);
  run.env.AGENTRE_E2E_DEVICE_ID = String(syncIdentity.deviceID);
  run.env.AGENTRE_E2E_DEVICE_FINGERPRINT = syncIdentity.deviceFingerprint;
  run.env.AGENTRE_E2E_REFRESH_TOKEN = syncIdentity.refreshToken;
  return fakeSync;
}

/** Starts the fake remote device and hands the app its pairing. */
async function startRemotePeer(run, supervisor) {
  const remoteIdentity = {
    instanceUUID: `e2e-fake-peer-${run.token.slice(0, 24)}`,
    deviceToken: `e2e-peer-token-${run.token.slice(8, 48)}`,
    url: "",
    controlURL: "",
    daemonFingerprint: "",
  };
  run.env.AGENTRE_E2E_REMOTE_INSTANCE_UUID = remoteIdentity.instanceUUID;
  run.env.AGENTRE_E2E_REMOTE_DEVICE_TOKEN = remoteIdentity.deviceToken;
  const fakePeer = supervisor.track(
    spawnLogged("go", fakePeerCommand(run), {
      cwd: REPO_ROOT,
      env: fakePeerEnvironment(run),
      logPath: join(run.logsDir, "fake-peer.log"),
    }),
  );
  const fakePeerExit = childResult(fakePeer);
  await Promise.race([
    waitForFile(run.remoteReadyPath),
    fakePeerExit.then((result) => {
      throw new Error(`fake remote peer exited before readiness (code ${result.code})`);
    }),
  ]);
  const remoteReady = JSON.parse(readFileSync(run.remoteReadyPath, "utf8"));
  if (!String(remoteReady.url ?? "").startsWith("ws://127.0.0.1:") ||
      !String(remoteReady.controlUrl ?? "").startsWith("http://127.0.0.1:") ||
      !String(remoteReady.daemonFingerprint ?? "").startsWith("sha256:")) {
    throw new Error("fake remote peer returned unsafe readiness data");
  }
  Object.assign(remoteIdentity, {
    url: remoteReady.url,
    controlURL: remoteReady.controlUrl,
    daemonFingerprint: remoteReady.daemonFingerprint,
  });
  run.remoteIdentity = remoteIdentity;
  run.env.AGENTRE_E2E_REMOTE_PEER_URL = remoteIdentity.url;
  run.env.AGENTRE_E2E_REMOTE_DAEMON_FINGERPRINT = remoteIdentity.daemonFingerprint;
}

async function main() {
  const playwrightArgs = process.argv.slice(2);
  const suites = selectDesktopSuites(playwrightArgs);
  await runNodeGuards();

  const fullSuite = playwrightArgs.length === 0;
  for (const [index, suite] of suites.entries()) {
    const exitCode = await runDesktopSuite(suite, {
      // A filter spanning several suites may match nothing in one of them.
      playwrightArgs: fullSuite || suites.length === 1 ? playwrightArgs : ["--pass-with-no-tests", ...playwrightArgs],
      fullSuite,
      first: index === 0,
    });
    if (exitCode !== 0) process.exit(exitCode);
  }
  process.exit(0);
}

async function runDesktopSuite(suite, { playwrightArgs, fullSuite, first }) {
  const run = await createRunContext();
  run.pluginFixtureDir = writeLocalPluginFixture(run.runRoot);
  run.appFixtureDir = writeLocalAppFixture(run.runRoot);
  run.remoteRecorderPath = join(run.logsDir, "fake-remote-recorder.json");
  run.remoteReadyPath = join(run.runRoot, "fake-remote-ready.json");
  const supervisor = new ProcessSupervisor();
  let fakeSync;
  let exitCode = 1;
  let failure;
  let interrupted = false;
  let artifactDir;
  let supervisorStopError;

  const stopSupervisedProcesses = async () => {
    try {
      await supervisor.stopAll();
    } catch (error) {
      supervisorStopError ??= error;
    }
  };
  const stopForSignal = async (signal) => {
    interrupted = true;
    failure = new Error(`runner received ${signal}`);
    await stopSupervisedProcesses();
  };
  const handlers = new Map(
    ["SIGINT", "SIGTERM"].map((signal) => {
      const handler = () => void stopForSignal(signal);
      process.once(signal, handler);
      return [signal, handler];
    }),
  );

  try {
    if (fullSuite && first) {
      // Headless agrctl account peer: needs no desktop, so it runs (and fails) first. Its
      // temp files live under the run root.
      const accountPeerTmp = join(run.runRoot, "account-peer-tmp");
      mkdirSync(accountPeerTmp, { recursive: true, mode: 0o700 });
      const accountPeer = supervisor.track(
        spawnLogged("go", accountPeerCommand(), {
          cwd: REPO_ROOT,
          env: { ...process.env, TMPDIR: accountPeerTmp },
          logPath: join(run.logsDir, "account-peer.log"),
        }),
      );
      const accountPeerResult = await childResult(accountPeer);
      if (accountPeerResult.code !== 0) {
        throw new Error(
          `headless agrctl account-peer smoke failed with exit ${accountPeerResult.code} (see logs/account-peer.log)`,
        );
      }
      if (interrupted) throw failure;

      // Headless SandboxFrame isolation probe (Chromium + WebKit): needs no desktop.
      await runIsolationSuite({
        logsDir: run.logsDir,
        outputDir: join(run.playwrightDir, "isolation"),
      });
      if (interrupted) throw failure;
    }

    if (first) await generateWailsBindings(run);

    if (suite.signedIn) {
      fakeSync = await startSignedInAccount(run);
      await startRemotePeer(run, supervisor);
    } else {
      run.env.AGENTRE_E2E_SIGNED_OUT = "1";
    }

    const vite = supervisor.track(
      spawnLogged("pnpm", viteCommand(run), {
        cwd: REPO_ROOT,
        env: process.env,
        logPath: join(run.logsDir, "vite.log"),
      }),
    );
    const viteExit = childResult(vite);
    await Promise.race([
      waitForURL(run.viteURL),
      viteExit.then((result) => {
        throw new Error(`Vite exited before readiness (code ${result.code})`);
      }),
    ]);

    const overlayPath = createAppOverlay(REPO_ROOT, run.runRoot);
    const app = supervisor.track(
      spawnLogged("wails", appCommand(run), {
        cwd: join(REPO_ROOT, "e2e", "app"),
        env: {
          ...appEnvironment(run),
          ...(suite.signedIn ? {} : NO_NETWORK_ENV),
          GOFLAGS: `${process.env.GOFLAGS ?? ""} -overlay=${overlayPath}`.trim(),
        },
        logPath: run.appLog,
      }),
    );
    const appExit = childResult(app);
    await Promise.race([
      waitForURL(run.baseURL),
      appExit.then((result) => {
        throw new Error(`dedicated E2E app exited before readiness (code ${result.code})`);
      }),
    ]);
    if (interrupted) throw failure;

    const playwright = supervisor.track(
      spawn(
        process.execPath,
        [playwrightCli, "test", ...playwrightArgs],
        {
          cwd: here,
          stdio: "inherit",
          env: {
            ...playwrightEnvironment(run),
            AGENTRE_E2E_SUITE: suite.name,
            ...(run.remoteIdentity
              ? {
                  AGENTRE_E2E_REMOTE_PEER_CONTROL_URL: run.remoteIdentity.controlURL,
                  AGENTRE_E2E_REMOTE_DAEMON_FINGERPRINT: run.remoteIdentity.daemonFingerprint,
                }
              : {}),
          },
          detached: process.platform !== "win32",
        },
      ),
    );
    const result = await childResult(playwright);
    if (result.code !== 0) {
      throw new Error(
        result.signal
          ? `Playwright terminated by ${result.signal}`
          : `Playwright failed with exit ${result.code}`,
      );
    }
    if (run.remoteIdentity) await assertRemoteDeviceCredentialPersisted(run);
    exitCode = 0;
  } catch (error) {
    failure = error;
  } finally {
    if (run.remoteIdentity) {
      try {
        const response = await fetch(`${run.remoteIdentity.controlURL}/snapshot`, {
          headers: { authorization: `Bearer ${run.controlToken}` },
        });
        if (response.ok) {
          writeFileSync(run.remoteRecorderPath, `${JSON.stringify(await response.json(), null, 2)}\n`, {
            mode: 0o600,
          });
        }
      } catch {
        // The peer may already have been terminated by a signal/failure path.
      }
    }
    await stopSupervisedProcesses();
    if (supervisorStopError) {
      exitCode = 1;
      failure = failure
        ? new Error(`${failure.message}\n${supervisorStopError.message}`)
        : supervisorStopError;
    }
    if (fakeSync) {
      writeFileSync(run.syncRecorderPath, `${JSON.stringify(fakeSync.snapshot(), null, 2)}\n`, {
        mode: 0o600,
      });
      await fakeSync.close();
    }
    for (const [signal, handler] of handlers) process.removeListener(signal, handler);

    if (exitCode === 0) {
      await run.remove();
    } else {
      artifactDir = await preserveFailureArtifacts(run, artifactRoot);
    }
  }

  if (failure) console.error(failure.message);
  if (artifactDir) console.error(`sanitized E2E artifacts preserved at ${artifactDir}`);
  return exitCode;
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
