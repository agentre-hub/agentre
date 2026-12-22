import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { deflateSync } from "node:zlib";

import { expect, test, type Locator, type Page, type TestInfo } from "@playwright/test";

import {
  e2eDataDir,
  issueByTitle,
  projectByName,
  reviewByTitle,
  runningSessionCount,
  seededLocalAgentID,
  sessionByPrompt,
  sessionUserMessageTexts,
} from "../fixtures/db";

const runID = process.env.AGENTRE_E2E_RUN_ID;
if (!runID) throw new Error("review e2e must be started by the E2E runner");

const REPO_ROOT = fileURLToPath(new URL("../..", import.meta.url));
const THIS_DIR = dirname(fileURLToPath(import.meta.url));
let agrctlBin = "";

type ReviewWailsWindow = {
  go: {
    app: {
      App: {
        ProjectAddMember(projectID: number, agentID: number): Promise<unknown>;
        IssueCreate(req: { projectId: number; title: string; stage?: string }): Promise<{ id: number }>;
      };
    };
  };
};

/** 构建真 agrctl 二进制到本次运行私有的临时目录（TMPDIR 由 runner 指向 runRoot）。 */
function agrctlBinary(): string {
  if (!agrctlBin) {
    const bin = join(mkdtempSync(join(tmpdir(), "agrctl-review-")), "agrctl");
    execFileSync("go", ["build", "-o", bin, "./cmd/agrctl"], { cwd: REPO_ROOT, stdio: "pipe" });
    agrctlBin = bin;
  }
  return agrctlBin;
}

const git = (cwd: string, ...args: string[]) =>
  execFileSync(
    "git",
    [
      "-c",
      "user.name=e2e",
      "-c",
      "user.email=e2e@example.invalid",
      "-c",
      "commit.gpgsign=false",
      ...args,
    ],
    { cwd, stdio: "pipe", encoding: "utf8" },
  ).trim();

/** 生成合法的固定像素纯色 PNG（不依赖外部图片工具）。 */
function makeSolidPNG(width: number, height: number, r: number, g: number, b: number): Buffer {
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  const crcTable = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = (c & 1) ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    crcTable[n] = c >>> 0;
  }
  const crc32 = (buf: Buffer) => {
    let c = 0xffffffff;
    for (let i = 0; i < buf.length; i++) c = crcTable[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
    return (c ^ 0xffffffff) >>> 0;
  };
  const chunk = (type: string, data: Buffer) => {
    const typeBuf = Buffer.from(type, "ascii");
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length, 0);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
    return Buffer.concat([len, typeBuf, data, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // RGB
  const raw = Buffer.alloc((1 + width * 3) * height);
  for (let y = 0; y < height; y++) {
    const rowStart = y * (1 + width * 3);
    raw[rowStart] = 0; // filter none
    for (let x = 0; x < width; x++) {
      const px = rowStart + 1 + x * 3;
      raw[px] = r;
      raw[px + 1] = g;
      raw[px + 2] = b;
    }
  }
  return Buffer.concat([
    sig,
    chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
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
  return realpathSync(path);
}

async function startProjectSession(
  page: Page,
  projectName: string,
  repoPath?: string,
): Promise<{ projectID: number; projectPath: string }> {
  await page.goto("/");
  await expect(page.getByTestId("new-chat-button")).toBeVisible();
  const projectPath = await createProject(page, projectName, repoPath);
  await expect.poll(() => projectByName(projectName)).not.toBeUndefined();
  const projectID = projectByName(projectName)!.id;
  await page.evaluate(
    ({ id, agentID }) =>
      (window as never as ReviewWailsWindow).go.app.App.ProjectAddMember(id, agentID),
    { id: projectID, agentID: seededLocalAgentID() },
  );
  await page.getByTestId(`project-add-${projectID}`).click();
  await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();
  return { projectID, projectPath };
}

async function createProjectIssue(page: Page, projectID: number, title: string): Promise<number> {
  const item = await page.evaluate(
    ({ id, issueTitle }) =>
      (window as never as ReviewWailsWindow).go.app.App.IssueCreate({
        projectId: id,
        title: issueTitle,
        stage: "doing",
      }),
    { id: projectID, issueTitle: title },
  );
  return item.id;
}

async function sendChat(page: Page, text: string, scope: Page | Locator = page) {
  const editor = scope.locator(".ProseMirror");
  await expect(editor).toBeVisible();
  await editor.click();
  await editor.pressSequentially(text);
  await scope.getByRole("main").locator('button[type="submit"]').click();
}

/** 让当前会话里的 fake agent 执行真实编译出的 agrctl，并返回其退出码和输出。 */
async function runAgrctlInSession(
  page: Page,
  args: string[],
  cwd: string,
): Promise<{ exitCode: number; stdout: string; stderr: string; prompt: string }> {
  const dir = mkdtempSync(join(tmpdir(), "agrctl-spec-"));
  const specPath = join(dir, "spec.json");
  const outFile = join(dir, "out.json");
  writeFileSync(
    specPath,
    JSON.stringify({ bin: agrctlBinary(), args, cwd, outFile }),
    "utf8",
  );
  const prompt = `e2e-exec-agrctl:${specPath}`;
  await sendChat(page, prompt);
  await expect.poll(() => existsSync(outFile), { timeout: 30_000 }).toBe(true);
  await expect.poll(() => runningSessionCount(), { timeout: 30_000 }).toBe(0);
  const res = JSON.parse(readFileSync(outFile, "utf8")) as {
    exitCode: number;
    stdout: string;
    stderr: string;
  };
  return { ...res, prompt };
}

/** 切到左侧「审阅」模块并点进指定标题的审阅详情页。 */
async function openReviewFromModule(page: Page, title: string) {
  await page.getByTestId("nav-reviews").click();
  await expect(page.getByTestId("review-list-page")).toBeVisible();
  const row = page.getByTestId("review-row").filter({ hasText: title }).first();
  await expect(row).toBeVisible();
  await row.click();
  await expect(page.getByTestId("review-detail-page")).toBeVisible();
}

/** 在 PierreDiff / DeliverablePierreFile 里点行号写一条行评论并保存草稿。 */
async function addPierreLineComment(container: Locator, lineNumber: number, body: string) {
  await expect(container).toBeVisible();
  const gutterLine = container.locator(`[data-column-number="${lineNumber}"]`).first();
  await expect(gutterLine).toBeVisible();
  await gutterLine.click();
  const editor = container.getByTestId("review-comment-editor");
  await expect(editor).toBeVisible();
  await editor.locator("textarea").fill(body);
  await editor.getByTestId("comment-editor-submit").click();
  await expect(editor).toBeHidden();
}

test.describe.serial("review module e2e", () => {
  test("Given a feature branch and linked task, when the agent creates a code review via agrctl, receives changes, pushes round 2, gets approved and squash-merged, then base has the merge, worktree/HEAD stay untouched, task is done, and session gets the merged message", async ({ page }) => {
    const projectName = `rev-code-${runID}`;
    const repoPath = join(e2eDataDir(), "projects", projectName);
    mkdirSync(repoPath, { recursive: true });
    git(repoPath, "init", "-q", "-b", "main");
    writeFileSync(
      join(repoPath, "calc.ts"),
      [
        "export function sum(items: number[]): number {",
        "  return items.reduce((acc, n) => acc + n, 0);",
        "}",
        "",
      ].join("\n"),
    );
    git(repoPath, "add", "calc.ts");
    git(repoPath, "commit", "-q", "-m", "initial commit");
    const initialMainSHA = git(repoPath, "rev-parse", "main");

    // 切到特性分支，让 main 处于未检出状态，并在工作区留一个未跟踪哨兵文件验证合并绝不碰工作区。
    const sourceBranch = "feat/review-calc";
    git(repoPath, "checkout", "-q", "-b", sourceBranch);
    writeFileSync(
      join(repoPath, "calc.ts"),
      [
        "export function sum(items: number[]): number {",
        "  return items.reduce((acc, n) => acc + n, 0);",
        "}",
        "",
        "export function average(items: number[]): number {",
        "  return sum(items) / items.length;",
        "}",
        "",
      ].join("\n"),
    );
    git(repoPath, "add", "calc.ts");
    git(repoPath, "commit", "-q", "-m", "add average helper");
    const sentinelContent = `untouched-${runID}\n`;
    writeFileSync(join(repoPath, "sentinel.txt"), sentinelContent);

    const { projectID } = await startProjectSession(page, projectName, repoPath);
    const issueTitle = `Code Review Task ${runID}`;
    const issueID = await createProjectIssue(page, projectID, issueTitle);
    const reviewTitle = `Add average helper ${runID}`;

    // 1. 会话内的 fake agent 用真 agrctl 发起代码审阅。
    const created = await runAgrctlInSession(
      page,
      [
        "create",
        "review",
        "--title",
        reviewTitle,
        "--base",
        "main",
        "--source",
        sourceBranch,
        "--issue",
        String(issueID),
        "--note",
        "Added average() helper for metrics.",
      ],
      repoPath,
    );
    expect(created.stderr).toBe("");
    expect(created.exitCode).toBe(0);
    expect(created.stdout).toContain("created");

    const session = sessionByPrompt(created.prompt);
    expect(session).toBeDefined();
    const createdReview = reviewByTitle(reviewTitle);
    expect(createdReview).toMatchObject({
      review_status: "pending",
      round: 1,
      issue_id: issueID,
    });

    // 2. 在审阅模块里看到该审阅，在 diff 里写行评论，提交「需修改」。
    await openReviewFromModule(page, reviewTitle);
    await page.getByTestId("review-tab-files").click();
    const diffHost = page.getByTestId("review-pierre").first();
    const lineComment = `Handle empty array before dividing (${runID})`;
    await addPierreLineComment(diffHost, 6, lineComment);

    await page.getByTestId("review-submit-open").click();
    const submitForm = page.getByTestId("submit-form");
    await expect(submitForm).toBeVisible();
    await submitForm.locator("textarea").fill("Please guard against division by zero.");
    await submitForm.getByTestId("review-request-changes").click();
    await expect.poll(() => reviewByTitle(reviewTitle)?.review_status).toBe("changes");

    // 3. 验证「需修改」消息到达了原对话，且包含评论内容。
    await expect
      .poll(() => {
        const msgs = sessionUserMessageTexts(session!.id).join("\n");
        return msgs.includes(lineComment) && msgs.includes("Please guard against division by zero.");
      })
      .toBe(true);
    await expect.poll(() => runningSessionCount()).toBe(0);

    // 4. agent 在特性分支直接修改被评论的那一行，并在原会话里用真 agrctl --ready 提交第 2 轮。
    writeFileSync(
      join(repoPath, "calc.ts"),
      [
        "export function sum(items: number[]): number {",
        "  return items.reduce((acc, n) => acc + n, 0);",
        "}",
        "",
        "export function average(items: number[]): number {",
        "  return items.length === 0 ? 0 : sum(items) / items.length;",
        "}",
        "",
      ].join("\n"),
    );
    git(repoPath, "add", "calc.ts");
    git(repoPath, "commit", "-q", "-m", "guard empty array in average");
    const headBeforeMerge = git(repoPath, "rev-parse", "HEAD");

    await page.getByTestId("nav-chat").click();
    const ready = await runAgrctlInSession(
      page,
      [
        "update",
        "review",
        String(createdReview!.id),
        "--ready",
        "--note",
        "Added empty-array guard.",
      ],
      repoPath,
    );
    expect(ready.stderr).toBe("");
    expect(ready.exitCode).toBe(0);
    await expect.poll(() => reviewByTitle(reviewTitle)?.round).toBe(2);

    // 5. 第 2 轮出现，旧对话串显示为 Outdated（已过时）。
    await openReviewFromModule(page, reviewTitle);
    const detail = page.getByTestId("review-detail-page");
    await expect(detail.getByText(/Round 2|delivered round 2/i).first()).toBeVisible();
    await page.getByTestId("review-tab-files").click();
    await expect(detail.getByText("Outdated").first()).toBeVisible();

    // 6. 批准 → squash 合并。
    await page.getByTestId("review-submit-open").click();
    await page.getByTestId("submit-form").getByTestId("review-approve").click();
    await expect.poll(() => reviewByTitle(reviewTitle)?.review_status).toBe("approved");

    await page.getByTestId("review-tab-overview").click();
    const mergeBtn = page.getByTestId("review-merge");
    await expect(mergeBtn).toBeVisible();
    await mergeBtn.click();
    // 还有没解决的讨论，合并前先确认一次。
    await page
      .getByRole("dialog", { name: "Merge into main?" })
      .getByRole("button", { name: "Squash and merge" })
      .click();
    await expect.poll(() => reviewByTitle(reviewTitle)?.review_status).toBe("merged");

    // 7. 校验基线分支包含合并提交、工作区与 HEAD 完全未动、关联任务进入已完成、会话收到合并通知。
    const mergedMainSHA = git(repoPath, "rev-parse", "main");
    expect(mergedMainSHA).not.toBe(initialMainSHA);
    expect(git(repoPath, "rev-list", "--count", "main")).toBe("2");
    expect(git(repoPath, "show", "main:calc.ts")).toContain("items.length === 0 ? 0");

    expect(git(repoPath, "rev-parse", "--abbrev-ref", "HEAD")).toBe(sourceBranch);
    expect(git(repoPath, "rev-parse", "HEAD")).toBe(headBeforeMerge);
    expect(readFileSync(join(repoPath, "sentinel.txt"), "utf8")).toBe(sentinelContent);
    expect(git(repoPath, "status", "--porcelain")).toBe("?? sentinel.txt");

    await expect.poll(() => issueByTitle(issueTitle)?.stage).toBe("done");
    await expect
      .poll(() => {
        const msgs = sessionUserMessageTexts(session!.id).join("\n");
        return msgs.includes(reviewTitle) && /已合并|merged/i.test(msgs);
      })
      .toBe(true);
    await expect.poll(() => runningSessionCount()).toBe(0);
  });

  test("Given a no-code delivery with note, checklist, Markdown and PNG, when reviewed with line comment, image pin and needs-changes mark, then approve is refused, changes reach the session, round 2 shows both versions and outdated pin, and approving finishes the task", async ({ page }) => {
    const projectName = `rev-nocode-${runID}`;
    const { projectID, projectPath } = await startProjectSession(page, projectName);
    const issueTitle = `No-Code Delivery Task ${runID}`;
    const issueID = await createProjectIssue(page, projectID, issueTitle);
    const reviewTitle = `Quarterly Metrics Report ${runID}`;

    const assetsDir = join(projectPath, "deliverables");
    mkdirSync(assetsDir, { recursive: true });
    const docPath = join(assetsDir, "report.md");
    const pngPath = join(assetsDir, "chart.png");
    const checklistPath = join(assetsDir, "checklist.json");

    writeFileSync(
      docPath,
      [
        "# Quarterly Metrics",
        "",
        "Latency stayed under 200ms in Q4.",
        "Error rate dropped by 15 percent.",
        "",
      ].join("\n"),
    );
    writeFileSync(pngPath, makeSolidPNG(64, 48, 40, 120, 210));
    writeFileSync(
      checklistPath,
      JSON.stringify([
        { id: "chk-summary", title: "Executive summary complete", state: "done" },
        { id: "chk-chart", title: "Latency chart attached", state: "done" },
      ]),
    );

    // 1. agent 用真 agrctl 交付无代码审阅（说明 + 清单 + Markdown + PNG）。
    const created = await runAgrctlInSession(
      page,
      [
        "create",
        "review",
        "--no-code",
        "--title",
        reviewTitle,
        "--issue",
        String(issueID),
        "--note",
        "Round 1 non-code delivery with report and chart.",
        "--checklist",
        checklistPath,
        "--attach",
        docPath,
        "--attach",
        pngPath,
      ],
      projectPath,
    );
    expect(created.stderr).toBe("");
    expect(created.exitCode).toBe(0);

    const session = sessionByPrompt(created.prompt);
    expect(session).toBeDefined();
    const createdReview = reviewByTitle(reviewTitle);
    expect(createdReview).toMatchObject({ review_status: "pending", round: 1, issue_id: issueID });

    // 2. 在审阅「文件」页里：标记清单一项「要改」、在 Markdown 写行评论、在图片上标点。
    await openReviewFromModule(page, reviewTitle);
    await page.getByTestId("review-tab-files").click();
    const chartItem = page
      .getByTestId("checklist-item")
      .filter({ hasText: "Latency chart attached" });
    await expect(chartItem).toBeVisible();
    await chartItem.getByTestId("checklist-mark-changes").click();
    // 标「要改」时清单项会顺手展开评论框；关掉它以免干扰后面文档/图片里的评论框定位。
    const checklistCancel = chartItem
      .getByTestId("review-comment-editor")
      .getByRole("button", { name: "Cancel" });
    if (await checklistCancel.isVisible().catch(() => false)) {
      await checklistCancel.click();
    }

    const sourceBtn = page.locator('[data-testid^="doc-view-source-"]').first();
    await expect(sourceBtn).toBeVisible();
    await sourceBtn.click();
    const docPierre = page.getByTestId("deliverable-pierre-file").first();
    const docComment = `Add p99 breakdown in section 1 (${runID})`;
    await addPierreLineComment(docPierre, 3, docComment);

    const addPinBtn = page.getByTestId("image-add-pin-kb").first();
    await expect(addPinBtn).toBeVisible();
    await addPinBtn.click();
    const pinComment = `Increase chart contrast (${runID})`;
    const pinEditor = page.getByTestId("review-comment-editor").last();
    await expect(pinEditor).toBeVisible();
    await pinEditor.locator("textarea").fill(pinComment);
    await pinEditor.getByTestId("comment-editor-submit").click();
    await expect(pinEditor).toBeHidden();

    // 3. 有「要改」条目时「通过」被拒；提交「需修改」，验证消息到达对话。
    await page.getByTestId("review-submit-open").click();
    const submitForm = page.getByTestId("submit-form");
    await expect(submitForm.getByTestId("review-approve")).toBeDisabled();
    await expect(submitForm.getByTestId("submit-approve-blocked")).toBeVisible();
    await submitForm.locator("textarea").fill("Please update the report and chart.");
    await submitForm.getByTestId("review-request-changes").click();
    await expect.poll(() => reviewByTitle(reviewTitle)?.review_status).toBe("changes");

    await expect
      .poll(() => {
        const msgs = sessionUserMessageTexts(session!.id).join("\n");
        return (
          msgs.includes(docComment) &&
          // 被评论的原文要一起带给 agent，它才知道在说哪一句。
          msgs.includes("Latency stayed under 200ms in Q4.") &&
          msgs.includes(pinComment) &&
          msgs.includes("Latency chart attached")
        );
      })
      .toBe(true);
    await expect.poll(() => runningSessionCount()).toBe(0);

    // 4. agent 交付新版本（更新 Markdown 与 PNG），用真 agrctl --ready。
    writeFileSync(
      docPath,
      [
        "# Quarterly Metrics",
        "",
        "Latency stayed under 200ms in Q4 (p99: 185ms).",
        "Error rate dropped by 15 percent.",
        "",
      ].join("\n"),
    );
    writeFileSync(pngPath, makeSolidPNG(64, 48, 20, 170, 90));
    writeFileSync(
      checklistPath,
      JSON.stringify([
        { id: "chk-summary", title: "Executive summary complete", state: "done" },
        { id: "chk-chart", title: "Latency chart attached", state: "done", note: "High-contrast v2" },
      ]),
    );

    await page.getByTestId("nav-chat").click();
    const ready = await runAgrctlInSession(
      page,
      [
        "update",
        "review",
        String(createdReview!.id),
        "--ready",
        "--note",
        "Delivered v2 report and high-contrast chart.",
        "--checklist",
        checklistPath,
        "--attach",
        docPath,
        "--attach",
        pngPath,
      ],
      projectPath,
    );
    expect(ready.stderr).toBe("");
    expect(ready.exitCode).toBe(0);
    await expect.poll(() => reviewByTitle(reviewTitle)?.round).toBe(2);

    // 5. 「自上一轮以来」展示两个版本，且旧图片标点显示为已过时（Outdated）。
    await openReviewFromModule(page, reviewTitle);
    await page.getByTestId("review-tab-files").click();
    await page.getByTestId("review-range").click();
    await page.getByRole("option", { name: /Since last round/i }).click();
    await expect(page.locator('[data-testid^="doc-diff-"]').first()).toBeVisible();
    await expect(page.getByTestId("image-compare").first()).toBeVisible();
    // 旧标点只画在旧图上；两条旧评论都还在，各自标为已过时。
    const compare = page.getByTestId("image-compare").first();
    await expect(
      compare.getByTestId("image-compare-prev").getByTestId("image-pin"),
    ).toHaveCount(1);
    await expect(
      compare.getByTestId("image-compare-curr").getByTestId("image-pin"),
    ).toHaveCount(0);
    for (const body of [docComment, pinComment]) {
      const thread = page.getByTestId("review-thread").filter({ hasText: body });
      await expect(thread).toBeVisible();
      await expect(thread.getByText("Outdated").first()).toBeVisible();
    }

    // 6. 通过审阅 → 关联任务进已完成。
    await page.getByTestId("review-tab-overview").click();
    await page.getByTestId("review-composer").getByTestId("review-approve").click();
    await expect.poll(() => reviewByTitle(reviewTitle)?.review_status).toBe("approved");
    await expect.poll(() => issueByTitle(issueTitle)?.stage).toBe("done");
    await expect.poll(() => runningSessionCount()).toBe(0);
  });

  test("Given the conversation review side window, when organizing into review it reaches the session, and a comment written while the agent is running shows Queued and can be withdrawn", async ({ page }) => {
    const projectName = `rev-side-${runID}`;
    const { projectPath } = await startProjectSession(page, projectName);

    // 先跑一轮普通消息，确保会话已落库并有可整理的上下文。
    const seedPrompt = `seed-side-review-${runID}`;
    await sendChat(page, seedPrompt);
    await expect(page.getByText(`e2e-fake-reply: ${seedPrompt}`)).toBeVisible();
    await expect.poll(() => runningSessionCount()).toBe(0);
    const session = sessionByPrompt(seedPrompt);
    expect(session).toBeDefined();

    // 1. 打开右侧「审阅」工具窗，点「整理成审阅」→ 指令到达当前会话。
    const reviewStripBtn = page.locator('[data-tool-window-button="review"]').first();
    await expect(reviewStripBtn).toBeVisible();
    await reviewStripBtn.click();
    const sidePanel = page.getByTestId("review-side-panel");
    await expect(sidePanel).toBeVisible();
    const msgCountBefore = sessionUserMessageTexts(session!.id).length;
    await sidePanel.getByTestId("side-review-organize").click();
    await expect
      .poll(() => sessionUserMessageTexts(session!.id).length)
      .toBeGreaterThan(msgCountBefore);
    await expect.poll(() => runningSessionCount()).toBe(0);

    // 2. 在该会话里建一个无代码审阅，以便侧边窗绑定到它。
    const reviewTitle = `Side Window Review ${runID}`;
    const created = await runAgrctlInSession(
      page,
      [
        "create",
        "review",
        "--no-code",
        "--title",
        reviewTitle,
        "--note",
        "Deliverable for side-panel queue test.",
      ],
      projectPath,
    );
    expect(created.stderr).toBe("");
    expect(created.exitCode).toBe(0);
    await expect(sidePanel.getByText("Deliverable for side-panel queue test.")).toBeVisible();

    // 3. 让 fake agent 进入持续运行态（e2e-hold:<releaseFile>），运行期间从侧边窗写评论。
    const releaseFile = join(mkdtempSync(join(tmpdir(), "rev-hold-")), "release");
    await sendChat(page, `e2e-hold:${releaseFile}`);
    await expect(page.getByText("e2e-hold-started")).toBeVisible();
    await expect.poll(() => runningSessionCount()).toBe(1);

    await sidePanel.getByTestId("review-submit-open").click();
    const queuedText = `Queued side-window comment ${runID}`;
    const submitForm = page.getByTestId("submit-form");
    await expect(submitForm).toBeVisible();
    await submitForm.locator("textarea").fill(queuedText);
    await submitForm.getByTestId("review-comment").click();

    // 4. 评论显示「排队中（Queued）」，并可撤回。
    const queuedBadge = sidePanel.getByTestId("queued-badge");
    await expect(queuedBadge).toBeVisible();
    await sidePanel.getByTestId("queued-withdraw").click();
    await expect(queuedBadge).toHaveCount(0);

    // 释放阻塞的 fake 轮次，保证收尾干净。
    writeFileSync(releaseFile, "go\n");
    await expect(page.getByText("e2e-hold-released")).toBeVisible();
    await expect.poll(() => runningSessionCount()).toBe(0);
  });

  test("Given a repo without origin where the base branch is checked out, when merging an approved review, then merge is refused with the reason and the review stays approved", async ({ page }) => {
    const projectName = `rev-blocked-${runID}`;
    const repoPath = join(e2eDataDir(), "projects", projectName);
    mkdirSync(repoPath, { recursive: true });
    git(repoPath, "init", "-q", "-b", "main");
    writeFileSync(join(repoPath, "app.ts"), "export const version = 1;\n");
    git(repoPath, "add", "app.ts");
    git(repoPath, "commit", "-q", "-m", "init");
    const mainSHA = git(repoPath, "rev-parse", "main");

    // 在特性分支提交改动后，故意切回 main（无 origin，且基线被检出）。
    git(repoPath, "checkout", "-q", "-b", "feat/blocked");
    writeFileSync(join(repoPath, "app.ts"), "export const version = 2;\n");
    git(repoPath, "add", "app.ts");
    git(repoPath, "commit", "-q", "-m", "bump version");
    git(repoPath, "checkout", "-q", "main");

    await startProjectSession(page, projectName, repoPath);
    const reviewTitle = `Blocked Merge Review ${runID}`;
    const created = await runAgrctlInSession(
      page,
      [
        "create",
        "review",
        "--title",
        reviewTitle,
        "--base",
        "main",
        "--source",
        "feat/blocked",
        "--note",
        "Bump version to 2.",
      ],
      repoPath,
    );
    expect(created.stderr).toBe("");
    expect(created.exitCode).toBe(0);

    await openReviewFromModule(page, reviewTitle);
    await page.getByTestId("review-composer").getByTestId("review-approve").click();
    await expect.poll(() => reviewByTitle(reviewTitle)?.review_status).toBe("approved");

    await page.getByTestId("review-merge").click();
    const refused = page.getByTestId("merge-refused");
    await expect(refused).toBeVisible();
    await expect(refused).toContainText(/checked out|worktree/i);

    expect(reviewByTitle(reviewTitle)?.review_status).toBe("approved");
    expect(git(repoPath, "rev-parse", "main")).toBe(mainSHA);
  });

  test("Given a deterministic code diff with an unresolved line comment, when rendered in unified/split and light/dark modes, then screenshots match the checked-in baselines", async ({ page }, testInfo: TestInfo) => {
    // 只有当前平台存在基线（或显式刷新基线时）才比对；CI（ubuntu-22.04）若尚未生成
    // linux 基线则明确跳过并说明原因，而不是用 macOS 基线误报。
    const probeBaseline = join(
      THIS_DIR,
      "review.spec.ts-snapshots",
      `diff-unified-light-chromium-${process.platform}.png`,
    );
    const updating =
      testInfo.config.updateSnapshots === "all" ||
      testInfo.config.updateSnapshots === "changed";
    if (!updating && !existsSync(probeBaseline)) {
      test.skip(
        true,
        `No diff screenshot baseline for platform "${process.platform}" (${probeBaseline}); see e2e/README.md to generate baselines in this environment`,
      );
    }

    await page.setViewportSize({ width: 1440, height: 900 });
    const projectName = `rev-visual-${runID}`;
    const repoPath = join(e2eDataDir(), "projects", projectName);
    mkdirSync(repoPath, { recursive: true });
    git(repoPath, "init", "-q", "-b", "main");
    mkdirSync(join(repoPath, "src"), { recursive: true });
    writeFileSync(
      join(repoPath, "src", "math.ts"),
      [
        "export function clamp(value: number, min: number, max: number): number {",
        "  if (value < min) return min;",
        "  if (value > max) return max;",
        "  return value;",
        "}",
        "",
      ].join("\n"),
    );
    git(repoPath, "add", "src/math.ts");
    git(repoPath, "commit", "-q", "-m", "init math");

    git(repoPath, "checkout", "-q", "-b", "feat/clamp-guard");
    writeFileSync(
      join(repoPath, "src", "math.ts"),
      [
        "export function clamp(value: number, min: number, max: number): number {",
        "  if (min > max) {",
        "    throw new RangeError('min must be <= max');",
        "  }",
        "  if (value < min) return min;",
        "  if (value > max) return max;",
        "  return value;",
        "}",
        "",
      ].join("\n"),
    );
    git(repoPath, "add", "src/math.ts");
    git(repoPath, "commit", "-q", "-m", "validate clamp bounds");

    await startProjectSession(page, projectName, repoPath);
    const reviewTitle = "Visual Diff Baseline Review";
    const created = await runAgrctlInSession(
      page,
      [
        "create",
        "review",
        "--title",
        reviewTitle,
        "--base",
        "main",
        "--source",
        "feat/clamp-guard",
        "--note",
        "Validate min/max bounds.",
      ],
      repoPath,
    );
    expect(created.stderr).toBe("");
    expect(created.exitCode).toBe(0);

    await openReviewFromModule(page, reviewTitle);
    await page.getByTestId("review-tab-files").click();
    const diffHost = page.getByTestId("review-pierre").first();
    // 写入并发布一条未解决行评论，使未解决行标记在截图中稳定呈现。
    await addPierreLineComment(diffHost, 3, "Include min and max values in the error message.");
    await page.getByTestId("review-submit-open").click();
    await page.getByTestId("submit-form").getByTestId("review-request-changes").click();
    // 提交落定后评论才从「待提交」变成已发出；截图要的是已发出的样子。
    await expect(diffHost.getByTestId("review-thread").getByText("Resolve")).toBeVisible();
    await expect.poll(() => runningSessionCount()).toBe(0);

    const setTheme = async (theme: "light" | "dark") => {
      const toggle = page.getByRole("button", { name: /^Toggle theme/ });
      for (let i = 0; i < 4; i++) {
        const isDark = await page.evaluate(() =>
          document.documentElement.classList.contains("dark"),
        );
        if (isDark === (theme === "dark")) break;
        await toggle.click();
      }
      await expect
        .poll(() =>
          page.evaluate(() => document.documentElement.classList.contains("dark")),
        )
        .toBe(theme === "dark");
      await page.evaluate(() => document.fonts.ready);
    };

    const shotTarget = () => page.getByTestId("review-pierre").first();

    for (const theme of ["light", "dark"] as const) {
      await setTheme(theme);
      for (const mode of ["unified", "split"] as const) {
        await page.getByTestId(`review-mode-${mode}`).click();
        await expect(shotTarget()).toBeVisible();
        await expect(shotTarget()).toHaveScreenshot(`diff-${mode}-${theme}.png`, {
          animations: "disabled",
          maxDiffPixelRatio: 0.02,
        });
      }
    }
  });
});
