import fs from "node:fs";
import path from "node:path";
import { expect, test } from "@playwright/test";
import { attachDiagnostics, signInDedicatedAccount, verifyRevisionAndHealth } from "./helpers/live";

const REQUIRE_LIVE = process.env.CONTINUUM_PHASE4_REQUIRE_LIVE === "1";
const EXPECTED_REVISION = process.env.EXPECTED_REVISION?.trim() || undefined;
const TARGET_REL_PATH = "work/browser-review.md";

function resolveConfig() {
  const email = process.env.CONTINUUM_PHASE4_BROWSER_EMAIL?.trim() || "";
  const password = process.env.CONTINUUM_PHASE4_BROWSER_PASSWORD ?? "";
  const filesRoot = process.env.CONTINUUM_FILES_ROOT?.trim() || "";
  const baseUrl = process.env.PLAYWRIGHT_BASE_URL?.trim() || "";
  const apiUrl = process.env.PLAYWRIGHT_API_URL?.trim() || "";

  const missing: string[] = [];
  if (!email) missing.push("CONTINUUM_PHASE4_BROWSER_EMAIL");
  if (!password) missing.push("CONTINUUM_PHASE4_BROWSER_PASSWORD");
  if (!filesRoot) missing.push("CONTINUUM_FILES_ROOT");

  if (REQUIRE_LIVE) {
    if (!baseUrl) missing.push("PLAYWRIGHT_BASE_URL");
    if (!apiUrl) missing.push("PLAYWRIGHT_API_URL");
    if (missing.length > 0) {
      throw new Error(
        `Missing required writable-file verification env vars: ${missing.join(", ")}. ` +
          "Run ./scripts/verify_writable_files.sh (or make verify-writable-files) to provision an isolated disposable stack.",
      );
    }
  }

  return { email, password, filesRoot, baseUrl, apiUrl, missing };
}

test("reviews an exact file workflow, applies it, and reads back the result", async ({ page }) => {
  const cfg = resolveConfig();
  test.skip(!REQUIRE_LIVE && cfg.missing.length > 0, "Requires a disposable account and writable fixture mount");

  const resolvedRoot = path.resolve(cfg.filesRoot);
  const workDir = path.join(resolvedRoot, "work");
  const targetFile = path.join(resolvedRoot, TARGET_REL_PATH);
  expect(fs.existsSync(workDir) && fs.statSync(workDir).isDirectory(), `Expected fixture directory ${workDir}`).toBe(true);
  expect(fs.existsSync(targetFile), `Fixture destination ${targetFile} must be absent before test starts`).toBe(false);

  const marker = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  const goal = `Write my project review (${marker})`;
  const earlyContent = `# Early review\nDraft marker: ${marker}`;
  const approvedContent = `# Approved project review\n\nApproved marker: ${marker}`;

  const diag = attachDiagnostics(page, { secretsToRedact: [cfg.password] });
  const revisionInfo = await verifyRevisionAndHealth(page, EXPECTED_REVISION);
  expect(revisionInfo.webRevision.length).toBeGreaterThan(0);
  expect(revisionInfo.apiRevision.length).toBeGreaterThan(0);

  // 1. Sign in, select work/, and enable writes in Settings.
  await signInDedicatedAccount(page, cfg.email, cfg.password);
  const meRes = await page.request.get("/api/me");
  expect(meRes.status()).toBe(200);
  const me = (await meRes.json()) as { id?: string; email?: string };
  expect(me.email?.toLowerCase()).toBe(cfg.email.toLowerCase());

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "Sources", exact: true }).click();
  await page.getByRole("button", { name: "Choose folders", exact: true }).click();
  const folderDialog = page.getByRole("dialog", { name: "Local folders" });
  await folderDialog.getByRole("checkbox", { name: "work", exact: true }).check();
  await folderDialog.getByRole("checkbox", { name: "Allow Continuum to edit these folders", exact: true }).check();
  await folderDialog.getByRole("button", { name: "Save folders", exact: true }).click();
  await expect(folderDialog).toBeHidden({ timeout: 15_000 });

  // 2. Prepare a file-write workflow in Agents and verify diff, pending state, and host absence.
  await page.getByRole("button", { name: "Agents", exact: true }).click();
  await page.getByRole("button", { name: "Plan a workflow", exact: true }).click();
  const actions = page.getByRole("dialog");
  await actions.getByLabel("Goal", { exact: true }).fill(goal);
  await actions.getByRole("button", { name: "Add explicit step" }).click();
  await actions.getByLabel("File path", { exact: true }).fill(TARGET_REL_PATH);
  await actions.getByLabel("Proposed contents", { exact: true }).fill(earlyContent);
  await actions.getByRole("button", { name: "Prepare workflow", exact: true }).click();

  const review = page.getByRole("article", { name: "Action review" });
  await expect(review.getByRole("status")).toHaveText("Waiting for approval");
  const initialDiff = review.getByLabel("Proposed file changes", { exact: true });
  await expect(initialDiff).toContainText("+# Early review");
  await expect(initialDiff).toContainText(`+Draft marker: ${marker}`);

  const hostAbsentAfterPrepare = !fs.existsSync(targetFile);
  expect(hostAbsentAfterPrepare, `File ${targetFile} must not exist before approval`).toBe(true);

  // 3. Revise proposal with distinguishable content and verify Version 2, diff, and host absence.
  await review.getByRole("button", { name: "Revise" }).click();
  await page.getByRole("textbox", { name: "Proposed contents", exact: true }).fill(approvedContent);
  await page.getByRole("button", { name: "Prepare new version", exact: true }).click();

  await expect(review.getByRole("status")).toHaveText("Waiting for approval");
  await expect(review.getByText(/Version 2/)).toBeVisible();
  await expect(review.getByText("Changes since version 1")).toBeVisible();
  const revisedDiff = review.getByLabel("Proposed file changes", { exact: true });
  await expect(revisedDiff).toContainText("+# Approved project review");
  await expect(revisedDiff).toContainText(`+Approved marker: ${marker}`);
  await expect(revisedDiff).not.toContainText("# Early review");
  await expect(revisedDiff).not.toContainText(`Draft marker: ${marker}`);

  const hostAbsentAfterRevise = !fs.existsSync(targetFile);
  expect(hostAbsentAfterRevise, `File ${targetFile} must not exist after revision before approval`).toBe(true);

  // 4. Approve revised version, wait for terminal completion, assert exact host content, read back, and reload.
  await review.getByRole("button", { name: "Approve version 2" }).click();
  await expect(review.getByRole("status")).toHaveText("Complete", { timeout: 20_000 });
  await expect(review.getByText("File change confirmed.", { exact: true })).toBeVisible();

  expect(fs.existsSync(targetFile), `Approved file ${targetFile} should exist on host`).toBe(true);
  const diskContent = fs.readFileSync(targetFile, "utf8");
  const hostExactMatchAfterApprove = diskContent === approvedContent;
  expect(diskContent, "Host file contents must match approved content exactly").toBe(approvedContent);

  await page.getByRole("dialog", { name: "Action details" }).getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Plan a workflow", exact: true }).click();
  await actions.getByText("Read a local document", { exact: true }).click();
  await actions.getByLabel("Document path", { exact: true }).fill(TARGET_REL_PATH);
  await actions.getByRole("button", { name: "Read document", exact: true }).click();
  const readBackPre = actions.locator("form pre");
  await expect(readBackPre).toHaveText(approvedContent);
  const readBackExactMatch = (await readBackPre.textContent()) === approvedContent;
  await actions.getByRole("button", { name: "Close", exact: true }).click();

  // Reload to verify the completed workflow persists in Agents -> History and opens cleanly.
  await page.goto("/?view=agent&tab=history");
  await page.reload();
  const escapedGoal = goal.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const goalEntries = page.getByRole("listitem").filter({ hasText: goal });
  await expect(goalEntries).toHaveCount(2, { timeout: 15_000 });
  await expect(goalEntries.filter({ hasText: "Cancelled" })).toHaveCount(1);
  const completedEntry = goalEntries.filter({ hasText: "Complete" });
  await expect(completedEntry).toHaveCount(1);
  await completedEntry.getByRole("button", { name: new RegExp(`^View ${escapedGoal}$`) }).click();
  const persistedReview = page.getByRole("article", { name: "Action review" });
  await expect(persistedReview.getByRole("status")).toHaveText("Complete");
  await expect(persistedReview.getByText(/Version 2/)).toBeVisible();
  await expect(persistedReview.getByText("File change confirmed.", { exact: true })).toBeVisible();
  const reloadPersisted = true;

  const screenshotPath = process.env.CONTINUUM_PHASE4_SCREENSHOT_PATH?.trim();
  if (screenshotPath) {
    fs.mkdirSync(path.dirname(screenshotPath), { recursive: true });
    await page.screenshot({ path: screenshotPath, animations: "disabled" });
  } else {
    await page.screenshot({ path: test.info().outputPath("writable-file-complete.png"), animations: "disabled" });
  }

  diag.assertClean();

  const resultPath = process.env.CONTINUUM_PHASE4_RESULT_PATH?.trim();
  if (resultPath) {
    fs.mkdirSync(path.dirname(resultPath), { recursive: true });
    fs.writeFileSync(
      resultPath,
      JSON.stringify(
        {
          web_revision: revisionInfo.webRevision,
          api_revision: revisionInfo.apiRevision,
          schema: revisionInfo.schema ?? null,
          target_path: TARGET_REL_PATH,
          host_absent_after_prepare: hostAbsentAfterPrepare,
          host_absent_after_revise: hostAbsentAfterRevise,
          host_exact_match_after_approve: hostExactMatchAfterApprove,
          read_back_exact_match: readBackExactMatch,
          reload_persisted: reloadPersisted,
          console_errors: diag.consoleErrors.length,
          page_errors: diag.pageErrors.length,
          network_failures: diag.networkFailures.length,
          status: "PASS",
        },
        null,
        2,
      ) + "\n",
    );
  }
});
