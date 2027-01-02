import { test, expect } from "@playwright/test";

const projectId = "11111111-1111-4111-8111-111111111111";
const snapshotPayload = {
  version: 1,
  restoration_limits: "v1 portable snapshot",
  project: { id: projectId, kind: "project", name: "Atlas" },
  sources: [
    { id: "22222222-2222-4222-8222-222222222222", kind: "local_file", title: "Draft.md", provider: "files", occurred_at: "2026-01-01T00:00:00Z" },
  ],
  memories: [
    {
      id: "33333333-3333-4333-8333-333333333333",
      source: "22222222-2222-4222-8222-222222222222",
      category: "semantic",
      statement: "Use PostgreSQL 17",
      provenance: "user",
      confidence: 1,
      extractor: "test",
      created_at: "2026-01-01T00:00:00Z",
      fact_type: "decision",
      fact_topic: "storage",
      decision_state: "approved",
    },
  ],
  entities: [{ id: projectId, kind: "project", name: "Atlas" }],
  relationships: [{ source: "22222222-2222-4222-8222-222222222222", entity: projectId, relationship: "confirmed" }],
  note_links: [],
};

test("uploads a portable snapshot, previews conflicts, switches conflict mode, and confirms restore", async ({ page }) => {
  const restoreCalls: { conflictMode: string; dryRun: boolean; targetProjectId?: string }[] = [];

  await page.route("**/api/me", (route) => route.fulfill({ json: { id: "00000000-0000-4000-8000-000000000001", email: "restore@example.test" } }));
  await page.route("**/api/overview", (route) => route.fulfill({ json: { open: 0, waiting: 0, approval: 0, done: 0, demo: false, hasSources: true } }));
  await page.route("**/api/projects?*", (route) =>
    route.fulfill({ json: [{ id: projectId, name: "Atlas", evidence_count: 1, first_discussed: "2026-01-01T00:00:00Z" }] }),
  );
  await page.route(`**/api/projects/${projectId}?*`, (route) =>
    route.fulfill({
      json: {
        name: "Atlas",
        objectives: [],
        events: [],
        tasks: [],
        related: [],
      },
    }),
  );
  await page.route("**/api/projects/restore", async (route) => {
    const body = route.request().postDataJSON() as { conflictMode: string; dryRun: boolean; targetProjectId?: string };
    restoreCalls.push(body);
    if (body.conflictMode === "report") {
      await route.fulfill({
        status: body.dryRun ? 200 : 409,
        json: {
          valid: true,
          dryRun: body.dryRun,
          conflictMode: "report",
          project: { action: "conflict", sourceId: projectId, targetId: projectId, name: "Atlas", kind: "project" },
          counts: {
            sources: { create: 0, skip: 0, conflict: 1 },
            memories: { create: 0, skip: 0, conflict: 1 },
            entities: { create: 0, skip: 0, conflict: 1 },
            relationships: { create: 0, skip: 1, conflict: 0 },
            noteLinks: { create: 0, skip: 0, conflict: 0 },
          },
          idMap: { project: {}, entities: {}, sources: {}, memories: {} },
          conflicts: [{ type: "project_exists", sourceId: projectId, existingId: projectId, detail: 'Project "Atlas" already exists' }],
          warnings: ["Restored sources are stored as metadata stubs under your internal Continuum connection."],
          excluded: ["Original raw source bodies", "Provider credentials and OAuth tokens"],
        },
      });
      return;
    }
    await route.fulfill({
      status: 200,
      json: {
        valid: true,
        dryRun: body.dryRun,
        conflictMode: body.conflictMode,
        project: {
          action: "create",
          sourceId: projectId,
          targetId: "44444444-4444-4444-8444-444444444444",
          name: "Atlas (copy)",
          kind: "project",
        },
        counts: {
          sources: { create: 1, skip: 0, conflict: 0 },
          memories: { create: 1, skip: 0, conflict: 0 },
          entities: { create: 1, skip: 0, conflict: 0 },
          relationships: { create: 1, skip: 0, conflict: 0 },
          noteLinks: { create: 0, skip: 0, conflict: 0 },
        },
        idMap: { project: {}, entities: {}, sources: {}, memories: {} },
        conflicts: [
          { type: "project_exists", sourceId: projectId, existingId: projectId, detail: 'Project "Atlas" already exists' },
        ],
        warnings: ["Restored sources are stored as metadata stubs under your internal Continuum connection."],
        excluded: ["Original raw source bodies", "Provider credentials and OAuth tokens"],
      },
    });
  });

  await page.goto("/?view=memory&project=" + projectId + "#project-memory");
  const timeline = page.getByRole("region", { name: "Project memory" });
  await timeline.getByRole("button", { name: "Restore snapshot", exact: true }).click();

  const dialog = page.getByRole("dialog", { name: "Restore project snapshot" });
  await expect(dialog).toBeVisible();
  await dialog.getByLabel("Snapshot JSON file").setInputFiles({
    name: "atlas-snapshot.json",
    mimeType: "application/json",
    buffer: Buffer.from(JSON.stringify(snapshotPayload)),
  });

  await expect(dialog.getByRole("heading", { name: "Dry-run preview" })).toBeVisible();
  await expect(dialog.getByText(/project_exists/)).toBeVisible();
  await expect(dialog.getByText("Original raw source bodies")).toBeVisible();

  const confirmBtn = dialog.getByRole("button", { name: "Restore snapshot", exact: true });
  await expect(confirmBtn).toBeDisabled();

  await dialog.getByLabel("Conflict handling").selectOption("new-copy");
  await expect(dialog.getByText("Atlas (copy)")).toBeVisible();
  await expect(confirmBtn).toBeEnabled();

  await confirmBtn.click();
  await expect(dialog.getByRole("heading", { name: "Restore complete" })).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Done", exact: true })).toBeVisible();

  expect(restoreCalls.map((c) => ({ mode: c.conflictMode, dryRun: c.dryRun }))).toEqual([
    { mode: "report", dryRun: true },
    { mode: "new-copy", dryRun: true },
    { mode: "new-copy", dryRun: false },
  ]);
});

test("displays restored note links and backlinks in the source-evidence dialog", async ({ page }) => {
  const draftId = "22222222-2222-4222-8222-222222222222";
  const nextId = "55555555-5555-4555-8555-555555555555";
  const noteCalls: string[] = [];

  await page.route("**/api/me", (route) => route.fulfill({ json: { id: "00000000-0000-4000-8000-000000000001", email: "restore@example.test" } }));
  await page.route("**/api/overview", (route) => route.fulfill({ json: { open: 0, waiting: 0, approval: 0, done: 0, demo: false, hasSources: true } }));
  await page.route("**/api/projects?*", (route) => route.fulfill({ json: [] }));
  await page.route(`**/api/sources/${draftId}`, (route) =>
    route.fulfill({
      json: {
        id: draftId,
        kind: "local_file",
        title: "Draft Note",
        body: "",
        url: `/?view=memory&source=${draftId}`,
        occurred_at: "2026-01-01T00:00:00Z",
        conversation_id: "",
        projects: ["Atlas"],
        metadata: {
          Restored: true,
          RestoredNoteLinks: [nextId],
          FilePath: "Atlas/Draft.md",
          FileSection: 1,
        },
      },
    }),
  );
  await page.route(`**/api/sources/${draftId}/note`, (route) => {
    noteCalls.push(draftId);
    return route.fulfill({
      json: {
        properties: null,
        links: [{ id: nextId, path: "Atlas/Next.md" }],
        backlinks: [],
        attachments: null,
      },
    });
  });

  await page.goto(`/?view=memory&source=${draftId}`);
  await expect(page.getByText("Note properties and relationships")).toBeVisible();
  await page.getByText("Note properties and relationships").click();
  await expect(page.getByRole("link", { name: "Atlas/Next.md" })).toHaveAttribute("href", `/?view=memory&source=${nextId}`);
  expect(noteCalls).toEqual([draftId]);
});
