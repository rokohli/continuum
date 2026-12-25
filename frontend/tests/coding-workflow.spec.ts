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

test("coding run prepares verified patch apply review while keeping patch download", async ({page})=>{
  const runId="4a77eb93-5a28-4c37-b804-124dda348c5e";
  const applyId="9f77eb93-5a28-4c37-b804-124dda348c5e";
  const base="1".repeat(40);
  const digest="a".repeat(64);
  const diff="diff --git a/baseline/app.go b/workspace/app.go\n--- a/baseline/app.go\n+++ b/workspace/app.go\n@@ -1 +1 @@\n-const v = 1\n+const v = 2\n";
  let approved=false;
  const codingRun={
    id:runId,title:"Fix retry constant",tool:"coding.run",state:"observed",activity_group:"history",
    created_at:"2026-12-21T12:00:00Z",payload_hash:"run-hash",
    payload:{repository:"fixture/parser",intent:"coding",agent:"codex",base},
    outcome:{summary:"Updated constant",files:["app.go"],diff},
  };
  const applyRun={
    id:applyId,title:"Apply verified patch to fixture/parser",tool:"coding.apply",
    state:approved?"verified":"approval",activity_group:approved?"history":"approval",
    created_at:"2026-12-21T12:01:00Z",execute_until:"2099-01-01T00:00:00Z",payload_hash:"apply-hash",
    payload:{title:"Apply verified patch to fixture/parser",repository:"fixture/parser",base,sourceRunId:runId,artifactDigest:digest,artifactBytes:diff.length,artifactFiles:["app.go"]},
    outcome:{},
  };
  await page.route("**/api/**",route=>{
    const url=new URL(route.request().url());
    const path=url.pathname;
    if(path==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"apply@example.test"}});
    if(path==="/api/coding")return route.fulfill({json:{enabled:true,available:true,repositories:["fixture/parser"],providers:[]}});
    if(path==="/api/runs"&&route.request().method()==="GET")return route.fulfill({json:[codingRun]});
    if(path==="/api/runs"&&route.request().method()==="POST"){
      const body=route.request().postDataJSON();
      if(body.preview&&body.tool==="email.draft"){
        return route.fulfill({json:{tool:"email.draft",payload:{to:"",subject:"",body:""},connection:"",sourceHash:"",description:"Draft an email in Gmail",demo:false}});
      }
      if(body.preview){
        expect(body).toMatchObject({tool:"coding.apply",parentRun:runId,preview:true});
        return route.fulfill({json:{tool:"coding.apply",payload:applyRun.payload,connection:"",sourceHash:"",description:"Apply a verified coding patch to the approved target repository",demo:false}});
      }
      expect(body).toMatchObject({tool:"coding.apply",parentRun:runId});
      return route.fulfill({status:201,json:{id:applyId,hash:"apply-hash",state:"approval"}});
    }
    if(path==="/api/runs/"+runId)return route.fulfill({json:codingRun});
    if(path==="/api/runs/"+applyId)return route.fulfill({json:{...applyRun,state:approved?"verified":"approval",outcome:approved?{diffVerified:true,artifactDigest:digest,verification:"Approved patch verified against base commit and applied cleanly to target checkout."}:{}}});
    if(path==="/api/runs/"+applyId+"/approve"){
      expect(route.request().postDataJSON()).toEqual({hash:"apply-hash"});
      approved=true;
      return route.fulfill({json:{state:"queued"}});
    }
    return route.fulfill({json:path==="/api/overview"?{hasSources:true}:path==="/api/proactive/briefing"?{suggestions:[]}:path==="/api/settings"?{}:[]});
  });
  await page.goto("/?view=agent");
  await page.getByRole("button",{name:"Prepare a single action",exact:true}).click();
  const genericDraft=page.getByRole("dialog",{name:"Prepare an action"});
  await expect(genericDraft.getByRole("group",{name:"Action type"})).toBeVisible();
  await expect(genericDraft.getByRole("radio",{name:"Apply verified patch"})).toHaveCount(0);
  await genericDraft.getByRole("button",{name:"Close",exact:true}).click();

  await page.goto("/?view=coding");
  await page.getByRole("button",{name:/fixture\/parser/}).click();
  const dialog=page.getByRole("dialog",{name:"Action details"});
  await dialog.getByText("Suggested code changes",{exact:true}).click();
  await expect(dialog.getByRole("button",{name:"Download patch",exact:true})).toBeVisible();
  await dialog.getByRole("button",{name:"Prepare patch apply",exact:true}).click();
  const draft=page.getByRole("dialog",{name:"Prepare an action"});
  await expect(draft.getByLabel("Patch SHA-256 digest")).toHaveValue(digest);
  await draft.getByRole("button",{name:"Request approval",exact:true}).click();
  await expect(dialog.getByRole("status")).toHaveText("Waiting for approval");
  await expect(dialog).toContainText(digest);
  await dialog.getByRole("button",{name:"Approve",exact:true}).click();
  await expect(dialog.getByRole("status")).toHaveText("Verified");
});

test("plans a coding DAG workflow, rejects cycles, and reviews dependency status", async ({ page, baseURL }) => {
  const id = "7c2f3f48-41b4-4cc4-a92a-e63e0d8c0f11";
  const goal = "Run parallel audits before synthesis";
  const expectedSteps = [
    { tool: "coding.run", dependsOn: [], payload: { repository: "fixture/api", prompt: "Audit API handlers", intent: "review", agent: "codex" } },
    { tool: "coding.run", dependsOn: [], payload: { repository: "fixture/ui", prompt: "Audit UI components", intent: "review", agent: "claude" } },
    { tool: "coding.run", dependsOn: [1, 2], payload: { repository: "fixture/docs", prompt: "Summarize findings", intent: "review", agent: "codex" } },
  ];
  let workflowState = "awaiting_approval";
  await page.route("**/api/workflows", route => {
    if (route.request().method() === "GET") return route.fulfill({ json: [] });
    const body = route.request().postDataJSON();
    if (Array.isArray(body?.steps) && body.steps[0]?.dependsOn?.includes(2) && body.steps[1]?.dependsOn?.includes(1)) {
      return route.fulfill({ status: 409, json: { error: "Coding workflow dependencies cannot contain a cycle" } });
    }
    expect(body).toMatchObject({ goal, steps: expectedSteps });
    return route.fulfill({ status: 201, json: { id } });
  });
  await page.route("**/api/workflows/" + id, route => route.fulfill({
    json: {
      id, goal, state: workflowState, completion: "coding_reports", dag: true, version: 1, plan_hash: "dag-plan-hash",
      expires_at: "2099-01-01T00:00:00Z", evidence: {},
      steps: expectedSteps.map((step, i) => ({
        ...step,
        id: "dag-step-" + i,
        workflow_step: i + 1,
        depends_on: step.dependsOn,
        state: workflowState === "partially_completed"
          ? (i === 0 ? "failed" : i === 1 ? "observed" : "cancelled")
          : "approval",
        payload: { ...step.payload, model: "fixture-" + step.payload.agent, base: String(i + 1).repeat(40), minutes: 10 },
        outcome: workflowState === "partially_completed" && i === 2
          ? { error: "Blocked because prerequisite step 1 ended as failed", blockedByStep: 1 }
          : workflowState === "partially_completed" && i === 1
            ? { summary: "UI audit complete" }
            : {},
      })),
    },
  }));
  await page.route("**/api/workflows/" + id + "/approve", route => {
    expect(route.request().postDataJSON()).toEqual({ hash: "dag-plan-hash", version: 1 });
    workflowState = "partially_completed";
    return route.fulfill({ json: true });
  });
  try {
    await page.goto("/?view=coding");
    await page.getByLabel("Email address").fill("coding-dag-" + Date.now() + "@example.test");
    await page.getByLabel("Password").fill("A private coding dag test passphrase");
    await page.getByRole("button", { name: "Create account", exact: true }).click();
    await page.getByRole("button", { name: "Plan coding workflow", exact: true }).click();
    const planner = page.getByRole("dialog", { name: "Plan coding workflow" });
    await planner.getByRole("textbox", { name: "Goal", exact: true }).fill(goal);
    await planner.getByRole("radio", { name: "Dependency graph (parallel / DAG)", exact: true }).check();
    await planner.getByRole("button", { name: "Add coding step", exact: true }).click();

    for (const [i, step] of expectedSteps.entries()) {
      const fields = planner.getByRole("group", { name: new RegExp("^Step " + (i + 1) + "\\b") });
      await fields.getByRole("textbox", { name: "Repository" }).fill(step.payload.repository);
      await fields.getByRole("textbox", { name: "Coding prompt" }).fill(step.payload.prompt);
      await fields.getByRole("group", { name: "Coding provider" }).locator(`input[value="${step.payload.agent}"]`).check();
    }

    // Exercise cycle rejection from backend before fixing prerequisites to a valid diamond/fan-in DAG.
    const step1 = planner.getByRole("group", { name: /^Step 1\b/ });
    const step2 = planner.getByRole("group", { name: /^Step 2\b/ });
    const step3 = planner.getByRole("group", { name: /^Step 3\b/ });
    await step1.getByRole("checkbox", { name: "Step 2", exact: true }).check();
    await step2.getByRole("checkbox", { name: "Step 1", exact: true }).check();
    await planner.getByRole("button", { name: "Prepare workflow", exact: true }).click();
    await expect(planner.getByRole("alert")).toContainText("cannot contain a cycle");

    await step1.getByRole("checkbox", { name: "Step 2", exact: true }).uncheck();
    await step2.getByRole("checkbox", { name: "Step 1", exact: true }).uncheck();
    await step3.getByRole("checkbox", { name: "Step 1", exact: true }).check();
    await step3.getByRole("checkbox", { name: "Step 2", exact: true }).check();
    await expect(step3.locator("legend").first()).toContainText("After step 1, 2");
    await planner.getByRole("button", { name: "Prepare workflow", exact: true }).click();

    const review = page.getByRole("dialog", { name: "Action details" });
    const graph = review.getByRole("list", { name: "Dependency graph" });
    await expect(graph).toContainText("Step 1 · fixture/api · Ready immediately");
    await expect(graph).toContainText("Step 2 · fixture/ui · Ready immediately");
    await expect(graph).toContainText("Step 3 · fixture/docs · After step 1, 2");
    await review.getByRole("button", { name: "Approve", exact: true }).click();
    await expect(review.getByRole("status")).toHaveText("Partially complete");
    await expect(graph).toContainText("Blocked because prerequisite step 1 ended as failed");
  } finally {
    await page.request.delete("/api/me", { headers: { Origin: new URL(baseURL!).origin }, data: { confirmation: "DELETE" } });
  }
});

test("skips exhausted uncertain steps when reconciling a coding DAG workflow", async ({ page }) => {
  const id = "8d3a1c19-7a04-4e6a-9870-3b2a58c2c8e1";
  const endpoint = "/api/workflows/" + id;
  const plan = { hash: "dag-reconcile-hash", version: 1 };
  let reconciled = false;
  await page.route("**/api/**", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/me") return route.fulfill({ json: { id: "fixture-owner", email: "dag-reconcile@example.test" } });
    if (path === "/api/assistant/turns") return route.fulfill({ json: [] });
    if (path === "/api/assistant/turn") return route.fulfill({ json: { turnId: 1, workflow: id } });
    if (path === endpoint + "/reconcile") {
      expect(route.request().postDataJSON()).toEqual({ ...plan, step: 2 });
      reconciled = true;
      return route.fulfill({ json: true });
    }
    if (path === endpoint) return route.fulfill({
      json: {
        id,
        goal: "Parallel DAG recovery",
        state: "waiting",
        completion: "coding_reports",
        dag: true,
        version: plan.version,
        plan_hash: plan.hash,
        expires_at: "2099-01-01T00:00:00Z",
        evidence: {},
        steps: [
          {
            id: "step-1",
            workflow_step: 1,
            workflow_retries: 2,
            depends_on: [],
            tool: "coding.run",
            state: "uncertain",
            payload: { repository: "fixture/one", agent: "codex", intent: "review" },
            outcome: { error: "Receipt mismatch" },
          },
          {
            id: "step-2",
            workflow_step: 2,
            workflow_retries: reconciled ? 1 : 0,
            depends_on: [],
            tool: "coding.run",
            state: reconciled ? "observed" : "uncertain",
            payload: { repository: "fixture/two", agent: "claude", intent: "review" },
            outcome: reconciled ? { summary: "Step 2 recovered" } : { error: "Awaiting receipt check" },
          },
        ],
      },
    });
    return route.fulfill({ json: path === "/api/overview" ? { hasSources: true } : path === "/api/proactive/briefing" ? { suggestions: [] } : path === "/api/settings" ? {} : [] });
  });

  await page.goto("/");
  await page.getByLabel("Ask Continuum").fill("Parallel DAG recovery");
  await page.getByRole("button", { name: "Ask", exact: true }).click();
  const review = page.getByRole("article", { name: "Action review" });
  const graph = review.getByRole("list", { name: "Dependency graph" });
  await expect(graph.getByRole("listitem").nth(0)).toContainText("Recovery checks exhausted (2 of 2 used)");
  await expect(graph.getByRole("button", { name: "Check coding result for step 1" })).toHaveCount(0);
  await expect(graph.getByRole("button", { name: "Check coding result for step 2" })).toBeVisible();
  const checkButton = review.getByRole("button", { name: "Check coding result", exact: true });
  await expect(checkButton).toBeVisible();
  await checkButton.click();
  await expect(review).toContainText("Step 2 recovered");
  expect(reconciled).toBe(true);
});

test("targets explicit parallel steps on reconcile and renders exhausted-recovery state without dead-end", async ({ page }) => {
  const id = "9e4b2d20-8b15-4f7b-a981-4c3b69d3d9f2";
  const endpoint = "/api/workflows/" + id;
  const plan = { hash: "dag-explicit-step-hash", version: 1 };
  let step2Observed = false;
  let step1Exhausted = false;
  let cancelled = false;

  await page.route("**/api/**", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/me") return route.fulfill({ json: { id: "fixture-owner", email: "dag-explicit@example.test" } });
    if (path === "/api/assistant/turns") return route.fulfill({ json: [] });
    if (path === "/api/assistant/turn") return route.fulfill({ json: { turnId: 1, workflow: id } });
    if (path === endpoint + "/reconcile") {
      expect(route.request().postDataJSON()).toEqual({ ...plan, step: 2 });
      step2Observed = true;
      step1Exhausted = true;
      return route.fulfill({ json: true });
    }
    if (path === endpoint + "/cancel") {
      expect(route.request().postDataJSON()).toEqual(plan);
      cancelled = true;
      return route.fulfill({ json: true });
    }
    if (path === endpoint) return route.fulfill({
      json: {
        id,
        goal: "Explicit parallel DAG recovery",
        state: cancelled ? "cancelled" : "waiting",
        cancelled_at: cancelled ? "2026-12-24T12:00:00Z" : undefined,
        completion: "coding_reports",
        dag: true,
        version: plan.version,
        plan_hash: plan.hash,
        expires_at: "2099-01-01T00:00:00Z",
        evidence: {},
        steps: [
          {
            id: "step-1",
            workflow_step: 1,
            workflow_retries: step1Exhausted ? 2 : 0,
            depends_on: [],
            tool: "coding.run",
            state: "uncertain",
            payload: { repository: "fixture/one", agent: "codex", intent: "review" },
            outcome: { error: "Receipt mismatch" },
          },
          {
            id: "step-2",
            workflow_step: 2,
            workflow_retries: step2Observed ? 1 : 0,
            depends_on: [],
            tool: "coding.run",
            state: step2Observed ? "observed" : "uncertain",
            payload: { repository: "fixture/two", agent: "claude", intent: "review" },
            outcome: step2Observed ? { summary: "Step 2 reconciled explicitly" } : { error: "Awaiting receipt check" },
          },
          {
            id: "step-3",
            workflow_step: 3,
            workflow_retries: 0,
            depends_on: [2],
            tool: "coding.run",
            state: step2Observed ? "observed" : "approval",
            payload: { repository: "fixture/three", agent: "codex", intent: "review" },
            outcome: step2Observed ? { summary: "Step 3 completed" } : {},
          },
        ],
      },
    });
    return route.fulfill({ json: path === "/api/overview" ? { hasSources: true } : path === "/api/proactive/briefing" ? { suggestions: [] } : path === "/api/settings" ? {} : [] });
  });

  await page.goto("/");
  await page.getByLabel("Ask Continuum").fill("Explicit parallel DAG recovery");
  await page.getByRole("button", { name: "Ask", exact: true }).click();
  const review = page.getByRole("article", { name: "Action review" });
  const graph = review.getByRole("list", { name: "Dependency graph" });

  // Both parallel steps are checkable; explicitly target step 2 from the Dependency graph list without duplicate footer button.
  await expect(review).toContainText("2 coding runs still need to be checked.");
  await expect(review.getByRole("button", { name: "Check coding result", exact: true })).toHaveCount(0);
  const step1Check = graph.getByRole("button", { name: "Check coding result for step 1" });
  const step2Check = graph.getByRole("button", { name: "Check coding result for step 2" });
  await expect(step1Check).toBeVisible();
  await expect(step2Check).toBeVisible();
  await step2Check.click();

  // Now only Step 1 remains uncertain and it has exhausted all 2 recovery checks while Steps 2-3 are observed.
  await expect(review).toContainText("Step 2 reconciled explicitly");
  await expect(review).toContainText("2 of 3 reports ready.");
  await expect(review.getByText("still needs to be checked", { exact: false })).toHaveCount(0);
  await expect(review).toContainText("Automatic recovery checks exhausted (2 of 2 used)");
  await expect(graph.getByRole("listitem").nth(0)).toContainText("Recovery checks exhausted (2 of 2 used)");
  await expect(review.getByRole("button", { name: /Check coding result/ })).toHaveCount(0);

  // Cancel remaining steps remains available and moves the workflow out of waiting.
  await review.getByRole("button", { name: "Cancel remaining steps", exact: true }).click();
  await expect(review.getByRole("status")).toHaveText("Cancelled");
  expect(step2Observed).toBe(true);
  expect(cancelled).toBe(true);
});
