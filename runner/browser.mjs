// Thin Playwright/Chromium controller for Slice 1 read-only browser.inspect and Slice 2 browser.submit (P1-22).
// Orchestrates isolated sessions (browser-session.mjs), canonical DOM snapshots (browser-dom.mjs),
// and outgoing payload verification (browser-payload.mjs).

import {
  redactComputerUseText,
  redactComputerUseURL,
  SENSITIVE_FORM_FIELD_RE,
} from "./computer-gate.mjs";
import {
  formPairsEqual,
  normalizedComparableURL,
  normalizeFormPairs,
  SHA256_HEX_RE,
  validateOutgoingSubmitRequest,
} from "./browser-payload.mjs";
import {
  computeDomHash,
  detectTakeoverGate,
  extractPageSnapshot,
  inspectSubmitPlan,
  verifyPreClickSnapshot,
} from "./browser-dom.mjs";
import {
  createDeferred,
  ensureHostFingerprint,
  ensureIsolatedProfileDir,
  isDeadlineExpired,
  isRequestOriginAllowed,
  loadPlaywright,
  openIsolatedBrowserSession,
  parseAuthorizedLoopbackURL,
  resolveChromiumExecutable,
  verifyIsolatedBrowserRuntime,
} from "./browser-session.mjs";

export function isAffirmativeConfirmationText(text) {
  const cleaned = String(text || "")
    .replace(/\[REDACTED\]/gi, " ")
    .replace(/\u2019/g, "'")
    .trim();
  if (!cleaned) return false;
  if (NEGATIVE_OUTCOME_RE.test(cleaned)) return false;
  return AFFIRMATIVE_CONFIRMATION_RE.test(cleaned);
}

// Keep in sync with browserNegativeOutcomeRE / browserAffirmativeConfRE in backend/browser_reconcile.go.
const NEGATIVE_OUTCOME_RE = /\b(?:not|no|never|none|unable|cannot|can't|couldn't|could\s+not|didn't|did\s+not|wasn't|was\s+not|weren't|were\s+not|won't|will\s+not|failed|fail|failure|error|errors|invalid|rejected|reject|denied|deny|declined|decline|pending|unconfirmed|unsaved|unreceived|unsubmitted|retry|try\s+again|problem|issue|warning|incomplete|blocked|cancelled|canceled|timeout|timed\s+out|please\s+review|please\s+fix|please\s+enter|please\s+correct)\b/i;
const AFFIRMATIVE_CONFIRMATION_RE = /\b(?:confirmation|confirmed|saved|received|submitted|accepted|completed|success|successful|successfully|thank\s+you|thanks)\b/i;

export {
  computeDomHash,
  detectTakeoverGate,
  ensureHostFingerprint,
  ensureIsolatedProfileDir,
  parseAuthorizedLoopbackURL,
  resolveChromiumExecutable,
  verifyIsolatedBrowserRuntime,
};

function makeBlockRecorder() {
  let blockedRequests = 0;
  const blockedReasons = new Set();
  return {
    recordBlock(reason) {
      blockedRequests++;
      if (blockedReasons.size < 6) blockedReasons.add(reason);
    },
    counts: () => ({ blockedRequests, blockedReasons: [...blockedReasons] }),
  };
}

function takeoverReceipt({ origin, url, title, httpStatus, domHash, preDomHash, observationRunId, targetSelector, profileId, runtime, takeoverReason, submitted, summary, verification, blockCounts }) {
  return {
    status: "owner_takeover_required",
    result: {
      origin,
      url,
      ...(url && submitted ? { resultUrl: url } : {}),
      title,
      ...(httpStatus !== undefined ? { httpStatus } : {}),
      domHash,
      ...(preDomHash ? { preDomHash, ...(submitted ? { postDomHash: domHash } : {}) } : {}),
      ...(observationRunId !== undefined ? { observationRunId } : {}),
      ...(targetSelector ? { targetSelector } : {}),
      profileId,
      runtime,
      takeoverRequired: true,
      takeoverReason,
      ...(submitted !== undefined ? { submitted, readBackVerified: false } : {}),
      text: "",
      fields: [],
      ...blockCounts,
      summary,
      verification,
    },
  };
}

async function handleManualRedirectRoute({ route, session, exactOriginOnly, recordBlock, isMutation, onSubmitStatus, onSubmitFinalStatus, onSubmitRedirectBlocked, onMainRedirect }) {
  const req = route.request();
  const method = String(req.method() ?? "GET").toUpperCase();
  const isMainNav = req.isNavigationRequest() && req.resourceType() === "document" && session.page && req.frame() === session.page.mainFrame();
  let currentURL = req.url();
  let currentMethod = method;
  let postData = isMutation ? req.postDataBuffer() : undefined;
  let headers = isMutation ? req.headers() : undefined;

  for (let hop = 0; hop < 5; hop++) {
    if (hop > 0 && currentMethod === "POST") {
      recordBlock("post_redirect_blocked");
      onSubmitRedirectBlocked?.("Blocked redirect that attempted to replay the POST submission; verify target state before retrying.");
      await route.abort("blockedbyclient");
      return;
    }
    const fetchOpts = {
      url: currentURL,
      method: currentMethod,
      maxRedirects: 0,
      timeout: Math.max(1000, session.remainingMs()),
    };
    if (currentMethod === "POST" && postData) {
      fetchOpts.data = postData;
      if (headers) {
        const safeHeaders = {};
        for (const [hk, hv] of Object.entries(headers)) {
          const lower = hk.toLowerCase();
          if (lower === "content-type" || lower === "accept") safeHeaders[hk] = hv;
        }
        fetchOpts.headers = safeHeaders;
      }
    }
    const resp = await route.fetch(fetchOpts);
    const status = resp.status();
    if (isMutation && hop === 0) onSubmitStatus?.(status);
    if (status >= 300 && status < 400) {
      const loc = resp.headers()["location"];
      let nextURL = "";
      try {
        if (loc) nextURL = new URL(loc, currentURL).toString();
      } catch {
        nextURL = "";
      }
      if (!nextURL) {
        recordBlock("redirect_blocked");
        if (isMutation) {
          onSubmitRedirectBlocked?.(loc
            ? "Submission response returned an invalid redirect URL. Redirect was blocked; verify target state before retrying."
            : "Submission response returned a redirect without a Location header. Redirect was blocked; verify target state before retrying.");
        }
        await route.abort("blockedbyclient");
        return;
      }
      if (!isRequestOriginAllowed(nextURL, exactOriginOnly)) {
        recordBlock("redirect_blocked");
        if (isMutation) {
          onSubmitRedirectBlocked?.("Submission response attempted to redirect outside the authorized loopback origin. Redirect was blocked; verify target state before retrying.");
        }
        await route.abort("blockedbyclient");
        return;
      }
      if (currentMethod === "POST" && status !== 301 && status !== 302 && status !== 303) {
        recordBlock("post_redirect_blocked");
        onSubmitRedirectBlocked?.(`Submission response returned HTTP ${status} redirect, which would replay the POST request. Redirect was blocked; verify target state before retrying.`);
        await route.abort("blockedbyclient");
        return;
      }
      if (isMainNav) {
        session.pendingMainRedirect = nextURL;
        if (isMutation) onMainRedirect?.();
        await route.abort("aborted");
        return;
      }
      currentURL = nextURL;
      if (currentMethod === "POST" && (status === 301 || status === 302 || status === 303)) {
        currentMethod = "GET";
        postData = undefined;
        headers = undefined;
      }
      continue;
    }
    if (isMutation) onSubmitFinalStatus?.(status);
    await route.fulfill({ response: resp });
    return;
  }
  recordBlock("redirect_blocked");
  if (isMutation) onSubmitRedirectBlocked?.("");
  await route.abort("blockedbyclient");
}

export async function inspectPage({
  url,
  allowedOrigins,
  profileRoot,
  profileId,
  timeoutMs = 15000,
  deadlineAt = 0,
  executablePath = process.env.BROWSER_CHROMIUM_PATH || "",
  signal,
  onStage,
}) {
  const { parsed: targetURL, origin: targetOrigin } = parseAuthorizedLoopbackURL(url, allowedOrigins);
  const { chromium, runtime } = await loadPlaywright();
  const { rootDir, profileId: safeProfileId } = await ensureIsolatedProfileDir(profileRoot, profileId);
  const execPath = await resolveChromiumExecutable(chromium, executablePath);
  if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
    return { status: "cancelled", result: { summary: "Stopped before launching browser." } };
  }

  const blocks = makeBlockRecorder();
  const exactOriginOnly = [targetOrigin];
  await onStage?.("launching");

  const session = await openIsolatedBrowserSession({
    chromium,
    rootDir,
    profileId: safeProfileId,
    prefix: "run",
    execPath,
    exactOriginOnly,
    timeoutMs,
    deadlineAt,
    signal,
    recordBlock: blocks.recordBlock,
    onRoute: async (route, s) => {
      const req = route.request();
      const method = String(req.method() ?? "GET").toUpperCase();
      if (method !== "GET" && method !== "HEAD") {
        blocks.recordBlock("mutation_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      const reqURL = req.url();
      if (reqURL === "about:blank") {
        await route.continue();
        return;
      }
      if (!isRequestOriginAllowed(reqURL, exactOriginOnly)) {
        blocks.recordBlock("cross_origin_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      try {
        await handleManualRedirectRoute({
          route,
          session: s,
          exactOriginOnly,
          recordBlock: blocks.recordBlock,
          isMutation: false,
        });
      } catch {
        await route.abort("failed");
      }
    },
  });

  try {
    if (session.isAbortedOrExpired()) {
      return { status: "cancelled", result: { summary: "Browser inspection cancelled during launch." } };
    }
    await onStage?.("inspecting");
    let response;
    try {
      response = await session.navigateLoop(targetURL.toString());
    } catch (navErr) {
      if (session.isAbortedOrExpired()) {
        return { status: "cancelled", result: { summary: "Browser inspection cancelled." } };
      }
      if (blocks.counts().blockedRequests > 0) {
        return {
          status: "failed",
          result: {
            error: "Navigation blocked by origin or mutation policy",
            origin: targetOrigin,
            profileId: safeProfileId,
            ...blocks.counts(),
          },
        };
      }
      throw navErr;
    }
    if (!response) {
      return {
        status: "failed",
        result: {
          error: "Redirect limit exceeded or left the authorized loopback origin",
          origin: targetOrigin,
          profileId: safeProfileId,
          ...blocks.counts(),
        },
      };
    }
    if (session.isAbortedOrExpired()) {
      return { status: "cancelled", result: { summary: "Browser inspection cancelled." } };
    }
    const finalURLRaw = session.page.url();
    if (!isRequestOriginAllowed(finalURLRaw, exactOriginOnly)) {
      blocks.recordBlock("redirect_blocked");
      return {
        status: "failed",
        result: {
          error: "Redirect left the authorized loopback origin",
          origin: targetOrigin,
          profileId: safeProfileId,
          ...blocks.counts(),
        },
      };
    }

    const httpStatus = response.status();
    const snap = await extractPageSnapshot(session.page);
    if (snap.takeoverReason) {
      return takeoverReceipt({
        origin: snap.finalParsed.origin.toLowerCase(),
        url: snap.safeURL,
        title: snap.safeTitle,
        httpStatus,
        domHash: snap.domHash,
        profileId: safeProfileId,
        runtime,
        takeoverReason: snap.takeoverReason,
        summary: `Stopped safely at ${snap.takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
        verification: "Stopped safely before reading sensitive authentication, verification, or checkout content.",
        blockCounts: blocks.counts(),
      });
    }

    return {
      status: "observed",
      result: {
        origin: snap.finalParsed.origin.toLowerCase(),
        url: snap.safeURL,
        title: snap.safeTitle,
        httpStatus,
        domHash: snap.domHash,
        profileId: safeProfileId,
        runtime,
        takeoverRequired: false,
        confirmationText: snap.confirmationText || undefined,
        alertText: snap.alertText || undefined,
        statusText: snap.statusText || undefined,
        text: snap.safeText,
        fields: snap.safeFields,
        forms: snap.safeForms,
        formCount: snap.formCount,
        formsComplete: snap.formsComplete,
        ...blocks.counts(),
        summary: snap.safeTitle
          ? `Inspected ${snap.safeTitle} (${snap.finalParsed.origin.toLowerCase()}) in isolated read-only mode.`
          : `Inspected ${snap.finalParsed.origin.toLowerCase()} in isolated read-only mode.`,
        verification: "Read-only page inspection completed in isolated Continuum browser profile.",
      },
    };
  } finally {
    await session.dispose();
  }
}

export async function submitForm({
  url,
  allowedOrigins,
  profileRoot,
  profileId,
  observationRunId = "",
  expectedDomHash,
  targetSelector,
  formValues = {},
  timeoutMs = 20000,
  deadlineAt = 0,
  executablePath = process.env.BROWSER_CHROMIUM_PATH || "",
  signal,
  onStage,
}) {
  const { parsed: targetURL, origin: targetOrigin } = parseAuthorizedLoopbackURL(url, allowedOrigins);
  const wantHash = String(expectedDomHash ?? "").trim().toLowerCase();
  if (!SHA256_HEX_RE.test(wantHash)) {
    throw new Error("A valid 64-character expectedDomHash is required for browser.submit");
  }
  const selector = String(targetSelector ?? "").trim();
  if (!selector || selector.length > 240) {
    throw new Error("A target form or submit control selector is required for browser.submit");
  }
  if (!formValues || typeof formValues !== "object" || Array.isArray(formValues)) {
    throw new Error("formValues must be a key/value object");
  }
  const fieldEntries = Object.entries(formValues);
  if (fieldEntries.length > 20) {
    throw new Error("At most 20 form fields may be submitted");
  }
  for (const [k, v] of fieldEntries) {
    if (!String(k).trim() || String(k).length > 120 || typeof v !== "string" || v.length > 2000) {
      throw new Error("Invalid form field name or value");
    }
    if (SENSITIVE_FORM_FIELD_RE.test(k)) {
      throw new Error("Sensitive credential or payment fields cannot be submitted automatically");
    }
  }

  const { chromium, runtime } = await loadPlaywright();
  const { rootDir, profileId: safeProfileId } = await ensureIsolatedProfileDir(profileRoot, profileId);
  const execPath = await resolveChromiumExecutable(chromium, executablePath);
  if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
    return { status: "cancelled", result: { submitted: false, summary: "Stopped before launching browser." } };
  }

  const blocks = makeBlockRecorder();
  const exactOriginOnly = [targetOrigin];
  const redactedSubmitted = Object.fromEntries(
    fieldEntries.map(([k, v]) => [redactComputerUseText(k, 120), SENSITIVE_FORM_FIELD_RE.test(k) ? "[REDACTED]" : redactComputerUseText(v, 400)]),
  );

  let allowSingleSubmit = false;
  let submitRequestFired = false;
  let submitRequestIsMainNav = false;
  let submitPlaywrightRequest = null;
  let submitBlockedError = "";
  let approvedActionURL = "";
  let expectedSubmitPairs = [];
  let submitRedirectBlocked = false;
  let submitRedirectReason = "";
  let submitHttpStatus = 0;
  let submitFinalHttpStatus = 0;

  const submitDispatched = createDeferred();
  const submitBlocked = createDeferred();
  const submitRouteSettled = createDeferred();
  const submitBrowserSettled = createDeferred();
  const mainRedirectDeferred = createDeferred();

  const baseReceipt = (overrides = {}) => ({
    origin: targetOrigin,
    profileId: safeProfileId,
    runtime,
    observationRunId,
    preDomHash: wantHash,
    targetSelector: selector,
    ...blocks.counts(),
    ...overrides,
  });
  const uncertainReceipt = (error) => ({
    status: "uncertain",
    result: baseReceipt({
      error,
      submitted: true,
      readBackVerified: false,
      httpStatus: submitHttpStatus || undefined,
      submittedFields: redactedSubmitted,
    }),
  });
  const failBeforeSubmit = (error, urlForReceipt = undefined) => ({
    status: "failed",
    result: baseReceipt({
      error,
      ...(urlForReceipt ? { url: urlForReceipt } : {}),
      submitted: false,
      readBackVerified: false,
    }),
  });

  await onStage?.("launching");
  const session = await openIsolatedBrowserSession({
    chromium,
    rootDir,
    profileId: safeProfileId,
    prefix: "submit",
    execPath,
    exactOriginOnly,
    timeoutMs,
    deadlineAt,
    signal,
    recordBlock: blocks.recordBlock,
    onRequestSettled: req => {
      if (submitPlaywrightRequest && req === submitPlaywrightRequest) {
        submitBrowserSettled.resolve();
      }
    },
    onRoute: async (route, s) => {
      const req = route.request();
      const method = String(req.method() ?? "GET").toUpperCase();
      const reqURL = req.url();
      if (reqURL === "about:blank") {
        await route.continue();
        return;
      }
      if (!isRequestOriginAllowed(reqURL, exactOriginOnly)) {
        blocks.recordBlock("cross_origin_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      try {
        parseAuthorizedLoopbackURL(reqURL, exactOriginOnly);
      } catch {
        blocks.recordBlock("credential_url_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      const isMutation = method !== "GET" && method !== "HEAD";
      if (isMutation) {
        if (method !== "POST" || !allowSingleSubmit || submitRequestFired) {
          blocks.recordBlock("mutation_blocked");
          await route.abort("blockedbyclient");
          return;
        }
        const check = validateOutgoingSubmitRequest(req, approvedActionURL, expectedSubmitPairs);
        if (!check.ok) {
          blocks.recordBlock(check.reason || "submit_mismatch_blocked");
          submitBlockedError = check.error || "Outgoing POST departed from the approved form action or values";
          allowSingleSubmit = false;
          submitBlocked.resolve();
          await route.abort("blockedbyclient");
          return;
        }
        submitRequestFired = true;
        allowSingleSubmit = false;
        submitRequestIsMainNav = Boolean(
          req.isNavigationRequest() && req.resourceType() === "document" && s.page && req.frame() === s.page.mainFrame(),
        );
        submitPlaywrightRequest = req;
        submitDispatched.resolve();
      }
      try {
        await handleManualRedirectRoute({
          route,
          session: s,
          exactOriginOnly,
          recordBlock: blocks.recordBlock,
          isMutation,
          onSubmitStatus: status => { submitHttpStatus = status; },
          onSubmitFinalStatus: status => { submitFinalHttpStatus = status; },
          onSubmitRedirectBlocked: reason => {
            submitRedirectBlocked = true;
            if (reason) submitRedirectReason = reason;
          },
          onMainRedirect: () => mainRedirectDeferred.resolve(),
        });
      } catch {
        await route.abort("failed");
      } finally {
        if (isMutation) submitRouteSettled.resolve();
      }
    },
  });

  try {
    if (session.isAbortedOrExpired()) {
      return { status: "cancelled", result: { submitted: false, summary: "Browser submission cancelled during launch." } };
    }
    const page = session.page;
    await onStage?.("verifying_prestate");
    let preResp;
    try {
      preResp = await session.navigateLoop(targetURL.toString());
    } catch (navErr) {
      if (session.isAbortedOrExpired()) {
        return { status: "cancelled", result: { submitted: false, summary: "Browser submission cancelled before load." } };
      }
      throw navErr;
    }
    if (!preResp) {
      return failBeforeSubmit("Pre-submit navigation redirect left the authorized loopback origin");
    }
    if (session.isAbortedOrExpired()) {
      return { status: "cancelled", result: { submitted: false, summary: "Browser submission cancelled before verification." } };
    }

    const preURL = page.url();
    if (!isRequestOriginAllowed(preURL, exactOriginOnly) ||
        normalizedComparableURL(preURL) !== normalizedComparableURL(targetURL.toString())) {
      return failBeforeSubmit(
        "Live page URL no longer matches the approved destination; refusing to submit",
        redactComputerUseURL(preURL),
      );
    }

    const preSnap = await extractPageSnapshot(page);
    if (preSnap.takeoverReason) {
      return takeoverReceipt({
        origin: preSnap.finalParsed.origin.toLowerCase(),
        url: preSnap.safeURL,
        title: preSnap.safeTitle,
        httpStatus: preResp.status(),
        domHash: preSnap.domHash,
        preDomHash: wantHash,
        observationRunId,
        targetSelector: selector,
        profileId: safeProfileId,
        runtime,
        takeoverReason: preSnap.takeoverReason,
        submitted: false,
        summary: `Stopped safely before submission at ${preSnap.takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
        verification: "No form fields were filled or submitted.",
        blockCounts: blocks.counts(),
      });
    }
    if (preSnap.domHash !== wantHash) {
      return {
        status: "failed",
        result: baseReceipt({
          error: "Page DOM drifted since inspection; refusing to submit stale form",
          url: preSnap.safeURL,
          domHash: preSnap.domHash,
          submitted: false,
          readBackVerified: false,
        }),
      };
    }

    const planCheck = await inspectSubmitPlan(page, {
      targetSel: selector,
      entries: fieldEntries,
      expectedOrigin: targetOrigin,
    });
    if (!planCheck.ok) {
      if (planCheck.takeover) {
        return takeoverReceipt({
          origin: targetOrigin,
          url: preSnap.safeURL,
          title: preSnap.safeTitle,
          domHash: preSnap.domHash,
          preDomHash: wantHash,
          observationRunId,
          targetSelector: selector,
          profileId: safeProfileId,
          runtime,
          takeoverReason: planCheck.takeover,
          submitted: false,
          summary: `Stopped safely before submission at ${planCheck.takeover.replace(/_/g, " ")}. Owner takeover is required.`,
          verification: "No form fields were filled or submitted.",
          blockCounts: blocks.counts(),
        });
      }
      return failBeforeSubmit(planCheck.error || "Target form or controls failed validation", preSnap.safeURL);
    }

    await onStage?.("filling");
    for (const f of planCheck.fields) {
      if (session.isAbortedOrExpired()) {
        return { status: "cancelled", result: { submitted: false, summary: "Cancelled before filling form." } };
      }
      const loc = page.locator(`[data-continuum-fill-id="${f.marker}"]`);
      if (f.tag === "select") {
        await loc.selectOption(f.value);
      } else if (f.type === "checkbox" || f.type === "radio") {
        await loc.setChecked(["true", "on", "yes", "1", "checked"].includes(f.value.toLowerCase()));
      } else {
        await loc.fill(f.value);
      }
    }
    if (session.isAbortedOrExpired()) {
      return { status: "cancelled", result: { submitted: false, summary: "Cancelled before clicking submit." } };
    }
    if (!isRequestOriginAllowed(page.url(), exactOriginOnly)) {
      return failBeforeSubmit("Page origin changed before submit click; aborted without submitting");
    }

    approvedActionURL = normalizedComparableURL(planCheck.action);
    expectedSubmitPairs = normalizeFormPairs(planCheck.expectedPairs);

    const snapshot = await verifyPreClickSnapshot(page, planCheck.fields);
    if (snapshot.takeover) {
      return takeoverReceipt({
        origin: targetOrigin,
        url: preSnap.safeURL,
        title: preSnap.safeTitle,
        domHash: preSnap.domHash,
        preDomHash: wantHash,
        observationRunId,
        targetSelector: selector,
        profileId: safeProfileId,
        runtime,
        takeoverReason: snapshot.takeover,
        submitted: false,
        summary: `Stopped safely before submission at ${snapshot.takeover.replace(/_/g, " ")}. Owner takeover is required.`,
        verification: "No submission request was dispatched.",
        blockCounts: blocks.counts(),
      });
    }
    if (!snapshot.ok ||
        snapshot.method !== "POST" ||
        snapshot.enctype !== planCheck.enctype ||
        normalizedComparableURL(snapshot.action) !== approvedActionURL) {
      return failBeforeSubmit(
        snapshot.error || "Form action, method, or encoding changed before submission; aborted without submitting",
        preSnap.safeURL,
      );
    }
    if (!formPairsEqual(normalizeFormPairs(snapshot.pairs), expectedSubmitPairs)) {
      return failBeforeSubmit(
        "Unfilled or approved form control values changed before submission; aborted without submitting",
        preSnap.safeURL,
      );
    }

    await onStage?.("submitting");
    allowSingleSubmit = true;
    const submitLocator = page.locator('[data-continuum-submit-id="continuum-submit-target"]');
    let navResp = null;
    try {
      const waitNav = page.waitForNavigation({
        waitUntil: "domcontentloaded",
        timeout: Math.max(1000, session.remainingMs()),
      }).catch(() => null);
      const clickPromise = submitLocator.click({ timeout: Math.max(1000, Math.min(session.remainingMs(), 5000)) });
      const firstEvent = await session.raceWithAbort(
        Promise.race([
          submitDispatched.promise.then(() => "dispatched"),
          submitBlocked.promise.then(() => "blocked"),
          clickPromise.then(() => "clicked"),
        ]),
        session.remainingMs(),
      );
      await clickPromise.catch(err => {
        if (!submitRequestFired) throw err;
      });
      if (firstEvent.kind === "aborted" || firstEvent.kind === "timeout") {
        if (submitRequestFired) throw new Error("Submission wait interrupted after POST dispatch");
        if (submitBlockedError) return failBeforeSubmit(submitBlockedError, preSnap.safeURL);
        return { status: "cancelled", result: { submitted: false, summary: "Cancelled before submission request left the browser." } };
      }
      if (!submitRequestFired && !submitBlockedError) {
        await session.raceWithAbort(
          Promise.race([submitDispatched.promise, submitBlocked.promise]),
          Math.min(session.remainingMs(), 1500),
        );
      }
      if (submitRequestFired && !submitRequestIsMainNav) {
        const settleRes = await session.raceWithAbort(
          Promise.all([submitRouteSettled.promise, submitBrowserSettled.promise]),
          session.remainingMs(),
        );
        if (settleRes.kind !== "done") throw new Error("Timed out or cancelled waiting for submission response");
        if (!submitRedirectBlocked && submitHttpStatus >= 200 && submitHttpStatus < 400 && !session.isAbortedOrExpired()) {
          const domWaitMs = Math.min(session.remainingMs(), 1500);
          if (domWaitMs > 0) {
            await page.waitForFunction(
              ({ prevConf, prevAlert, prevText, prevFormCount }) => {
                const confEl = document.querySelector("[data-confirmation], .confirmation, [role='status']");
                const conf = confEl ? String(confEl.textContent || "").replace(/\s+/g, " ").trim() : "";
                if (conf && conf !== prevConf) return true;
                const alertEl = document.querySelector("[role='alert'], [aria-invalid='true']");
                const alert = alertEl ? String(alertEl.textContent || "").replace(/\s+/g, " ").trim() : "";
                if (alert && alert !== prevAlert) return true;
                if (document.querySelectorAll("form").length !== prevFormCount) return true;
                const curText = String(document.body?.textContent || "").replace(/\s+/g, " ").trim();
                return curText !== prevText;
              },
              {
                prevConf: snapshot.baselineConf,
                prevAlert: snapshot.baselineAlert,
                prevText: snapshot.baselineText,
                prevFormCount: snapshot.baselineFormCount,
              },
              { timeout: domWaitMs },
            ).catch(async err => {
              const msg = String(err instanceof Error ? err.message : err);
              if (/execution context was destroyed|navigat/i.test(msg)) {
                await page.waitForLoadState("domcontentloaded", { timeout: Math.max(500, session.remainingMs()) }).catch(() => {});
              }
            });
          }
        }
      } else if (submitRequestFired && submitRequestIsMainNav) {
        const navWait = await session.raceWithAbort(
          Promise.race([
            waitNav.then(r => ({ nav: r })),
            mainRedirectDeferred.promise.then(() => ({ redirected: true })),
          ]),
          session.remainingMs(),
        );
        if (navWait.kind !== "done") throw new Error("Timed out or cancelled waiting for submission navigation");
        if (navWait.value?.nav) navResp = navWait.value.nav;
        if (session.pendingMainRedirect) {
          const nextURL = session.pendingMainRedirect;
          session.pendingMainRedirect = "";
          if (!isRequestOriginAllowed(nextURL, exactOriginOnly)) {
            blocks.recordBlock("redirect_blocked");
            submitRedirectBlocked = true;
          } else {
            navResp = await session.navigateLoop(nextURL);
          }
        }
      }
    } catch (submitErr) {
      if (submitRequestFired) {
        return uncertainReceipt("Submission request was dispatched, but waiting for the response failed or was interrupted. Verify the target page before retrying.");
      }
      if (session.isAbortedOrExpired()) {
        return { status: "cancelled", result: { submitted: false, summary: "Cancelled before submission request left the browser." } };
      }
      throw submitErr;
    }

    if (submitRedirectBlocked) {
      return uncertainReceipt(submitRedirectReason || "Submission response attempted to redirect outside the authorized loopback origin. Redirect was blocked; verify target state before retrying.");
    }
    if (!submitRequestFired) {
      return failBeforeSubmit(submitBlockedError || "Clicking submit did not dispatch a POST request to the authorized origin.", preSnap.safeURL);
    }
    if (session.isAbortedOrExpired()) {
      return uncertainReceipt("Submission was sent, then cancelled or timed out before read-back verification completed. Verify the target page before retrying.");
    }

    await onStage?.("verifying");
    if (!isRequestOriginAllowed(page.url(), exactOriginOnly)) {
      blocks.recordBlock("redirect_blocked");
      return uncertainReceipt("Post-submit page left the authorized loopback origin; verify target state before retrying.");
    }

    const postSnap = await extractPageSnapshot(page);
    const finalStatus = navResp ? navResp.status() : (submitFinalHttpStatus || submitHttpStatus);
    if (postSnap.takeoverReason) {
      return takeoverReceipt({
        origin: postSnap.finalParsed.origin.toLowerCase(),
        url: postSnap.safeURL,
        title: postSnap.safeTitle,
        httpStatus: finalStatus || submitHttpStatus || 0,
        domHash: postSnap.domHash,
        preDomHash: wantHash,
        observationRunId,
        targetSelector: selector,
        profileId: safeProfileId,
        runtime,
        takeoverReason: postSnap.takeoverReason,
        submitted: true,
        summary: `Submission triggered a ${postSnap.takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
        verification: "Stopped safely before reading sensitive post-submit gate content.",
        blockCounts: blocks.counts(),
      });
    }

    if (submitHttpStatus >= 400 || finalStatus >= 400) {
      return {
        status: "failed",
        result: baseReceipt({
          error: `Submission returned HTTP ${finalStatus || submitHttpStatus}`,
          origin: postSnap.finalParsed.origin.toLowerCase(),
          url: postSnap.safeURL,
          resultUrl: postSnap.safeURL,
          title: postSnap.safeTitle,
          httpStatus: finalStatus || submitHttpStatus,
          domHash: postSnap.domHash,
          postDomHash: postSnap.domHash,
          submitted: true,
          readBackVerified: false,
          statusText: postSnap.statusText || undefined,
          submittedFields: redactedSubmitted,
          text: postSnap.safeText,
          fields: postSnap.safeFields,
        }),
      };
    }

    const preLines = new Set(preSnap.safeText.split("\n").map(line => line.trim()).filter(Boolean));
    const addedLines = postSnap.safeText.split("\n").map(line => line.trim()).filter(line => line && !preLines.has(line));
    const newConfirmation = Boolean(
      postSnap.confirmationText &&
      postSnap.confirmationText !== preSnap.confirmationText &&
      isAffirmativeConfirmationText(postSnap.confirmationText),
    );
    const newAlert = Boolean(postSnap.alertText && postSnap.alertText !== preSnap.alertText);
    const effectiveStatus = finalStatus || submitHttpStatus;
    const httpOK = (submitHttpStatus >= 200 && submitHttpStatus < 400) && (effectiveStatus >= 200 && effectiveStatus < 400);
    const domChanged = postSnap.domHash !== wantHash;
    const sameFormStillPresent = postSnap.allFormSignatures.some(pf =>
      preSnap.allFormSignatures.some(orig => orig.selector === pf.selector && orig.method === pf.method && orig.action === pf.action),
    );
    const affirmativeAddedLine = !newAlert ? addedLines.find(isAffirmativeConfirmationText) || "" : "";
    const confirmationText = newConfirmation
      ? postSnap.confirmationText
      : affirmativeAddedLine.slice(0, 240);
    const hasOutcomeChange = Boolean(newConfirmation || (!sameFormStillPresent && affirmativeAddedLine));
    if (!(httpOK && domChanged && !newAlert && hasOutcomeChange)) {
      const uncertainError = newAlert
        ? `Submission returned a page alert without confirmation (${postSnap.alertText.slice(0, 200)}); verify target state before retrying.`
        : "Submission request fired, but no post-submit outcome change or confirmation could be verified.";
      return {
        status: "uncertain",
        result: baseReceipt({
          error: uncertainError,
          origin: postSnap.finalParsed.origin.toLowerCase(),
          url: postSnap.safeURL,
          resultUrl: postSnap.safeURL,
          httpStatus: effectiveStatus,
          postDomHash: postSnap.domHash,
          submitted: true,
          readBackVerified: false,
          statusText: (newAlert ? postSnap.alertText : "") || undefined,
          submittedFields: redactedSubmitted,
        }),
      };
    }

    return {
      status: "verified",
      result: baseReceipt({
        origin: postSnap.finalParsed.origin.toLowerCase(),
        url: postSnap.safeURL,
        resultUrl: postSnap.safeURL,
        title: postSnap.safeTitle,
        httpStatus: effectiveStatus,
        domHash: postSnap.domHash,
        postDomHash: postSnap.domHash,
        takeoverRequired: false,
        submitted: true,
        readBackVerified: true,
        statusText: confirmationText,
        confirmation: confirmationText,
        submittedFields: redactedSubmitted,
        text: postSnap.safeText,
        fields: postSnap.safeFields,
        summary: confirmationText
          ? `Submitted form on ${postSnap.finalParsed.origin.toLowerCase()} and verified: ${confirmationText}`
          : `Submitted form on ${postSnap.finalParsed.origin.toLowerCase()} and verified updated page state.`,
        verification: "Post-submit page state was read back and verified in the isolated Continuum browser profile.",
      }),
    };
  } finally {
    await session.dispose();
  }
}
