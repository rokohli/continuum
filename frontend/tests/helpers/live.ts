import { expect, type Page, type Request } from "@playwright/test";

export interface AllowedErrorStatus {
  pathPrefix: string;
  status: number;
}

export interface BrowserDiagnostics {
  consoleErrors: string[];
  pageErrors: string[];
  networkFailures: string[];
  assertClean: () => void;
}

function redactText(input: string, secrets: string[]): string {
  let out = input;
  for (const secret of secrets) {
    if (secret && secret.length >= 4) {
      out = out.split(secret).join("[REDACTED]");
    }
  }
  return out;
}

/**
 * Monitors browser console errors, uncaught page errors, and unexpected HTTP >= 400
 * or failed network requests. Allows the initial unauthenticated GET /api/me -> 401
 * check unless strict auth is active.
 */
export function attachDiagnostics(
  page: Page,
  options?: {
    allowedStatuses?: AllowedErrorStatus[];
    secretsToRedact?: string[];
  },
): BrowserDiagnostics {
  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  const networkFailures: string[] = [];
  const secrets = options?.secretsToRedact ?? [];
  const allowed: AllowedErrorStatus[] = [
    { pathPrefix: "/api/me", status: 401 },
    ...(options?.allowedStatuses ?? []),
  ];

  page.on("console", (msg) => {
    if (msg.type() === "error") {
      const text = msg.text();
      // Chromium logs a generic 401 console resource message on the intentional initial /api/me auth probe.
      if (text.includes("status of 401") && allowed.some((a) => a.pathPrefix === "/api/me" && a.status === 401)) {
        return;
      }
      consoleErrors.push(redactText(text, secrets));
    }
  });

  page.on("pageerror", (err) => {
    pageErrors.push(redactText(err.message || String(err), secrets));
  });

  page.on("requestfailed", (req: Request) => {
    const failure = req.failure()?.errorText ?? "failed";
    if (failure === "net::ERR_ABORTED") return;
    networkFailures.push(`${req.method()} ${new URL(req.url()).pathname} -> ${redactText(failure, secrets)}`);
  });

  page.on("response", (res) => {
    const status = res.status();
    if (status < 400) return;
    const path = new URL(res.url()).pathname;
    if (allowed.some((rule) => path.startsWith(rule.pathPrefix) && rule.status === status)) {
      return;
    }
    networkFailures.push(`${res.request().method()} ${path} -> HTTP ${status}`);
  });

  return {
    consoleErrors,
    pageErrors,
    networkFailures,
    assertClean() {
      expect(pageErrors, `Uncaught page errors: ${pageErrors.join("; ")}`).toEqual([]);
      expect(consoleErrors, `Browser console errors: ${consoleErrors.join("; ")}`).toEqual([]);
      expect(networkFailures, `Unexpected network failures: ${networkFailures.join("; ")}`).toEqual([]);
    },
  };
}

export async function verifyRevisionAndHealth(
  page: Page,
  expectedRevision?: string,
): Promise<{ webRevision: string; apiRevision: string; schema?: string }> {
  const docResponse = await page.goto("/");
  expect(docResponse, "Root document response should exist").not.toBeNull();
  expect(docResponse!.status(), "Root document should return 200").toBe(200);

  const headerRevision = docResponse!.headers()["x-continuum-revision"] ?? "";
  const metaRevision =
    (await page.locator('meta[name="continuum-revision"]').getAttribute("content")) ?? "";
  const webRevision = metaRevision || headerRevision || "unknown";

  const apiHealthUrl = process.env.PLAYWRIGHT_API_URL
    ? `${process.env.PLAYWRIGHT_API_URL.replace(/\/$/, "")}/health/ready`
    : "/api/health/ready";
  const healthRes = await page.request.get(apiHealthUrl);
  expect(healthRes.status(), `Health endpoint ${apiHealthUrl} should return 200`).toBe(200);
  const healthBody = (await healthRes.json()) as {
    ok?: boolean;
    revision?: string;
    schema?: string;
  };
  expect(healthBody.ok).toBe(true);
  const apiRevision = healthBody.revision ?? "unknown";

  if (expectedRevision) {
    expect(webRevision, `Web revision mismatch (header=${headerRevision}, meta=${metaRevision})`).toBe(
      expectedRevision,
    );
    expect(apiRevision, "API revision mismatch").toBe(expectedRevision);
  }

  return { webRevision, apiRevision, schema: healthBody.schema };
}

export async function registerSyntheticAccount(page: Page, prefix = "live-smoke"): Promise<string> {
  const email = `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 7)}@example.test`;
  const password = "Synthetic live smoke verification passphrase";
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Create account", exact: true }).click();
  await expect(page.getByLabel("Ask Continuum")).toBeVisible();
  return email;
}

export async function deleteSyntheticAccount(page: Page, baseURL: string): Promise<void> {
  const res = await page.request.delete("/api/me", {
    headers: { Origin: new URL(baseURL).origin },
    data: { confirmation: "DELETE" },
  });
  if (!res.ok() && res.status() !== 401) {
    throw new Error(`Failed to clean up synthetic account: HTTP ${res.status()}`);
  }
}

export async function signInDedicatedAccount(
  page: Page,
  email: string,
  password: string,
): Promise<void> {
  await page.goto("/");
  await expect(page.getByLabel("Email address")).toBeVisible({ timeout: 15_000 });
  const signInToggle = page.getByRole("button", { name: "Already have an account? Sign in" });
  if (await signInToggle.isVisible()) {
    await signInToggle.click();
  }
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByLabel("Ask Continuum")).toBeVisible({ timeout: 15_000 });
}
