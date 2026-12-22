import { createHash } from "node:crypto";

const rawPrefixes = ["workspace/", "baseline/", "/work/", "/base/", "work/", "base/"];
export const maxPatchBytes = 500000;
export const patchSizeMessage = "The complete patch exceeds the receipt limit and was omitted.";

export function artifactManifest(id, repository, base, files, diff, omittedReason) {
  const diffBytes = typeof diff === "string" ? Buffer.byteLength(diff, "utf8") : 0;
  if (diff === null || diffBytes >= maxPatchBytes) {
    return {
      kind: "patch", runId: id, repository, base, status: "omitted",
      bytes: diffBytes,
      files, omittedReason: omittedReason || patchSizeMessage,
    };
  }
  if (!diff) {
    return { kind: "patch", runId: id, repository, base, status: "none", bytes: 0, files: [] };
  }
  const buf = Buffer.from(diff, "utf8");
  return {
    kind: "patch", runId: id, repository, base, status: "ready",
    digest: createHash("sha256").update(buf).digest("hex"),
    bytes: buf.byteLength,
    files,
  };
}

/** Validate that a patch-relative path has no unsafe characters or traversal segments. */
export function validateSafeRelativePath(rel) {
  if (!rel || rel.includes("\0") || rel.includes("\n") || rel.includes("\r")) {
    throw new Error("Patch contains an unsupported or unsafe file path");
  }
  const parts = rel.split("/");
  if (rel.startsWith("/") || parts.some(part => !part || part === "." || part === ".." || part === ".git")) {
    throw new Error("Patch contains an invalid relative path");
  }
  return rel;
}

/** Extract validated relative paths from `git diff --no-index --raw -z --no-renames` output. */
export function parseRawDiffZ(raw) {
  const tokens = raw.split("\0");
  if (tokens.length > 0 && tokens[tokens.length - 1] === "") tokens.pop();
  if (tokens.length % 2 !== 0) {
    throw new Error("Unsupported raw diff output");
  }
  const files = [];
  const seen = new Set();
  for (let i = 0; i < tokens.length; i += 2) {
    const meta = tokens[i];
    const path = tokens[i + 1];
    if (!meta.startsWith(":")) {
      throw new Error("Unsupported raw diff output");
    }
    const prefix = rawPrefixes.find(p => path.startsWith(p));
    if (!prefix) {
      throw new Error("Patch path is outside the isolated workspace prefix");
    }
    const rel = validateSafeRelativePath(path.slice(prefix.length));
    if (!seen.has(rel)) {
      seen.add(rel);
      files.push(rel);
    }
  }
  if (files.length === 0) {
    throw new Error("Patch contains no changed files");
  }
  return files;
}

/** Extract validated relative paths from `git apply --numstat -z -p2` output. */
export function parseApplyNumstatZ(raw) {
  const tokens = raw.split("\0");
  if (tokens.length > 0 && tokens[tokens.length - 1] === "") tokens.pop();
  const files = [];
  const seen = new Set();
  for (const record of tokens) {
    const firstTab = record.indexOf("\t");
    const secondTab = firstTab >= 0 ? record.indexOf("\t", firstTab + 1) : -1;
    if (secondTab < 0) {
      throw new Error("Unsupported patch numstat output");
    }
    const rel = validateSafeRelativePath(record.slice(secondTab + 1));
    if (!seen.has(rel)) {
      seen.add(rel);
      files.push(rel);
    }
  }
  if (files.length === 0) {
    throw new Error("Patch contains no changed files");
  }
  return files;
}
