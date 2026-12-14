import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, realpathSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  agrctlOverlayCountOfKind,
  assistantMessageCountContaining,
  e2eDataDir,
  engineProfileIDByName,
  errorSessionCountContaining,
  mainDatabaseFileFromPragma,
  pinnedSessionByPrompt,
  projectByName,
  runningSessionCount,
  seededLocalAgentID,
  sessionByPrompt,
  sessionMessageCounts,
  userMessageCountContaining,
} from "../fixtures/db";
import { forkedSessionFrom, sessionForkState } from "../lib/fork-oracle.mjs";

const runID = process.env.AGENTRE_E2E_RUN_ID;
if (!runID) throw new Error("desktop smoke must be started by the E2E runner");
const SUCCESS_PROMPT = `desktop-smoke-persist-${runID}`;
const SECOND_TURN_PROMPT = `desktop-smoke-second-turn-${runID}`;
const PROJECT_NAME = `desktop-project-${runID}`;
const FAILURE_REASON = `desktop-smoke-boundary-${runID}`;
const FAILURE_PROMPT = `e2e-runtime-fail:${FAILURE_REASON}`;
const ReplyPattern = "e2e-fake-reply:";
const FAILURE_TEXT = `e2e-runtime-failure: ${FAILURE_REASON}`;

async function createChat(page: Page) {
  await page.getByTestId("new-chat-button").click();
  await page.getByTestId("new-agent-chat-item").click();
  await page.locator('[data-testid^="agent-picker-item-"]').first().click();
  await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();
}

async function send(page: Page, text: string, scope: Page | Locator = page) {
  const editor = scope.locator(".ProseMirror");
  await expect(editor).toBeVisible();
  await editor.click();
  await editor.pressSequentially(text);
  await scope.getByRole("main").locator('button[type="submit"]').click();
}

const REPO_ROOT = fileURLToPath(new URL("../..", import.meta.url));
let agrctlBin = "";

/** 真 agrctl 二进制，构建进本次运行私有的临时目录（TMPDIR 由 runner 指到运行根内）。 */
function agrctlBinary(): string {
  if (!agrctlBin) {
    const bin = join(mkdtempSync(join(tmpdir(), "agrctl-")), "agrctl");
    execFileSync("go", ["build", "-o", bin, "./cmd/agrctl"], { cwd: REPO_ROOT, stdio: "pipe" });
    agrctlBin = bin;
  }
  return agrctlBin;
}

/** 以「本机上的一个程序」身份对桌面端跑一条 agrctl 命令：--desktop 强制本机桌面为执行者，
 *  控制端点取自运行私有数据目录里的握手文件（AGENTRE_DATA_DIR 已由 runner 注入）。 */
function agrctlAgainstDesktop(...args: string[]) {
  const result = spawnSync(agrctlBinary(), ["--desktop", ...args], {
    env: process.env,
    encoding: "utf8",
    timeout: 60_000,
  });
  return { code: result.status, stdout: result.stdout.trim(), stderr: result.stderr.trim() };
}

async function createProject(page: Page, name: string, existingPath?: string): Promise<string> {
  const path = existingPath ?? join(e2eDataDir(), "projects", name);
  mkdirSync(path, { recursive: true });
  await page.getByTestId("new-chat-button").click();
  await page.getByTestId("project-create-trigger").click();
  const dialog = page.getByRole("dialog");
  await dialog.getByTestId("project-create-path").fill(path);
  await dialog.getByTestId("project-create-name").fill(name);
  await dialog.getByTestId("project-create-submit").click();
  await expect(dialog).toBeHidden();
  return path;
}

test.describe.serial("desktop smoke", () => {
  test("Given a fresh isolated app, when chat completes and the page reloads, then UI and SQLite retain the deterministic turn", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    await createChat(page);
    await send(page, SUCCESS_PROMPT);

    await expect(page.getByText(`e2e-fake-reply: ${SUCCESS_PROMPT}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    expect(userMessageCountContaining(SUCCESS_PROMPT)).toBe(1);
    expect(assistantMessageCountContaining(`e2e-fake-reply: ${SUCCESS_PROMPT}`)).toBe(1);
    expect(mainDatabaseFileFromPragma()).toBe(realpathSync(join(e2eDataDir(), "agentre.db")));

    const firstTurnSession = sessionByPrompt(SUCCESS_PROMPT);
    expect(firstTurnSession).toMatchObject({
      agent_status: "idle",
      provider_session_id: `e2e-fake-${firstTurnSession?.id}`,
    });

    await send(page, SECOND_TURN_PROMPT);
    await expect(page.getByText(`e2e-fake-reply: ${SECOND_TURN_PROMPT}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);

    const secondTurnSession = sessionByPrompt(SECOND_TURN_PROMPT);
    expect(secondTurnSession?.id).toBe(firstTurnSession?.id);
    expect(secondTurnSession?.provider_session_id).toBe(firstTurnSession?.provider_session_id);
    expect(sessionMessageCounts(firstTurnSession!.id)).toEqual({ user: 2, assistant: 2 });

    await page.reload();
    await expect(page.getByText(SUCCESS_PROMPT, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(`e2e-fake-reply: ${SUCCESS_PROMPT}`)).toBeVisible();
    await expect(page.getByText(SECOND_TURN_PROMPT, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(`e2e-fake-reply: ${SECOND_TURN_PROMPT}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    expect(sessionMessageCounts(firstTurnSession!.id)).toEqual({ user: 2, assistant: 2 });
  });

  test("Given a chat with one finished reply, when the user forks it and sends a new message in the branch, then the branch copies the transcript, derives its own provider session, and the source stays untouched", async ({ page }) => {
    const sourcePrompt = `desktop-fork-source-${runID}`;
    const branchPrompt = `desktop-fork-branch-${runID}`;
    const databaseFile = join(e2eDataDir(), "agentre.db");

    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    await createChat(page);
    await send(page, sourcePrompt);
    await expect(page.getByText(`e2e-fake-reply: ${sourcePrompt}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);

    const source = sessionByPrompt(sourcePrompt)!;
    const sourceID = source.id;
    const sourceProviderSessionID = `e2e-fake-${sourceID}`;
    expect(source.provider_session_id).toBe(sourceProviderSessionID);
    expect(sessionMessageCounts(sourceID)).toEqual({ user: 1, assistant: 1 });
    const sourceTitle = sessionForkState(databaseFile, sourceID)!.title;
    expect(sourceTitle).not.toBe("");

    // 图标组平时 opacity-0、悬停才渐显：先停到这条回复上，分叉图标才可点（与用户操作一致）。
    const replyRow = page.locator("article").filter({ hasText: `e2e-fake-reply: ${sourcePrompt}` });
    await replyRow.hover();
    const forkButton = replyRow.getByRole("button", { name: "Fork to new chat" });
    await expect(forkButton).toBeVisible();
    await forkButton.click();

    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText("Fork to a new chat");
    await dialog.getByRole("button", { name: "Fork", exact: true }).click();
    await expect(dialog).toBeHidden();

    // 新对话的 tab 立即成为当前 tab，头部标出来源，原对话的 tab 留着。
    const activePanel = page.locator('[data-tab-id][data-active="true"]');
    const forkOrigin = activePanel.getByTestId("chat-header-fork-origin");
    await expect(forkOrigin).toContainText("Forked from");
    await expect(forkOrigin).toContainText(sourceTitle);

    // 落库形态：第二条会话、来源与分叉点已记、首轮待从原 provider 会话派生、转录已复制。
    const branch = forkedSessionFrom(databaseFile, sourceID)!;
    expect(branch.forked_from_session_id).toBe(sourceID);
    expect(branch.forked_from_message_id).toBeGreaterThan(0);
    expect(branch.pending_fork_provider_session_id).toBe(sourceProviderSessionID);
    // 分叉点是最后一条回复 = claudecode 整段派生，不带位置。
    expect(branch.pending_fork_anchor).toBe("");
    expect(sessionMessageCounts(branch.id)).toEqual({ user: 1, assistant: 1 });
    expect(branch.title).toBe(`${sourceTitle} · 分支`);
    await expect(page.locator('[role="tab"][data-active="true"]')).toContainText(branch.title);

    // 复制过来的历史原样出现在新对话里。头部「分叉自」那段也写着来源标题，所以按转录
    // 段落找这两条消息，不按整页文字找。
    await expect(
      activePanel.getByRole("paragraph").filter({ hasText: sourcePrompt }).first(),
    ).toHaveText(sourcePrompt);
    await expect(
      activePanel.getByRole("paragraph").filter({ hasText: `e2e-fake-reply: ${sourcePrompt}` }).first(),
    ).toHaveText(`e2e-fake-reply: ${sourcePrompt}`);

    // 在分支里续聊：fake 从复制的上下文起轮，派生出自己的 provider 会话后才认领并清空待派生。
    await send(page, branchPrompt, activePanel);
    await expect(activePanel.getByText(`e2e-fake-reply: ${branchPrompt}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect
      .poll(() => sessionForkState(databaseFile, branch.id)?.provider_session_id)
      .toBe(`e2e-fake-${branch.id}`);
    expect(sessionForkState(databaseFile, branch.id)).toMatchObject({
      pending_fork_provider_session_id: "",
      pending_fork_anchor: "",
    });

    // 原对话一行不变：消息计数与 provider 会话都还是分叉前那份。
    expect(sessionMessageCounts(sourceID)).toEqual({ user: 1, assistant: 1 });
    expect(sessionForkState(databaseFile, sourceID)).toMatchObject({
      provider_session_id: sourceProviderSessionID,
      pending_fork_provider_session_id: "",
    });
  });

  test("Given the deterministic runtime failure directive, when a turn fails, then the UI and SQLite reach an error terminal state instead of running forever", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    await createChat(page);
    await send(page, FAILURE_PROMPT);

    const errorCard = page.getByTestId("turn-error-card");
    await expect(errorCard.getByText("This turn did not finish.")).toBeVisible();
    await errorCard.getByRole("button", { name: "Details" }).click();
    await expect(errorCard.getByText(FAILURE_TEXT)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect.poll(() => errorSessionCountContaining(FAILURE_TEXT)).toBe(1);
  });

  test("Given a project with a local member, when chat starts from its group, then the session executes in that project path and remains grouped after reload", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    const projectPath = await createProject(page, PROJECT_NAME);
    const project = await expect.poll(() => projectByName(PROJECT_NAME)).not.toBeUndefined();
    void project;
    const projectID = projectByName(PROJECT_NAME)!.id;

    await page.evaluate(
      ({ projectID: id, agentID }) =>
        (window as never as ProjectWailsWindow).go.app.App.ProjectAddMember(id, agentID),
      { projectID, agentID: seededLocalAgentID() },
    );
    await page.getByTestId(`project-add-${projectID}`).click();
    await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();
    const cwdPrompt = `e2e-assert-cwd:${projectPath}`;
    await send(page, cwdPrompt);

    await expect(page.getByText(`e2e-cwd-ok:${projectPath}`, { exact: false })).toBeVisible();
    await expect.poll(() => runningSessionCount()).toBe(0);
    expect(sessionByPrompt(cwdPrompt)).toMatchObject({
      project_id: projectID,
      agent_status: "idle",
    });

    await page.reload();
    await expect(page.getByText(PROJECT_NAME, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(cwdPrompt, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(`e2e-cwd-ok:${projectPath}`, { exact: false })).toBeVisible();
  });

  // late:Codex 的顺序 —— send 先到、子会话已经出了一步,前台 shell 调用才登记进父轮。
  const agrctlSendShapes = {
    fg: "a foreground Bash call running agrctl send --wait",
    bg: "a background Bash call running agrctl send --wait",
    late: "an agrctl send --wait that reaches the desktop before its foreground Bash call is registered",
  } as const;
  for (const mode of ["fg", "bg", "late"] as const) {
    test(`Given ${agrctlSendShapes[mode]}, when the child session works and finishes, then the shell call is upgraded in place into one subagent card with live steps and the final text, and it survives a reload`, async ({ page }) => {
      const label = `ctl-${mode}-${runID}`;
      // 库里的卡片计数跨用例累计(同一 kind 的前一个用例已留下一张):只看这一轮新增的。
      const expectedKind = mode === "bg" ? "local_bash" : "agrctl_send";
      const overlaysBefore = agrctlOverlayCountOfKind(expectedKind);
      await page.goto("/");
      await expect(page.getByTestId("new-chat-button")).toBeVisible();
      await createChat(page);
      await send(page, `e2e-agrctl-send:${mode}:${seededLocalAgentID()}:${label}`);

      // 升级:父轮的 shell 调用原地变成一张子代理卡(且只有一张)。
      const card = page.getByTestId("agent-spawn-card");
      await expect(card).toHaveCount(1);
      await card.locator('[aria-expanded]').first().click();

      // 实时步骤:子会话的嵌套 Bash 步骤在卡片仍在运行时出现。
      await expect(card.getByText("echo e2e-step-1").first()).toBeVisible();
      await expect(card.getByTestId("agent-spawn-status-pill")).toBeVisible();

      // 收尾:子会话最终文本进入 SUMMARY,轮结束。
      await expect(card.getByText(new RegExp(`${ReplyPattern}.*${label}`))).toBeVisible();
      await expect(card.getByText("echo e2e-step-2").first()).toBeVisible();
      await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
      await expect.poll(() => runningSessionCount()).toBe(0);

      // 落库形态:前台是 agrctl 专属 kind;后台保留 local_bash(后台面板语义)。
      await expect.poll(() => agrctlOverlayCountOfKind(expectedKind)).toBe(overlaysBefore + 1);

      // 重载:卡片仍是同一张,步骤与最终文本都在。
      await page.reload();
      const reloaded = page.getByTestId("agent-spawn-card");
      await expect(reloaded).toHaveCount(1);
      await reloaded.locator('[aria-expanded]').first().click();
      await expect(reloaded.getByText("echo e2e-step-2").first()).toBeVisible();
      await expect(reloaded.getByText(new RegExp(`${ReplyPattern}.*${label}`))).toBeVisible();
    });
  }

  // 异步:不带 --wait 的 send —— 父轮的 shell 调用拿到会话 id 就收尾,子会话在自己的轮次里
  // 继续跑,卡片跟着它更新到收口。
  test("Given an async agrctl send, when the parent turn ends and the child keeps working, then the shell call is upgraded in place into one subagent card that keeps taking steps after the parent stopped running, settles with the child's final text, and survives a reload", async ({ page }) => {
    const label = `ctl-async-${runID}`;
    const prompt = `e2e-agrctl-send:async:${seededLocalAgentID()}:${label}`;
    const overlaysBefore = agrctlOverlayCountOfKind("agrctl_async");
    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    await createChat(page);
    await send(page, prompt);

    // 升级:父轮的 shell 调用原地变成一张子代理卡(且只有一张),卡片还在跑。
    const card = page.getByTestId("agent-spawn-card");
    await expect(card).toHaveCount(1);
    await card.locator('[aria-expanded]').first().click();
    await expect(card.getByTestId("agent-spawn-status-pill").getByRole("img", { name: "Running" })).toBeVisible();

    // 父轮已收尾(异步 send 不等子会话),此刻只有子会话在跑。
    await expect.poll(() => sessionByPrompt(prompt)?.agent_status).toBe("idle");
    await expect.poll(() => runningSessionCount()).toBe(1);
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);

    // 父轮结束后子会话继续跑:后面那步嵌套步骤这时才出现。
    await expect(card.getByText("echo e2e-step-2").first()).toBeVisible();

    // 收尾:最终文本进 SUMMARY,且从不退回成 shell 输出(会话 id)。
    await expect(card.getByText(new RegExp(`${ReplyPattern}.*${label}`))).toBeVisible();
    await expect(card.getByTestId("agent-spawn-outcome")).toBeVisible();
    await expect(card.getByText(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-/)).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);

    // 落库形态:异步卡的 overlay kind 是 agrctl_async。
    await expect.poll(() => agrctlOverlayCountOfKind("agrctl_async")).toBe(overlaysBefore + 1);

    // 重载:卡片仍是同一张,步骤与最终文本都在。
    await page.reload();
    const reloaded = page.getByTestId("agent-spawn-card");
    await expect(reloaded).toHaveCount(1);
    await reloaded.locator('[aria-expanded]').first().click();
    await expect(reloaded.getByText("echo e2e-step-2").first()).toBeVisible();
    await expect(reloaded.getByText(new RegExp(`${ReplyPattern}.*${label}`))).toBeVisible();
  });

  test("Given a long-running async agrctl send, when its row in the background-tasks popover is stopped, then the child stops and the card settles as Stopped", async ({ page }) => {
    const label = `ctl-async-stop-${runID}`;
    const childTask = `e2e-child-steps:8 ${label}`;
    const prompt = `e2e-agrctl-send:async:${seededLocalAgentID()}:${label}:8`;
    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    await createChat(page);
    await send(page, prompt);

    const card = page.getByTestId("agent-spawn-card");
    await expect(card).toHaveCount(1);
    await card.locator('[aria-expanded]').first().click();
    // 父轮结束、子会话还在跑(8 步要跑很久),卡片仍是运行中。
    await expect.poll(() => sessionByPrompt(prompt)?.agent_status).toBe("idle");
    await expect(card.getByText("echo e2e-step-1").first()).toBeVisible();
    await expect(card.getByTestId("agent-spawn-status-pill").getByRole("img", { name: "Running" })).toBeVisible();

    // 会话头部的后台任务弹层:「子代理」一节列出这条子会话,行上有 Stop。
    await page.getByRole("button", { name: /^Background tasks: \d+ running$/ }).first().click();
    const subagents = page.getByRole("region", { name: "Subagents" });
    await expect(subagents).toBeVisible();
    await expect(subagents.getByText(childTask)).toBeVisible();
    await subagents.getByRole("button", { name: "Stop", exact: true }).click();

    // 停止 = 停掉子会话:卡片收成已停止,后台任务胶囊也不再报有东西在跑。
    await expect(card.getByTestId("agent-spawn-status-pill").getByRole("img", { name: "Stopped" })).toBeVisible();
    await expect(page.getByRole("button", { name: /^Background tasks:/ })).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
  });

  test("Given the desktop's control channel, when agrctl send names --device local and --engine, then the turn runs on this desktop with that engine profile and the session is pinned to both", async () => {
    const prompt = `agrctl-engine-device-${runID}`;
    const engineID = engineProfileIDByName("E2E Remote Backend");

    const sent = agrctlAgainstDesktop(
      "send", "--agent-id", String(seededLocalAgentID()),
      "--device", "local", "--engine", "E2E Remote Backend", "--wait", "--timeout", "45s", prompt,
    );

    expect(sent.stderr).not.toContain("Error:");
    expect(sent.code).toBe(0);
    expect(sent.stdout).toContain(`e2e-fake-reply: ${prompt}`);
    await expect.poll(() => pinnedSessionByPrompt(prompt)?.agent_status).toBe("idle");
    // 换用的那份钉在会话上（成员自己的是 E2E Local Backend）；本机执行 = 空指纹。
    expect(pinnedSessionByPrompt(prompt)).toMatchObject({
      engine_profile_id: engineID,
      exec_device_fingerprint: "",
    });
  });

  test("Given agrctl send naming a device or an engine profile that does not exist, when it reaches the desktop, then it is a usage error listing the choices and no session is started", () => {
    const agent = String(seededLocalAgentID());
    const noDevicePrompt = `agrctl-no-device-${runID}`;
    const noEnginePrompt = `agrctl-no-engine-${runID}`;

    const noDevice = agrctlAgainstDesktop("send", "--agent-id", agent, "--device", "nowhere", noDevicePrompt);
    expect(noDevice.code).toBe(2);
    expect(noDevice.stderr).toMatch(/--device "nowhere" is not a device agent .* can be dispatched to \(one of: /);

    const noEngine = agrctlAgainstDesktop("send", "--agent-id", agent, "--engine", "nobody", noEnginePrompt);
    expect(noEngine.code).toBe(2);
    expect(noEngine.stderr).toMatch(/--engine "nobody" is not an engine profile \(one of: .*E2E Local Backend/);

    expect(pinnedSessionByPrompt(noDevicePrompt)).toBeUndefined();
    expect(pinnedSessionByPrompt(noEnginePrompt)).toBeUndefined();
  });
});

// ---- 右侧工具窗（spec 2026-11-24-chat-right-toolwindows）----

const git = (cwd: string, ...args: string[]) =>
  execFileSync("git", ["-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", ...args], {
    cwd,
    stdio: "pipe",
  });

type Repo = { name: string; path: string; worktreePath: string; branch: string; fileName: string };

/** 在 e2e 数据目录下建一个带提交、带同仓库兄弟 worktree 的真实 git 仓库。 */
function makeRepo(label: string): Repo {
  const name = `tw-${label}-${runID}`;
  const root = join(e2eDataDir(), "projects");
  const path = join(root, name);
  const fileName = "notes.md";
  mkdirSync(path, { recursive: true });
  git(path, "init", "-q", "-b", "main");
  writeFileSync(join(path, fileName), `# ${name}\n`);
  git(path, "add", fileName);
  git(path, "commit", "-q", "-m", "init");
  const branch = `wt-${label}-${runID}`;
  const worktreePath = join(root, `${name}-wt`);
  git(path, "worktree", "add", "-q", "-b", branch, worktreePath);
  return {
    name,
    path: realpathSync(path),
    worktreePath: realpathSync(worktreePath),
    branch,
    fileName,
  };
}

/** 把已建好的仓库登记成项目并从分组「＋」开一个新会话。 */
async function startProjectSession(page: Page, repo: Repo) {
  await page.goto("/");
  await expect(page.getByTestId("new-chat-button")).toBeVisible();
  await createProject(page, repo.name, repo.path);
  const projectID = projectByName(repo.name)!.id;
  await page.evaluate(
    ({ projectID: id, agentID }) =>
      (window as never as ProjectWailsWindow).go.app.App.ProjectAddMember(id, agentID),
    { projectID, agentID: seededLocalAgentID() },
  );
  await page.getByTestId(`project-add-${projectID}`).click();
  await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();
  return projectID;
}

test.describe("right tool windows", () => {
  test("Given a session in a git project, when it opens with the default layout, then Changes and Directory are docked together with content and the icon strip hides and shows them", async ({ page }) => {
    const repo = makeRepo("open");
    await startProjectSession(page, repo);
    await send(page, `tool-window-open-${runID}`);
    await expect(page.getByText(`e2e-fake-reply: tool-window-open-${runID}`)).toBeVisible();

    const strip = page.getByRole("toolbar", { name: "Tool windows" });
    const changesButton = strip.getByRole("button", { name: "Changes", exact: true });
    const directoryButton = strip.getByRole("button", { name: "Directory", exact: true });
    const changes = page.getByRole("region", { name: "Changes" });
    const directory = page.getByRole("region", { name: "Directory" });

    // 默认布局：不用点图标，右上「变更」与右下「目录」同时停靠显示。
    await expect(changesButton).toHaveAttribute("aria-pressed", "true");
    await expect(directoryButton).toHaveAttribute("aria-pressed", "true");
    await expect(changes).toHaveAttribute("data-floating", "false");
    await expect(directory).toHaveAttribute("data-floating", "false");
    // 「变更」只列 git 未提交；刚提交过的仓库是干净的。
    await expect(changes.getByText("The working tree is clean, nothing uncommitted")).toBeVisible();
    await expect(directory.getByText(repo.fileName)).toBeVisible();

    // 图标条是显隐开关：点一次收起目录（变更不受影响），再点一次重新显示内容。
    await directoryButton.click();
    await expect(directoryButton).toHaveAttribute("aria-pressed", "false");
    await expect(directory).toHaveCount(0);
    await expect(changes).toBeVisible();
    await directoryButton.click();
    await expect(directoryButton).toHaveAttribute("aria-pressed", "true");
    await expect(directory.getByText(repo.fileName)).toBeVisible();
  });

  test("Given a file link in an assistant reply, when it is clicked, then the file opens in the editor split next to the conversation", async ({ page }) => {
    const repo = makeRepo("link");
    await startProjectSession(page, repo);
    const filePath = join(repo.path, repo.fileName);
    await send(page, `see [the notes](${filePath}) ${runID}`);
    await expect(page.getByText(`e2e-fake-reply: see`)).toBeVisible();
    await expect(page.getByTestId("editor-split")).toHaveAttribute("data-layout", "chat");

    await page.getByRole("link", { name: "the notes" }).last().click();

    await expect(page.getByTestId("editor-split")).toHaveAttribute("data-layout", "split");
    const preview = page.getByRole("complementary", { name: "File preview" });
    await expect(preview).toBeVisible();
    await expect(preview.getByText(repo.fileName).first()).toBeVisible();
  });

  test("Given an agent that enters a sibling worktree mid-turn, when its tool event arrives, then the header capsule follows to the worktree while the turn is still running and shows the follow notice", async ({ page }) => {
    const repo = makeRepo("follow");
    await startProjectSession(page, repo);
    await send(page, `tool-window-first-${runID}`);
    await expect(page.getByText(`e2e-fake-reply: tool-window-first-${runID}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    const capsule = page.getByTestId("work-root-capsule");
    await expect(capsule).toHaveAttribute("data-kind", "main");

    await send(page, `e2e-enter-worktree:${repo.worktreePath}`);

    await expect(capsule).toHaveAttribute("data-kind", "worktree");
    await expect(capsule).toContainText(repo.branch);
    // 切换发生在轮次进行中:fake 在进入 worktree 之后还把轮次保持开着。
    await expect(page.getByTestId("tab-running-dot")).toBeVisible();
    const notice = page.getByTestId("work-root-notice");
    await expect(notice).toContainText("Followed the agent to worktree");
    await expect(notice.getByRole("button", { name: /^Stay in / })).toBeVisible();

    // 轮次最终正常结束,胶囊仍停在 worktree。
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0, { timeout: 30_000 });
    await expect(capsule).toHaveAttribute("data-kind", "worktree");
  });

  test("Given a board task, when a session is started from its card menu and the first message is sent, then the card lists the linked session", async ({ page }) => {
    const repo = makeRepo("board");
    const projectID = await startProjectSession(page, repo);
    const title = `board-task-${runID}`;
    await page.evaluate(
      ({ projectID: id, agentID, title: taskTitle }) =>
        (window as never as IssueWailsWindow).go.app.App.IssueCreate({
          projectID: id,
          title: taskTitle,
          body: "",
          labelIDs: [],
          stage: "todo",
          assigneeAgentID: agentID,
          engineProfileId: 0,
          deviceFingerprint: "",
          llmProviderKey: "",
          llmModelKey: "",
        }),
      { projectID, agentID: seededLocalAgentID(), title },
    );

    await page.getByTestId("nav-issues").click();
    const card = page.locator('[data-testid^="board-card-"]', { hasText: title }).first();
    await expect(card).toBeVisible();
    await expect(card.getByTestId(/^board-card-sessions-/)).toHaveCount(0);

    await card.getByRole("button", { name: "Task actions" }).click({ force: true });
    await page.getByRole("menuitem", { name: "Start session" }).click();

    // 开始会话只预填、不关联:输入框里是任务标题,发出首条消息才关联。
    // 先开过的会话标签页仍挂着自己的输入框:只看当前可见的那一个。
    await expect(page.locator(".ProseMirror:visible")).toContainText(title);
    await page.getByRole("main").locator('button[type="submit"]').click();
    await expect(page.getByText(`e2e-fake-reply: ${title}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);

    await page.getByTestId("nav-issues").click();
    const linked = page
      .locator('[data-testid^="board-card-"]', { hasText: title })
      .first()
      .getByTestId(/^board-card-sessions-/);
    await expect(linked).toBeVisible();
    await expect(linked.getByText(title)).toBeVisible();
  });
});

type IssueWailsWindow = {
  go: { app: { App: { IssueCreate(request: Record<string, unknown>): Promise<unknown> } } };
};

type ProjectWailsWindow = {
  go: { app: { App: { ProjectAddMember(projectID: number, agentID: number): Promise<void> } } };
};
