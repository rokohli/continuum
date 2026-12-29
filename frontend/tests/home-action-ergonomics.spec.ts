import { expect, test } from "@playwright/test";
import { attachDiagnostics, deleteSyntheticAccount, registerSyntheticAccount } from "./helpers/live";

test.describe("Home action ergonomics regressions", () => {
  let syntheticAccountCreated = false;

  test.afterEach(async ({ page, baseURL }) => {
    if (syntheticAccountCreated && baseURL) {
      syntheticAccountCreated = false;
      await deleteSyntheticAccount(page, baseURL);
    }
  });

  test("reviews, approves, and persists standalone email.send and github.comment actions from Home", async ({
    page,
  }) => {
    const diag = attachDiagnostics(page);
    await page.goto("/");
    await registerSyntheticAccount(page, "home-ergonomics-runs");
    syntheticAccountCreated = true;

    const emailRunId = "11111111-1111-4111-8111-111111111111";
    const commentRunId = "22222222-2222-4222-8222-222222222222";
    let emailState: "approval" | "verified" = "approval";
    let commentState: "approval" | "verified" = "approval";
    let emailApproved = 0;
    let commentApproved = 0;

    const threadId = "33333333-3333-4333-8333-333333333333";
    const emailPrompt = 'Send an email to team@example.test with subject "Status" and body "Ready".';
    const commentPrompt = 'Post a comment on GitHub issue #41 in rokohli/continuum saying "Proposal only".';
    const savedTurns: Array<{ id: number; question: string; reply: { answer: string; run?: string } }> = [];

    await page.route("**/api/assistant/threads*", (route) => {
      if (route.request().method() === "GET") {
        return route.fulfill({
          json: savedTurns.length
            ? [{ id: threadId, title: "Home actions", turn_count: savedTurns.length, updated_at: "2026-12-29T00:00:00Z" }]
            : [],
        });
      }
      return route.continue();
    });
    await page.route("**/api/assistant/turns*", (route) => route.fulfill({ json: savedTurns }));

    await page.route("**/api/assistant/turn", (route) => {
      const { message } = route.request().postDataJSON();
      if (message === emailPrompt) {
        const reply = { answer: "I prepared this for your review.", run: emailRunId };
        savedTurns.push({ id: 1, question: message, reply });
        return route.fulfill({ json: { ...reply, turnId: 1, thread: { id: threadId, title: "Home actions" } } });
      }
      expect(message).toBe(commentPrompt);
      const reply = { answer: "I prepared this for your review.", run: commentRunId };
      savedTurns.push({ id: 2, question: message, reply });
      return route.fulfill({ json: { ...reply, turnId: 2, thread: { id: threadId, title: "Home actions" } } });
    });

    await page.route(`**/api/runs/${emailRunId}`, (route) =>
      route.fulfill({
        json: {
          id: emailRunId,
          tool: "email.send",
          provider: "gmail",
          account: "owner@example.test",
          state: emailState,
          payload_hash: "email-hash-1",
          payload: { to: "team@example.test", subject: "Status", body: "Ready" },
          outcome: emailState === "verified" ? { summary: "Email sent and verified." } : {},
          events: emailState === "verified" ? [{ stage: "queued", data: { actor: "user" }, created_at: "2026-12-29T00:01:00Z" }] : [],
        },
      }),
    );
    await page.route(`**/api/runs/${emailRunId}/approve`, (route) => {
      expect(route.request().postDataJSON()).toEqual({ hash: "email-hash-1" });
      emailApproved++;
      emailState = "verified";
      return route.fulfill({ json: true });
    });

    await page.route(`**/api/runs/${commentRunId}`, (route) =>
      route.fulfill({
        json: {
          id: commentRunId,
          tool: "github.comment",
          provider: "github",
          account: "rokohli",
          state: commentState,
          payload_hash: "comment-hash-1",
          payload: { repository: "rokohli/continuum", number: "41", body: "Proposal only" },
          outcome:
            commentState === "verified"
              ? {
                  summary: "Comment confirmed on GitHub.",
                  url: "https://github.com/rokohli/continuum/issues/41#issuecomment-411",
                }
              : {},
          events: commentState === "verified" ? [{ stage: "queued", data: { actor: "user" }, created_at: "2026-12-29T00:02:00Z" }] : [],
        },
      }),
    );
    await page.route(`**/api/runs/${commentRunId}/approve`, (route) => {
      expect(route.request().postDataJSON()).toEqual({ hash: "comment-hash-1" });
      commentApproved++;
      commentState = "verified";
      return route.fulfill({ json: true });
    });

    const ask = page.getByLabel("Ask Continuum");
    const conversation = page.getByRole("region", { name: "Conversation" });

    // 1. Standalone email.send review and approval.
    await ask.fill(emailPrompt);
    await ask.press("Enter");
    const emailReview = conversation.getByRole("article", { name: "Action review" }).first();
    await expect(emailReview.getByText("Send email · Gmail")).toBeVisible();
    await expect(emailReview.getByText("Status", { exact: true })).toBeVisible();
    await expect(emailReview.getByText("To team@example.test")).toBeVisible();
    await expect(emailReview.getByText("Ready", { exact: true })).toBeVisible();
    await emailReview.getByRole("button", { name: "Approve", exact: true }).click();
    await expect(emailReview.getByRole("status")).toHaveText("Verified");
    expect(emailApproved).toBe(1);

    // 2. Standalone github.comment review and approval with normalized owner/repo #41.
    await ask.fill(commentPrompt);
    await ask.press("Enter");
    const commentReview = conversation.getByRole("article", { name: "Action review" }).nth(1);
    await expect(commentReview.getByText("Post GitHub comment · Github")).toBeVisible();
    await expect(commentReview.getByText("rokohli/continuum #41")).toBeVisible();
    await expect(commentReview.getByText("Proposal only", { exact: true })).toBeVisible();
    await commentReview.getByRole("button", { name: "Approve", exact: true }).click();
    await expect(commentReview.getByRole("status")).toHaveText("Verified");
    await expect(commentReview.getByRole("link", { name: "Open result" })).toHaveAttribute(
      "href",
      "https://github.com/rokohli/continuum/issues/41#issuecomment-411",
    );
    expect(commentApproved).toBe(1);

    // 3. Reloading preserves the open saved thread and both verified run reviews.
    await page.reload();
    const reloadedReviews = page.getByRole("region", { name: "Conversation" }).getByRole("article", { name: "Action review" });
    await expect(reloadedReviews).toHaveCount(2);
    await expect(reloadedReviews.nth(0).getByRole("status")).toHaveText("Verified");
    await expect(reloadedReviews.nth(1).getByRole("status")).toHaveText("Verified");

    diag.assertClean();
  });

  test("preserves existing document content during an incremental file.edit approval flow from Home", async ({
    page,
  }) => {
    const diag = attachDiagnostics(page);
    await page.goto("/");
    await registerSyntheticAccount(page, "home-ergonomics-file");
    syntheticAccountCreated = true;

    const workflowId = "44444444-4444-4444-8444-444444444444";
    const prompt = 'Append "- Review PR #42" to notes/plan.md.';
    const originalBody = "# Plan\n- Keep baseline item\n";
    const updatedBody = "# Plan\n- Keep baseline item\n- Review PR #42\n";
    const diff = " # Plan\n - Keep baseline item\n+- Review PR #42\n";
    let state: "awaiting_approval" | "completed" = "awaiting_approval";
    let approved = 0;

    await page.route("**/api/assistant/turn", (route) => {
      expect(route.request().postDataJSON().message).toBe(prompt);
      return route.fulfill({ json: { workflow: workflowId, answer: "I prepared this for your review." } });
    });

    await page.route(`**/api/workflows/${workflowId}`, (route) =>
      route.fulfill({
        json: {
          id: workflowId,
          goal: prompt,
          state,
          version: 1,
          plan_hash: "file-edit-hash-1",
          expires_at: "2030-01-01T00:00:00Z",
          evidence: {},
          steps: [
            {
              id: "step-file-edit",
              workflow_step: 1,
              tool: "file.edit",
              provider: "files",
              state: state === "completed" ? "verified" : "approval",
              payload: {
                body: updatedBody,
                file: {
                  path: "notes/plan.md",
                  displayPath: "notes/plan.md",
                  previous: originalBody,
                  diff,
                  consequence: "Replaces the reviewed version atomically. The previous content can be restored with a new approval.",
                },
              },
            },
          ],
        },
      }),
    );

    await page.route(`**/api/workflows/${workflowId}/approve`, (route) => {
      expect(route.request().postDataJSON()).toEqual({ hash: "file-edit-hash-1", version: 1 });
      approved++;
      state = "completed";
      return route.fulfill({ json: true });
    });

    const ask = page.getByLabel("Ask Continuum");
    await ask.fill(prompt);
    await ask.press("Enter");

    const review = page.getByRole("article", { name: "Action review" });
    await expect(review.getByText("notes/plan.md", { exact: true })).toBeVisible();
    await expect(review.getByRole("status")).toHaveText("Waiting for approval");

    // Verify diff preserves unrelated baseline content and only adds the new line.
    const diffPre = review.getByLabel("Proposed file changes");
    await expect(diffPre).toContainText("Keep baseline item");
    await expect(diffPre).toContainText("+- Review PR #42");
    await expect(diffPre).not.toContainText("-- Keep baseline item");

    // Verify full proposed file contains both original and appended lines.
    await review.getByText("Exact action details", { exact: true }).click();
    await expect(review.getByText(updatedBody.trim(), { exact: false })).toBeVisible();
    expect(approved).toBe(0);

    await review.getByRole("button", { name: "Approve", exact: true }).click();
    await expect(review.getByRole("status")).toHaveText("Complete");
    expect(approved).toBe(1);

    diag.assertClean();
  });
});
