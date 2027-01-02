import { expect, test } from "@playwright/test";

test("Settings toggles explicit allowWrites off by default for loopback submits", async ({ page }) => {
  const fp = "a".repeat(64);
  let policy = {
    browserEnabled: true,
    desktopEnabled: false,
    allowWrites: false,
    allowDownloads: false,
    allowUploads: false,
    isolatedProfile: true,
    credentialMode: "owner_takeover_only",
    allowedOrigins: ["http://127.0.0.1:43210"],
    allowedApps: [],
    maxDownloadBytes: 5242880,
    emergencyStop: false,
    policyVersion: 2,
    pairedHosts: 1,
    runtimeAvailable: true,
    runtimeHosts: [
      { profileId: "continuum-local", fingerprint: fp, runtime: "playwright-core/1.65.1", loopbackOnly: true },
    ],
  };

  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname.replace(/^\/api\//, "");
    const json = (data: unknown, status = 200) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) });

    if (path === "me") return json({ id: "u1", email: "owner@example.test" });
    if (path === "settings") return json({ timezone: "UTC", inference: "ollama", model: "qwen3:4b", approvalPolicy: "ask" });
    if (path === "diagnostics") return json({ overall: "ok", checks: [] });
    if (path === "computer-use/policy" && req.method() === "GET") return json(policy);
    if (path === "computer-use/policy" && req.method() === "PUT") {
      const body = req.postDataJSON();
      policy = { ...policy, ...body, policyVersion: policy.policyVersion + 1 };
      return json(policy);
    }
    if (path === "computer-use/hosts") {
      return json([{
        id: "11111111-1111-4111-8111-111111111111",
        label: "Local isolated browser",
        fingerprint: fp,
        profileId: "continuum-local",
        status: "paired",
        browserAllowed: true,
        desktopAllowed: false,
      }]);
    }
    return json([]);
  });

  await page.goto("/?view=settings");
  const gate = page.getByRole("region", { name: "Computer-use safety gate" });
  await expect(gate.getByText("Loopback inspect ready")).toBeVisible();
  await expect(gate.getByText("Read-only (writes off)")).toBeVisible();
  await gate.getByRole("button", { name: "Allow loopback form submits" }).click();
  await expect(gate.getByText("Loopback inspect & submit ready")).toBeVisible();
  await expect(gate.getByRole("button", { name: "Disable loopback form submits" })).toBeVisible();
});

test("Threads renders browser.submit approval details, takeover resume, and uncertain messaging", async ({ page }) => {
  const threadId = "22222222-2222-4222-8222-222222222222";
  const submitRunId = "33333333-3333-4333-8333-333333333333";
  const takeoverRunId = "44444444-4444-4444-8444-444444444444";
  const uncertainRunId = "55555555-5555-4555-8555-555555555555";
  const freshRunId = "66666666-6666-4666-8666-666666666666";

  let submitState = "approval";
  let takeoverState = "waiting";
  let takeoverFreshId = "";
  let cancelledTakeover = false;

  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname.replace(/^\/api\//, "");
    const json = (data: unknown, status = 200) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) });

    if (path === "me") return json({ id: "u1", email: "owner@example.test" });
    if (path === "settings") return json({ timezone: "UTC", inference: "ollama", model: "qwen3:4b", approvalPolicy: "full" });
    if (path === "assistant/threads") return json([{ id: threadId, title: "Submit form", turn_count: 3 }]);
    if (path === "assistant/turns") {
      return json([
        { id: 1, question: "Submit form", reply: { answer: "Prepared submission.", run: submitRunId } },
        { id: 2, question: "Inspect login", reply: { answer: "Stopped at login gate.", run: takeoverRunId } },
        { id: 3, question: "Check crash", reply: { answer: "Submission outcome uncertain.", run: uncertainRunId } },
      ]);
    }
    if (path === `runs/${submitRunId}/approve` && req.method() === "POST") {
      submitState = "executing";
      return json({ state: "queued" });
    }
    if (path === `runs/${takeoverRunId}/resume` && req.method() === "POST") {
      takeoverState = "cancelled";
      takeoverFreshId = freshRunId;
      return json({ state: "cancelled", freshObservationRunId: freshRunId });
    }
    if (path === `runs/${takeoverRunId}/cancel` && req.method() === "POST") {
      cancelledTakeover = true;
      takeoverState = "cancelled";
      return json({ state: "cancelled" });
    }
    if (path === `runs/${uncertainRunId}/reconcile` && req.method() === "POST") {
      return json({ state: "uncertain", reconciliationRunId: freshRunId });
    }
    if (path === `runs/${submitRunId}`) {
      return json({
        id: submitRunId,
        tool: "browser.submit",
        state: submitState,
        payload: {
          url: "http://127.0.0.1:43210/form",
          hostId: "11111111-1111-4111-8111-111111111111",
          profileId: "continuum-local",
          observationRunId: "77777777-7777-4777-8777-777777777777",
          domHash: "abcdef1234567890".repeat(4),
          targetSelector: "form#feedback-form",
          formValues: { name: "Ada Lovelace", note: "Release check", api_token: "raw-should-mask" },
        },
        payload_hash: "h-submit",
        created_at: new Date().toISOString(),
        execute_until: new Date(Date.now() + 600_000).toISOString(),
        provider_ref: "browser-submit:" + submitRunId,
        outcome: submitState === "verified" ? {
          origin: "http://127.0.0.1:43210",
          resultUrl: "http://127.0.0.1:43210/done",
          profileId: "continuum-local",
          preDomHash: "abcdef1234567890".repeat(4),
          postDomHash: "1234567890abcdef".repeat(4),
          readBackVerified: true,
          statusText: "Saved OK-42",
          blockedRequests: 1,
        } : {},
        events: [],
      });
    }
    if (path === `runs/${takeoverRunId}`) {
      return json({
        id: takeoverRunId,
        tool: "browser.submit",
        state: takeoverState,
        payload: { url: "http://127.0.0.1:43210/login", hostId: "11111111-1111-4111-8111-111111111111", profileId: "continuum-local" },
        payload_hash: "h-takeover",
        created_at: new Date().toISOString(),
        execute_until: new Date(Date.now() + 600_000).toISOString(),
        provider_ref: "",
        outcome: {
          takeoverRequired: true,
          takeoverReason: "login_form",
          ...(takeoverFreshId ? { freshObservationRunId: takeoverFreshId } : {}),
        },
        events: [],
      });
    }
    if (path === `runs/${freshRunId}`) {
      return json({
        id: freshRunId,
        tool: "browser.inspect",
        state: "observed",
        payload: { url: "http://127.0.0.1:43210/login", hostId: "11111111-1111-4111-8111-111111111111", profileId: "continuum-local" },
        payload_hash: "h-fresh",
        created_at: new Date().toISOString(),
        execute_until: new Date(Date.now() + 60_000).toISOString(),
        provider_ref: "browser:" + freshRunId,
        outcome: { profileId: "continuum-local", domHash: "9".repeat(64) },
        events: [],
      });
    }
    if (path === `runs/${uncertainRunId}`) {
      return json({
        id: uncertainRunId,
        tool: "browser.submit",
        state: "uncertain",
        payload: { url: "http://127.0.0.1:43210/form", hostId: "11111111-1111-4111-8111-111111111111", profileId: "continuum-local" },
        payload_hash: "h-uncertain",
        created_at: new Date().toISOString(),
        execute_until: new Date(Date.now() + 600_000).toISOString(),
        provider_ref: "",
        can_reconcile: true,
        outcome: { error: "Runner disconnected after submit started" },
        events: [],
      });
    }
    return json([]);
  });

  await page.goto(`/?view=threads&thread=${threadId}`);
  const sealed = page.getByLabel("Sealed browser submission details");
  await expect(sealed.getByText("http://127.0.0.1:43210", { exact: true })).toBeVisible();
  await expect(sealed.getByText("http://127.0.0.1:43210/form", { exact: true })).toBeVisible();
  await expect(sealed.getByText("form#feedback-form")).toBeVisible();
  await expect(sealed.getByText("11111111-1111-4111-8111-111111111111")).toBeVisible();
  await expect(sealed.getByText("continuum-local")).toBeVisible();
  await expect(sealed.getByText("abcdef123456")).toBeVisible();
  await expect(sealed.getByText("Ada Lovelace")).toBeVisible();
  await expect(sealed.getByText("raw-should-mask")).toHaveCount(0);
  await expect(sealed.getByText("[REDACTED]")).toBeVisible();

  await page.getByRole("button", { name: "Approve" }).click();
  await expect(page.getByText("Pending execution and read-back verification before confirming the outcome.")).toBeVisible();
  await expect(page.getByText("Submitted & verified")).toHaveCount(0);
  submitState = "verified";
  await expect(page.getByText("Submitted & verified").first()).toBeVisible({ timeout: 5_000 });
  await expect(page.getByText("Read-back verified")).toBeVisible();
  await expect(page.getByText("Saved OK-42")).toBeVisible();

  await expect(page.getByText("Owner takeover required").first()).toBeVisible();
  await page.getByRole("button", { name: "Re-inspect / Resume" }).click();
  await expect(page.getByText("Fresh observation started:")).toBeVisible();
  await expect(page.getByRole("link", { name: "Open inspection run" })).toHaveAttribute("href", `/?view=agent&kind=run&action=${freshRunId}`);
  await expect(page.getByText("Inspected").first()).toBeVisible();

  // Reload preserves link to fresh observation run from persisted outcome.
  await page.reload();
  await expect(page.getByRole("link", { name: "Open inspection run" })).toHaveAttribute("href", `/?view=agent&kind=run&action=${freshRunId}`);
  await expect(page.getByText("do not blindly retry")).toBeVisible();
  await expect(page.getByRole("button", { name: "Check outcome" })).toBeVisible();
  expect(cancelledTakeover).toBe(false);
});

test("Legacy owner_takeover_required run displays takeover banner, Re-inspect / Resume, and Cancel", async ({ page }) => {
  const legacyId = "88888888-8888-4888-8888-888888888888";
  let state = "owner_takeover_required";

  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname.replace(/^\/api\//, "");
    const json = (data: unknown, status = 200) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) });

    if (path === "me") return json({ id: "u1", email: "owner@example.test" });
    if (path === "settings") return json({ timezone: "UTC", inference: "ollama", model: "qwen3:4b", approvalPolicy: "ask" });
    if (path === `runs/${legacyId}/cancel` && req.method() === "POST") {
      state = "cancelled";
      return json({ state: "cancelled" });
    }
    if (path === `runs/${legacyId}`) {
      return json({
        id: legacyId,
        tool: "browser.inspect",
        state,
        payload: { url: "http://127.0.0.1:43210/login", hostId: "11111111-1111-4111-8111-111111111111", profileId: "continuum-local" },
        payload_hash: "h-legacy",
        created_at: new Date().toISOString(),
        execute_until: new Date(Date.now() + 600_000).toISOString(),
        provider_ref: "",
        outcome: { takeoverRequired: true, takeoverReason: "login_form" },
        events: [],
      });
    }
    return json([]);
  });

  await page.goto(`/?view=agent&kind=run&action=${legacyId}`);
  await expect(page.getByText("Owner takeover required").first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Re-inspect / Resume" })).toBeVisible();
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("button", { name: "Re-inspect / Resume" })).toHaveCount(0);
});
