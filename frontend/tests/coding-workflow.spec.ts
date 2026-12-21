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
      await fields.getByRole("group", { name: "Coding provider" }).locator(`input[value="${step.payload.agent}"]`).check();
    }
    await planner.getByRole("button", { name: "Prepare workflow", exact: true }).click();
    const review = page.getByRole("dialog", { name: "Action details" });
    await expect(review.getByText("Coding steps")).toBeVisible();
    await expect(review.getByText("fixture-codex", { exact: true })).toBeVisible();
    await expect(review.getByText("2".repeat(40), { exact: true })).toBeVisible();
    await review.getByRole("button", { name: "Approve", exact: true }).click();
    await expect(review.getByText("Reports ready", { exact: true })).toBeVisible();
  } finally {
    await page.request.delete("/api/me", { headers: { Origin: new URL(baseURL!).origin }, data: { confirmation: "DELETE" } });
  }
});

test("Home reviews an ordered coding proposal and displays the resulting reports", async ({ page }) => {
  const id = "af603fee-4566-4dd8-83f1-1c9003c489fd";
  const endpoint = "/api/workflows/" + id;
  const goal = "Review parser coverage, then review the documentation examples";
  const approval = { hash: "reviewed-coding-plan", version: 1 };
  const steps = [
    { repository: "fixture/parser", agent: "codex", base: "1".repeat(40), summary: "Parser findings" },
    { repository: "fixture/docs", agent: "claude", base: "2".repeat(40), summary: "Documentation findings" },
  ];
  let approved = false;
  await page.route("**/api/**", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/me") return route.fulfill({ json: { id: "fixture-owner", email: "coding@example.test" } });
    if (path === "/api/assistant/turn") {
      expect(route.request().postDataJSON().message).toBe(goal);
      return route.fulfill({ json: { workflow: id, turnId: 1, answer: "I prepared this for your review." } });
    }
    if (path === endpoint + "/approve") {
      expect(route.request().postDataJSON()).toEqual(approval);
      approved = true;
      return route.fulfill({ json: true });
    }
    if (path === endpoint) return route.fulfill({ json: {
      id, goal, version: approval.version, plan_hash: approval.hash, completion: "coding_reports",
      state: approved ? "reports_ready" : "awaiting_approval", evidence: {},
      steps: steps.map(({ summary, ...payload }, i) => ({
        id: String(i), workflow_step: i + 1, tool: "coding.run", state: approved ? "observed" : "approval",
        payload: { ...payload, model: "fixture-" + payload.agent, intent: "review" },
        outcome: approved ? { summary } : {},
      })),
    } });
    return route.fulfill({ json: path === "/api/overview" ? { hasSources: true } : path === "/api/proactive/briefing" ? { suggestions: [] } : [] });
  });
  await page.goto("/");
  await page.getByLabel("Ask Continuum").fill(goal);
  await page.getByRole("button", { name: "Ask", exact: true }).click();
  const review = page.getByRole("article", { name: "Action review" });
  await expect(review.getByText("Each step starts after the previous step returns a matching report.", { exact: false })).toBeVisible();
  const reviewedSteps = review.getByRole("listitem");
  await expect(reviewedSteps.nth(0)).toContainText("fixture/parser");
  await expect(reviewedSteps.nth(1)).toContainText("fixture/docs");
  await reviewedSteps.nth(1).getByText("Exact action details").click();
  await expect(reviewedSteps.nth(1)).toContainText(steps[1].base);
  await expect(reviewedSteps.nth(1)).toContainText("fixture-claude");
  expect(approved).toBe(false);
  await review.getByRole("button", { name: "Approve", exact: true }).click();
  await expect(review.getByRole("status")).toHaveText("Reports ready");
  await expect(reviewedSteps.nth(0)).toContainText(steps[0].summary);
  await expect(reviewedSteps.nth(1)).toContainText(steps[1].summary);
  await expect(review.getByText("Review any suggested changes before applying them.", { exact: false })).toBeVisible();
});

test("active coding runs show live milestones and keep technical details collapsed", async ({page})=>{
  const id="4a77eb93-5a28-4c37-b804-124dda348c5e";
  const run={
    id,title:"Review the parser",tool:"coding.run",state:"executing",activity_group:"running",phase:"Running Codex",
    created_at:"2026-12-13T12:00:00Z",payload_hash:"fixture-hash",
    payload:{repository:"fixture/parser",intent:"review",agent:"codex"},
  };
  await page.route("**/api/**",route=>{
    const path=new URL(route.request().url()).pathname;
    if(path==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"run@example.test"}});
    if(path==="/api/runs")return route.fulfill({json:[run]});
    if(path==="/api/runs/"+id)return route.fulfill({json:{...run,events:[
      {id:1,stage:"provider",created_at:"2026-12-13T12:00:01Z",data:{stage:"sandbox",phase:"Preparing isolated workspace",summary:"Preparing a workspace from the approved commit."}},
      {id:2,stage:"provider",created_at:"2026-12-13T12:00:02Z",data:{stage:"provider_started",phase:"Running Codex",summary:"The coding agent started."}},
    ]}});
    return route.fulfill({json:path==="/api/overview"?{hasSources:true}:path==="/api/proactive/briefing"?{suggestions:[]}:[]});
  });
  await page.goto("/");
  await expect(page.getByRole("region",{name:"In motion"})).toContainText("Running Codex");
  await page.getByRole("button",{name:"Agents",exact:true}).click();
  const running=page.getByRole("region",{name:"In progress"});
  await expect(running).toContainText("Running Codex");
  await running.getByRole("button",{name:"View Review the parser"}).click();
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.locator(".review-order")).toContainText("Running Codex");
  await review.getByRole("button",{name:"Log",exact:true}).click();
  const log=review.getByRole("region",{name:"Run log"});
  await expect(log).toContainText("Preparing isolated workspace");
  await expect(log).toContainText("The coding agent started.");
  const event=log.getByRole("listitem").last();
  await expect(event.locator("pre")).toBeHidden();
  await event.getByText("Technical details",{exact:true}).click();
  await expect(event.locator("pre")).toContainText("provider_started");
});
