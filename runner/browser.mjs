// Thin Playwright/Chromium controller for Slice 1 read-only browser.inspect and Slice 2 browser.submit (P1-22).
// Enforces dedicated isolated Continuum profiles, loopback-only origin allowlists,
// blocked service workers/mutations/redirects/transfers, takeover gate stops,
// observation-bound domHash + unique-control checks, single-shot submission, and
// bounded redacted read-back receipts.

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
  redactComputerUseURL,
  sanitizeComputerUseEnv,
  SENSITIVE_FORM_FIELD_RE,
  SENSITIVE_URL_PARAM_RE,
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
const MAX_TEXT_LEN = 4000;
const MAX_FIELD_COUNT = 20;
const MAX_FIELD_LEN = 160;
const MAX_TITLE_LEN = 160;
const MAX_FORM_COUNT = 6;
const MAX_FORM_INPUTS = 16;

function isDeadlineExpired(deadlineAt) {
  return Number.isFinite(deadlineAt) && deadlineAt > 0 && Date.now() >= deadlineAt;
}

function normalizedComparableURL(rawURL) {
  const parsed = new URL(String(rawURL));
  const path = parsed.pathname === "" ? "/" : parsed.pathname;
  return `${parsed.origin.toLowerCase()}${path}${parsed.search}`;
}

function normalizeEOL(value) {
  return String(value ?? "").replace(/\r\n/g, "\n").replace(/\r/g, "\n");
}

function normalizeFormPairs(pairs) {
  return (Array.isArray(pairs) ? pairs : [])
    .map(([k, v]) => [String(k), normalizeEOL(v)])
    .sort((a, b) => (a[0] === b[0] ? (a[1] < b[1] ? -1 : a[1] > b[1] ? 1 : 0) : a[0] < b[0] ? -1 : 1));
}

function formPairsEqual(actual, expected) {
  if (actual.length !== expected.length) return false;
  for (let i = 0; i < actual.length; i++) {
    if (actual[i][0] !== expected[i][0] || actual[i][1] !== expected[i][1]) return false;
  }
  return true;
}

function parseMultipartFormData(bodyText, boundary) {
  const delimiter = `--${boundary}`;
  const rawParts = bodyText.split(delimiter);
  if (rawParts.length < 2) return { ok: false, reason: "invalid_multipart", error: "Malformed multipart form payload" };
  const pairs = [];
  for (let i = 1; i < rawParts.length; i++) {
    const part = rawParts[i];
    if (part.startsWith("--")) break;
    const trimmedStart = part.startsWith("\r\n") ? part.slice(2) : part.startsWith("\n") ? part.slice(1) : part;
    let sepIdx = trimmedStart.indexOf("\r\n\r\n");
    let sepLen = 4;
    if (sepIdx < 0) {
      sepIdx = trimmedStart.indexOf("\n\n");
      sepLen = 2;
    }
    if (sepIdx < 0) return { ok: false, reason: "invalid_multipart", error: "Malformed multipart part headers" };
    const headerBlock = trimmedStart.slice(0, sepIdx);
    let value = trimmedStart.slice(sepIdx + sepLen);
    if (value.endsWith("\r\n")) value = value.slice(0, -2);
    else if (value.endsWith("\n")) value = value.slice(0, -1);
    const dispLine = headerBlock.split(/\r?\n/).find(line => /^content-disposition\s*:/i.test(line)) || "";
    if (/;\s*filename\*?\s*=/i.test(dispLine)) {
      return { ok: false, reason: "upload_blocked", error: "File uploads are blocked in Slice 2" };
    }
    const nameMatch = dispLine.match(/;\s*name="((?:\\.|[^"\\])*)"/i);
    if (!nameMatch) return { ok: false, reason: "invalid_multipart", error: "Multipart form part missing field name" };
    const fieldName = nameMatch[1].replace(/\\(.)/g, "$1");
    pairs.push([fieldName, value]);
  }
  return { ok: true, pairs };
}

function parseOutgoingPostPairs(postDataBuffer, contentTypeHeader, expectedCount) {
  const ct = String(contentTypeHeader || "").trim();
  const mime = ct.split(";")[0].trim().toLowerCase();
  const bodyBuf = postDataBuffer && Buffer.isBuffer(postDataBuffer) ? postDataBuffer : null;
  if (!bodyBuf || bodyBuf.length === 0) {
    if (expectedCount === 0 && (!mime || mime === "application/x-www-form-urlencoded")) {
      return { ok: true, pairs: [] };
    }
    if (mime === "application/json") {
      return { ok: false, reason: "submit_payload_mismatch", error: "Outgoing JSON submission payload was empty" };
    }
    return { ok: false, reason: "submit_payload_mismatch", error: "Outgoing submission payload was empty or unreadable" };
  }
  if (mime === "application/x-www-form-urlencoded") {
    const params = new URLSearchParams(bodyBuf.toString("utf8"));
    return { ok: true, pairs: [...params.entries()] };
  }
  if (mime === "multipart/form-data") {
    const boundaryMatch = ct.match(/boundary=(?:"([^"]+)"|([^;\s]+))/i);
    if (!boundaryMatch) {
      return { ok: false, reason: "submit_payload_mismatch", error: "Multipart form submission missing boundary" };
    }
    const boundary = boundaryMatch[1] || boundaryMatch[2];
    return parseMultipartFormData(bodyBuf.toString("utf8"), boundary);
  }
  if (mime === "application/json") {
    let parsed;
    try {
      parsed = JSON.parse(bodyBuf.toString("utf8"));
    } catch {
      return { ok: false, reason: "submit_payload_mismatch", error: "Outgoing JSON submission payload could not be parsed" };
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return { ok: false, reason: "submit_payload_mismatch", error: "Outgoing JSON submission payload must be a flat object" };
    }
    const pairs = [];
    for (const [k, v] of Object.entries(parsed)) {
      if (typeof v !== "string") {
        return { ok: false, reason: "submit_payload_mismatch", error: "Outgoing JSON submission payload contains non-string fields" };
      }
      pairs.push([k, v]);
    }
    return { ok: true, pairs };
  }
  return { ok: false, reason: "submit_content_type_blocked", error: `Unsupported outgoing submission Content-Type: ${mime || "missing"}` };
}

function validateOutgoingSubmitRequest(req, approvedActionURL, expectedSubmitPairs) {
  let reqComparable;
  try {
    reqComparable = normalizedComparableURL(req.url());
  } catch {
    return { ok: false, reason: "submit_destination_mismatch", error: "Outgoing submission URL was invalid" };
  }
  if (!approvedActionURL || reqComparable !== approvedActionURL) {
    return {
      ok: false,
      reason: "submit_destination_mismatch",
      error: "Outgoing POST destination departed from the approved form action; blocked without submitting",
    };
  }
  const headers = req.headers();
  const contentType = headers["content-type"] || headers["Content-Type"] || "";
  const parsed = parseOutgoingPostPairs(req.postDataBuffer(), contentType, expectedSubmitPairs.length);
  if (!parsed.ok) {
    return parsed;
  }
  const actualPairs = normalizeFormPairs(parsed.pairs);
  if (!formPairsEqual(actualPairs, expectedSubmitPairs)) {
    return {
      ok: false,
      reason: "submit_payload_mismatch",
      error: "Outgoing POST payload departed from the approved form values; blocked without submitting",
    };
  }
  return { ok: true };
}

function digestFormPairs(pairs, hasFile = false) {
  return createHash("sha256")
    .update(JSON.stringify({
      hasFile: Boolean(hasFile),
      pairs: normalizeFormPairs(pairs),
    }))
    .digest("hex");
}

export function computeDomHash({ origin, pathname, title, fields, forms, formCount, textDigest }) {
  return createHash("sha256")
    .update(JSON.stringify({
      origin: String(origin || "").toLowerCase(),
      path: String(pathname || "/"),
      title: String(title || ""),
      fields: (fields || []).map(f => f.name),
      ...(Number.isFinite(formCount) ? { formCount } : {}),
      forms: (forms || []).map(form => ({
        selector: form.selector,
        action: form.action || "",
        method: String(form.method || "GET").toUpperCase(),
        ...(form.enctype ? { enctype: String(form.enctype).toLowerCase() } : {}),
        ...(form.controlsDigest ? { controlsDigest: form.controlsDigest } : {}),
        ...(Number.isFinite(form.submitterCount) ? { submitterCount: form.submitterCount } : {}),
        submitSelector: form.submitSelector || "",
        submitters: (form.submitters || []).map(s => ({
          selector: s.selector || "",
          method: String(s.method || "GET").toUpperCase(),
          action: s.action || "",
          ...(s.enctype ? { enctype: String(s.enctype).toLowerCase() } : {}),
          ...(s.dataDigest ? { dataDigest: s.dataDigest } : {}),
        })),
        inputs: (form.inputs || []).map(inp => ({
          name: inp.name || "",
          type: inp.type || "",
          selector: inp.selector || "",
        })),
      })),
      textDigest: String(textDigest || ""),
    }))
    .digest("hex");
}

function sanitizeExtractedFields(extractedFields) {
  return (Array.isArray(extractedFields) ? extractedFields : []).map(f => ({
    name: redactComputerUseText(f.name, 80),
    value: SENSITIVE_FORM_FIELD_RE.test(String(f.name || ""))
      ? "[REDACTED]"
      : redactComputerUseText(f.value, MAX_FIELD_LEN),
  }));
}

function sanitizeExtractedForms(extractedForms) {
  return (Array.isArray(extractedForms) ? extractedForms : []).slice(0, MAX_FORM_COUNT).map(form => ({
    selector: redactComputerUseText(form.selector, 160),
    method: String(form.method || "GET").toUpperCase().slice(0, 12),
    ...(form.action ? { action: redactComputerUseURL(form.action, 256) } : {}),
    ...(form.submitSelector ? { submitSelector: redactComputerUseText(form.submitSelector, 160) } : {}),
    ...(Array.isArray(form.submitters) && form.submitters.length > 0 ? {
      submitters: form.submitters.slice(0, 8).map(s => ({
        selector: redactComputerUseText(s.selector, 160),
        method: String(s.method || "GET").toUpperCase().slice(0, 12),
        ...(s.action ? { action: redactComputerUseURL(s.action, 256) } : {}),
      })),
    } : {}),
    inputs: (Array.isArray(form.inputs) ? form.inputs : []).slice(0, MAX_FORM_INPUTS).map(inp => ({
      name: redactComputerUseText(inp.name, 80),
      type: String(inp.type || "text").toLowerCase().slice(0, 32),
      selector: redactComputerUseText(inp.selector, 160),
      ...(inp.label ? { label: redactComputerUseText(inp.label, 80) } : {}),
    })),
  }));
}

async function installContextHardening(context, recordBlock) {
  // Block WebSockets before any document script can run (init script + routeWebSocket defense-in-depth).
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

async function extractPageSnapshot(page) {
  const extracted = await page.evaluate(({ maxText, maxFields, maxFieldLen, maxTitle, maxForms, maxInputs }) => {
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

    // Evaluate takeover gates and return BEFORE reading body text, structured fields, or form metadata.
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

    const secretKeyRE = /(?:password|passwd|secret|token|cookie|otp|mfa|passcode|cvv|cvc|ssn|card|private[\s_-]*key|api[\s_-]*key|credential|authorization)/i;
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

    const confirmationEl = document.querySelector("[data-confirmation], .confirmation, [role='status']");
    const confirmationText = confirmationEl ? String(confirmationEl.textContent || "").replace(/\s+/g, " ").trim().slice(0, 320) : "";
    const alertEl = document.querySelector("[role='alert'], [aria-invalid='true']");
    const alertText = alertEl ? String(alertEl.textContent || "").replace(/\s+/g, " ").trim().slice(0, 320) : "";
    const statusText = confirmationText || alertText;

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

    const cssIdent = (s) => (typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(s) : s.replace(/[^A-Za-z0-9_-]/g, "\\$&"));
    const cssAttr = (s) => String(s).replace(/\\/g, "\\\\").replace(/"/g, '\\"');
    const isUniqueSelector = (sel, el) => {
      if (!sel || sel.length > 160) return false;
      try {
        const matches = document.querySelectorAll(sel);
        return matches.length === 1 && matches[0] === el;
      } catch {
        return false;
      }
    };
    const siblingStep = (el) => {
      const tag = el.tagName.toLowerCase();
      const parent = el.parentElement;
      if (!parent) return tag;
      const sameTag = Array.from(parent.children).filter(child => child.tagName === el.tagName);
      return sameTag.length === 1 ? tag : `${tag}:nth-of-type(${sameTag.indexOf(el) + 1})`;
    };
    const buildUniqueSelector = (el, scopeSel = "") => {
      if (!el) return "";
      const tag = el.tagName.toLowerCase();
      const id = el.getAttribute("id");
      const name = el.getAttribute("name");
      const type = el.getAttribute("type");
      const candidates = [];
      if (id) {
        candidates.push(tag === "form" ? `form#${cssIdent(id)}` : `#${cssIdent(id)}`);
        candidates.push(`${tag}#${cssIdent(id)}`);
      }
      if (scopeSel) {
        if (name) candidates.push(`${scopeSel} [name="${cssAttr(name)}"]`);
        candidates.push(type !== null ? `${scopeSel} ${tag}[type="${cssAttr(type)}"]` : `${scopeSel} ${tag}:not([type])`);
      } else if (name) {
        candidates.push(`${tag}[name="${cssAttr(name)}"]`);
      }
      for (const candidate of candidates) {
        if (isUniqueSelector(candidate, el)) return candidate;
      }
      const parts = [];
      let cur = el;
      while (cur && cur.nodeType === 1 && cur !== document.documentElement) {
        const curId = cur.getAttribute("id");
        if (curId) {
          const anchored = `${cur.tagName.toLowerCase()}#${cssIdent(curId)}${parts.length ? ` > ${parts.join(" > ")}` : ""}`;
          if (isUniqueSelector(anchored, el)) return anchored;
        }
        parts.unshift(siblingStep(cur));
        const pathSel = parts.join(" > ");
        if (isUniqueSelector(pathSel, el)) return pathSel;
        cur = cur.parentElement;
      }
      return "";
    };
    const labelFor = (el) => {
      const id = el.getAttribute("id");
      if (id) {
        const lbl = document.querySelector(`label[for="${cssIdent(id)}"]`);
        if (lbl) return String(lbl.textContent || "").replace(/\s+/g, " ").trim().slice(0, 80);
      }
      const parent = el.closest("label");
      if (parent) return String(parent.textContent || "").replace(/\s+/g, " ").trim().slice(0, 80);
      return String(el.getAttribute("aria-label") || el.getAttribute("placeholder") || "").replace(/\s+/g, " ").trim().slice(0, 80);
    };

    const resolveFormAction = (formEl, submitEl = null) => {
      const hasSubmitAction = Boolean(submitEl?.hasAttribute("formaction"));
      const raw = (hasSubmitAction ? submitEl.getAttribute("formaction") : formEl.getAttribute("action")) || "";
      const prop = hasSubmitAction ? submitEl.formAction : formEl.action;
      try {
        return typeof prop === "string" && prop
          ? prop
          : (raw ? new URL(raw, document.baseURI).toString() : window.location.href);
      } catch {
        return "";
      }
    };
    const isSubmitterControl = (el) => {
      const tag = el.tagName.toLowerCase();
      if (tag === "input") return (el.getAttribute("type") || "").toLowerCase() === "submit";
      if (tag === "button") {
        const type = el.getAttribute("type");
        return type === null || type.toLowerCase() === "submit";
      }
      return false;
    };
    const readFormDataPairs = (formEl, submitEl = null) => {
      const pairs = [];
      let hasFile = false;
      try {
        const fd = submitEl ? new FormData(formEl, submitEl) : new FormData(formEl);
        for (const [k, v] of fd.entries()) {
          if (typeof v !== "string") {
            hasFile = true;
            pairs.push([String(k), "__FILE__"]);
          } else {
            pairs.push([String(k), v]);
          }
        }
      } catch {
        return { pairs: [], hasFile: false };
      }
      return { pairs, hasFile };
    };
    const forms = [];
    const formControlData = [];
    const allFormEls = Array.from(document.querySelectorAll("form"));
    const formEls = allFormEls.slice(0, maxForms);
    for (let i = 0; i < formEls.length; i++) {
      const form = formEls[i];
      const selector = buildUniqueSelector(form);
      const method = (form.getAttribute("method") || "GET").toUpperCase();
      const enctype = (form.getAttribute("enctype") || "application/x-www-form-urlencoded").toLowerCase();
      const action = resolveFormAction(form);
      const allSubmitEls = Array.from(form.elements).filter(isSubmitterControl);
      const submitEls = allSubmitEls.slice(0, 8);
      const submitBtn = submitEls[0] || null;
      const submitSelector = submitBtn ? buildUniqueSelector(submitBtn, selector) : "";
      const submitters = submitEls.map(el => ({
        selector: buildUniqueSelector(el, selector),
        method: (el.getAttribute("formmethod") || method).toUpperCase(),
        enctype: (el.getAttribute("formenctype") || enctype).toLowerCase(),
        action: resolveFormAction(form, el),
      }));
      const baseFD = readFormDataPairs(form);
      formControlData.push({
        basePairs: baseFD.pairs,
        baseHasFile: baseFD.hasFile,
        submitters: submitEls.map(el => {
          const sfd = readFormDataPairs(form, el);
          return { pairs: sfd.pairs, hasFile: sfd.hasFile };
        }),
      });
      const inputs = [];
      for (const el of form.querySelectorAll("input, textarea, select")) {
        if (inputs.length >= maxInputs) break;
        const tag = el.tagName.toLowerCase();
        const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
        if (type === "hidden" || type === "submit" || type === "button" || type === "password" || type === "file") {
          continue;
        }
        const name = el.getAttribute("name") || "";
        const id = el.getAttribute("id") || "";
        if (!name && !id) continue;
        const inpSelector = id
          ? `#${cssIdent(id)}`
          : `[name="${cssAttr(name)}"]`;
        inputs.push({ name, type, selector: inpSelector, label: labelFor(el) });
      }
      forms.push({
        selector,
        method,
        enctype,
        action,
        submitterCount: allSubmitEls.length,
        submitSelector,
        submitters,
        inputs,
      });
    }

    return {
      title,
      takeoverReason: "",
      text: rawText,
      statusText,
      confirmationText,
      alertText,
      fields,
      forms,
      formCount: allFormEls.length,
      formControlData,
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
    maxForms: MAX_FORM_COUNT,
    maxInputs: MAX_FORM_INPUTS,
  });

  const finalURLRaw = page.url();
  const finalParsed = new URL(finalURLRaw);
  const safeURL = redactComputerUseURL(finalURLRaw);
  const safeTitle = redactComputerUseText(extracted.title, MAX_TITLE_LEN);
  const extractedFields = Array.isArray(extracted.fields) ? extracted.fields : [];
  const extractedForms = Array.isArray(extracted.forms) ? extracted.forms : [];
  const rawControlData = Array.isArray(extracted.formControlData) ? extracted.formControlData : [];
  // Hash raw successful form-control pairs in Node and discard them immediately so
  // unfilled/hidden/prefilled values are bound to domHash without leaking into receipts.
  const formsForHash = extractedForms.map((form, idx) => {
    const cd = rawControlData[idx] || {};
    const submitterDigests = Array.isArray(cd.submitters) ? cd.submitters : [];
    return {
      ...form,
      controlsDigest: digestFormPairs(cd.basePairs, cd.baseHasFile),
      submitters: (form.submitters || []).map((s, sIdx) => ({
        ...s,
        dataDigest: digestFormPairs(submitterDigests[sIdx]?.pairs, submitterDigests[sIdx]?.hasFile),
      })),
    };
  });
  const takeoverReason = extracted.takeoverReason || detectTakeoverGate(extracted);
  const textDigest = takeoverReason ? "" : createHash("sha256").update(String(extracted.text || "")).digest("hex");
  const domHash = computeDomHash({
    origin: finalParsed.origin.toLowerCase(),
    pathname: finalParsed.pathname,
    title: safeTitle,
    fields: takeoverReason ? [] : extractedFields,
    forms: takeoverReason ? [] : formsForHash,
    formCount: takeoverReason ? 0 : (Number.isFinite(extracted.formCount) ? extracted.formCount : extractedForms.length),
    textDigest,
  });

  return {
    finalURLRaw,
    finalParsed,
    safeURL,
    safeTitle,
    takeoverReason,
    domHash,
    statusText: takeoverReason ? "" : redactComputerUseText(extracted.statusText || "", 320),
    confirmationText: takeoverReason ? "" : redactComputerUseText(extracted.confirmationText || "", 320),
    alertText: takeoverReason ? "" : redactComputerUseText(extracted.alertText || "", 320),
    safeText: takeoverReason ? "" : redactComputerUseText(extracted.text, MAX_TEXT_LEN),
    safeFields: takeoverReason ? [] : sanitizeExtractedFields(extractedFields),
    safeForms: takeoverReason ? [] : sanitizeExtractedForms(extractedForms),
  };
}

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
  const allow = new Set((allowedOrigins || []).map(canonicalOrigin).filter(Boolean));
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

  let blockedRequests = 0;
  const blockedReasons = new Set();
  const recordBlock = reason => {
    blockedRequests++;
    if (blockedReasons.size < 6) blockedReasons.add(reason);
  };

  await onStage?.("launching");
  const exactOriginOnly = [targetOrigin];
  // Use a fresh ephemeral isolated profile directory per run so cookies/localStorage
  // never persist across owners or across runs in Slice 1/2's unauthenticated loopback mode.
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
    if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
      return { status: "cancelled", result: { summary: "Browser inspection cancelled during launch." } };
    }
    await installContextHardening(context, recordBlock);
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
      if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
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

    if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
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
    const snap = await extractPageSnapshot(page);
    if (snap.takeoverReason) {
      return {
        status: "owner_takeover_required",
        result: {
          origin: snap.finalParsed.origin.toLowerCase(),
          url: snap.safeURL,
          title: snap.safeTitle,
          httpStatus,
          domHash: snap.domHash,
          profileId: safeProfileId,
          runtime,
          takeoverRequired: true,
          takeoverReason: snap.takeoverReason,
          text: "",
          fields: [],
          blockedRequests,
          blockedReasons: [...blockedReasons],
          summary: `Stopped safely at ${snap.takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
          verification: "Stopped safely before reading sensitive authentication, verification, or checkout content.",
        },
      };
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
        text: snap.safeText,
        fields: snap.safeFields,
        forms: snap.safeForms,
        blockedRequests,
        blockedReasons: [...blockedReasons],
        summary: snap.safeTitle
          ? `Inspected ${snap.safeTitle} (${snap.finalParsed.origin.toLowerCase()}) in isolated read-only mode.`
          : `Inspected ${snap.finalParsed.origin.toLowerCase()} in isolated read-only mode.`,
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
    await rm(runProfileDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }).catch(() => {});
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

  let blockedRequests = 0;
  const blockedReasons = new Set();
  const recordBlock = reason => {
    blockedRequests++;
    if (blockedReasons.size < 6) blockedReasons.add(reason);
  };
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
  let pendingMainRedirect = "";
  let mainPage = null;

  const createDeferred = () => {
    let resolve;
    const promise = new Promise(r => { resolve = r; });
    return { promise, resolve };
  };
  const submitDispatched = createDeferred();
  const submitBlocked = createDeferred();
  const submitRouteSettled = createDeferred();
  const submitBrowserSettled = createDeferred();
  const mainRedirectDeferred = createDeferred();
  const abortDeferred = createDeferred();

  const clampedTimeout = Math.max(1000, Math.min(timeoutMs, 25000));
  const runStartedAt = Date.now();
  const hardDeadlineAt = Number.isFinite(deadlineAt) && deadlineAt > 0
    ? Math.min(deadlineAt, runStartedAt + clampedTimeout)
    : runStartedAt + clampedTimeout;
  const remainingMs = () => Math.max(0, hardDeadlineAt - Date.now());
  const raceWithAbort = (promise, ms = remainingMs()) => {
    const waitMs = Math.max(0, ms);
    let timer;
    const timeoutPromise = new Promise(resolve => {
      timer = setTimeout(() => resolve("timeout"), waitMs);
    });
    return Promise.race([
      promise.then(value => ({ kind: "done", value })),
      abortDeferred.promise.then(() => ({ kind: "aborted" })),
      timeoutPromise.then(() => ({ kind: "timeout" })),
    ]).finally(() => clearTimeout(timer));
  };

  await onStage?.("launching");
  const exactOriginOnly = [targetOrigin];
  const runProfileDir = await mkdtemp(join(rootDir, `${safeProfileId}-submit-`));
  await chmod(runProfileDir, 0o700).catch(() => {});
  let context;
  let abortListener;
  let requestFinishedListener;
  let requestFailedListener;
  let deadlineTimer;
  const redactedSubmitted = Object.fromEntries(
    fieldEntries.map(([k, v]) => [redactComputerUseText(k, 120), SENSITIVE_FORM_FIELD_RE.test(k) ? "[REDACTED]" : redactComputerUseText(v, 400)]),
  );

  try {
    context = await chromium.launchPersistentContext(runProfileDir, launchOptions(execPath));
    deadlineTimer = setTimeout(() => {
      abortDeferred.resolve();
      void context?.close().catch(() => {});
    }, Math.max(0, remainingMs()));
    if (signal) {
      abortListener = () => {
        abortDeferred.resolve();
        void context.close().catch(() => {});
      };
      signal.addEventListener("abort", abortListener, { once: true });
    }
    if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
      return { status: "cancelled", result: { submitted: false, summary: "Browser submission cancelled during launch." } };
    }
    await installContextHardening(context, recordBlock);
    await context.route("**/*", async route => {
      const req = route.request();
      const method = String(req.method() ?? "GET").toUpperCase();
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
      try {
        parseAuthorizedLoopbackURL(reqURL, exactOriginOnly);
      } catch {
        recordBlock("credential_url_blocked");
        await route.abort("blockedbyclient");
        return;
      }
      const isMutation = method !== "GET" && method !== "HEAD";
      if (isMutation) {
        if (method !== "POST" || !allowSingleSubmit || submitRequestFired) {
          recordBlock("mutation_blocked");
          await route.abort("blockedbyclient");
          return;
        }
        const check = validateOutgoingSubmitRequest(req, approvedActionURL, expectedSubmitPairs);
        if (!check.ok) {
          recordBlock(check.reason || "submit_mismatch_blocked");
          submitBlockedError = check.error || "Outgoing POST departed from the approved form action or values";
          allowSingleSubmit = false;
          submitBlocked.resolve();
          await route.abort("blockedbyclient");
          return;
        }
        submitRequestFired = true;
        allowSingleSubmit = false;
      }
      const isMainNav = req.isNavigationRequest() && req.resourceType() === "document" && mainPage && req.frame() === mainPage.mainFrame();
      if (isMutation) {
        submitRequestIsMainNav = Boolean(isMainNav);
        submitPlaywrightRequest = req;
        submitDispatched.resolve();
      }
      try {
        let currentURL = reqURL;
        let currentMethod = method;
        let postData = isMutation ? req.postDataBuffer() : undefined;
        let headers = isMutation ? req.headers() : undefined;
        for (let hop = 0; hop < 5; hop++) {
          if (hop > 0 && currentMethod === "POST") {
            recordBlock("post_redirect_blocked");
            submitRedirectBlocked = true;
            submitRedirectReason = "Blocked redirect that attempted to replay the POST submission; verify target state before retrying.";
            await route.abort("blockedbyclient");
            return;
          }
          const fetchOpts = {
            url: currentURL,
            method: currentMethod,
            maxRedirects: 0,
            timeout: Math.max(1000, remainingMs()),
          };
          if (currentMethod === "POST" && postData) {
            fetchOpts.data = postData;
            if (headers) {
              const safeHeaders = {};
              for (const [hk, hv] of Object.entries(headers)) {
                const lower = hk.toLowerCase();
                if (lower === "content-type" || lower === "accept") {
                  safeHeaders[hk] = hv;
                }
              }
              fetchOpts.headers = safeHeaders;
            }
          }
          const resp = await route.fetch(fetchOpts);
          const status = resp.status();
          if (isMutation && hop === 0) {
            submitHttpStatus = status;
          }
          if (status >= 300 && status < 400) {
            const loc = resp.headers()["location"];
            if (!loc) {
              recordBlock("redirect_blocked");
              if (isMutation) {
                submitRedirectBlocked = true;
                submitRedirectReason = "Submission response returned a redirect without a Location header. Redirect was blocked; verify target state before retrying.";
              }
              await route.abort("blockedbyclient");
              return;
            }
            let nextURL;
            try {
              nextURL = new URL(loc, currentURL).toString();
            } catch {
              recordBlock("redirect_blocked");
              if (isMutation) {
                submitRedirectBlocked = true;
                submitRedirectReason = "Submission response returned an invalid redirect URL. Redirect was blocked; verify target state before retrying.";
              }
              await route.abort("blockedbyclient");
              return;
            }
            if (!isRequestOriginAllowed(nextURL, exactOriginOnly)) {
              recordBlock("redirect_blocked");
              if (isMutation) {
                submitRedirectBlocked = true;
                submitRedirectReason = "Submission response attempted to redirect outside the authorized loopback origin. Redirect was blocked; verify target state before retrying.";
              }
              await route.abort("blockedbyclient");
              return;
            }
            if (currentMethod === "POST" && status !== 301 && status !== 302 && status !== 303) {
              recordBlock("post_redirect_blocked");
              submitRedirectBlocked = true;
              submitRedirectReason = `Submission response returned HTTP ${status} redirect, which would replay the POST request. Redirect was blocked; verify target state before retrying.`;
              await route.abort("blockedbyclient");
              return;
            }
            if (isMainNav) {
              pendingMainRedirect = nextURL;
              if (isMutation) {
                mainRedirectDeferred.resolve();
              }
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
          await route.fulfill({ response: resp });
          return;
        }
        recordBlock("redirect_blocked");
        if (isMutation) submitRedirectBlocked = true;
        await route.abort("blockedbyclient");
      } catch {
        await route.abort("failed");
      } finally {
        if (isMutation) {
          submitRouteSettled.resolve();
        }
      }
    });

    const page = context.pages()[0] ?? await context.newPage();
    mainPage = page;
    requestFinishedListener = req => {
      if (submitPlaywrightRequest && req === submitPlaywrightRequest) {
        submitBrowserSettled.resolve();
      }
    };
    requestFailedListener = req => {
      if (submitPlaywrightRequest && req === submitPlaywrightRequest) {
        submitBrowserSettled.resolve();
      }
    };
    page.on("requestfinished", requestFinishedListener);
    page.on("requestfailed", requestFailedListener);
    page.on("download", download => {
      recordBlock("download_blocked");
      void download.cancel().catch(() => {});
    });
    page.setDefaultTimeout(clampedTimeout);

    const navigateLoop = async (startURL) => {
      let resp;
      let navURL = startURL;
      const visited = new Set([navURL]);
      for (let hop = 0; hop <= 5; hop++) {
        pendingMainRedirect = "";
        try {
          resp = await page.goto(navURL, { waitUntil: "domcontentloaded", timeout: Math.max(1000, remainingMs()) });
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
    };

    await onStage?.("verifying_prestate");
    let preResp;
    try {
      preResp = await navigateLoop(targetURL.toString());
    } catch (navErr) {
      if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
        return { status: "cancelled", result: { submitted: false, summary: "Browser submission cancelled before load." } };
      }
      throw navErr;
    }
    if (!preResp) {
      return {
        status: "failed",
        result: {
          error: "Pre-submit navigation redirect left the authorized loopback origin",
          origin: targetOrigin,
          profileId: safeProfileId,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }
    if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
      return { status: "cancelled", result: { submitted: false, summary: "Browser submission cancelled before verification." } };
    }

    const preURL = page.url();
    if (!isRequestOriginAllowed(preURL, exactOriginOnly) ||
        normalizedComparableURL(preURL) !== normalizedComparableURL(targetURL.toString())) {
      return {
        status: "failed",
        result: {
          error: "Live page URL no longer matches the approved destination; refusing to submit",
          origin: targetOrigin,
          url: redactComputerUseURL(preURL),
          profileId: safeProfileId,
          observationRunId,
          preDomHash: wantHash,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    const preSnap = await extractPageSnapshot(page);
    if (preSnap.takeoverReason) {
      return {
        status: "owner_takeover_required",
        result: {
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
          takeoverRequired: true,
          takeoverReason: preSnap.takeoverReason,
          submitted: false,
          readBackVerified: false,
          text: "",
          fields: [],
          blockedRequests,
          blockedReasons: [...blockedReasons],
          summary: `Stopped safely before submission at ${preSnap.takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
          verification: "No form fields were filled or submitted.",
        },
      };
    }

    if (preSnap.domHash !== wantHash) {
      return {
        status: "failed",
        result: {
          error: "Page DOM drifted since inspection; refusing to submit stale form",
          origin: targetOrigin,
          url: preSnap.safeURL,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          domHash: preSnap.domHash,
          targetSelector: selector,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    // Check target control/form uniqueness, visibility, enabled state, origin safety, and field bindings.
    const planCheck = await page.evaluate(({ targetSel, entries, expectedOrigin, sensitivePattern, sensitiveFlags }) => {
      const sensitiveFieldRe = new RegExp(sensitivePattern, sensitiveFlags);
      const labelFor = (el) => {
        const id = el.getAttribute("id");
        if (id) {
          const escId = typeof CSS !== "undefined" && typeof CSS.escape === "function"
            ? CSS.escape(id)
            : id.replace(/[^A-Za-z0-9_-]/g, "\\$&");
          const lbl = document.querySelector(`label[for="${escId}"]`);
          if (lbl) return String(lbl.textContent || "");
        }
        const parent = el.closest("label");
        return parent ? String(parent.textContent || "") : "";
      };
      const isVisible = (el) => {
        if (!el) return false;
        const style = window.getComputedStyle(el);
        if (style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity || "1") === 0) return false;
        const rect = el.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0;
      };
      const isEnabled = (el) => !el.disabled && !el.closest("fieldset[disabled]") && el.getAttribute("aria-disabled") !== "true";

      let matches;
      try {
        matches = Array.from(document.querySelectorAll(targetSel));
      } catch {
        return { ok: false, error: "Invalid target selector syntax" };
      }
      if (matches.length !== 1) {
        return { ok: false, error: `Target control matched ${matches.length} elements (expected exactly 1)` };
      }
      const matched = matches[0];
      if (!isVisible(matched) || !isEnabled(matched)) {
        return { ok: false, error: "Target form or submit control is hidden or disabled" };
      }

      let form = null;
      let submitEl = null;
      if (matched.tagName === "FORM") {
        form = matched;
        const submitCandidates = Array.from(form.querySelectorAll('button[type="submit"], input[type="submit"], button:not([type])'))
          .filter(el => isVisible(el) && isEnabled(el));
        if (submitCandidates.length !== 1) {
          return { ok: false, error: `Target form has ${submitCandidates.length} visible enabled submit controls (expected exactly 1)` };
        }
        submitEl = submitCandidates[0];
      } else {
        submitEl = matched;
        form = matched.closest("form");
        if (!form) {
          return { ok: false, error: "Target submit control is not inside a form element" };
        }
      }

      const hasSubmitAction = submitEl.hasAttribute("formaction");
      const rawAction = (hasSubmitAction ? submitEl.getAttribute("formaction") : form.getAttribute("action")) || "";
      const propAction = hasSubmitAction ? submitEl.formAction : form.action;
      let actionURL;
      try {
        const resolved = typeof propAction === "string" && propAction
          ? propAction
          : (rawAction ? new URL(rawAction, document.baseURI).toString() : window.location.href);
        actionURL = new URL(resolved);
      } catch {
        return { ok: false, error: "Form action URL is invalid" };
      }
      if (actionURL.username || actionURL.password || (actionURL.protocol !== "http:" && actionURL.protocol !== "https:")) {
        return { ok: false, error: "Form action uses an unsafe scheme or embedded credentials" };
      }
      if (actionURL.origin.toLowerCase() !== expectedOrigin.toLowerCase()) {
        return { ok: false, error: "Form action targets a different origin than authorized" };
      }
      const method = (submitEl.getAttribute("formmethod") || form.getAttribute("method") || "GET").toUpperCase();
      if (method !== "POST") {
        return { ok: false, error: `Unsupported form method ${method}; Slice 2 supports POST forms only` };
      }
      const enctype = (submitEl.getAttribute("formenctype") || form.getAttribute("enctype") || "application/x-www-form-urlencoded").toLowerCase();

      if (form.querySelector('input[type="file"]')) {
        return { ok: false, error: "File upload inputs are blocked in Slice 2" };
      }
      if (form.querySelector('input[type="password"]')) {
        return { ok: false, takeover: "login_form", error: "Form contains a password field" };
      }

      const baselinePairs = [];
      for (const [k, v] of new FormData(form, submitEl).entries()) {
        if (typeof v !== "string") {
          return { ok: false, error: "File uploads are blocked in Slice 2" };
        }
        baselinePairs.push([k, v]);
      }

      const resolvedFields = [];
      const fieldDeltas = [];
      for (const [key, value] of entries) {
        let candidates = [];
        if (key.startsWith("#")) {
          try {
            candidates = Array.from(form.querySelectorAll(key));
          } catch {
            return { ok: false, error: `Invalid field selector ${key}` };
          }
        } else {
          const esc = key.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
          candidates = Array.from(form.querySelectorAll(`[name="${esc}"]`));
        }
        if (candidates.length !== 1) {
          return { ok: false, error: `Field "${key}" matched ${candidates.length} controls (expected exactly 1)` };
        }
        const el = candidates[0];
        const tag = el.tagName.toLowerCase();
        const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
        if (!isVisible(el) || !isEnabled(el) || el.readOnly) {
          return { ok: false, error: `Field "${key}" is hidden, disabled, or read-only` };
        }
        if (type === "password" || type === "hidden" || type === "file" || type === "submit" || type === "button") {
          return { ok: false, error: `Field "${key}" has unsupported or sensitive input type "${type}"` };
        }
        const autoTokens = String(el.getAttribute("autocomplete") || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
        const isSensitiveAuto = autoTokens.some(tok =>
          tok === "current-password" || tok === "new-password" || tok === "one-time-code" || tok.startsWith("cc-"),
        );
        const controlMeta = [
          el.getAttribute("name") || "",
          el.getAttribute("id") || "",
          el.getAttribute("aria-label") || "",
          el.getAttribute("placeholder") || "",
          labelFor(el),
        ].join(" ");
        if (isSensitiveAuto || sensitiveFieldRe.test(controlMeta)) {
          return { ok: false, error: `Field "${key}" resolves to a sensitive credential or payment control and cannot be submitted automatically` };
        }
        const marker = `continuum-field-${resolvedFields.length}`;
        el.setAttribute("data-continuum-fill-id", marker);
        resolvedFields.push({ key, value, type, tag, marker });

        const controlName = el.getAttribute("name") || "";
        if (controlName) {
          if (type === "checkbox") {
            const submitVal = el.hasAttribute("value") ? el.getAttribute("value") : "on";
            const wantChecked = ["true", "on", "yes", "1", "checked"].includes(value.toLowerCase());
            fieldDeltas.push({
              name: controlName,
              removes: el.checked ? [[controlName, submitVal]] : [],
              adds: wantChecked ? [[controlName, submitVal]] : [],
            });
          } else if (type === "radio") {
            const submitVal = el.hasAttribute("value") ? el.getAttribute("value") : "on";
            const wantChecked = ["true", "on", "yes", "1", "checked"].includes(value.toLowerCase());
            const removes = [];
            if (wantChecked) {
              for (const sibling of Array.from(form.elements)) {
                if (sibling.tagName === "INPUT" && sibling.type === "radio" && sibling.name === controlName && sibling.checked) {
                  removes.push([controlName, sibling.hasAttribute("value") ? sibling.getAttribute("value") : "on"]);
                }
              }
            } else if (el.checked) {
              removes.push([controlName, submitVal]);
            }
            fieldDeltas.push({
              name: controlName,
              removes,
              adds: wantChecked ? [[controlName, submitVal]] : [],
            });
          } else {
            fieldDeltas.push({
              name: controlName,
              removes: [[controlName, el.value]],
              adds: [[controlName, value]],
            });
          }
        }
      }
      submitEl.setAttribute("data-continuum-submit-id", "continuum-submit-target");
      return { ok: true, method, enctype, action: actionURL.toString(), fields: resolvedFields, baselinePairs, fieldDeltas };
    }, {
      targetSel: selector,
      entries: fieldEntries,
      expectedOrigin: targetOrigin,
      sensitivePattern: SENSITIVE_FORM_FIELD_RE.source,
      sensitiveFlags: SENSITIVE_FORM_FIELD_RE.flags,
    });

    if (!planCheck.ok) {
      if (planCheck.takeover) {
        return {
          status: "owner_takeover_required",
          result: {
            origin: targetOrigin,
            url: preSnap.safeURL,
            title: preSnap.safeTitle,
            domHash: preSnap.domHash,
            preDomHash: wantHash,
            observationRunId,
            targetSelector: selector,
            profileId: safeProfileId,
            runtime,
            takeoverRequired: true,
            takeoverReason: planCheck.takeover,
            submitted: false,
            readBackVerified: false,
            text: "",
            fields: [],
            blockedRequests,
            blockedReasons: [...blockedReasons],
          },
        };
      }
      return {
        status: "failed",
        result: {
          error: planCheck.error || "Target form or controls failed validation",
          origin: targetOrigin,
          url: preSnap.safeURL,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    await onStage?.("filling");
    for (const f of planCheck.fields) {
      if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
        return { status: "cancelled", result: { submitted: false, summary: "Cancelled before filling form." } };
      }
      const loc = page.locator(`[data-continuum-fill-id="${f.marker}"]`);
      if (f.tag === "select") {
        await loc.selectOption(f.value);
      } else if (f.type === "checkbox" || f.type === "radio") {
        const wantChecked = ["true", "on", "yes", "1", "checked"].includes(f.value.toLowerCase());
        await loc.setChecked(wantChecked);
      } else {
        await loc.fill(f.value);
      }
    }

    if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
      return { status: "cancelled", result: { submitted: false, summary: "Cancelled before clicking submit." } };
    }

    // Re-check origin and takeover gate right before allowing the single submission POST.
    const justBeforeURL = page.url();
    if (!isRequestOriginAllowed(justBeforeURL, exactOriginOnly)) {
      return {
        status: "failed",
        result: {
          error: "Page origin changed before submit click; aborted without submitting",
          origin: targetOrigin,
          profileId: safeProfileId,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    approvedActionURL = normalizedComparableURL(planCheck.action);
    const computedExpectedPairs = normalizeFormPairs(planCheck.baselinePairs);
    for (const delta of planCheck.fieldDeltas) {
      for (const [rk, rv] of normalizeFormPairs(delta.removes)) {
        const idx = computedExpectedPairs.findIndex(([k, v]) => k === rk && v === rv);
        if (idx >= 0) computedExpectedPairs.splice(idx, 1);
      }
      for (const [ak, av] of normalizeFormPairs(delta.adds)) {
        computedExpectedPairs.push([ak, av]);
      }
    }
    expectedSubmitPairs = normalizeFormPairs(computedExpectedPairs);

    const snapshot = await page.evaluate((expectedFields) => {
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
      const takeover = hasPasswordInput
        ? "login_form"
        : captchaFrame
          ? "captcha_gate"
          : mfaInput
            ? "mfa_gate"
            : paymentInput
              ? "checkout_gate"
              : "";
      if (takeover) {
        return { ok: false, takeover, error: `Stopped safely before submission at ${takeover.replace(/_/g, " ")}` };
      }

      const submitEl = document.querySelector('[data-continuum-submit-id="continuum-submit-target"]');
      const form = submitEl?.closest("form");
      if (!submitEl || !form) return { ok: false, error: "Target form disappeared before submission" };
      const normEOL = (v) => String(v ?? "").replace(/\r\n/g, "\n").replace(/\r/g, "\n");
      for (const f of expectedFields) {
        const el = document.querySelector(`[data-continuum-fill-id="${f.marker}"]`);
        if (!el) return { ok: false, error: `Field "${f.key}" disappeared before submission` };
        if (f.type === "checkbox" || f.type === "radio") {
          const wantChecked = ["true", "on", "yes", "1", "checked"].includes(f.value.toLowerCase());
          if (Boolean(el.checked) !== wantChecked) {
            return { ok: false, error: `Field "${f.key}" changed from its approved value before submission; aborted without submitting` };
          }
        } else if (normEOL(el.value) !== normEOL(f.value)) {
          return { ok: false, error: `Field "${f.key}" changed from its approved value before submission; aborted without submitting` };
        }
      }
      const hasSubmitAction = submitEl.hasAttribute("formaction");
      const rawAction = (hasSubmitAction ? submitEl.getAttribute("formaction") : form.getAttribute("action")) || "";
      const propAction = hasSubmitAction ? submitEl.formAction : form.action;
      const rawMethod = (submitEl.getAttribute("formmethod") || form.getAttribute("method") || "GET").toUpperCase();
      const rawEnctype = (submitEl.getAttribute("formenctype") || form.getAttribute("enctype") || "application/x-www-form-urlencoded").toLowerCase();
      let action = "";
      try {
        action = typeof propAction === "string" && propAction
          ? propAction
          : (rawAction ? new URL(rawAction, document.baseURI).toString() : window.location.href);
      } catch {
        return { ok: false, error: "Form action URL became invalid before submission" };
      }
      const pairs = [];
      for (const [k, v] of new FormData(form, submitEl).entries()) {
        if (typeof v !== "string") {
          return { ok: false, error: "File uploads are blocked in Slice 2" };
        }
        pairs.push([k, v]);
      }
      const confEl = document.querySelector("[data-confirmation], .confirmation, [role='status']");
      const alertEl = document.querySelector("[role='alert'], [aria-invalid='true']");
      return {
        ok: true,
        action,
        method: rawMethod,
        enctype: rawEnctype,
        pairs,
        baselineText: String(document.body?.textContent || "").replace(/\s+/g, " ").trim(),
        baselineConf: confEl ? String(confEl.textContent || "").replace(/\s+/g, " ").trim() : "",
        baselineAlert: alertEl ? String(alertEl.textContent || "").replace(/\s+/g, " ").trim() : "",
        baselineFormCount: document.querySelectorAll("form").length,
      };
    }, planCheck.fields);
    if (snapshot.takeover) {
      return {
        status: "owner_takeover_required",
        result: {
          origin: targetOrigin,
          url: preSnap.safeURL,
          title: preSnap.safeTitle,
          domHash: preSnap.domHash,
          preDomHash: wantHash,
          observationRunId,
          targetSelector: selector,
          profileId: safeProfileId,
          runtime,
          takeoverRequired: true,
          takeoverReason: snapshot.takeover,
          submitted: false,
          readBackVerified: false,
          text: "",
          fields: [],
          blockedRequests,
          blockedReasons: [...blockedReasons],
          summary: `Stopped safely before submission at ${snapshot.takeover.replace(/_/g, " ")}. Owner takeover is required.`,
          verification: "No submission request was dispatched.",
        },
      };
    }
    if (!snapshot.ok ||
        snapshot.method !== "POST" ||
        snapshot.enctype !== planCheck.enctype ||
        normalizedComparableURL(snapshot.action) !== approvedActionURL) {
      return {
        status: "failed",
        result: {
          error: snapshot.error || "Form action, method, or encoding changed before submission; aborted without submitting",
          origin: targetOrigin,
          url: preSnap.safeURL,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }
    const actualPostFillPairs = normalizeFormPairs(snapshot.pairs);
    if (!formPairsEqual(actualPostFillPairs, expectedSubmitPairs)) {
      return {
        status: "failed",
        result: {
          error: "Unfilled or approved form control values changed before submission; aborted without submitting",
          origin: targetOrigin,
          url: preSnap.safeURL,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    await onStage?.("submitting");
    allowSingleSubmit = true;
    const submitLocator = page.locator('[data-continuum-submit-id="continuum-submit-target"]');
    let navResp = null;
    try {
      const waitNav = page.waitForNavigation({
        waitUntil: "domcontentloaded",
        timeout: Math.max(1000, remainingMs()),
      }).catch(() => null);
      const clickPromise = submitLocator.click({ timeout: Math.max(1000, Math.min(remainingMs(), 5000)) });
      const firstEvent = await raceWithAbort(
        Promise.race([
          submitDispatched.promise.then(() => "dispatched"),
          submitBlocked.promise.then(() => "blocked"),
          clickPromise.then(() => "clicked"),
        ]),
        remainingMs(),
      );
      await clickPromise.catch(err => {
        if (!submitRequestFired) throw err;
      });
      if (firstEvent.kind === "aborted" || firstEvent.kind === "timeout") {
        if (submitRequestFired) {
          throw new Error("Submission wait interrupted after POST dispatch");
        }
        return {
          status: "cancelled",
          result: { submitted: false, summary: "Cancelled before submission request left the browser." },
        };
      }
      if (!submitRequestFired && !submitBlockedError) {
        // Give async microtask/event-loop submit handlers a bounded chance to dispatch.
        await raceWithAbort(
          Promise.race([
            submitDispatched.promise,
            submitBlocked.promise,
          ]),
          Math.min(remainingMs(), 1500),
        );
      }
      if (submitRequestFired && !submitRequestIsMainNav) {
        // XHR/fetch submission: wait for the actual POST response and browser delivery
        // within the remaining deadline instead of blocking on waitForNavigation or a fixed sleep.
        const settleRes = await raceWithAbort(
          Promise.all([submitRouteSettled.promise, submitBrowserSettled.promise]),
          remainingMs(),
        );
        if (settleRes.kind !== "done") {
          throw new Error("Timed out or cancelled waiting for submission response");
        }
        if (!submitRedirectBlocked && submitHttpStatus >= 200 && submitHttpStatus < 400 && !signal?.aborted && Date.now() < hardDeadlineAt) {
          const domWaitMs = Math.min(remainingMs(), 1500);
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
                await page.waitForLoadState("domcontentloaded", { timeout: Math.max(500, remainingMs()) }).catch(() => {});
              }
            });
          }
        }
      } else if (submitRequestFired && submitRequestIsMainNav) {
        const navWait = await raceWithAbort(
          Promise.race([
            waitNav.then(r => ({ nav: r })),
            mainRedirectDeferred.promise.then(() => ({ redirected: true })),
          ]),
          remainingMs(),
        );
        if (navWait.kind !== "done") {
          throw new Error("Timed out or cancelled waiting for submission navigation");
        }
        if (navWait.value?.nav) {
          navResp = navWait.value.nav;
        }
        if (pendingMainRedirect) {
          const nextURL = pendingMainRedirect;
          pendingMainRedirect = "";
          if (!isRequestOriginAllowed(nextURL, exactOriginOnly)) {
            recordBlock("redirect_blocked");
            submitRedirectBlocked = true;
          } else {
            navResp = await navigateLoop(nextURL);
          }
        }
      }
    } catch (submitErr) {
      if (submitRequestFired) {
        return {
          status: "uncertain",
          result: {
            error: "Submission request was dispatched, but waiting for the response failed or was interrupted. Verify the target page before retrying.",
            origin: targetOrigin,
            profileId: safeProfileId,
            runtime,
            observationRunId,
            preDomHash: wantHash,
            targetSelector: selector,
            submitted: true,
            readBackVerified: false,
            httpStatus: submitHttpStatus || undefined,
            submittedFields: redactedSubmitted,
            blockedRequests,
            blockedReasons: [...blockedReasons],
          },
        };
      }
      if (signal?.aborted || isDeadlineExpired(deadlineAt)) {
        return { status: "cancelled", result: { submitted: false, summary: "Cancelled before submission request left the browser." } };
      }
      throw submitErr;
    }

    if (submitRedirectBlocked) {
      return {
        status: "uncertain",
        result: {
          error: submitRedirectReason || "Submission response attempted to redirect outside the authorized loopback origin. Redirect was blocked; verify target state before retrying.",
          origin: targetOrigin,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: true,
          readBackVerified: false,
          httpStatus: submitHttpStatus || undefined,
          submittedFields: redactedSubmitted,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    if (!submitRequestFired) {
      return {
        status: "failed",
        result: {
          error: submitBlockedError || "Clicking submit did not dispatch a POST request to the authorized origin.",
          origin: targetOrigin,
          url: preSnap.safeURL,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: false,
          readBackVerified: false,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    if (signal?.aborted || Date.now() >= hardDeadlineAt) {
      return {
        status: "uncertain",
        result: {
          error: "Submission was sent, then cancelled or timed out before read-back verification completed. Verify the target page before retrying.",
          origin: targetOrigin,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: true,
          readBackVerified: false,
          httpStatus: submitHttpStatus || undefined,
          submittedFields: redactedSubmitted,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    await onStage?.("verifying");
    const postURL = page.url();
    if (!isRequestOriginAllowed(postURL, exactOriginOnly)) {
      recordBlock("redirect_blocked");
      return {
        status: "uncertain",
        result: {
          error: "Post-submit page left the authorized loopback origin; verify target state before retrying.",
          origin: targetOrigin,
          profileId: safeProfileId,
          runtime,
          observationRunId,
          preDomHash: wantHash,
          targetSelector: selector,
          submitted: true,
          readBackVerified: false,
          httpStatus: submitHttpStatus || undefined,
          submittedFields: redactedSubmitted,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    const postSnap = await extractPageSnapshot(page);
    const finalStatus = navResp ? navResp.status() : submitHttpStatus;
    if (postSnap.takeoverReason) {
      return {
        status: "owner_takeover_required",
        result: {
          origin: postSnap.finalParsed.origin.toLowerCase(),
          url: postSnap.safeURL,
          resultUrl: postSnap.safeURL,
          title: postSnap.safeTitle,
          httpStatus: finalStatus || submitHttpStatus || 0,
          domHash: postSnap.domHash,
          preDomHash: wantHash,
          postDomHash: postSnap.domHash,
          observationRunId,
          targetSelector: selector,
          profileId: safeProfileId,
          runtime,
          takeoverRequired: true,
          takeoverReason: postSnap.takeoverReason,
          submitted: true,
          readBackVerified: false,
          text: "",
          fields: [],
          blockedRequests,
          blockedReasons: [...blockedReasons],
          summary: `Submission triggered a ${postSnap.takeoverReason.replace(/_/g, " ")}. Owner takeover is required.`,
          verification: "Stopped safely before reading sensitive post-submit gate content.",
        },
      };
    }

    if (submitHttpStatus >= 400 || finalStatus >= 400) {
      return {
        status: "failed",
        result: {
          error: `Submission returned HTTP ${finalStatus || submitHttpStatus}`,
          origin: postSnap.finalParsed.origin.toLowerCase(),
          url: postSnap.safeURL,
          resultUrl: postSnap.safeURL,
          title: postSnap.safeTitle,
          httpStatus: finalStatus || submitHttpStatus,
          domHash: postSnap.domHash,
          preDomHash: wantHash,
          postDomHash: postSnap.domHash,
          observationRunId,
          targetSelector: selector,
          profileId: safeProfileId,
          runtime,
          submitted: true,
          readBackVerified: false,
          statusText: postSnap.statusText || undefined,
          submittedFields: redactedSubmitted,
          text: postSnap.safeText,
          fields: postSnap.safeFields,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    const preLines = new Set(
      preSnap.safeText.split("\n").map(line => line.trim()).filter(Boolean),
    );
    const addedLines = postSnap.safeText
      .split("\n")
      .map(line => line.trim())
      .filter(line => line && !preLines.has(line));
    const newConfirmation = Boolean(
      postSnap.confirmationText && postSnap.confirmationText !== preSnap.confirmationText,
    );
    const newAlert = Boolean(
      postSnap.alertText && postSnap.alertText !== preSnap.alertText,
    );
    const effectiveStatus = finalStatus || submitHttpStatus;
    const httpOK = (submitHttpStatus >= 200 && submitHttpStatus < 400) &&
      (effectiveStatus >= 200 && effectiveStatus < 400);
    const domChanged = postSnap.domHash !== wantHash;
    const sameFormStillPresent = postSnap.safeForms.some(pf =>
      preSnap.safeForms.some(orig => orig.selector === pf.selector && orig.method === pf.method && orig.action === pf.action),
    );
    const confirmationText = newConfirmation
      ? postSnap.confirmationText
      : (!newAlert && addedLines.length > 0 ? addedLines[0].slice(0, 240) : "");
    const hasOutcomeChange = Boolean(
      newConfirmation ||
      (!sameFormStillPresent && addedLines.length > 0),
    );
    const hasReadBackEvidence = Boolean(
      httpOK && domChanged && !newAlert && hasOutcomeChange,
    );
    if (!hasReadBackEvidence) {
      const uncertainError = newAlert
        ? `Submission returned a page alert without confirmation (${postSnap.alertText.slice(0, 200)}); verify target state before retrying.`
        : "Submission request fired, but no post-submit outcome change or confirmation could be verified.";
      return {
        status: "uncertain",
        result: {
          error: uncertainError,
          origin: postSnap.finalParsed.origin.toLowerCase(),
          url: postSnap.safeURL,
          resultUrl: postSnap.safeURL,
          httpStatus: effectiveStatus,
          preDomHash: wantHash,
          postDomHash: postSnap.domHash,
          observationRunId,
          targetSelector: selector,
          profileId: safeProfileId,
          runtime,
          submitted: true,
          readBackVerified: false,
          statusText: (newAlert ? postSnap.alertText : "") || undefined,
          submittedFields: redactedSubmitted,
          blockedRequests,
          blockedReasons: [...blockedReasons],
        },
      };
    }

    return {
      status: "verified",
      result: {
        origin: postSnap.finalParsed.origin.toLowerCase(),
        url: postSnap.safeURL,
        resultUrl: postSnap.safeURL,
        title: postSnap.safeTitle,
        httpStatus: effectiveStatus,
        domHash: postSnap.domHash,
        preDomHash: wantHash,
        postDomHash: postSnap.domHash,
        observationRunId,
        targetSelector: selector,
        profileId: safeProfileId,
        runtime,
        takeoverRequired: false,
        submitted: true,
        readBackVerified: true,
        statusText: confirmationText,
        confirmation: confirmationText,
        submittedFields: redactedSubmitted,
        text: postSnap.safeText,
        fields: postSnap.safeFields,
        blockedRequests,
        blockedReasons: [...blockedReasons],
        summary: confirmationText
          ? `Submitted form on ${postSnap.finalParsed.origin.toLowerCase()} and verified: ${confirmationText}`
          : `Submitted form on ${postSnap.finalParsed.origin.toLowerCase()} and verified updated page state.`,
        verification: "Post-submit page state was read back and verified in the isolated Continuum browser profile.",
      },
    };
  } finally {
    if (deadlineTimer) {
      clearTimeout(deadlineTimer);
    }
    if (abortListener && signal) {
      signal.removeEventListener("abort", abortListener);
    }
    if (mainPage && requestFinishedListener) {
      mainPage.off("requestfinished", requestFinishedListener);
    }
    if (mainPage && requestFailedListener) {
      mainPage.off("requestfailed", requestFailedListener);
    }
    if (context) {
      await context.close().catch(() => {});
    }
    await rm(runProfileDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }).catch(() => {});
  }
}
