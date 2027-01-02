import http from "node:http";
import fs from "node:fs";
import path from "node:path";
import crypto from "node:crypto";
import { expect, test } from "@playwright/test";
import {
  attachDiagnostics,
  deleteSyntheticAccount,
  registerSyntheticAccount,
  verifyRevisionAndHealth,
} from "./helpers/live";

const runLive = process.env.CONTINUUM_LIVE_BROWSER === "1";

function canonicalSeal(params: {
  destination: string;
  target: string;
  formValues: Record<string, string>;
  hostId: string;
  profileId: string;
  observationRunId: string;
  domHash: string;
  policyVersion: number;
}) {
  const pairs = Object.keys(params.formValues)
    .sort()
    .map((k) => `${k}=${params.formValues[k]}`);
  const canonical = JSON.stringify({
    tool: "browser.submit",
    mode: "browser",
    actionKind: "write",
    operation: "submit",
    destination: params.destination,
    target: params.target,
    payload: pairs,
    hostId: params.hostId.toLowerCase(),
    profileId: params.profileId.toLowerCase(),
    observationRunId: params.observationRunId.toLowerCase(),
    domHash: params.domHash.toLowerCase(),
    policyVersion: params.policyVersion,
  });
  return crypto.createHash("sha256").update(canonical).digest("hex");
}

function startFixtureServer() {
  const counts = { submitPosts: 0, uncertainPosts: 0, allPosts: 0, loginHits: 0 };
  const lastBodies: string[] = [];

  const server = http.createServer((req, res) => {
    const url = new URL(req.url || "/", "http://127.0.0.1");
    if (req.method === "POST") {
      let body = "";
      req.on("data", (chunk) => (body += String(chunk)));
      req.on("end", () => {
        counts.allPosts++;
        lastBodies.push(`${url.pathname}:${body.slice(0, 200)}`);
        if (url.pathname === "/submit") {
          counts.submitPosts++;
          const params = new URLSearchParams(body);
          const name = (params.get("name") || "").replace(/[<>]/g, "");
          const note = (params.get("note") || "").replace(/[<>]/g, "");
          res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
          res.end(`<!doctype html><html><head><title>Saved</title></head><body>
            <h1>Feedback Received</h1>
            <div role="status" data-testid="confirmation">Confirmation: SAVED-OK-42</div>
            <p>Submitted name: ${name}</p>
            <p>Submitted note: ${note}</p>
          </body></html>`);
          return;
        }
        if (url.pathname === "/uncertain-submit") {
          counts.uncertainPosts++;
          res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
          res.end(`<!doctype html><html><head><title>Uncertain Form</title></head><body>
            <h1>Pending Review</h1>
            <form id="uncertain-form" method="POST" action="/uncertain-submit">
              <label for="name">Name</label>
              <input id="name" name="name" type="text" />
              <button id="uncertain-submit-btn" type="submit">Send update</button>
            </form>
          </body></html>`);
          return;
        }
        res.writeHead(404);
        res.end("not found");
      });
      return;
    }

    if (url.pathname === "/form") {
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      res.end(`<!doctype html><html><head><title>Fixture Feedback Form</title></head><body>
        <h1>Fixture Feedback Form</h1>
        <form id="feedback-form" method="POST" action="/submit">
          <label for="name">Name</label>
          <input id="name" name="name" type="text" />
          <label for="note">Note</label>
          <textarea id="note" name="note"></textarea>
          <button id="submit-btn" type="submit">Submit feedback</button>
        </form>
      </body></html>`);
      return;
    }

    if (url.pathname === "/login") {
      counts.loginHits++;
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      res.end(`<!doctype html><html><head><title>Owner Login</title></head><body>
        <h1>Sign in required</h1>
        <form id="login-form" method="POST" action="/login">
          <label for="pw">Password</label>
          <input id="pw" name="password" type="password" />
          <button type="submit">Sign in</button>
        </form>
      </body></html>`);
      return;
    }

    if (url.pathname === "/uncertain-form") {
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      res.end(`<!doctype html><html><head><title>Uncertain Form</title></head><body>
        <h1>Pending Review</h1>
        <form id="uncertain-form" method="POST" action="/uncertain-submit">
          <label for="name">Name</label>
          <input id="name" name="name" type="text" />
          <button id="uncertain-submit-btn" type="submit">Send update</button>
        </form>
      </body></html>`);
      return;
    }

    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    res.end("<html><body>ok</body></html>");
  });

  return new Promise<{
    origin: string;
    counts: typeof counts;
    lastBodies: string[];
    close: () => Promise<void>;
  }>((resolve, reject) => {
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      if (!addr || typeof addr === "string") {
        reject(new Error("unexpected fixture address"));
        return;
      }
      resolve({
        origin: `http://127.0.0.1:${addr.port}`,
        counts,
        lastBodies,
        close: () => new Promise((done) => server.close(() => done())),
      });
    });
  });
}

test.describe("P1-22 Slice 3 live unmocked browser verification", () => {
  test.skip(!runLive, "Set CONTINUUM_LIVE_BROWSER=1 with a running isolated browser runner");

  test("full live inspect -> approve -> submit -> reload, invalidation, takeover waiting/resume, and uncertain reconciliation", async ({ page, baseURL }) => {
    test.setTimeout(240_000);
    const originBase = baseURL || "http://localhost:3000";
    const evidenceDir = path.resolve(process.cwd(), "..", ".continuum", "verification");
    fs.mkdirSync(evidenceDir, { recursive: true });
    const fixture = await startFixtureServer();
    const diag = attachDiagnostics(page, {
      allowedStatuses: [{ pathPrefix: "/api/runs/", status: 409 }],
    });

    const report: Record<string, unknown> = {
      timestamp: new Date().toISOString(),
      fixtureOrigin: fixture.origin,
      journeys: {},
    };

    try {
      // 1. Revision parity and schema 038.sql
      const rev = await verifyRevisionAndHealth(page, process.env.EXPECTED_REVISION);
      report.revision = rev;
      expect(rev.schema).toBe("038.sql");

      // 2. Register isolated synthetic owner account
      await registerSyntheticAccount(page, "smoke-slice3");

      // 3. Configure local model for Home + enable computer-use policy via real Settings UI
      const settingsRes = await page.request.patch("/api/settings", {
        headers: { Origin: originBase },
        data: {
          timezone: "UTC",
          inference: "ollama",
          model: process.env.CONTINUUM_LIVE_MODEL || "qwen3:4b",
          approvalPolicy: "ask",
        },
      });
      expect(settingsRes.status()).toBe(200);

      await page.goto("/?view=settings");
      const gate = page.getByRole("region", { name: "Computer-use safety gate" });
      await expect(gate).toBeVisible();
      await gate.getByRole("button", { name: "Enable browser inspection" }).click();
      await expect(gate.getByRole("button", { name: "Disable browser inspection" })).toBeVisible();
      await gate.getByRole("button", { name: "Allow loopback form submits" }).click();
      await expect(gate.getByRole("button", { name: "Disable loopback form submits" })).toBeVisible();
      await gate.getByLabel("Allowed loopback origin").fill(fixture.origin);
      await gate.getByRole("button", { name: "Add origin" }).click();
      await expect(gate.getByText(fixture.origin)).toBeVisible();
      await gate.getByRole("button", { name: "Pair detected host" }).click();
      await expect(gate.getByText("Loopback inspect & submit ready")).toBeVisible();
      await page.screenshot({ path: path.join(evidenceDir, "slice3-settings-ready.png"), fullPage: true });

      const policyRes = await page.request.get("/api/computer-use/policy");
      const policy = (await policyRes.json()) as { policyVersion: number; runtimeAvailable: boolean };
      expect(policy.runtimeAvailable).toBe(true);
      const hostsRes = await page.request.get("/api/computer-use/hosts");
      const hosts = (await hostsRes.json()) as { id: string; profileId: string; status: string }[];
      const pairedHost = hosts.find((h) => h.status === "paired")!;
      expect(pairedHost).toBeTruthy();

      const waitForRunSettled = async (runId: string) => {
        const deadline = Date.now() + 45_000;
        while (Date.now() < deadline) {
          const r = await page.request.get(`/api/runs/${runId}`);
          const body = (await r.json()) as { state: string; tool: string; payload_hash: string; outcome?: Record<string, unknown>; can_reconcile?: boolean };
          if (body.state !== "queued" && body.state !== "executing") {
            return body;
          }
          await page.waitForTimeout(300);
        }
        throw new Error(`Timed out waiting for run ${runId}`);
      };

      const inspectViaHome = async (url: string, extraInstruction = "") => {
        const message = extraInstruction
          ? `${extraInstruction} ${url}`
          : `Inspect the exact URL ${url} with browser_inspect and summarize what you see. Do not submit anything.`;
        let lastTurn: { run?: string; answer?: string; thread?: { id: string } } = {};
        for (let attempt = 0; attempt < 2; attempt++) {
          const turnRes = await page.request.post("/api/assistant/turn", {
            headers: { Origin: originBase },
            data: { thread: "new", message },
          });
          expect(turnRes.status()).toBe(200);
          lastTurn = (await turnRes.json()) as { run?: string; answer?: string; thread?: { id: string } };
          if (lastTurn.run) {
            const runBody = await waitForRunSettled(lastTurn.run);
            return { turn: lastTurn, runBody };
          }
        }
        throw new Error(`Home did not execute browser_inspect for ${url}: ${JSON.stringify(lastTurn)}`);
      };

      // Journey A: Home inspect -> manual approval -> 1 submission -> verified receipt after reload
      const { turn: turnA, runBody: inspectA } = await inspectViaHome(`${fixture.origin}/form`);
      expect(inspectA.state).toBe("observed");
      const domHashA = String(inspectA.outcome?.domHash ?? "");
      expect(domHashA).toMatch(/^[0-9a-f]{64}$/);
      const formValuesA = { name: "Ada Lovelace", note: "Slice 3 live check" };
      const curPolicyA = (await (await page.request.get("/api/computer-use/policy")).json()) as { policyVersion: number };
      const submitPrepA = await page.request.post("/api/runs", {
        headers: { Origin: originBase },
        data: {
          tool: "browser.submit",
          payload: {
            url: `${fixture.origin}/form`,
            hostId: pairedHost.id,
            profileId: pairedHost.profileId,
            expected: String(curPolicyA.policyVersion),
            observationRunId: turnA.run,
            domHash: domHashA,
            targetSelector: "form#feedback-form",
            formValues: formValuesA,
            actionHash: canonicalSeal({
              destination: `${fixture.origin}/form`,
              target: "form#feedback-form",
              formValues: formValuesA,
              hostId: pairedHost.id,
              profileId: pairedHost.profileId,
              observationRunId: turnA.run!,
              domHash: domHashA,
              policyVersion: curPolicyA.policyVersion,
            }),
          },
        },
      });
      expect(submitPrepA.status()).toBe(201);
      const createdA = (await submitPrepA.json()) as { id: string; hash: string; state: string };
      expect(createdA.state).toBe("approval");
      expect(fixture.counts.submitPosts).toBe(0);

      // Open the prepared run directly in UI, manually approve, verify receipt, reload!
      await page.goto(`/?view=agent&kind=run&action=${createdA.id}`);
      await expect(page.getByText("Waiting for approval").first()).toBeVisible();
      await page.getByRole("button", { name: "Approve" }).click();
      await expect(page.getByText("Submitted & verified").first()).toBeVisible({ timeout: 30_000 });
      expect(fixture.counts.submitPosts).toBe(1);
      await page.reload();
      await expect(page.getByText("Submitted & verified").first()).toBeVisible();
      await expect(page.getByText("SAVED-OK-42").first()).toBeVisible();
      await page.screenshot({ path: path.join(evidenceDir, "slice3-submit-verified-reload.png"), fullPage: true });
      const verifiedRunA = await waitForRunSettled(createdA.id);
      expect(verifiedRunA.state).toBe("verified");
      expect(verifiedRunA.outcome?.readBackVerified).toBe(true);
      (report.journeys as Record<string, unknown>).inspectApproveSubmitReload = {
        inspectRunId: turnA.run,
        submitRunId: createdA.id,
        submitPosts: fixture.counts.submitPosts,
        state: verifiedRunA.state,
        readBackVerified: verifiedRunA.outcome?.readBackVerified,
      };

      // Journey B: Approval invalidated before dispatch (policy version drift -> HTTP 409, zero extra POSTs)
      const { turn: turnB, runBody: inspectB } = await inspectViaHome(`${fixture.origin}/form`);
      expect(inspectB.state).toBe("observed");
      const domHashB = String(inspectB.outcome?.domHash ?? "");
      const curPolicyB = (await (await page.request.get("/api/computer-use/policy")).json()) as {
        policyVersion: number;
        allowedOrigins: string[];
      };
      const submitPrepB = await page.request.post("/api/runs", {
        headers: { Origin: originBase },
        data: {
          tool: "browser.submit",
          payload: {
            url: `${fixture.origin}/form`,
            hostId: pairedHost.id,
            profileId: pairedHost.profileId,
            expected: String(curPolicyB.policyVersion),
            observationRunId: turnB.run,
            domHash: domHashB,
            targetSelector: "form#feedback-form",
            formValues: { name: "Grace Hopper", note: "Should invalidate" },
            actionHash: canonicalSeal({
              destination: `${fixture.origin}/form`,
              target: "form#feedback-form",
              formValues: { name: "Grace Hopper", note: "Should invalidate" },
              hostId: pairedHost.id,
              profileId: pairedHost.profileId,
              observationRunId: turnB.run!,
              domHash: domHashB,
              policyVersion: curPolicyB.policyVersion,
            }),
          },
        },
      });
      expect(submitPrepB.status()).toBe(201);
      const createdB = (await submitPrepB.json()) as { id: string; hash: string };
      // Bump policy version -> invalidates prepared approval.
      const bumpRes = await page.request.put("/api/computer-use/policy", {
        headers: { Origin: originBase },
        data: {
          browserEnabled: true,
          allowWrites: true,
          isolatedProfile: true,
          credentialMode: "owner_takeover_only",
          allowedOrigins: curPolicyB.allowedOrigins,
        },
      });
      expect(bumpRes.status()).toBe(200);
      const approveB = await page.request.post(`/api/runs/${createdB.id}/approve`, {
        headers: { Origin: originBase },
        data: { hash: createdB.hash },
      });
      expect(approveB.status()).toBe(409);
      expect(fixture.counts.submitPosts).toBe(1);
      (report.journeys as Record<string, unknown>).approvalInvalidation = {
        submitRunId: createdB.id,
        approveStatus: approveB.status(),
        submitPosts: fixture.counts.submitPosts,
      };

      // Journey C: Owner takeover (state='waiting') and explicit fresh-inspect resume
      const { turn: turnC, runBody: inspectC } = await inspectViaHome(`${fixture.origin}/login`);
      expect(inspectC.state).toBe("waiting");
      expect(inspectC.outcome?.takeoverRequired).toBe(true);
      await page.goto(`/?view=agent&kind=run&action=${turnC.run}`);
      await expect(page.getByText("Owner takeover required").first()).toBeVisible();
      await page.screenshot({ path: path.join(evidenceDir, "slice3-takeover-waiting.png"), fullPage: true });
      const [resumeHttp] = await Promise.all([
        page.waitForResponse((r) => r.url().includes(`/api/runs/${turnC.run}/resume`) && r.request().method() === "POST"),
        page.getByRole("button", { name: "Resume (fresh check)" }).click(),
      ]);
      expect(resumeHttp.status()).toBe(200);
      const resumeBody = (await resumeHttp.json()) as { state: string; freshObservationRunId: string };
      expect(resumeBody.state).toBe("cancelled");
      const freshC = await waitForRunSettled(resumeBody.freshObservationRunId);
      expect(freshC.tool).toBe("browser.inspect");
      expect(freshC.state).toBe("waiting");
      expect(fixture.counts.allPosts).toBe(1);
      (report.journeys as Record<string, unknown>).takeoverAndResume = {
        pausedRunId: turnC.run,
        pausedState: inspectC.state,
        takeoverReason: inspectC.outcome?.takeoverReason,
        freshObservationRunId: resumeBody.freshObservationRunId,
        freshState: freshC.state,
        allPosts: fixture.counts.allPosts,
      };

      // Journey D: Uncertain reconciliation via linked read-only inspect without a second POST
      const { turn: turnD, runBody: inspectD } = await inspectViaHome(`${fixture.origin}/uncertain-form`);
      expect(inspectD.state).toBe("observed");
      const domHashD = String(inspectD.outcome?.domHash ?? "");
      const curPolicyD = (await (await page.request.get("/api/computer-use/policy")).json()) as { policyVersion: number };
      const formValuesD = { name: "Alan Turing" };
      const submitPrepD = await page.request.post("/api/runs", {
        headers: { Origin: originBase },
        data: {
          tool: "browser.submit",
          payload: {
            url: `${fixture.origin}/uncertain-form`,
            hostId: pairedHost.id,
            profileId: pairedHost.profileId,
            expected: String(curPolicyD.policyVersion),
            observationRunId: turnD.run,
            domHash: domHashD,
            targetSelector: "form#uncertain-form",
            formValues: formValuesD,
            actionHash: canonicalSeal({
              destination: `${fixture.origin}/uncertain-form`,
              target: "form#uncertain-form",
              formValues: formValuesD,
              hostId: pairedHost.id,
              profileId: pairedHost.profileId,
              observationRunId: turnD.run!,
              domHash: domHashD,
              policyVersion: curPolicyD.policyVersion,
            }),
          },
        },
      });
      expect(submitPrepD.status()).toBe(201);
      const createdD = (await submitPrepD.json()) as { id: string; hash: string };
      await page.goto(`/?view=agent&kind=run&action=${createdD.id}`);
      const [approveHttpD] = await Promise.all([
        page.waitForResponse((r) => r.url().includes(`/api/runs/${createdD.id}/approve`) && r.request().method() === "POST"),
        page.getByRole("button", { name: "Approve" }).click(),
      ]);
      expect(approveHttpD.status()).toBe(200);
      const settledD = await waitForRunSettled(createdD.id);
      expect(settledD.state).toBe("uncertain");
      expect(fixture.counts.uncertainPosts).toBe(1);
      await page.reload();
      await expect(page.getByRole("button", { name: "Check outcome" })).toBeVisible({ timeout: 15_000 });
      const [recHttp] = await Promise.all([
        page.waitForResponse((r) => r.url().includes(`/api/runs/${createdD.id}/reconcile`) && r.request().method() === "POST"),
        page.getByRole("button", { name: "Check outcome" }).click(),
      ]);
      expect(recHttp.status()).toBe(200);
      const recBody = (await recHttp.json()) as { state: string; reconciliationRunId: string };
      expect(recBody.state).toBe("uncertain");
      expect(recBody.reconciliationRunId).toBeTruthy();
      const recInspect = await waitForRunSettled(recBody.reconciliationRunId);
      expect(recInspect.tool).toBe("browser.inspect");
      expect(recInspect.state).toBe("observed");
      const afterRecD = await waitForRunSettled(createdD.id);
      expect(afterRecD.state).toBe("uncertain");
      expect(fixture.counts.uncertainPosts).toBe(1);
      expect(fixture.counts.allPosts).toBe(2);
      await page.screenshot({ path: path.join(evidenceDir, "slice3-uncertain-reconcile.png"), fullPage: true });
      (report.journeys as Record<string, unknown>).uncertainReconciliation = {
        submitRunId: createdD.id,
        reconciliationRunId: recBody.reconciliationRunId,
        reconciliationInspectState: recInspect.state,
        parentStateAfterReconcile: afterRecD.state,
        uncertainPosts: fixture.counts.uncertainPosts,
        allPosts: fixture.counts.allPosts,
      };

      report.fixtureCounts = fixture.counts;
      report.consoleErrors = diag.consoleErrors;
      report.pageErrors = diag.pageErrors;
      report.networkFailures = diag.networkFailures;
      diag.assertClean();
      fs.writeFileSync(path.join(evidenceDir, "slice3-live-report.json"), JSON.stringify(report, null, 2));
    } finally {
      await deleteSyntheticAccount(page, originBase).catch(() => {});
      await fixture.close();
    }
  });
});
