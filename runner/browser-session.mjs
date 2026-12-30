// Isolated Playwright/Chromium session, profile, origin, deadline, and navigation management (P1-22).

import { createHash, randomBytes } from "node:crypto";
import { constants as fsConstants } from "node:fs";
import { access, chmod, lstat, mkdir, mkdtemp, readFile, realpath, rm, writeFile } from "node:fs/promises";
import { isAbsolute, join, resolve } from "node:path";
import {
  canonicalOrigin,
  hasSensitiveFragment,
  isIsolatedProfileId,
  isLoopbackHostname,
  redactComputerUseText,
  sanitizeComputerUseEnv,
  SENSITIVE_URL_PARAM_RE,
} from "./computer-gate.mjs";
import { SHA256_HEX_RE } from "./browser-payload.mjs";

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

export function isDeadlineExpired(deadlineAt) {
  return Number.isFinite(deadlineAt) && deadlineAt > 0 && Date.now() >= deadlineAt;
}

export function createDeferred() {
  let resolve;
  const promise = new Promise(r => { resolve = r; });
  return { promise, resolve };
}

export async function loadPlaywright() {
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

export function parseAuthorizedLoopbackURL(rawURL, allowedOrigins) {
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
  if (hasSensitiveFragment(parsed.hash)) {
    throw new Error("Credential-bearing URL fragment parameters are blocked");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("Browser destination scheme is blocked");
  }
  if (!isLoopbackHostname(parsed.hostname)) {
    throw new Error("Slice 1 browser inspection supports loopback fixture origins only");
  }
  const origin = parsed.origin.toLowerCase();
  const allow = Array.isArray(allowedOrigins) ? allowedOrigins.map(canonicalOrigin).filter(Boolean) : [];
  if (!allow.includes(origin)) {
    throw new Error(`Origin ${origin} is outside the approved site allowlist`);
  }
  return { parsed, origin };
}

export function isRequestOriginAllowed(rawURL, allowedOrigins) {
  let parsed;
  try {
    parsed = new URL(rawURL);
  } catch {
    return false;
  }
  if (parsed.username || parsed.password) return false;
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return false;
  if (!isLoopbackHostname(parsed.hostname)) return false;
  const allow = new Set((allowedOrigins || []).map(canonicalOrigin).filter(Boolean));
  return allow.has(parsed.origin.toLowerCase());
}

export function launchOptions(executablePath) {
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

export async function installContextHardening(context, recordBlock) {
  await context.addInitScript(() => {
    const BlockedWebSocket = function () {
      throw new DOMException("WebSockets are blocked in isolated browser mode", "SecurityError");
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

// Opens an ephemeral isolated Chromium context with unified abort/deadline timer,
// cleanup registration, download blocking, and a shared manual-redirect navigateLoop.
export async function openIsolatedBrowserSession({
  chromium,
  rootDir,
  profileId,
  prefix,
  execPath,
  exactOriginOnly,
  timeoutMs,
  deadlineAt = 0,
  signal,
  recordBlock,
  onRoute,
  onRequestSettled,
}) {
  const clampedTimeout = Math.max(1000, Math.min(timeoutMs, 25000));
  const startedAt = Date.now();
  const hardDeadlineAt = Number.isFinite(deadlineAt) && deadlineAt > 0
    ? Math.min(deadlineAt, startedAt + clampedTimeout)
    : startedAt + clampedTimeout;
  const remainingMs = () => Math.max(0, hardDeadlineAt - Date.now());
  const abortDeferred = createDeferred();
  const raceWithAbort = (promise, ms = remainingMs()) => {
    const waitMs = Math.max(0, ms);
    let timer;
    const timeoutPromise = new Promise(resolveTimer => {
      timer = setTimeout(() => resolveTimer("timeout"), waitMs);
    });
    return Promise.race([
      promise.then(value => ({ kind: "done", value })),
      abortDeferred.promise.then(() => ({ kind: "aborted" })),
      timeoutPromise.then(() => ({ kind: "timeout" })),
    ]).finally(() => clearTimeout(timer));
  };

  const runProfileDir = await mkdtemp(join(rootDir, `${profileId}-${prefix}-`));
  await chmod(runProfileDir, 0o700).catch(() => {});

  let context;
  let page;
  let abortListener;
  let deadlineTimer;
  let requestListener;
  let pendingMainRedirect = "";

  const state = {
    get page() { return page; },
    get pendingMainRedirect() { return pendingMainRedirect; },
    set pendingMainRedirect(value) { pendingMainRedirect = value; },
    get hardDeadlineAt() { return hardDeadlineAt; },
    get clampedTimeout() { return clampedTimeout; },
    remainingMs,
    raceWithAbort,
    isAbortedOrExpired: () => Boolean(signal?.aborted) || Date.now() >= hardDeadlineAt,
    async navigateLoop(startURL) {
      let resp;
      let navURL = startURL;
      const visited = new Set([navURL]);
      for (let hop = 0; hop <= 5; hop++) {
        pendingMainRedirect = "";
        try {
          resp = await page.goto(navURL, {
            waitUntil: "domcontentloaded",
            timeout: Math.max(1000, remainingMs()),
          });
          return resp;
        } catch (navErr) {
          if (pendingMainRedirect) {
            const nextURL = pendingMainRedirect;
            pendingMainRedirect = "";
            if (hop >= 5 || visited.has(nextURL) || !isRequestOriginAllowed(nextURL, exactOriginOnly)) {
              recordBlock("redirect_blocked");
              return null;
            }
            visited.add(nextURL);
            navURL = nextURL;
            continue;
          }
          throw navErr;
        }
      }
      return resp;
    },
    async dispose() {
      if (deadlineTimer) clearTimeout(deadlineTimer);
      if (abortListener && signal) signal.removeEventListener("abort", abortListener);
      if (page && requestListener) {
        page.off("requestfinished", requestListener);
        page.off("requestfailed", requestListener);
      }
      if (context) await context.close().catch(() => {});
      await rm(runProfileDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }).catch(() => {});
    },
  };

  try {
    context = await chromium.launchPersistentContext(runProfileDir, launchOptions(execPath));
    deadlineTimer = setTimeout(() => {
      abortDeferred.resolve();
      void context?.close().catch(() => {});
    }, remainingMs());
    if (signal) {
      abortListener = () => {
        abortDeferred.resolve();
        void context?.close().catch(() => {});
      };
      signal.addEventListener("abort", abortListener, { once: true });
    }
    await installContextHardening(context, recordBlock);
    await context.route("**/*", route => onRoute(route, state));
    page = context.pages()[0] ?? await context.newPage();
    if (onRequestSettled) {
      requestListener = req => onRequestSettled(req);
      page.on("requestfinished", requestListener);
      page.on("requestfailed", requestListener);
    }
    page.on("download", download => {
      recordBlock("download_blocked");
      void download.cancel().catch(() => {});
    });
    page.setDefaultTimeout(clampedTimeout);
    return state;
  } catch (err) {
    await state.dispose();
    throw err;
  }
}
