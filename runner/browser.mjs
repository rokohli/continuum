// Thin Playwright/Chromium controller for Slice 1 read-only browser.inspect (P1-22).
// Enforces dedicated isolated Continuum profiles, loopback-only origin allowlists,
// blocked service workers/mutations/redirects/transfers, takeover gate stops, and
// bounded redacted receipts.

import { createHash, randomBytes } from "node:crypto";
import { constants as fsConstants } from "node:fs";
import { access, chmod, lstat, mkdir, mkdtemp, readFile, realpath, rm, writeFile } from "node:fs/promises";
import { isAbsolute, join, resolve } from "node:path";
import {
  isIsolatedProfileId,
  isLoopbackHostname,
  redactComputerUseText,
  redactComputerUseURL,
  sanitizeComputerUseEnv,
} from "./computer-gate.mjs";

const BLOCKED_PROFILE_PATH_MARKERS = [
  "google/chrome",
  "mozilla/firefox",
  "library/safari",
  "microsoft/edge",
  "bravesoftware",
  "user data",
  ".config/chromium",
  ".config/google-chrome",
];

const LAUNCH_ARGS = [
  "--disable-extensions",
  "--disable-background-networking",
  "--disable-sync",
  "--no-first-run",
  "--no-default-browser-check",
  "--disable-default-apps",
  "--disable-popup-blocking",
];

const SHA256_HEX_RE = /^[0-9a-f]{64}$/i;
const SENSITIVE_URL_PARAM_RE = /^(?:token|access_token|refresh_token|id_token|auth_token|code|key|api_key|apikey|secret|client_secret|password|passwd|auth|authorization|session|session_id|sessionid|cookie|otp|mfa|passcode|credential|creds|sig|signature|bearer)$/i;
const MAX_TEXT_LEN = 4000;
const MAX_FIELD_COUNT = 20;
const MAX_FIELD_LEN = 160;
const MAX_TITLE_LEN = 160;

async function loadPlaywright() {
  const mod = await import("playwright-core");
  const pkg = JSON.parse(await readFile(new URL("./node_modules/playwright-core/package.json", import.meta.url), "utf8"));
  return { chromium: mod.chromium, runtime: `playwright-core/${pkg.version || "unknown"}` };
}

function isSafeProfileRoot(rawRoot) {
  const root = String(rawRoot ?? "").trim();
  if (!root || !isAbsolute(root) || root.includes("\0")) return false;
  const lower = resolve(root).toLowerCase();
  if (BLOCKED_PROFILE_PATH_MARKERS.some(m => lower.includes(m))) return false;
  return true;
}

export async function ensureIsolatedProfileDir(profileRoot, profileId) {
  if (!isSafeProfileRoot(profileRoot)) {
    throw new Error("Browser profile root must be an absolute non-personal directory");
  }
  const normalizedId = String(profileId ?? "").trim().toLowerCase();
  if (!isIsolatedProfileId(normalizedId)) {
    throw new Error("Browser automation requires an isolated continuum-* profileId");
  }
  const absRoot = resolve(profileRoot);
  await mkdir(absRoot, { recursive: true, mode: 0o700 });
  const rootInfo = await lstat(absRoot);
  if (rootInfo.isSymbolicLink() || !rootInfo.isDirectory()) {
    throw new Error("Browser profile root cannot be a symlink");
  }
  const rootReal = await realpath(absRoot);
  if (BLOCKED_PROFILE_PATH_MARKERS.some(m => rootReal.toLowerCase().includes(m))) {
    throw new Error("Resolved browser profile root points to a personal browser directory");
  }
  const profileDir = join(rootReal, normalizedId);
  await mkdir(profileDir, { recursive: true, mode: 0o700 });
  const info = await lstat(profileDir);
  if (info.isSymbolicLink() || !info.isDirectory()) {
    throw new Error("Browser profile directory cannot be a symlink");
  }
  await chmod(profileDir, 0o700).catch(() => {});
  return { profileDir, profileId: normalizedId, rootDir: rootReal };
}

export async function ensureHostFingerprint(profileRoot, explicitFingerprint = "") {
  const trimmed = String(explicitFingerprint ?? "").trim().toLowerCase();
  if (trimmed) {
    if (!SHA256_HEX_RE.test(trimmed)) {
      throw new Error("BROWSER_HOST_FINGERPRINT must be a 64-character SHA-256 hex digest");
    }
    return trimmed;
  }
  if (!isSafeProfileRoot(profileRoot)) {
    throw new Error("Browser profile root must be an absolute non-personal directory");
  }
  const absRoot = resolve(profileRoot);
  await mkdir(absRoot, { recursive: true, mode: 0o700 });
  const fpPath = join(absRoot, ".browser-host-fingerprint");
  try {
    const existing = (await readFile(fpPath, "utf8")).trim().toLowerCase();
    if (SHA256_HEX_RE.test(existing)) return existing;
  } catch { /* Create a persistent host identity below. */ }
  const created = createHash("sha256").update(randomBytes(32)).digest("hex");
  await writeFile(fpPath, created + "\n", { mode: 0o600 });
  return created;
}

export async function resolveChromiumExecutable(chromium, explicitPath = process.env.BROWSER_CHROMIUM_PATH || "") {
  const candidate = String(explicitPath ?? "").trim();
  if (candidate) {
    if (!isAbsolute(candidate)) {
      throw new Error("BROWSER_CHROMIUM_PATH must be an absolute path");
    }
    await access(candidate, fsConstants.X_OK);
    return candidate;
  }
  const bundled = chromium.executablePath();
  if (bundled) {
    await access(bundled, fsConstants.X_OK);
    return bundled;
  }
  throw new Error("Chromium executable is unavailable on this host");
}

function parseAuthorizedLoopbackURL(rawURL, allowedOrigins) {
  let parsed;
  try {
    parsed = new URL(String(rawURL ?? "").trim());
  } catch {
    throw new Error("Invalid browser destination URL");
  }
  if (parsed.username || parsed.password) {
    throw new Error("Embedded URL credentials are blocked");
  }
  for (const key of parsed.searchParams.keys()) {
    if (SENSITIVE_URL_PARAM_RE.test(key.trim())) {
      throw new Error("Credential-bearing URL query parameters are blocked");
    }
  }
  if (parsed.hash && SENSITIVE_URL_PARAM_RE.test(parsed.hash.slice(1).split("=")[0]?.trim() || "")) {
    throw new Error("Credential-bearing URL fragment parameters are blocked");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("Browser destination scheme is blocked");
  }
  if (!isLoopbackHostname(parsed.hostname)) {
    throw new Error("Slice 1 browser inspection supports loopback fixture origins only");
  }
  const origin = parsed.origin.toLowerCase();
  const allow = Array.isArray(allowedOrigins) ? allowedOrigins.map(o => String(o).trim().toLowerCase()) : [];
  if (!allow.includes(origin)) {
    throw new Error(`Origin ${origin} is outside the approved site allowlist`);
  }
  return { parsed, origin };
}

function isRequestOriginAllowed(rawURL, allowedOrigins) {
  let parsed;
  try {
    parsed = new URL(rawURL);
  } catch {
    return false;
  }
  if (parsed.username || parsed.password) return false;
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return false;
  if (!isLoopbackHostname(parsed.hostname)) return false;
  const allow = new Set((allowedOrigins || []).map(o => String(o).trim().toLowerCase()));
  return allow.has(parsed.origin.toLowerCase());
}

function launchOptions(executablePath) {
  return {
    headless: true,
    chromiumSandbox: true,
    executablePath,
    env: sanitizeComputerUseEnv(process.env),
    serviceWorkers: "block",
    acceptDownloads: false,
    ignoreHTTPSErrors: false,
    args: LAUNCH_ARGS,
  };
}

export async function verifyIsolatedBrowserRuntime({
  profileRoot,
  profileId = "continuum-local",
  fingerprint = "",
  executablePath = process.env.BROWSER_CHROMIUM_PATH || "",
}) {
  let probeDir = "";
  try {
    const { chromium, runtime } = await loadPlaywright();
    const fp = await ensureHostFingerprint(profileRoot, fingerprint);
    const { rootDir, profileId: safeProfileId } = await ensureIsolatedProfileDir(profileRoot, profileId);
    const execPath = await resolveChromiumExecutable(chromium, executablePath);
    probeDir = await mkdtemp(join(rootDir, `${safeProfileId}-probe-`));
    await chmod(probeDir, 0o700).catch(() => {});
    const context = await chromium.launchPersistentContext(probeDir, launchOptions(execPath));
    try {
      const page = context.pages()[0] ?? await context.newPage();
      await page.goto("about:blank", { waitUntil: "domcontentloaded", timeout: 5000 });
    } finally {
      await context.close().catch(() => {});
    }
    return {
      available: true,
      runtime,
      loopbackOnly: true,
      hosts: [
        {
          profileId: safeProfileId,
          fingerprint: fp,
          runtime,
          loopbackOnly: true,
        },
      ],
    };
  } catch (error) {
    return {
      available: false,
      loopbackOnly: true,
      error: redactComputerUseText(error instanceof Error ? error.message : "Browser runtime probe failed"),
      hosts: [],
    };
  } finally {
    if (probeDir) {
      await rm(probeDir, { recursive: true, force: true }).catch(() => {});
    }
  }
}

export function detectTakeoverGate(snapshot) {
  const s = snapshot || {};
  if (s.hasPasswordInput) return "login_form";
  if (s.hasCaptcha) return "captcha_gate";
  if (s.hasMfaInput) return "mfa_gate";
  if (s.hasPaymentInput) return "checkout_gate";
  return "";
}

export async function inspectPage({
  url,
  allowedOrigins,
  profileRoot,
  profileId,
  timeoutMs = 15000,
  executablePath = process.env.BROWSER_CHROMIUM_PATH || "",
  signal,
  onStage,
}) {
  const { parsed: targetURL, origin: targetOrigin } = parseAuthorizedLoopbackURL(url, allowedOrigins);
  const { chromium, runtime } = await loadPlaywright();
  const { rootDir, profileId: safeProfileId } = await ensureIsolatedProfileDir(profileRoot, profileId);
  const execPath = await resolveChromiumExecutable(chromium, executablePath);
  if (signal?.aborted) {
    return { status: "cancelled", result: { summary: "Stopped before launching browser." } };
  }

  let blockedRequests = 0;
  const blockedReasons = new Set();
  const recordBlock = reason => {
    blockedRequests++;
    if (blockedReasons.size < 6) blockedReasons.add(reason);
  };

  await onStage?.("launching");
  const exactOriginOnly = [targetOrigin];
  // Use a fresh ephemeral isolated profile directory per inspection so cookies/localStorage
  // never persist across owners or across runs in Slice 1's unauthenticated read-only mode.
  const runProfileDir = await mkdtemp(join(rootDir, `${safeProfileId}-run-`));
  await chmod(runProfileDir, 0o700).catch(() => {});
  let context;
  let abortListener;
  let pendingMainRedirect = "";
  let mainPage = null;
  try {
    context = await chromium.launchPersistentContext(runProfileDir, launchOptions(execPath));
    if (signal) {
      abortListener = () => { void context.close().catch(() => {}); };
      signal.addEventListener("abort", abortListener, { once: true });
    }
    // Block WebSockets before any document script can run (init script + routeWebSocket defense-in-depth).
    await context.addInitScript(() => {
      const BlockedWebSocket = function () {
        throw new DOMException("WebSockets are blocked during read-only inspection", "SecurityError");
      };
      BlockedWebSocket.CONNECTING = 0;
      BlockedWebSocket.OPEN = 1;
      BlockedWebSocket.CLOSING = 2;
      BlockedWebSocket.CLOSED = 3;
      try {
        Object.defineProperty(globalThis, "WebSocket", {
          value: BlockedWebSocket,
          writable: false,
          configurable: false,
        });
      } catch {
        globalThis.WebSocket = BlockedWebSocket;
      }
    });
    if (typeof context.routeWebSocket === "function") {
      await context.routeWebSocket("**/*", ws => {
        recordBlock("websocket_blocked");
        ws.close({ code: 1008, reason: "WebSockets blocked" });
      });
    }
    context.on("page", extra => {
      recordBlock("popup_blocked");
      void extra.close().catch(() => {});
    });
    await context.route("**/*", async route => {
      const req = route.request();
      const method = String(req.method() ?? "GET").toUpperCase();
      if (method !== "GET" && method !== "HEAD") {
        recordBlock("mutation_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      const reqURL = req.url();
      if (reqURL === "about:blank") {
        await route.continue();
        return;
      }
      if (!isRequestOriginAllowed(reqURL, exactOriginOnly)) {
        recordBlock("cross_origin_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      const isMainNav = req.isNavigationRequest() && req.resourceType() === "document" && mainPage && req.frame() === mainPage.mainFrame();
      // Manually check redirects (maxRedirects: 0) on every request so Chromium never fetches a cross-origin 3xx target.
      try {
        let currentURL = reqURL;
        for (let hop = 0; hop < 5; hop++) {
          const resp = await route.fetch({ url: currentURL, method, maxRedirects: 0 });
          const status = resp.status();
          if (status >= 300 && status < 400) {
            const loc = resp.headers()["location"];
            if (!loc) {
              recordBlock("redirect_blocked");
              await route.abort("blockedbyclient");
              return;
            }
            let nextURL;
            try {
              nextURL = new URL(loc, currentURL).toString();
            } catch {
              recordBlock("redirect_blocked");
              await route.abort("blockedbyclient");
              return;
            }
            if (!isRequestOriginAllowed(nextURL, exactOriginOnly)) {
              recordBlock("redirect_blocked");
              await route.abort("blockedbyclient");
              return;
            }
            // For top-level same-origin redirects, re-navigate via page.goto so Chromium updates
            // document.URL, relative asset resolution, and path-based domHash accurately.
            if (isMainNav) {
              pendingMainRedirect = nextURL;
              await route.abort("aborted");
              return;
            }
            currentURL = nextURL;
            continue;
          }
          await route.fulfill({ response: resp });
          return;
        }
        recordBlock("redirect_blocked");
        await route.abort("blockedbyclient");
      } catch {
        await route.abort("failed");
      }
    });

    const page = context.pages()[0] ?? await context.newPage();
    mainPage = page;
    page.on("download", download => {
      recordBlock("download_blocked");
      void download.cancel().catch(() => {});
    });
    page.setDefaultTimeout(Math.max(1000, Math.min(timeoutMs, 25000)));

    await onStage?.("inspecting");
    let response;
    let navURL = targetURL.toString();
    const visitedRedirects = new Set([navURL]);
    try {
      for (let hop = 0; hop <= 5; hop++) {
        pendingMainRedirect = "";
        try {
          response = await page.goto(navURL, {
            waitUntil: "domcontentloaded",
            timeout: Math.max(1000, Math.min(timeoutMs, 25000)),
          });
          break;
        } catch (navErr) {
          if (pendingMainRedirect) {
            const nextURL = pendingMainRedirect;
            pendingMainRedirect = "";
            if (hop >= 5 || visitedRedirects.has(nextURL) || !isRequestOriginAllowed(nextURL, exactOriginOnly)) {
              recordBlock("redirect_blocked");
              return {
                status: "failed",
                result: {
                  error: "Redirect limit exceeded or left the authorized loopback origin",
                  origin: targetOrigin,
                  profileId: safeProfileId,
                  blockedRequests,
                  blockedReasons: [...blockedReasons],
                },
              };
            }
            visitedRedirects.add(nextURL);
            navURL = nextURL;
            continue;
          }
          throw navErr;
        }
      }
    } catch (navErr) {
      if (signal?.aborted) {
        return { status: "cancelled", result: { summary: "Browser inspection cancelled." } };
      }
      if (blockedRequests > 0) {
        return {
          status: "failed",
          result: {
            error: "Navigation blocked by origin or mutation policy",
            origin: targetOrigin,
            profileId: safeProfileId,
            blockedRequests,
            blockedReasons: [...blockedReasons],
          },
        };
      }
      throw navErr;
    }

    if (signal?.aborted) {
      return { status: "cancelled", result: { summary: "Browser inspection cancelled." } };
    }

    const finalURLRaw = page.url();
    if (!isRequestOriginAllowed(finalURLRaw, exactOriginOnly)) {
      recordBlock("redirect_blocked");
      return {
        status: "failed",
        result: {
          error: "Redirect left the authorized loopback origin",
          origin: targetOrigin,
          profileId: safeProfileId,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    const httpStatus = response ? response.status() : 0;
    const extracted = await page.evaluate(({ maxText, maxFields, maxFieldLen, maxTitle }) => {
      const hasPasswordInput = Boolean(document.querySelector('input[type="password"]'));
      const captchaFrame = Array.from(document.querySelectorAll("iframe[src], div[class], form[action]")).some(el => {
        const hay = [
          el.getAttribute("src") || "",
          el.getAttribute("class") || "",
          el.getAttribute("id") || "",
          el.getAttribute("title") || "",
        ].join(" ").toLowerCase();
        return /recaptcha|hcaptcha|turnstile|cf-challenge|captcha/.test(hay);
      });
      const mfaInput = Array.from(document.querySelectorAll("input")).some(el => {
        const type = (el.getAttribute("type") || "").toLowerCase();
        if (type === "hidden" || type === "submit" || type === "button") return false;
        const auto = (el.getAttribute("autocomplete") || "").toLowerCase();
        const hay = [
          el.getAttribute("name") || "",
          el.getAttribute("id") || "",
          el.getAttribute("placeholder") || "",
          el.getAttribute("aria-label") || "",
        ].join(" ").toLowerCase();
        return auto === "one-time-code" || /\b(otp|mfa|2fa|totp|verification.?code|auth.?code|passcode)\b/.test(hay);
      });
      const paymentInput = Array.from(document.querySelectorAll("input")).some(el => {
        const auto = (el.getAttribute("autocomplete") || "").toLowerCase();
        if (/^cc-/.test(auto)) return true;
        const hay = [
          el.getAttribute("name") || "",
          el.getAttribute("id") || "",
          el.getAttribute("placeholder") || "",
          el.getAttribute("aria-label") || "",
        ].join(" ").toLowerCase();
        return /\b(card.?number|credit.?card|cvv|cvc|expiry|expiration|routing.?number|account.?number)\b/.test(hay);
      });

      const title = (document.title || "").replace(/\s+/g, " ").trim().slice(0, maxTitle);

      // Evaluate takeover gates and return BEFORE reading body text or structured fields.
      const takeoverReason = hasPasswordInput
        ? "login_form"
        : captchaFrame
          ? "captcha_gate"
          : mfaInput
            ? "mfa_gate"
            : paymentInput
              ? "checkout_gate"
              : "";
      if (takeoverReason) {
        return {
          title,
          takeoverReason,
          hasPasswordInput,
          hasCaptcha: captchaFrame,
          hasMfaInput: mfaInput,
          hasPaymentInput: paymentInput,
        };
      }

      const secretKeyRE = /(?:password|passwd|secret|token|cookie|otp|passcode|cvv|ssn|card|private[\s_-]*key|api[\s_-]*key|credential|authorization)/i;
      const fields = [];
      const pushField = (name, value) => {
        if (fields.length >= maxFields) return;
        const cleanName = String(name || "").replace(/\s+/g, " ").trim().slice(0, 80);
        const cleanValue = String(value || "").replace(/\s+/g, " ").trim().slice(0, maxFieldLen);
        if (!cleanName || !cleanValue) return;
        fields.push({ name: cleanName, value: cleanValue });
      };

      const bodyClone = document.body ? document.body.cloneNode(true) : null;
      if (bodyClone) {
        for (const el of bodyClone.querySelectorAll("script,style,noscript,template,svg,input[type='password'],input[type='hidden']")) {
          el.remove();
        }
        for (const dt of bodyClone.querySelectorAll("dl dt")) {
          const dd = dt.nextElementSibling;
          if (dd && dd.tagName === "DD" && secretKeyRE.test(dt.textContent || "")) {
            dd.textContent = "[REDACTED]";
          }
          dt.appendChild(document.createTextNode(": "));
          if (dd) dd.appendChild(document.createTextNode("\n"));
        }
        for (const row of bodyClone.querySelectorAll("tr")) {
          const cells = row.querySelectorAll("th,td");
          if (cells.length === 2) {
            if (secretKeyRE.test(cells[0].textContent || "")) {
              cells[1].textContent = "[REDACTED]";
            }
            cells[0].appendChild(document.createTextNode(": "));
          }
        }
        for (const el of bodyClone.querySelectorAll("[data-field], [data-key]")) {
          const k = el.getAttribute("data-field") || el.getAttribute("data-key") || "";
          if (secretKeyRE.test(k)) {
            el.textContent = "[REDACTED]";
          }
        }
        for (const block of bodyClone.querySelectorAll("h1,h2,h3,h4,p,li,tr,div")) {
          block.appendChild(document.createTextNode("\n"));
        }
      }
      const rawText = (bodyClone?.textContent || "")
        .replace(/\r/g, "")
        .replace(/[ \t]+/g, " ")
        .replace(/ *\n */g, "\n")
        .replace(/\n{3,}/g, "\n\n")
        .trim()
        .slice(0, maxText);

      for (const dt of document.querySelectorAll("dl dt")) {
        const dd = dt.nextElementSibling;
        if (dd && dd.tagName === "DD") {
          pushField(dt.textContent, dd.textContent);
        }
      }
      for (const row of document.querySelectorAll("tr")) {
        const cells = row.querySelectorAll("th,td");
        if (cells.length === 2) {
          pushField(cells[0].textContent, cells[1].textContent);
        }
      }
      for (const el of document.querySelectorAll("[data-field], [data-key]")) {
        const k = el.getAttribute("data-field") || el.getAttribute("data-key");
        pushField(k, el.textContent);
      }

      return {
        title,
        takeoverReason: "",
        text: rawText,
        fields,
        hasPasswordInput,
        hasCaptcha: captchaFrame,
        hasMfaInput: mfaInput,
        hasPaymentInput: paymentInput,
      };
    }, {
      maxText: MAX_TEXT_LEN,
      maxFields: MAX_FIELD_COUNT,
      maxFieldLen: MAX_FIELD_LEN,
      maxTitle: MAX_TITLE_LEN,
    });

    const safeURL = redactComputerUseURL(finalURLRaw);
    const safeTitle = redactComputerUseText(extracted.title, MAX_TITLE_LEN);
    const finalParsed = new URL(finalURLRaw);
    const extractedFields = Array.isArray(extracted.fields) ? extracted.fields : [];
    const domHash = createHash("sha256")
      .update(JSON.stringify({
        origin: finalParsed.origin.toLowerCase(),
        path: finalParsed.pathname,
        title: safeTitle,
        fields: extractedFields.map(f => f.name),
      }))
      .digest("hex");

    const takeoverReason = extracted.takeoverReason || detectTakeoverGate(extracted);
    if (takeoverReason) {
      return {
        status: "observed",
        result: {
          origin: finalParsed.origin.toLowerCase(),
          url: safeURL,
          title: safeTitle,
          httpStatus,
          domHash,
          profileId: safeProfileId,
          runtime,
          takeoverRequired: true,
          takeoverReason,
          text: "",
          fields: [],
          blockedRequests,
          blockedReasons: [...blockedReasons],
          summary: `Stopped safely at ${takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
          verification: "Stopped safely before reading sensitive authentication, verification, or checkout content.",
        },
      };
    }

    const safeFields = extractedFields.map(f => ({
      name: redactComputerUseText(f.name, 80),
      value: /(?:password|passwd|secret|token|cookie|otp|passcode|cvv|ssn|card|private[\s_-]*key|api[\s_-]*key|credential|authorization)/i.test(f.name)
        ? "[REDACTED]"
        : redactComputerUseText(f.value, MAX_FIELD_LEN),
    }));
    const safeText = redactComputerUseText(extracted.text, MAX_TEXT_LEN);

    return {
      status: "observed",
      result: {
        origin: finalParsed.origin.toLowerCase(),
        url: safeURL,
        title: safeTitle,
        httpStatus,
        domHash,
        profileId: safeProfileId,
        runtime,
        takeoverRequired: false,
        text: safeText,
        fields: safeFields,
        blockedRequests,
        blockedReasons: [...blockedReasons],
        summary: safeTitle
          ? `Inspected ${safeTitle} (${finalParsed.origin.toLowerCase()}) in isolated read-only mode.`
          : `Inspected ${finalParsed.origin.toLowerCase()} in isolated read-only mode.`,
        verification: "Read-only page inspection completed in isolated Continuum browser profile.",
      },
    };
  } finally {
    if (abortListener && signal) {
      signal.removeEventListener("abort", abortListener);
    }
    if (context) {
      await context.close().catch(() => {});
    }
    await rm(runProfileDir, { recursive: true, force: true }).catch(() => {});
  }
}
