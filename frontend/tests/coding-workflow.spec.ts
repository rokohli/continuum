import { expect, test } from "@playwright/test";

test("reviews the exact steps of a coding workflow before approval", async ({ page, baseURL }) => {
  const id = "4a77eb93-5a28-4c37-b804-124dda348c5e";
  const goal = "Review parser and documentation";
  const steps = [
    { tool: "coding.run", payload: { repository: "fixture/parser", prompt: "Review parser test coverage", intent: "review", agent: "codex" } },
    { tool: "coding.run", payload: { repository: "fixture/docs", prompt: "Review the documentation examples", intent: "review", agent: "claude" } },
  ];
  let state = "awaiting_approval";
  await page.route("**/api/workflows", route => {
    if (route.request().method() === "GET") return route.fulfill({ json: [] });
    expect(route.request().postDataJSON()).toMatchObject({ goal, steps });
    return route.fulfill({ json: { id }, status: 201 });
  });
  await page.route("**/api/workflows/" + id, route => route.fulfill({
    json: {
      id, goal, state, completion: "coding_reports", version: 1, plan_hash: "fixture-plan-hash",
      expires_at: "2099-01-01T00:00:00Z", evidence: {},
      steps: steps.map((step, i) => ({
        ...step, id: String(i), state: state === "reports_ready" ? "observed" : "approval", workflow_step: i + 1,
        payload: { ...step.payload, model: "fixture-" + step.payload.agent, base: String(i + 1).repeat(40), minutes: 10 },
      })),
    },
  }));
  await page.route("**/api/workflows/" + id + "/approve", route => {
    expect(route.request().postDataJSON()).toEqual({ hash: "fixture-plan-hash", version: 1 });
    state = "reports_ready";
    return route.fulfill({ json: true });
  });
  try {
    await page.goto("/?view=coding");
    await page.getByLabel("Email address").fill("coding-plan-" + Date.now() + "@example.test");
    await page.getByLabel("Password").fill("A private coding test passphrase");
    await page.getByRole("button", { name: "Create account", exact: true }).click();
    await page.getByRole("button", { name: "Plan coding workflow", exact: true }).click();
    const planner = page.getByRole("dialog", { name: "Plan coding workflow" });
    await planner.getByRole("textbox", { name: "Goal", exact: true }).fill(goal);
    for (const [i, step] of steps.entries()) {
      const fields = planner.getByRole("group", { name: new RegExp("^Step " + (i + 1) + "\\b") });
      await fields.getByRole("textbox", { name: "Repository" }).fill(step.payload.repository);
      await fields.getByRole("textbox", { name: "Coding prompt" }).fill(step.payload.prompt);
      await fields.getByRole("combobox", { name: "Coding provider" }).selectOption(step.payload.agent);
    }
    await planner.getByRole("button", { name: "Prepare workflow", exact: true }).click();
    const review = page.getByRole("dialog", { name: "Coding workflow review" });
    await expect(review.getByText("Coding steps")).toBeVisible();
    await expect(review.getByText("fixture-codex", { exact: true })).toBeVisible();
    await review.getByText("Code version", { exact: true }).nth(1).click();
    await expect(review.getByText("2".repeat(40), { exact: true })).toBeVisible();
    await review.getByRole("button", { name: "Approve", exact: true }).click();
    await expect(review.getByText("Reports ready", { exact: true })).toBeVisible();
  } finally {
    await page.request.delete("/api/me", { headers: { Origin: new URL(baseURL!).origin }, data: { confirmation: "DELETE" } });
  }
});
