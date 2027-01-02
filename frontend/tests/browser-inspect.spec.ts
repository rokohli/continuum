import { expect, test } from "@playwright/test";

test("Settings computer-use safety gate enables loopback inspect and pairs detected host", async ({ page }) => {
  const fp = "a".repeat(64);
  let policy = {
    browserEnabled: false,
    desktopEnabled: false,
    allowWrites: false,
    allowDownloads: false,
    allowUploads: false,
    isolatedProfile: true,
    credentialMode: "owner_takeover_only",
    allowedOrigins: [] as string[],
    allowedApps: [] as string[],
    maxDownloadBytes: 5242880,
    emergencyStop: false,
    stopReason: "",
    policyVersion: 1,
    pairedHosts: 0,
    runtimeAvailable: false,
    runtimeHosts: [
      { profileId: "continuum-local", fingerprint: fp, runtime: "playwright-core/1.65.1", loopbackOnly: true },
    ],
  };
  const hosts: {
    id: string;
    label: string;
    fingerprint: string;
    profileId: string;
    status: string;
    browserAllowed: boolean;
    desktopAllowed: boolean;
  }[] = [];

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
      policy = {
        ...policy,
        ...body,
        policyVersion: policy.policyVersion + 1,
        runtimeAvailable: hosts.some((h) => h.status === "paired" && h.browserAllowed),
      };
      return json(policy);
    }
    if (path === "computer-use/hosts" && req.method() === "GET") return json(hosts);
    if (path === "computer-use/hosts" && req.method() === "POST") {
      const body = req.postDataJSON();
      const host = {
        id: "11111111-1111-1111-1111-111111111111",
        label: body.label,
        fingerprint: body.fingerprint,
        profileId: body.profileId,
        status: "paired",
        browserAllowed: true,
        desktopAllowed: false,
      };
      hosts.push(host);
      policy = { ...policy, pairedHosts: hosts.length, runtimeAvailable: true };
      return json({ host, pairingToken: "cu_testtoken" }, 201);
    }
    if (path === "computer-use/hosts/11111111-1111-1111-1111-111111111111" && req.method() === "DELETE") {
      hosts[0].status = "revoked";
      policy = { ...policy, pairedHosts: 0, runtimeAvailable: false };
      return json(hosts[0]);
    }
    return json([]);
  });

  await page.goto("/?view=settings");
  const gate = page.getByRole("region", { name: "Computer-use safety gate" });
  await expect(gate).toBeVisible();
  await expect(gate.getByText("Gated & disabled")).toBeVisible();
  await expect(gate.getByText("Runtime unavailable")).toBeVisible();
  await expect(gate.getByText("Start the isolated runner and check host pairing")).toBeVisible();
  await expect(gate.getByText("Clear")).toBeVisible();

  await gate.getByRole("button", { name: "Enable browser inspection" }).click();
  await expect(gate.getByRole("button", { name: "Disable browser inspection" })).toBeVisible();

  await gate.getByLabel("Allowed loopback origin").fill("http://127.0.0.1:43210");
  await gate.getByRole("button", { name: "Add origin" }).click();
  await expect(gate.getByText("http://127.0.0.1:43210")).toBeVisible();

  await gate.getByRole("button", { name: "Pair detected host" }).click();
  await expect(gate.getByText("Runtime ready")).toBeVisible();
  await expect(gate.getByText("Loopback inspect ready")).toBeVisible();
  await expect(gate.getByRole("list", { name: "Paired computer-use hosts" }).getByText("continuum-local")).toBeVisible();

  // Live readiness transition while Settings stays open (without manual reload).
  policy = { ...policy, runtimeAvailable: false, emergencyStop: false };
  await expect(gate.getByText("Runtime unavailable", { exact: true })).toBeVisible({ timeout: 8_000 });
  policy = { ...policy, runtimeAvailable: true, browserEnabled: false, emergencyStop: true, stopReason: "Stopped for check" };
  await expect(gate.getByText("Runtime ready", { exact: true })).toBeVisible({ timeout: 8_000 });
  await expect(gate.getByText("Emergency stop active").first()).toBeVisible();
  await expect(gate.getByText("Browser off")).toBeVisible();
});

test("Threads retains browser.inspect redacted receipt across reload", async ({ page }) => {
  const threadId = "22222222-2222-2222-2222-222222222222";
  const runId = "33333333-3333-3333-3333-333333333333";
  await page.route("**/api/**", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname.replace(/^\/api\//, "");
    const json = (data: unknown, status = 200) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) });

    if (path === "me") return json({ id: "u1", email: "owner@example.test" });
    if (path === "settings") return json({ timezone: "UTC", inference: "ollama", model: "qwen3:4b", approvalPolicy: "ask" });
    if (path === "assistant/threads") return json([{ id: threadId, title: "Inspect fixture", turn_count: 1 }]);
    if (path === "assistant/turns") {
      return json([
        {
          id: 1,
          question: "Inspect http://127.0.0.1:43210/page",
          reply: { answer: "The fixture code is ORCHID-4829.", run: runId },
        },
      ]);
    }
    if (path === `runs/${runId}`) {
      return json({
        id: runId,
        tool: "browser.inspect",
        state: "observed",
        payload: { url: "http://127.0.0.1:43210/page", hostId: "11111111-1111-1111-1111-111111111111", profileId: "continuum-local" },
        payload_hash: "h",
        created_at: new Date().toISOString(),
        execute_until: new Date(Date.now() + 60_000).toISOString(),
        provider_ref: "browser:" + runId,
        outcome: {
          origin: "http://127.0.0.1:43210",
          url: "http://127.0.0.1:43210/page",
          title: "Fixture Console",
          profileId: "continuum-local",
          domHash: "abcdef1234567890".repeat(4),
          blockedRequests: 2,
          summary: "Inspected Fixture Console (http://127.0.0.1:43210) in isolated read-only mode.",
        },
        events: [],
      });
    }
    return json([]);
  });

  await page.goto(`/?view=threads&thread=${threadId}`);
  await expect(page.getByText("The fixture code is ORCHID-4829.")).toBeVisible();
  await expect(page.getByText("Inspected").first()).toBeVisible();
  await expect(page.getByText("continuum-local")).toBeVisible();
  await expect(page.getByText("abcdef123456")).toBeVisible();
  await expect(page.getByText("Blocked: 2")).toBeVisible();
});
