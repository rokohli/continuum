import { expect, test } from "@playwright/test";

test.afterEach(async ({ page, baseURL }) => {
  await page.request.delete("/api/me", {
    headers: { Origin: new URL(baseURL!).origin },
    data: { confirmation: "DELETE" },
  });
});

test("Connections surfaces coding agents, clear status, and folder setup guidance", async ({ page }) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("conn-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic connections test passphrase");
  await page.getByRole("button", { name: "Create account", exact: true }).click();

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "Sources", exact: true }).click();

  // Sample data shows an explicit Connected status once loaded.
  await page.getByRole("button", { name: "Load demo workspace", exact: true }).click();
  await expect(page.getByText("Demo workspace", { exact: true })).toBeVisible();
  const sampleRow = page.locator(".settings-list > li").filter({ hasText: "Sample data" });
  await expect(sampleRow.getByText("Connected", { exact: true })).toBeVisible();

  // Local folders links to setup when folder access is unavailable.
  await page.getByRole("button", { name: "Choose folders", exact: true }).click();
  await expect(page.getByText("Folder access is not available for this account yet.")).toBeVisible();
  await expect(page.getByRole("link", { name: "folder setup guide" })).toBeVisible();
  await page.getByRole("dialog", { name: "Local folders" }).getByRole("button", { name: "Close", exact: true }).click();

  // Coding agents are accessible directly inside Connections without going to Advanced.
  await page.getByRole("button", { name: "Manage coding agents", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Connect coding agents", exact: true })).toBeVisible();
  await expect(page.getByText(/persistent MCP access/i).first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Connect Codex", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Connect Claude Code", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Connect Cursor / Grok Build", exact: true })).toBeVisible();
  await expect(page.getByRole("region", { name: "Workspace access" })).toHaveCount(0);
  await page.getByText("Manual & project-scoped tokens", { exact: true }).click();
  const workspaceAccess = page.getByRole("region", { name: "Workspace access" });
  await workspaceAccess.getByRole("button", { name: "Issue Codex token", exact: true }).click();
  await expect(workspaceAccess.getByLabel("Codex token", { exact: true })).toBeVisible();
  await expect(workspaceAccess.getByRole("button", { name: "Copy token", exact: true })).toBeVisible();
  await expect(workspaceAccess.getByRole("button", { name: "Copy MCP setup", exact: true })).toBeVisible();
  await expect(workspaceAccess.locator("small").getByText(/python3 scripts\/agent_memory\.py mcp-install codex/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Reconnect Codex", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Disconnect Codex", exact: true })).toBeVisible();

  // Advanced no longer duplicates Connect coding agents.
  await page.getByRole("link", { name: "Advanced", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Agent memory audit", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Connect coding agents", exact: true })).toHaveCount(0);
  await page.getByRole("link", { name: "Sources", exact: true }).click();

  // GitHub connected with 0 selected repos shows inline guidance and quick Choose repositories button.
  await page.route("**/api/connections", async route => {
    const res = await route.fetch();
    const list = await res.json();
    await route.fulfill({
      response: res,
      json: [
        ...list,
        {
          id: "11111111-2222-4444-8888-bbbbbbbbbbbb",
          provider: "github",
          account: "octo",
          scopes: "",
          status: "connected",
          error: "",
          config: { selected: [] },
        },
      ],
    });
  });
  await page.reload();
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "Sources", exact: true }).click();
  const githubRow = page.locator(".settings-list > li").filter({ hasText: "GitHub" });
  await expect(githubRow.getByText("Connected · Choose repositories to get started")).toBeVisible();
  await expect(githubRow.getByRole("button", { name: "Choose repositories", exact: true })).toBeVisible();
});

test("Agent handoffs and decisions can be verified or approved in Project Memory", async ({ page, playwright, baseURL }) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("agent-promo-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic promotion test passphrase");
  await page.getByRole("button", { name: "Create account", exact: true }).click();

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "Sources", exact: true }).click();
  await page.getByRole("button", { name: "Load demo workspace", exact: true }).click();
  await expect(page.getByText("Demo workspace", { exact: true })).toBeVisible();

  const projectsRes = await page.request.get("/api/projects");
  expect(projectsRes.ok()).toBeTruthy();
  const projects = (await projectsRes.json()) as { id: string; name: string }[];
  const project = projects[0];
  expect(project).toBeTruthy();

  await page.getByRole("button", { name: "Manage coding agents", exact: true }).click();
  await page.getByText("Manual & project-scoped tokens", { exact: true }).click();
  await page.getByRole("group", { name: "Limit access to a project", exact: true }).locator(`input[value="${project.id}"]`).check();
  const scoped = page.getByRole("region", { name: "Project-only access" });
  await scoped.getByRole("button", { name: "Issue Codex token", exact: true }).click();
  const token = await scoped.getByLabel("Codex token", { exact: true }).inputValue();

  const agent = await playwright.request.newContext({
    baseURL,
    extraHTTPHeaders: { Authorization: "Bearer " + token },
  });
  try {
    const handoffPost = await agent.post("/api/agent-memory", {
      data: {
        session: "codex-e2e-s1",
        title: "MCP streaming check",
        goal: "Verify cross-session memory",
        summary: "Added stdio MCP endpoint and unit tests.",
        observations: ["Stdio transport avoids extra ports"],
        refs: ["scripts/continuum_mcp.py"],
        next_action: "Verify in browser timeline",
      },
    });
    expect(handoffPost.status()).toBe(201);

    const decisionPost = await agent.post("/api/agent-memory", {
      data: {
        kind: "decision",
        session: "codex-e2e-s1",
        title: "Standardize stdio MCP",
        summary: "Use newline-delimited JSON-RPC over stdio.",
      },
    });
    expect(decisionPost.status()).toBe(201);

    const origin={Origin:new URL(baseURL!).origin};
    const preview=await page.request.post("/api/imports?provider=claude&filename=second.txt&summary=true",{
      headers:{...origin,"Content-Type":"text/plain"},
      data:"Project: Second review project\nWe decided to record the fixture decision.",
    });
    expect(preview.status()).toBe(201);
    const batch=(await preview.json()).id;
    const queued=await page.request.post("/api/imports/"+batch+"/start",{headers:origin,data:{all:true,extract:true,inference:"off"}});
    expect(queued.ok()).toBeTruthy();
    const loadProjects=async()=>(await (await page.request.get("/api/projects")).json()) as {id:string;name:string}[];
    await expect.poll(async()=>(await loadProjects()).map(item=>item.name),{timeout:15000}).toContain("Second review project");
    const secondProject=(await loadProjects()).find(item=>item.name==="Second review project")!;
    const grant=await page.request.post("/api/projects/"+secondProject.id+"/agent-grants/claude-code",{
      headers:origin,data:{},
    });
    expect(grant.status()).toBe(201);
    const secondAgent=await playwright.request.newContext({baseURL,extraHTTPHeaders:{Authorization:"Bearer "+(await grant.json()).token}});
    try {
      const contributed=await secondAgent.post("/api/agent-memory",{data:{
        session:"claude-e2e-s1",title:"Review a second project",summary:"This pending handoff belongs to the other project.",
      }});
      expect(contributed.status()).toBe(201);
    } finally {
      await secondAgent.dispose();
    }
    await page.goto("/?view=memory");
    await page.getByRole("button",{name:"Agent memory · 3",exact:true}).click();
    const queue=page.getByRole("region",{name:"Contribution review"});
    await expect(queue.getByText("MCP streaming check",{exact:true})).toBeVisible();
    const second=queue.getByRole("listitem").filter({hasText:"Review a second project"});
    await expect(second.getByRole("link",{name:secondProject.name,exact:true})).toHaveAttribute("href",
      "/?view=memory&panel=overview&project="+secondProject.id+"#project-memory");
    await queue.getByLabel("Project",{exact:true}).selectOption(secondProject.id);
    await expect(queue.getByText("MCP streaming check",{exact:true})).toHaveCount(0);
    await second.getByRole("button",{name:"Reject",exact:true}).click();
    await expect(page.getByRole("button",{name:"Agent memory · 2",exact:true})).toBeVisible();

    // Trigger a session-attributed context read for the retrieval log.
    const ctxRead = await agent.get("/api/agent-memory?view=context&session=codex-e2e-s2");
    expect(ctxRead.ok()).toBeTruthy();

    await page.goto("/?view=memory&project=" + project.id + "#project-memory");
    const timeline = page.getByRole("region", { name: "Project memory" });

    // Approve the proposed decision and verify it surfaces as Current in Decisions view.
    const decisionBtn = timeline.getByRole("button", { name: /Standardize stdio MCP/ });
    await expect(decisionBtn).toContainText("Proposed decision from Codex");
    await decisionBtn.click();
    await timeline.getByRole("button", { name: "Approve decision", exact: true }).click();
    await expect(timeline.getByRole("button", { name: /Standardize stdio MCP/ })).toContainText("Approved decision from Codex");

    // Verify the agent handoff and check rich fields.
    const handoffBtn = timeline.getByRole("button", { name: /MCP streaming check/ });
    await expect(handoffBtn).toContainText("Agent report from Codex");
    await handoffBtn.click();
    await expect(timeline.getByText("Verify cross-session memory")).toBeVisible();
    await expect(timeline.getByText("Stdio transport avoids extra ports")).toBeVisible();
    await expect(timeline.getByText("Verify in browser timeline")).toBeVisible();
    await timeline.getByRole("button", { name: "Verify handoff", exact: true }).click();
    await expect(timeline.getByRole("button", { name: /MCP streaming check/ })).toContainText("Verified agent report from Codex");

    await page.goto("/?view=settings#advanced");
    await page.getByText("Coding agent retrieval log", { exact: true }).click();
    await page.getByRole("button",{name:"Inspect",exact:true}).first().click();
    await expect(page.getByText(/Codex read context .*session codex-e2e-s2/i)).toBeVisible();
  } finally {
    await agent.dispose();
  }
});

test("Source configuration and disconnect refresh projects and proactive settings", async ({ page, baseURL }) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("conn-inval-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic connection invalidation passphrase");
  await page.getByRole("button", { name: "Create account", exact: true }).click();
  await expect(page.getByLabel("Ask Continuum")).toBeVisible();

  const headers = { Origin: new URL(baseURL!).origin };
  const connId = "11111111-2222-4444-8888-cccccccccccc";
  let connected = true;
  let selectedRepos = ["octo/alpha"];
  let projectsList = [{ id: "p-alpha", name: "Alpha Repo" }];
  let monitoring = {
    enabled: true,
    minutes: 30,
    sources: ["github"],
    mode: "observe",
    quietStart: "",
    quietEnd: "",
    dailyLimit: 5,
    confidence: 70,
    proposalLimit: 3,
    perScanLimit: 5,
    attemptLimit: 3,
    notifications: false,
    personalizeHome: false,
    prepare: false,
    observationTrial: false,
    observationBatch: 5,
  };
  const putPayloads: { sources: string[]; enabled: boolean }[] = [];

  await page.route("**/api/projects**", async route => {
    await route.fulfill({ json: projectsList });
  });
  await page.route("**/api/proactive/settings", async route => {
    if (route.request().method() === "PUT") {
      const next = route.request().postDataJSON() as typeof monitoring;
      putPayloads.push({ sources: next.sources, enabled: next.enabled });
      monitoring = next;
      await route.fulfill({ json: monitoring });
      return;
    }
    await route.fulfill({ json: monitoring });
  });
  await page.route("**/api/connections/" + connId + "/options", async route => {
    await route.fulfill({ json: [{ id: "octo/alpha", name: "octo/alpha" }] });
  });
  await page.route("**/api/connections/" + connId, async route => {
    const method = route.request().method();
    if (method === "PATCH") {
      selectedRepos = [];
      projectsList = [];
      await route.fulfill({ json: { selected: [], exclude: [], historyDays: 60 } });
      return;
    }
    if (method === "DELETE") {
      connected = false;
      monitoring = {
        ...monitoring,
        sources: monitoring.sources.filter(s => s !== "github"),
        enabled: false,
      };
      await route.fulfill({ json: { disconnected: true, revoked: false } });
      return;
    }
    await route.continue();
  });
  await page.route("**/api/connections", async route => {
    const res = await route.fetch();
    const list = (await res.json()) as unknown[];
    await route.fulfill({
      response: res,
      json: [
        ...list,
        {
          id: connId,
          provider: "github",
          account: "octo",
          scopes: "",
          status: connected ? "connected" : "disconnected",
          error: "",
          config: { selected: selectedRepos, historyDays: 60 },
        },
      ],
    });
  });

  await page.reload();
  const projectsNav = page.getByRole("navigation", { name: "Projects", exact: true });
  await expect(projectsNav.getByRole("button", { name: "Alpha Repo", exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "Sources", exact: true }).click();

  // Removing a repository via ConnectionEditor refreshes indexed data (projects sidebar).
  await page.getByRole("button", { name: "Manage GitHub", exact: true }).click();
  await page.getByRole("button", { name: "Change repositories", exact: true }).click();
  const repoDialog = page.getByRole("dialog", { name: "Repositories" });
  await repoDialog.getByRole("checkbox", { name: "octo/alpha" }).uncheck();
  await repoDialog.getByRole("button", { name: "Save repositories", exact: true }).click();
  await expect(projectsNav.getByRole("button", { name: "Alpha Repo", exact: true })).toHaveCount(0);

  // Disconnecting GitHub refreshes proactive-settings so toggling another source does not restore github.
  const githubDetails = page.getByRole("region", { name: "GitHub details" });
  await expect(githubDetails.getByRole("checkbox", { name: "Allow proactive assistance for GitHub" })).toBeChecked();
  await githubDetails.getByRole("button", { name: "Disconnect", exact: true }).click();
  await page.getByRole("dialog", { name: "Disconnect GitHub" }).getByRole("button", { name: "Keep imported data", exact: true }).click();
  await expect(page.getByText("Disconnected from Continuum.", { exact: false })).toBeVisible();

  await page.getByRole("checkbox", { name: "Allow proactive assistance for confirmed commitments" }).check();
  await expect(page.getByText("Source permission updated.")).toBeVisible();
  expect(putPayloads).toEqual([{ sources: ["tasks"], enabled: false }]);

  // Ensure server-side account exists for cleanup in afterEach.
  void headers;
});
