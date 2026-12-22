import { createHash } from "node:crypto";

const utf8Fatal = new TextDecoder("utf-8", { fatal: true });
const gitEscapes = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13, '"': 34, "\\": 92 };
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

export function unquoteGitPath(raw) {
  if (!raw.startsWith('"')) return raw;
  if (raw.length < 2 || !raw.endsWith('"')) {
    throw new Error("Patch contains an unsupported or unsafe file path");
  }
  const inner = raw.slice(1, -1);
  const bytes = [];
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i];
    if (ch !== "\\") {
      for (const b of Buffer.from(ch, "utf8")) bytes.push(b);
      continue;
    }
    i++;
    if (i >= inner.length) throw new Error("Patch contains an unsupported or unsafe file path");
    const esc = inner[i];
    if (Object.hasOwn(gitEscapes, esc)) {
      bytes.push(gitEscapes[esc]);
    } else if (/^[0-7]{3}$/.test(inner.slice(i, i + 3))) {
      bytes.push(Number.parseInt(inner.slice(i, i + 3), 8));
      i += 2;
    } else {
      throw new Error("Patch contains an unsupported or unsafe file path");
    }
  }
  try {
    return utf8Fatal.decode(Uint8Array.from(bytes));
  } catch {
    throw new Error("Patch contains an unsupported or unsafe file path");
  }
}

function parseDiffGitPaths(rest) {
  if (rest.startsWith('"')) {
    let end = 1;
    while (end < rest.length) {
      if (rest[end] === "\\") {
        end += 2;
        continue;
      }
      if (rest[end] === '"') break;
      end++;
    }
    if (end >= rest.length - 2 || rest[end] !== '"' || rest[end + 1] !== " ") {
      throw new Error("Unsupported diff header");
    }
    return [rest.slice(0, end + 1), rest.slice(end + 2)];
  }
  const quotedMid = rest.indexOf(' "b/');
  const plainMid = rest.indexOf(" b/");
  const mid = quotedMid > 0 && (plainMid < 0 || quotedMid < plainMid) ? quotedMid : plainMid;
  if (mid <= 0) throw new Error("Unsupported diff header");
  return [rest.slice(0, mid), rest.slice(mid + 1)];
}

export function validatePatchPaths(patch) {
  const files = [];
  const check = (raw, prefixes) => {
    const decoded = unquoteGitPath(raw);
    if (!decoded || decoded.includes("\0") || decoded.includes("\n") || decoded.includes("\r")) {
      throw new Error("Patch contains an unsupported or unsafe file path");
    }
    const prefix = prefixes.find(p => decoded.startsWith(p));
    if (!prefix) {
      throw new Error("Patch path is outside the isolated workspace prefix");
    }
    const rel = decoded.slice(prefix.length);
    const parts = rel.split("/");
    if (!rel || parts.some(part => !part || part === "." || part === ".." || part === ".git")) {
      throw new Error("Patch contains an invalid relative path");
    }
    if (!files.includes(rel) && files.length < 300) files.push(rel);
  };
  let oldRemaining = 0;
  let newRemaining = 0;
  let inBinary = false;
  for (const line of patch.split("\n")) {
    if (inBinary) {
      if (!line.startsWith("diff --git ")) continue;
      inBinary = false;
    }
    if (oldRemaining > 0 || newRemaining > 0) {
      if (line.startsWith("-")) {
        oldRemaining = Math.max(0, oldRemaining - 1);
      } else if (line.startsWith("+")) {
        newRemaining = Math.max(0, newRemaining - 1);
      } else if (line.startsWith(" ") || line === "") {
        oldRemaining = Math.max(0, oldRemaining - 1);
        newRemaining = Math.max(0, newRemaining - 1);
      }
      continue;
    }
    const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
    if (hunk) {
      oldRemaining = hunk[2] === undefined ? 1 : Number(hunk[2]);
      newRemaining = hunk[4] === undefined ? 1 : Number(hunk[4]);
      continue;
    }
    if (line === "GIT binary patch") {
      inBinary = true;
      continue;
    }
    if (line.startsWith("diff --git ")) {
      const [left, right] = parseDiffGitPaths(line.slice("diff --git ".length));
      check(left, ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
      check(right, ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    } else if (line.startsWith("--- ") && line !== "--- /dev/null") {
      check(line.slice(4).replace(/\t$/, ""), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
    } else if (line.startsWith("+++ ") && line !== "+++ /dev/null") {
      check(line.slice(4).replace(/\t$/, ""), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    } else if (line.startsWith("rename from ") || line.startsWith("copy from ")) {
      check("a/" + unquoteGitPath(line.slice(line.indexOf("from ") + 5)), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
    } else if (line.startsWith("rename to ") || line.startsWith("copy to ")) {
      check("b/" + unquoteGitPath(line.slice(line.indexOf("to ") + 3)), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    }
  }
  if (files.length === 0) {
    throw new Error("Patch contains no changed files");
  }
  return files;
}
