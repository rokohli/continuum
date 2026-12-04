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
  await page.getByRole("link", { name: "Connections and data", exact: true }).click();

  // Sample data shows an explicit Connected status once loaded.
  await page.getByRole("button", { name: "Load demo workspace", exact: true }).click();
  await expect(page.getByText("Demo workspace", { exact: true })).toBeVisible();
  const sampleRow = page.locator(".settings-list > li").filter({ hasText: "Sample data" });
  await expect(sampleRow.getByText("Connected", { exact: true })).toBeVisible();

  // Local folders modal explains account ID mount config when unmounted.
  await page.getByRole("button", { name: "Choose folders", exact: true }).click();
  await expect(page.getByText("Folder access is not available for this account yet.")).toBeVisible();
  await expect(page.getByText(/CONTINUUM_FILES_OWNER=/)).toBeVisible();
  await page.getByRole("dialog", { name: "Local folders" }).getByRole("button", { name: "Close", exact: true }).click();

  // Coding agents are accessible directly inside Connections without going to Advanced.
  await page.getByRole("button", { name: "Manage coding agents", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Connect coding agents", exact: true })).toBeVisible();
  const workspaceAccess = page.getByRole("region", { name: "Workspace access" });
  await workspaceAccess.getByRole("button", { name: "Issue Codex token", exact: true }).click();
  await expect(workspaceAccess.getByLabel("Codex token", { exact: true })).toBeVisible();
  await expect(workspaceAccess.getByRole("button", { name: "Copy token", exact: true })).toBeVisible();
  await expect(workspaceAccess.getByRole("button", { name: "Copy MCP setup", exact: true })).toBeVisible();
  await expect(workspaceAccess.locator("small").getByText(/python3 scripts\/agent_memory\.py mcp-install codex/)).toBeVisible();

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
  await page.getByRole("link", { name: "Connections and data", exact: true }).click();
  const githubRow = page.locator(".settings-list > li").filter({ hasText: "GitHub" });
  await expect(githubRow.getByText("Connected · Select repositories to start syncing")).toBeVisible();
  await expect(githubRow.getByRole("button", { name: "Choose repositories", exact: true })).toBeVisible();
});

test("Agent handoffs and decisions can be verified or approved in Project Memory", async ({ page, playwright, baseURL }) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("agent-promo-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic promotion test passphrase");
  await page.getByRole("button", { name: "Create account", exact: true }).click();

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("link", { name: "Connections and data", exact: true }).click();
  await page.getByRole("button", { name: "Load demo workspace", exact: true }).click();
  await expect(page.getByText("Demo workspace", { exact: true })).toBeVisible();

  const projectsRes = await page.request.get("/api/projects");
  expect(projectsRes.ok()).toBeTruthy();
  const projects = (await projectsRes.json()) as { id: string; name: string }[];
  const project = projects[0];
  expect(project).toBeTruthy();

  await page.getByRole("button", { name: "Manage coding agents", exact: true }).click();
  await page.getByRole("combobox", { name: "Project for scoped access", exact: true }).selectOption(project.id);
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

    // Confirm context read appears in Activity -> Activity tools -> Codex retrieval log.
    await page.getByRole("button", { name: "Activity", exact: true }).click();
    await page.getByRole("button", { name: "Activity tools", exact: true }).click();
    await page.getByText("Codex retrieval log", { exact: true }).click();
    await page.getByText("Retrieval details", { exact: true }).first().click();
    await expect(page.getByText(/Codex read context .*session codex-e2e-s2/i)).toBeVisible();
  } finally {
    await agent.dispose();
  }
});
