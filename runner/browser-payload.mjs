// Canonical URL, form-pair, and outgoing POST payload helpers for isolated browser automation (P1-22).

import { createHash } from "node:crypto";

export const SHA256_HEX_RE = /^[0-9a-f]{64}$/i;

export function normalizedComparableURL(rawURL) {
  const parsed = new URL(String(rawURL));
  const path = parsed.pathname === "" ? "/" : parsed.pathname;
  return `${parsed.origin.toLowerCase()}${path}${parsed.search}`;
}

export function normalizeEOL(value) {
  return String(value ?? "").replace(/\r\n/g, "\n").replace(/\r/g, "\n");
}

export function normalizeFormPairs(pairs) {
  return (Array.isArray(pairs) ? pairs : [])
    .map(([k, v]) => [String(k), normalizeEOL(v)])
    .sort((a, b) => (a[0] === b[0] ? (a[1] < b[1] ? -1 : a[1] > b[1] ? 1 : 0) : a[0] < b[0] ? -1 : 1));
}

export function formPairsEqual(actual, expected) {
  if (actual.length !== expected.length) return false;
  for (let i = 0; i < actual.length; i++) {
    if (actual[i][0] !== expected[i][0] || actual[i][1] !== expected[i][1]) return false;
  }
  return true;
}

export function digestFormPairs(pairs, hasFile = false) {
  return createHash("sha256")
    .update(JSON.stringify({
      hasFile: Boolean(hasFile),
      pairs: normalizeFormPairs(pairs),
    }))
    .digest("hex");
}

export function applyFieldDeltas(baselinePairs, fieldDeltas) {
  const expected = normalizeFormPairs(baselinePairs);
  for (const delta of fieldDeltas || []) {
    for (const [rk, rv] of normalizeFormPairs(delta.removes)) {
      const idx = expected.findIndex(([k, v]) => k === rk && v === rv);
      if (idx >= 0) expected.splice(idx, 1);
    }
    for (const [ak, av] of normalizeFormPairs(delta.adds)) {
      expected.push([ak, av]);
    }
  }
  return normalizeFormPairs(expected);
}

export function parseMultipartFormData(bodyText, boundary) {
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

export function parseOutgoingPostPairs(postDataBuffer, contentTypeHeader, expectedCount) {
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

export function validateOutgoingSubmitRequest(req, approvedActionURL, expectedSubmitPairs) {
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
