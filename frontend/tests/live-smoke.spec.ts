import { expect, test } from "@playwright/test";
import {
  attachDiagnostics,
  deleteSyntheticAccount,
  registerSyntheticAccount,
  signInDedicatedAccount,
  verifyRevisionAndHealth,
} from "./helpers/live";

const READONLY_SMOKE = process.env.CONTINUUM_SMOKE_READONLY === "1";
const EXPECTED_REVISION = process.env.EXPECTED_REVISION?.trim() || undefined;
const TEST_EMAIL = process.env.CONTINUUM_TEST_EMAIL?.trim() || "";
const TEST_PASSWORD = process.env.CONTINUUM_TEST_PASSWORD ?? "";

test.describe("Live end-to-end browser verification (unmocked)", () => {
  let syntheticAccountCreated = false;

  test.afterEach(async ({ page, baseURL }) => {
    if (syntheticAccountCreated && baseURL) {
      syntheticAccountCreated = false;
      await deleteSyntheticAccount(page, baseURL);
    }
  });

  test("@smoke verifies running web/API revision, health readiness, and clean initial render", async ({ page }) => {
    const diag = attachDiagnostics(page);
    const info = await verifyRevisionAndHealth(page, EXPECTED_REVISION);

    expect(info.webRevision.length).toBeGreaterThan(0);
    expect(info.apiRevision.length).toBeGreaterThan(0);
    await expect(page.getByLabel("Email address")).toBeVisible();
    await expect(page.getByLabel("Password")).toBeVisible();
    await expect(page.getByRole("button", { name: "Create account", exact: true })).toBeVisible();

    diag.assertClean();
  });

  test("@smoke @live exercises full-stack workspace, Memory persistence, Home turn, worker execution, and agent grant lifecycle", async ({
    page,
  }) => {
    test.skip(READONLY_SMOKE, "Skipped mutable synthetic journey when CONTINUUM_SMOKE_READONLY=1");
    test.setTimeout(90_000);

    const diag = attachDiagnostics(page);
    await verifyRevisionAndHealth(page, EXPECTED_REVISION);

    await registerSyntheticAccount(page, "smoke");
    syntheticAccountCreated = true;

      // 1. Load Demo Workspace and verify persistence across full page reload.
      await page.getByRole("button", { name: "Settings", exact: true }).click();
      await page.getByRole("link", { name: "Sources", exact: true }).click();
      await page.getByRole("button", { name: "Load demo workspace", exact: true }).click();
      await expect(page.getByText("Demo workspace", { exact: true })).toBeVisible();
      await page.reload();
      await expect(page.getByRole("button", { name: "Manage Sample data", exact: true })).toBeVisible();

      // 2. Memory create -> reload persistence -> search -> correct -> search verification (real PostgreSQL + pgvector).
      const marker = "smoke-" + Date.now();
      const initialColor = `cerulean-${marker}`;
      const correctedColor = `emerald-${marker}`;
      const initialPref = `For ${marker} verification, my preferred chart accent is ${initialColor}.`;
      const updatedPref = `For ${marker} verification, my preferred chart accent is ${correctedColor}.`;

      await page.getByRole("button", { name: "Memory", exact: true }).click();
      await page.getByRole("button", { name: "Add preference", exact: true }).click();
      await page.getByLabel("Statement", { exact: true }).fill(initialPref);
      await page.getByRole("button", { name: "Save memory", exact: true }).click();
      await expect(page.getByText("Memory saved", { exact: true })).toBeVisible();

      await page.reload();
      await page.getByRole("button", { name: "Memory", exact: true }).click();
      const memorySearch = page.getByRole("searchbox", { name: "Ask your memory", exact: true });
      await memorySearch.fill(`What is my chart accent preference for ${marker}?`);
      await page.getByRole("button", { name: "Search", exact: true }).click();
      await expect(page.locator(".answer")).toContainText(initialColor);

      await page.getByRole("button", { name: new RegExp(initialColor) }).click();
      const editor = page.getByRole("region", { name: "Selected memory", exact: true });
      await editor.getByRole("button", { name: "Correct", exact: true }).click();
      await editor.getByRole("textbox", { name: "Statement", exact: true }).fill(updatedPref);
      await editor.getByRole("button", { name: "Save memory", exact: true }).click();
      await expect(page.locator(".answer")).toHaveCount(0);

      await memorySearch.fill(`What is my chart accent preference for ${marker}?`);
      await page.getByRole("button", { name: "Search", exact: true }).click();
      await expect(page.locator(".answer")).toContainText(correctedColor);
      await expect(page.locator(".answer")).not.toContainText(initialColor);

      // 3. Real Home conversation turn (unmocked: works with local Ollama or deterministic offline fallback).
      await page.getByRole("button", { name: "Home", exact: true }).click();
      const conversation = page.getByRole("region", { name: "Conversation" });
      const askInput = page.getByLabel("Ask Continuum");
      await askInput.fill("What did I decide about my project architecture?");
      await askInput.press("Enter");
      await expect(
        conversation.getByText(/Go modular monolith|Architecture decision for Studio Relay|Studio Relay/i).first(),
      ).toBeVisible({ timeout: 25_000 });
      await conversation.getByText(/Supporting sources|Related sources/).first().click();
      await expect(conversation.locator("details a").first()).toBeVisible();

      // 4. Real Commitment -> Prepare -> Request approval -> Approve -> Worker execution & persistence.
      await page.getByRole("button", { name: "Agents", exact: true }).click();
      await page.getByRole("button", { name: "Commitments", exact: true }).click();
      await page.getByRole("button", { name: /share the latest design handoff/i }).click();
      await page.getByRole("button", { name: "Confirm", exact: true }).click();
      await page.getByRole("button", { name: "Prepare action" }).click();
      await expect(page.getByLabel("Recipient")).toHaveValue("mira@example.test");
      await page.getByRole("button", { name: "Request approval" }).click();
      await page.getByRole("button", { name: "Approve", exact: true }).click();
      await expect(page.getByText("Demo action verified.")).toBeVisible({ timeout: 20_000 });
      await page.getByRole("button", { name: "Close", exact: true }).click();

      // Verify state persisted across reload.
      await page.reload();
      await page.getByRole("button", { name: "Agents", exact: true }).click();
      await page.getByRole("button", { name: "Commitments", exact: true }).click();
      await expect(page.getByRole("button", { name: /share the latest design handoff/i })).toContainText(
        "Waiting",
      );

      // 4b. Confirm a project commitment and add a project objective, then verify Project Memory Overview & Goals (P1-16).
      await page.getByRole("button", { name: /Fix delayed webhook retries/i }).click();
      await page.getByRole("button", { name: "Confirm", exact: true }).click();
      await expect(page.getByLabel("Change task status")).toHaveValue("open");
      await page.getByRole("button", { name: "Close", exact: true }).click();
      await page.getByRole("button", { name: "Memory", exact: true }).click();
      await page.getByRole("button", { name: "Add note", exact: true }).click();
      await page.getByLabel("Type").selectOption("decision");
      await page.getByLabel("Project (optional)").selectOption({ label: "studio/relay" });
      await page.getByLabel("Statement", { exact: true }).fill("Keep background jobs in Postgres for Studio Relay");
      await page.getByRole("button", { name: "Save memory", exact: true }).click();
      await expect(page.getByText("Memory saved", { exact: true })).toBeVisible();

      await page.getByRole("button", { name: "Add note", exact: true }).click();
      await page.getByLabel("Project (optional)").selectOption({ label: "studio/relay" });
      await page.getByLabel("Statement", { exact: true }).fill("Objective: Keep background jobs in Postgres");
      await page.getByRole("button", { name: "Save memory", exact: true }).click();
      await expect(page.getByText("Memory saved", { exact: true })).toBeVisible();

      await page.getByRole("navigation", { name: "Projects" }).getByRole("button", { name: "studio/relay" }).click();
      await expect(page.getByRole("region", { name: "Next tasks" })).toContainText("Fix delayed webhook retries");
      await expect(page.getByRole("region", { name: "Current decisions" })).toContainText(
        "Keep background jobs in Postgres for Studio Relay",
      );
      await page.getByRole("group", { name: "Project views" }).getByRole("button", { name: "Work", exact: true }).click();
      await expect(page.getByRole("region", { name: "Goals" })).toContainText("Keep background jobs in Postgres");
      await page.reload();
      await expect(page.getByRole("region", { name: "Next tasks" })).toContainText("Fix delayed webhook retries");

      // 5. Coding agent shared-memory grant issue and revoke lifecycle.
      await page.getByRole("button", { name: "Settings", exact: true }).click();
      await page.getByRole("link", { name: "General", exact: true }).click();
      const systemHealth = page.getByRole("region", { name: "System health" });
      await expect(systemHealth).toBeVisible();
      await expect(systemHealth.getByRole("list", { name: "Subsystem health" })).toContainText("Migrations");
      await expect(systemHealth.getByRole("list", { name: "Subsystem health" })).toContainText("Last verified backup");
      const cuGate = page.getByRole("region", { name: "Computer-use safety gate" });
      await expect(cuGate).toBeVisible();
      await expect(cuGate).toContainText("Gated & disabled");
      await cuGate.getByRole("button", { name: "Engage emergency stop", exact: true }).click();
      await expect(cuGate).toContainText("Emergency stop active");
      await page.reload();
      await expect(page.getByRole("region", { name: "Computer-use safety gate" })).toContainText("Emergency stop active");
      await page.getByRole("region", { name: "Computer-use safety gate" }).getByRole("button", { name: "Clear emergency stop", exact: true }).click();
      await expect(page.getByRole("region", { name: "Computer-use safety gate" })).toContainText("Gated & disabled");
      await page.getByRole("link", { name: "AI and models", exact: true }).click();
      await expect(page.getByRole("heading", { name: "Local models & embeddings" })).toBeVisible();
      await expect(page.getByText("Ollama endpoint", { exact: true })).toBeVisible();
      await page.getByRole("link", { name: "Advanced", exact: true }).click();
      await page.getByRole("button", { name: "Diagnostics and audit log", exact: true }).click();
      await expect(page.getByRole("list", { name: "Subsystem diagnostics" })).toContainText("Storage");
      const [bundleDownload] = await Promise.all([
        page.waitForEvent("download"),
        page.getByRole("button", { name: "Download diagnostic bundle", exact: true }).click(),
      ]);
      expect(bundleDownload.suggestedFilename()).toMatch(/^continuum-diagnostics-.*\.json$/);
      const bundleRes = await page.request.get("/api/diagnostics/bundle");
      expect(bundleRes.status()).toBe(200);
      const bundleJson = (await bundleRes.json()) as { subsystems?: { id: string }[]; redactions?: string[] };
      expect(bundleJson.subsystems?.length).toBe(7);
      expect(bundleJson.redactions?.length).toBeGreaterThan(0);

      await page.getByRole("link", { name: "Sources", exact: true }).click();
      await page.getByRole("button", { name: "Manage coding agents", exact: true }).click();
      await page.getByText("Manual & project-scoped tokens", { exact: true }).click();
      const workspaceAccess = page.getByRole("region", { name: "Workspace access" });
      await workspaceAccess.getByRole("button", { name: "Issue Codex token", exact: true }).click();
      await expect(workspaceAccess.getByLabel("Codex token", { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Disconnect Codex", exact: true }).click();
      await expect(page.getByRole("button", { name: "Connect Codex", exact: true })).toBeVisible();

      await page.getByRole("button", { name: "Home", exact: true }).click();
      await expect(page.getByLabel("Ask Continuum")).toBeVisible();
      await page.screenshot({ path: "../.continuum/verification/live-smoke-home.png", animations: "disabled" });

      diag.assertClean();
  });

  test("@smoke @live verifies dedicated test account read-only navigation across primary destinations", async ({
    page,
  }) => {
    test.skip(
      !TEST_EMAIL || !TEST_PASSWORD,
      "Set CONTINUUM_TEST_EMAIL and CONTINUUM_TEST_PASSWORD to run authenticated read-only smoke",
    );

    const diag = attachDiagnostics(page, { secretsToRedact: [TEST_PASSWORD] });
    await verifyRevisionAndHealth(page, EXPECTED_REVISION);
    await signInDedicatedAccount(page, TEST_EMAIL, TEST_PASSWORD);

    const meRes = await page.request.get("/api/me");
    expect(meRes.status()).toBe(200);

    // Traverse primary destinations without mutating user or production data.
    await expect(page.getByLabel("Ask Continuum")).toBeVisible();
    await page.getByRole("button", { name: "Threads", exact: true }).click();
    await expect(page.getByRole("heading", { name: "Threads" })).toBeVisible();
    await page.getByRole("button", { name: "Memory", exact: true }).click();
    await expect(page.getByRole("searchbox", { name: "Ask your memory" })).toBeVisible();
    await page.getByRole("button", { name: "Agents", exact: true }).click();
    await expect(page.getByRole("region", { name: "Needs your approval" })).toBeVisible();
    await page.getByRole("button", { name: "Settings", exact: true }).click();
    await expect(page.getByRole("navigation", { name: "Settings sections" })).toBeVisible();

    // Sign out cleanly so no session persists in any artifacts.
    await page.getByRole("link", { name: "General", exact: true }).click();
    await page.getByRole("button", { name: "Sign out", exact: true }).click();
    await expect(page.getByLabel("Email address")).toBeVisible();

    diag.assertClean();
  });
});
