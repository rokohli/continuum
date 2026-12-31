import { expect, test } from "@playwright/test";

test.afterEach(async ({ page, baseURL }) => {
  await page.request.delete("/api/me", {
    headers: { Origin: new URL(baseURL!).origin },
    data: { confirmation: "DELETE" },
  });
});

test("Budget gates persist limits, surface Home exhaustion, and recover after reset", async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin;
  const email = `budget-${Date.now()}@example.test`;

  await page.goto("/");
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password").fill("A synthetic budget passphrase");
  await page.getByRole("button", { name: "Create account", exact: true }).click();
  await expect(page.getByRole("button", { name: "Settings", exact: true })).toBeVisible();

  // Persist dailyTokens and maxConcurrentCoding via Settings API and verify diagnostics window.
  const patchLimits = await page.request.patch("/api/settings", {
    headers: { Origin: origin },
    data: { dailyCents: 100, dailyTokens: 5000, maxConcurrentCoding: 1 },
  });
  expect(patchLimits.ok()).toBeTruthy();

  const diagBefore = await (await page.request.get("/api/diagnostics")).json();
  expect(diagBefore.budget.dailyTokensLimit).toBe(5000);
  expect(diagBefore.budget.maxConcurrentCoding).toBe(1);
  expect(diagBefore.budget.dailyCentsLimit).toBe(100);

  // Settings UI displays and persists cloud budget across reload.
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "AI and models", exact: true }).click();
  const centsInput = page.getByLabel("Daily cloud budget (cents)");
  await expect(centsInput).toBeVisible();
  await centsInput.fill("25");
  const saved = page.waitForResponse((res) => res.url().includes("/api/settings") && res.request().method() === "PATCH");
  await page.getByRole("button", { name: "Save settings", exact: true }).click();
  expect((await saved).ok()).toBeTruthy();
  await page.reload();
  await expect(page.getByLabel("Daily cloud budget (cents)")).toHaveValue("25");

  // Reset dailyTokens and maxConcurrentCoding back to 0 (unlimited) and confirm persistence.
  const resetLimits = await page.request.patch("/api/settings", {
    headers: { Origin: origin },
    data: { dailyTokens: 0, maxConcurrentCoding: 0 },
  });
  expect(resetLimits.ok()).toBeTruthy();
  const settingsAfterReset = await (await page.request.get("/api/settings")).json();
  expect(settingsAfterReset.dailyTokens).toBe(0);
  expect(settingsAfterReset.maxConcurrentCoding).toBe(0);

  // Verify Home surfaces budget exhaustion error and recovers on retry once reset/released.
  await page.getByRole("button", { name: "Home", exact: true }).click();
  let attempt = 0;
  await page.route("**/api/assistant/turn", async (route) => {
    attempt += 1;
    if (attempt === 1) {
      return route.fulfill({
        status: 429,
        contentType: "application/json",
        body: JSON.stringify({
          error: "Daily token budget reached. Wait for the rolling 24-hour window to reset or increase dailyTokens in Settings.",
        }),
      });
    }
    if (attempt === 2) {
      return route.fulfill({
        status: 429,
        contentType: "application/json",
        body: JSON.stringify({
          error: "Maximum concurrent coding runs reached. Wait for an active run to finish or increase maxConcurrentCoding in Settings.",
        }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ answer: "Recovered after budget reset." }),
    });
  });

  const input = page.getByLabel("Ask Continuum");
  await input.fill("Check token budget gate");
  await input.press("Enter");
  await expect(page.getByText(/Daily token budget reached/)).toBeVisible();

  await input.fill("Check concurrency budget gate");
  await input.press("Enter");
  await expect(page.getByText(/Maximum concurrent coding runs reached/)).toBeVisible();

  await input.fill("Retry after releasing budget");
  await input.press("Enter");
  await expect(page.getByText("Recovered after budget reset.")).toBeVisible();
});
