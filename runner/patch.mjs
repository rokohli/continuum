import { createHash } from "node:crypto";
import { lstat, mkdir, mkdtemp, readlink, realpath, rm } from "node:fs/promises";
import { dirname, isAbsolute, join, relative, resolve } from "node:path";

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

/** Ensure a symlink does not resolve outside rootReal. */
export async function assertSafeSymlinkTarget(rootReal, full, message) {
  const rawTarget = await readlink(full);
  const resolved = resolve(dirname(full), rawTarget);
  const rel = relative(rootReal, resolved);
  if (rel === ".." || rel.startsWith("../") || isAbsolute(rel)) {
    throw new Error(message);
  }
  try {
    const actual = await realpath(resolved);
    const actualRel = relative(rootReal, actual);
    if (actualRel === ".." || actualRel.startsWith("../") || isAbsolute(actualRel)) {
      throw new Error(message);
    }
  } catch (err) {
    if (err?.code !== "ENOENT") throw err;
  }
}

/** Ensure approved patch paths and their existing parent directories do not escape rootDir. */
export async function assertApprovedPathsSafe(rootDir, files) {
  const rootReal = await realpath(rootDir);
  const checked = new Set();
  for (const file of files) {
    const parts = file.split("/");
    let cur = "";
    for (const part of parts) {
      cur = cur ? `${cur}/${part}` : part;
      if (checked.has(cur)) continue;
      checked.add(cur);
      let info;
      try {
        info = await lstat(join(rootReal, cur));
      } catch (err) {
        if (err?.code === "ENOENT" || err?.code === "ENOTDIR") break;
        throw err;
      }
      if (info.isSymbolicLink()) {
        await assertSafeSymlinkTarget(rootReal, join(rootReal, cur), "External symlinks are not allowed in applied changes");
      }
    }
  }
}

/**
 * Parse, verify against HEAD in an isolated index, apply, and scope-check a patch
 * against a clean checkout without scanning unrelated ignored files.
 */
export async function applyVerifiedPatch({ repository, patchFile, root, artifactFiles, git }) {
  const resolvedPatchFile = resolve(patchFile);
  const expectedFiles = parseApplyNumstatZ(git(["-C", repository, "apply", "--numstat", "--whitespace=nowarn", "-z", "-p2", resolvedPatchFile]));
  const sortedExpected = [...expectedFiles].sort();
  if (Array.isArray(artifactFiles) && artifactFiles.length > 0) {
    const sortedManifest = [...artifactFiles].sort();
    const sameFiles = sortedExpected.length === sortedManifest.length &&
      sortedExpected.every((file, index) => file === sortedManifest[index]);
    if (!sameFiles) {
      throw new Error("Patch file list did not match the approved manifest");
    }
  }

  // Verify the patch against HEAD in a temporary index and object store so repo
  // ignore-rule edits and pre-existing ignored trees cannot skew change detection.
  const objectsDir = resolve(repository, git(["-C", repository, "rev-parse", "--git-path", "objects"]).trim());
  const verifyRoot = await mkdtemp(join(root, "verify-"));
  try {
    const verifyObjects = join(verifyRoot, "objects");
    await mkdir(verifyObjects, { mode: 0o700 });
    const verifyEnv = {
      GIT_INDEX_FILE: join(verifyRoot, "index"),
      GIT_OBJECT_DIRECTORY: verifyObjects,
      GIT_ALTERNATE_OBJECT_DIRECTORIES: objectsDir,
    };
    git(["-C", repository, "read-tree", "HEAD"], { env: verifyEnv });
    try {
      git(["-C", repository, "apply", "--cached", "--whitespace=nowarn", "-p2", resolvedPatchFile], { env: verifyEnv });
    } catch {
      throw new Error("Patch conflicts with target repository at the approved base commit");
    }
    const cachedFiles = git(
      ["-C", repository, "-c", "core.quotePath=false", "diff-index", "--cached", "--name-only", "-z", "HEAD"],
      { env: verifyEnv },
    ).split("\0").filter(Boolean);
    for (const file of cachedFiles) validateSafeRelativePath(file);
    const sortedCached = [...new Set(cachedFiles)].sort();
    if (sortedCached.length !== sortedExpected.length || sortedCached.some((file, index) => file !== sortedExpected[index])) {
      throw new Error("Patch file list did not match the approved patch files");
    }
  } finally {
    await rm(verifyRoot, { recursive: true, force: true });
  }

  await assertApprovedPathsSafe(repository, expectedFiles);
  try {
    git(["-C", repository, "apply", "--check", "--whitespace=nowarn", "-p2", resolvedPatchFile]);
  } catch {
    throw new Error("Patch conflicts with target repository at the approved base commit");
  }
  git(["-C", repository, "apply", "--whitespace=nowarn", "-p2", resolvedPatchFile]);
  try {
    await assertApprovedPathsSafe(repository, expectedFiles);
    const tracked = git(["-C", repository, "-c", "core.quotePath=false", "diff", "--name-only", "-z", "HEAD"])
      .split("\0")
      .filter(Boolean);
    const expectedSet = new Set(expectedFiles);
    if (tracked.some(file => !expectedSet.has(file))) {
      throw new Error("Applied changes did not match the approved patch files");
    }
    const observed = new Set(tracked);
    const missing = expectedFiles.filter(file => !observed.has(file));
    for (let i = 0; i < missing.length; i += 500) {
      const chunk = missing.slice(i, i + 500);
      const pathSpecs = chunk.map(file => ":(literal)" + file);
      const modeTracked = git([
        "-C", repository, "-c", "core.quotePath=false", "-c", "core.filemode=true",
        "diff", "--name-only", "-z", "HEAD", "--", ...pathSpecs,
      ]).split("\0").filter(Boolean);
      const created = git([
        "-C", repository, "-c", "core.quotePath=false", "ls-files", "--others", "-z", "--",
        ...pathSpecs,
      ]).split("\0").filter(Boolean);
      for (const file of [...modeTracked, ...created]) observed.add(file);
    }
    const changed = [...observed].sort();
    if (changed.length !== sortedExpected.length || changed.some((file, index) => file !== sortedExpected[index])) {
      throw new Error("Applied changes did not match the approved patch files");
    }
  } catch (verifyError) {
    try { git(["-C", repository, "apply", "-R", "--whitespace=nowarn", "-p2", resolvedPatchFile]); } catch {}
    throw verifyError;
  }
  return expectedFiles;
}
