// Shared DOM snapshot, takeover-gate, selector, and form-validation helpers for browser.mjs (P1-22).
// Browser-side helper functions are serialized once into an IIFE via evaluateWithDomHelpers so
// takeover detection, action resolution, visibility checks, and label lookup have a single source of truth.

import { createHash } from "node:crypto";
import {
  redactComputerUseText,
  redactComputerUseURL,
  SENSITIVE_FORM_FIELD_RE,
} from "./computer-gate.mjs";
import { digestFormPairs } from "./browser-payload.mjs";

export const MAX_TEXT_LEN = 4000;
export const MAX_FIELD_COUNT = 20;
export const MAX_FIELD_LEN = 160;
export const MAX_TITLE_LEN = 160;
export const MAX_FORM_COUNT = 6;
export const MAX_FORM_INPUTS = 16;

// Single source of truth for DOM helpers executed inside Playwright's page.evaluate context.
const SHARED_DOM_HELPERS_SOURCE = `
  const cssIdent = (s) => (typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(s) : String(s).replace(/[^A-Za-z0-9_-]/g, "\\\\$&"));
  const cssAttr = (s) => String(s).replace(/\\\\/g, "\\\\\\\\").replace(/"/g, '\\\\"');
  const normEOL = (v) => String(v ?? "").replace(/\\r\\n/g, "\\n").replace(/\\r/g, "\\n");
  const isCheckedValue = (v) => ["true", "on", "yes", "1", "checked"].includes(String(v ?? "").toLowerCase());
  const isVisible = (el) => {
    if (!el) return false;
    const style = window.getComputedStyle(el);
    if (style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity || "1") === 0) return false;
    const rect = el.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0;
  };
  const isEnabled = (el) => !el.disabled && !el.closest("fieldset[disabled]") && el.getAttribute("aria-disabled") !== "true";
  const labelFor = (el) => {
    const id = el.getAttribute("id");
    if (id) {
      const lbl = document.querySelector(\`label[for="\${cssIdent(id)}"]\`);
      if (lbl) return String(lbl.textContent || "").replace(/\\s+/g, " ").trim().slice(0, 80);
    }
    const parent = el.closest("label");
    if (parent) return String(parent.textContent || "").replace(/\\s+/g, " ").trim().slice(0, 80);
    return String(el.getAttribute("aria-label") || el.getAttribute("placeholder") || "").replace(/\\s+/g, " ").trim().slice(0, 80);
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
  const resolveFormMethod = (formEl, submitEl = null) =>
    ((submitEl?.getAttribute("formmethod") || formEl.getAttribute("method") || "GET")).toUpperCase();
  const resolveFormEnctype = (formEl, submitEl = null) =>
    ((submitEl?.getAttribute("formenctype") || formEl.getAttribute("enctype") || "application/x-www-form-urlencoded")).toLowerCase();
  const isSubmitterControl = (el) => {
    const tag = el.tagName.toLowerCase();
    if (tag === "input") return (el.getAttribute("type") || "").toLowerCase() === "submit";
    if (tag === "button") {
      const type = el.getAttribute("type");
      return type === null || type.toLowerCase() === "submit";
    }
    return false;
  };
  const resolveFormOwner = (el) => (el && el.form instanceof HTMLFormElement ? el.form : null);
  const listFormControlState = (formEl) => {
    const state = [];
    for (const el of Array.from(formEl.elements)) {
      const tag = el.tagName.toLowerCase();
      if (tag === "fieldset" || tag === "object" || tag === "output") continue;
      const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
      const entry = {
        tag,
        type,
        name: el.getAttribute("name") || "",
        id: el.getAttribute("id") || "",
        disabled: Boolean(el.disabled || el.closest("fieldset[disabled]")),
        readOnly: Boolean(el.readOnly),
        value: tag === "select" ? String(el.value || "") : String(el.value ?? ""),
      };
      if (type === "checkbox" || type === "radio") {
        entry.checked = Boolean(el.checked);
        entry.hasValueAttr = el.hasAttribute("value");
        entry.rawValueAttr = el.hasAttribute("value") ? el.getAttribute("value") : "";
      } else if (tag === "select") {
        entry.options = Array.from(el.options || []).map(opt => ({
          value: String(opt.value ?? ""),
          selected: Boolean(opt.selected),
          disabled: Boolean(opt.disabled),
        }));
      }
      state.push(entry);
    }
    return state;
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
      return { ok: false, pairs: [], hasFile: false };
    }
    return { ok: true, pairs, hasFile };
  };
  const isSensitiveControl = (el, sensitiveFieldRe) => {
    const autoTokens = String(el.getAttribute("autocomplete") || "").trim().toLowerCase().split(/\\s+/).filter(Boolean);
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
    return isSensitiveAuto || sensitiveFieldRe.test(controlMeta);
  };
  const findSensitiveSuccessfulControl = (formEl, submitEl, sensitiveFieldRe, pairKeys = []) => {
    for (const key of pairKeys) {
      if (sensitiveFieldRe.test(String(key || ""))) {
        return String(key || "control");
      }
    }
    for (const el of Array.from(formEl.elements)) {
      const tag = el.tagName.toLowerCase();
      if (tag === "fieldset" || tag === "object" || tag === "output") continue;
      if (el.disabled || el.closest("fieldset[disabled]") || el.closest("datalist")) continue;
      const name = el.getAttribute("name") || "";
      if (!name) continue;
      const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
      if (type === "button" || type === "reset") continue;
      if ((tag === "button" || type === "submit" || type === "image") && el !== submitEl) continue;
      if ((type === "checkbox" || type === "radio") && !el.checked) continue;
      if (isSensitiveControl(el, sensitiveFieldRe)) {
        return name;
      }
    }
    return "";
  };
  const detectTakeover = () => {
    const hasPasswordInput = Boolean(document.querySelector('input[type="password"]'));
    const hasCaptcha = Array.from(document.querySelectorAll("iframe[src], div[class], form[action]")).some(el => {
      const hay = [
        el.getAttribute("src") || "",
        el.getAttribute("class") || "",
        el.getAttribute("id") || "",
        el.getAttribute("title") || "",
      ].join(" ").toLowerCase();
      return /recaptcha|hcaptcha|turnstile|cf-challenge|captcha/.test(hay);
    });
    const hasMfaInput = Array.from(document.querySelectorAll("input")).some(el => {
      const type = (el.getAttribute("type") || "").toLowerCase();
      if (type === "hidden" || type === "submit" || type === "button") return false;
      const auto = (el.getAttribute("autocomplete") || "").toLowerCase();
      const hay = [
        el.getAttribute("name") || "",
        el.getAttribute("id") || "",
        el.getAttribute("placeholder") || "",
        el.getAttribute("aria-label") || "",
      ].join(" ").toLowerCase();
      return auto === "one-time-code" || /\\b(otp|mfa|2fa|totp|verification.?code|auth.?code|passcode)\\b/.test(hay);
    });
    const hasPaymentInput = Array.from(document.querySelectorAll("input")).some(el => {
      const auto = (el.getAttribute("autocomplete") || "").toLowerCase();
      if (/^cc-/.test(auto)) return true;
      const hay = [
        el.getAttribute("name") || "",
        el.getAttribute("id") || "",
        el.getAttribute("placeholder") || "",
        el.getAttribute("aria-label") || "",
      ].join(" ").toLowerCase();
      return /\\b(card.?number|credit.?card|cvv|cvc|expiry|expiration|routing.?number|account.?number)\\b/.test(hay);
    });
    const takeoverReason = hasPasswordInput
      ? "login_form"
      : hasCaptcha
        ? "captcha_gate"
        : hasMfaInput
          ? "mfa_gate"
          : hasPaymentInput
            ? "checkout_gate"
            : "";
    return { takeoverReason, hasPasswordInput, hasCaptcha, hasMfaInput, hasPaymentInput };
  };
`;

function evaluateWithDomHelpers(page, fn, arg) {
  const serializedArg = JSON.stringify(arg === undefined ? null : arg);
  const source = `(() => { ${SHARED_DOM_HELPERS_SOURCE} return (${fn.toString()})(${serializedArg}); })()`;
  // Passing a source string directly to page.evaluate runs via CDP Runtime.evaluate, bypassing page CSP.
  return page.evaluate(source);
}

export function detectTakeoverGate(snapshot) {
  const s = snapshot || {};
  if (s.hasPasswordInput) return "login_form";
  if (s.hasCaptcha) return "captcha_gate";
  if (s.hasMfaInput) return "mfa_gate";
  if (s.hasPaymentInput) return "checkout_gate";
  return "";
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
    ...(Number.isFinite(form.submitterCount) && form.submitterCount >= 0 ? { submitterCount: Math.floor(form.submitterCount) } : {}),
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

export async function extractPageSnapshot(page) {
  const extracted = await evaluateWithDomHelpers(page, ({ maxText, maxFields, maxFieldLen, maxTitle, maxForms, maxInputs }) => {
    const gate = detectTakeover();
    const title = (document.title || "").replace(/\s+/g, " ").trim().slice(0, maxTitle);
    // Return BEFORE reading body text, structured fields, or form metadata when a takeover gate is present.
    if (gate.takeoverReason) {
      return {
        title,
        takeoverReason: gate.takeoverReason,
        hasPasswordInput: gate.hasPasswordInput,
        hasCaptcha: gate.hasCaptcha,
        hasMfaInput: gate.hasMfaInput,
        hasPaymentInput: gate.hasPaymentInput,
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
    }
    // Extract structured status fields from the sanitized bodyClone so DOM-aware
    // redaction (password/hidden removal, dl/tr/data-field masking) matches safeText.
    const confirmationEl = bodyClone ? bodyClone.querySelector("[data-confirmation], .confirmation, [role='status']") : null;
    const confirmationText = confirmationEl ? String(confirmationEl.textContent || "").replace(/\s+/g, " ").trim().slice(0, 320) : "";
    const alertEl = bodyClone ? bodyClone.querySelector("[role='alert'], [aria-invalid='true']") : null;
    const alertText = alertEl ? String(alertEl.textContent || "").replace(/\s+/g, " ").trim().slice(0, 320) : "";
    const statusText = confirmationText || alertText;
    if (bodyClone) {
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
      if (dd && dd.tagName === "DD") pushField(dt.textContent, dd.textContent);
    }
    for (const row of document.querySelectorAll("tr")) {
      const cells = row.querySelectorAll("th,td");
      if (cells.length === 2) pushField(cells[0].textContent, cells[1].textContent);
    }
    for (const el of document.querySelectorAll("[data-field], [data-key]")) {
      pushField(el.getAttribute("data-field") || el.getAttribute("data-key"), el.textContent);
    }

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

    const forms = [];
    const formHashData = [];
    const allFormEls = Array.from(document.querySelectorAll("form"));
    // Hash ALL forms and ALL submitters independently of receipt display caps
    // so targeting a 7th form or 9th submitter can never bypass stale-DOM binding.
    for (let i = 0; i < allFormEls.length; i++) {
      const form = allFormEls[i];
      const selector = buildUniqueSelector(form);
      const method = resolveFormMethod(form);
      const enctype = resolveFormEnctype(form);
      const action = resolveFormAction(form);
      const allSubmitEls = Array.from(form.elements).filter(isSubmitterControl);
      const allSubmitters = allSubmitEls.map(el => {
        const sfd = readFormDataPairs(form, el);
        return {
          selector: buildUniqueSelector(el, selector),
          method: resolveFormMethod(form, el),
          enctype: resolveFormEnctype(form, el),
          action: resolveFormAction(form, el),
          pairs: sfd.pairs,
          hasFile: sfd.hasFile,
        };
      });
      const baseFD = readFormDataPairs(form);
      const controlState = listFormControlState(form);
      const hashInputs = [];
      for (const el of Array.from(form.elements)) {
        const tag = el.tagName.toLowerCase();
        const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
        if (type === "hidden" || type === "submit" || type === "button" || type === "password" || type === "file") {
          continue;
        }
        hashInputs.push({
          name: el.getAttribute("name") || "",
          type,
          selector: el.getAttribute("id") ? `#${cssIdent(el.getAttribute("id"))}` : (el.getAttribute("name") ? `[name="${cssAttr(el.getAttribute("name"))}"]` : ""),
        });
      }
      formHashData.push({
        selector,
        method,
        enctype,
        action,
        submitterCount: allSubmitEls.length,
        submitSelector: allSubmitters[0]?.selector || "",
        submitters: allSubmitters,
        inputs: hashInputs,
        basePairs: baseFD.pairs,
        baseHasFile: baseFD.hasFile,
        controlState,
      });

      if (i >= maxForms) continue;
      const submitters = allSubmitters.slice(0, 8).map(({ selector: sSel, method: sMethod, enctype: sEnctype, action: sAction }) => ({
        selector: sSel,
        method: sMethod,
        enctype: sEnctype,
        action: sAction,
      }));
      const inputs = [];
      for (const el of Array.from(form.elements)) {
        if (inputs.length >= maxInputs) break;
        const tag = el.tagName.toLowerCase();
        if (tag !== "input" && tag !== "textarea" && tag !== "select") continue;
        const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
        if (type === "hidden" || type === "submit" || type === "button" || type === "password" || type === "file") {
          continue;
        }
        const name = el.getAttribute("name") || "";
        const id = el.getAttribute("id") || "";
        if (!name && !id) continue;
        const inpSelector = id ? `#${cssIdent(id)}` : `[name="${cssAttr(name)}"]`;
        inputs.push({ name, type, selector: inpSelector, label: labelFor(el) });
      }
      forms.push({
        selector,
        method,
        enctype,
        action,
        submitterCount: allSubmitEls.length,
        submitSelector: allSubmitters[0]?.selector || "",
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
      formHashData,
      hasPasswordInput: gate.hasPasswordInput,
      hasCaptcha: gate.hasCaptcha,
      hasMfaInput: gate.hasMfaInput,
      hasPaymentInput: gate.hasPaymentInput,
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
  const rawFormHashData = Array.isArray(extracted.formHashData) ? extracted.formHashData : [];
  const formsForHash = rawFormHashData.map(form => ({
    selector: form.selector,
    method: form.method,
    enctype: form.enctype,
    action: form.action,
    submitterCount: form.submitterCount,
    submitSelector: form.submitSelector,
    controlsDigest: createHash("sha256")
      .update(JSON.stringify({
        formData: digestFormPairs(form.basePairs, form.baseHasFile),
        controls: Array.isArray(form.controlState) ? form.controlState : [],
      }))
      .digest("hex"),
    submitters: (Array.isArray(form.submitters) ? form.submitters : []).map(s => ({
      selector: s.selector,
      method: s.method,
      enctype: s.enctype,
      action: s.action,
      dataDigest: digestFormPairs(s.pairs, s.hasFile),
    })),
    inputs: Array.isArray(form.inputs) ? form.inputs : [],
  }));
  const allFormSignatures = rawFormHashData.map(form => ({
    selector: String(form.selector || ""),
    method: String(form.method || "GET").toUpperCase(),
    action: redactComputerUseURL(form.action || "", 256),
  }));
  const takeoverReason = extracted.takeoverReason || detectTakeoverGate(extracted);
  const formCount = takeoverReason ? 0 : (Number.isFinite(extracted.formCount) ? Math.max(0, Math.floor(extracted.formCount)) : rawFormHashData.length);
  const safeForms = takeoverReason ? [] : sanitizeExtractedForms(extractedForms);
  const formsComplete = !takeoverReason &&
    formCount === safeForms.length &&
    safeForms.every(form => {
      if (!form.selector) return false;
      const subs = Array.isArray(form.submitters) ? form.submitters : [];
      if (Number.isFinite(form.submitterCount) && form.submitterCount > subs.length) return false;
      return subs.every(sub => Boolean(sub.selector));
    });
  const textDigest = takeoverReason ? "" : createHash("sha256").update(String(extracted.text || "")).digest("hex");
  const domHash = computeDomHash({
    origin: finalParsed.origin.toLowerCase(),
    pathname: finalParsed.pathname,
    title: safeTitle,
    fields: takeoverReason ? [] : extractedFields,
    forms: takeoverReason ? [] : formsForHash,
    formCount: takeoverReason ? 0 : (Number.isFinite(extracted.formCount) ? extracted.formCount : rawFormHashData.length),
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
    safeForms,
    formCount,
    formsComplete,
    allFormSignatures: takeoverReason ? [] : allFormSignatures,
  };
}

export async function inspectSubmitPlan(page, { targetSel, entries, expectedOrigin }) {
  return evaluateWithDomHelpers(page, ({ targetSel, entries, expectedOrigin, sensitivePattern, sensitiveFlags }) => {
    const sensitiveFieldRe = new RegExp(sensitivePattern, sensitiveFlags);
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
      const submitCandidates = Array.from(form.elements).filter(el => isSubmitterControl(el) && isVisible(el) && isEnabled(el));
      if (submitCandidates.length !== 1) {
        return { ok: false, error: `Target form has ${submitCandidates.length} visible enabled submit controls (expected exactly 1)` };
      }
      submitEl = submitCandidates[0];
    } else {
      submitEl = matched;
      form = resolveFormOwner(matched);
      if (!form) {
        return { ok: false, error: "Target submit control is not associated with a form element" };
      }
    }

    const resolvedAction = resolveFormAction(form, submitEl);
    let actionURL;
    try {
      actionURL = new URL(resolvedAction);
    } catch {
      return { ok: false, error: "Form action URL is invalid" };
    }
    if (actionURL.username || actionURL.password || (actionURL.protocol !== "http:" && actionURL.protocol !== "https:")) {
      return { ok: false, error: "Form action uses an unsafe scheme or embedded credentials" };
    }
    if (actionURL.origin.toLowerCase() !== expectedOrigin.toLowerCase()) {
      return { ok: false, error: "Form action targets a different origin than authorized" };
    }
    const method = resolveFormMethod(form, submitEl);
    if (method !== "POST") {
      return { ok: false, error: `Unsupported form method ${method}; Slice 2 supports POST forms only` };
    }
    const enctype = resolveFormEnctype(form, submitEl);

    const formControls = Array.from(form.elements);
    if (formControls.some(el => el.tagName === "INPUT" && (el.getAttribute("type") || "").toLowerCase() === "file")) {
      return { ok: false, error: "File upload inputs are blocked in Slice 2" };
    }
    if (formControls.some(el => el.tagName === "INPUT" && (el.getAttribute("type") || "").toLowerCase() === "password")) {
      return { ok: false, takeover: "login_form", error: "Form contains a password field" };
    }

    const baselineFD = readFormDataPairs(form, submitEl);
    if (!baselineFD.ok || baselineFD.hasFile) {
      return { ok: false, error: "File uploads are blocked in Slice 2" };
    }
    const sensitiveBaseline = findSensitiveSuccessfulControl(form, submitEl, sensitiveFieldRe, baselineFD.pairs.map(([k]) => k));
    if (sensitiveBaseline) {
      return {
        ok: false,
        error: "Form contains a sensitive credential or payment control and cannot be submitted automatically",
      };
    }

    const resolvedFields = [];
    const overrides = new Map();
    const checkedRadioGroups = new Set();
    for (const [key, value] of entries) {
      let candidates = [];
      if (key.startsWith("#")) {
        try {
          candidates = formControls.filter(el => el.matches(key));
        } catch {
          return { ok: false, error: `Invalid field selector ${key}` };
        }
      } else {
        candidates = formControls.filter(el => el.getAttribute("name") === key);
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
      if (isSensitiveControl(el, sensitiveFieldRe)) {
        return { ok: false, error: `Field "${key}" resolves to a sensitive credential or payment control and cannot be submitted automatically` };
      }
      const marker = `continuum-field-${resolvedFields.length}`;
      el.setAttribute("data-continuum-fill-id", marker);
      resolvedFields.push({ key, value, type, tag, marker });
      overrides.set(el, { value, type, tag });
      if (type === "radio" && isCheckedValue(value)) {
        const controlName = el.getAttribute("name") || "";
        if (controlName) checkedRadioGroups.add(controlName);
      }
    }

    // Build expected FormData pairs in exact HTML tree order so repeated field names
    // keep their approved within-name sequence after filling.
    const expectedPairs = [];
    for (const el of Array.from(form.elements)) {
      const tag = el.tagName.toLowerCase();
      if (tag === "fieldset" || tag === "object" || tag === "output") continue;
      if (el.disabled || el.closest("fieldset[disabled]") || el.closest("datalist")) continue;
      const name = el.getAttribute("name") || "";
      if (!name) continue;
      const type = tag === "input" ? (el.getAttribute("type") || "text").toLowerCase() : tag;
      if (type === "button" || type === "reset") continue;
      if ((tag === "button" || type === "submit" || type === "image") && el !== submitEl) continue;

      const ov = overrides.get(el);
      if (type === "checkbox") {
        const checked = ov ? isCheckedValue(ov.value) : Boolean(el.checked);
        if (checked) expectedPairs.push([name, el.hasAttribute("value") ? el.getAttribute("value") : "on"]);
      } else if (type === "radio") {
        const checked = ov
          ? isCheckedValue(ov.value)
          : (checkedRadioGroups.has(name) ? false : Boolean(el.checked));
        if (checked) expectedPairs.push([name, el.hasAttribute("value") ? el.getAttribute("value") : "on"]);
      } else if (tag === "select" && el.multiple) {
        if (ov) {
          expectedPairs.push([name, ov.value]);
        } else {
          for (const opt of Array.from(el.selectedOptions || [])) {
            if (!opt.disabled) expectedPairs.push([name, opt.value]);
          }
        }
      } else if (tag === "select") {
        if (ov) {
          expectedPairs.push([name, ov.value]);
        } else if (el.selectedIndex >= 0) {
          expectedPairs.push([name, el.value]);
        }
      } else {
        expectedPairs.push([name, ov ? ov.value : el.value]);
      }
    }

    submitEl.setAttribute("data-continuum-submit-id", "continuum-submit-target");
    return {
      ok: true,
      method,
      enctype,
      action: actionURL.toString(),
      fields: resolvedFields,
      baselinePairs: baselineFD.pairs,
      expectedPairs,
    };
  }, {
    targetSel,
    entries,
    expectedOrigin,
    sensitivePattern: SENSITIVE_FORM_FIELD_RE.source,
    sensitiveFlags: SENSITIVE_FORM_FIELD_RE.flags,
  });
}

export async function verifyPreClickSnapshot(page, expectedFields) {
  return evaluateWithDomHelpers(page, ({ fields, sensitivePattern, sensitiveFlags }) => {
    const sensitiveFieldRe = new RegExp(sensitivePattern, sensitiveFlags);
    const gate = detectTakeover();
    if (gate.takeoverReason) {
      return {
        ok: false,
        takeover: gate.takeoverReason,
        error: `Stopped safely before submission at ${gate.takeoverReason.replace(/_/g, " ")}`,
      };
    }

    const submitEl = document.querySelector('[data-continuum-submit-id="continuum-submit-target"]');
    const form = resolveFormOwner(submitEl);
    if (!submitEl || !form) return { ok: false, error: "Target form disappeared before submission" };

    for (const f of fields) {
      const el = document.querySelector(`[data-continuum-fill-id="${f.marker}"]`);
      if (!el) return { ok: false, error: `Field "${f.key}" disappeared before submission` };
      if (f.type === "checkbox" || f.type === "radio") {
        if (Boolean(el.checked) !== isCheckedValue(f.value)) {
          return { ok: false, error: `Field "${f.key}" changed from its approved value before submission; aborted without submitting` };
        }
      } else if (normEOL(el.value) !== normEOL(f.value)) {
        return { ok: false, error: `Field "${f.key}" changed from its approved value before submission; aborted without submitting` };
      }
    }

    const action = resolveFormAction(form, submitEl);
    if (!action) {
      return { ok: false, error: "Form action URL became invalid before submission" };
    }
    const fd = readFormDataPairs(form, submitEl);
    if (!fd.ok || fd.hasFile) {
      return { ok: false, error: "File uploads are blocked in Slice 2" };
    }
    if (findSensitiveSuccessfulControl(form, submitEl, sensitiveFieldRe, fd.pairs.map(([k]) => k))) {
      return {
        ok: false,
        error: "Form contains a sensitive credential or payment control and cannot be submitted automatically",
      };
    }
    const confEl = document.querySelector("[data-confirmation], .confirmation, [role='status']");
    const alertEl = document.querySelector("[role='alert'], [aria-invalid='true']");
    return {
      ok: true,
      action,
      method: resolveFormMethod(form, submitEl),
      enctype: resolveFormEnctype(form, submitEl),
      pairs: fd.pairs,
      baselineText: String(document.body?.textContent || "").replace(/\s+/g, " ").trim(),
      baselineConf: confEl ? String(confEl.textContent || "").replace(/\s+/g, " ").trim() : "",
      baselineAlert: alertEl ? String(alertEl.textContent || "").replace(/\s+/g, " ").trim() : "",
      baselineFormCount: document.querySelectorAll("form").length,
    };
  }, {
    fields: expectedFields,
    sensitivePattern: SENSITIVE_FORM_FIELD_RE.source,
    sensitiveFlags: SENSITIVE_FORM_FIELD_RE.flags,
  });
}
