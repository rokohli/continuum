import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { chmod, mkdir, mkdtemp, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { applyVerifiedPatch, artifactManifest, parseApplyNumstatZ, parseRawDiffZ, validateSafeRelativePath } from "./patch.mjs";

function gitNoIndex(root, extraArgs, gitFlags = []) {
  try {
    return execFileSync(
      "git",
      ["-C", root, ...gitFlags, "diff", "--no-index", ...extraArgs, "--no-renames", "--", "baseline", "workspace"],
      { encoding: "utf8" },
    );
  } catch (err) {
    if (err.status === 1) return err.stdout;
    throw err;
  }
}

function gitApplyNumstatZ(root, patchText) {
  const patchFile = join(root, "check.patch");
  return writeFile(patchFile, patchText).then(() =>
    execFileSync("git", ["-C", root, "apply", "--numstat", "-z", "-p2", "check.patch"], { encoding: "utf8" }),
  );
}

test("Git porcelain handles SQL/Lua comment hunks, deletions, binary, and mode-only files", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-patch-test-"));
  try {
    await mkdir(join(dir, "baseline"));
    await mkdir(join(dir, "workspace"));
    await writeFile(join(dir, "baseline/query.sql"), "-- old comment\nSELECT 1;\n");
    await writeFile(join(dir, "workspace/query.sql"), "++ added line\nSELECT 1;\n");
    await writeFile(join(dir, "baseline/removed.txt"), "gone\n");
    await writeFile(join(dir, "workspace/image.bin"), Buffer.from([0, 1, 2, 3]));
    await writeFile(join(dir, "baseline/script.sh"), "#!/bin/sh\necho hi\n");
    await writeFile(join(dir, "workspace/script.sh"), "#!/bin/sh\necho hi\n");
    await chmod(join(dir, "baseline/script.sh"), 0o644);
    await chmod(join(dir, "workspace/script.sh"), 0o755);

    const diff = gitNoIndex(dir, ["--binary", "--no-ext-diff", "--no-textconv"]);
    const raw = gitNoIndex(dir, ["--raw", "-z"]);
    assert.match(diff, /\n--- old comment\n/);
    assert.match(diff, /\n\+\+\+ added line\n/);
    assert.deepEqual(parseRawDiffZ(raw).sort(), ["image.bin", "query.sql", "removed.txt", "script.sh"]);
    const numstat = await gitApplyNumstatZ(dir, diff);
    assert.deepEqual(parseApplyNumstatZ(numstat).sort(), ["image.bin", "query.sql", "removed.txt", "script.sh"]);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("Git porcelain handles non-ASCII quoted paths and rejects unsafe relative paths", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-patch-quoted-"));
  try {
    await mkdir(join(dir, "baseline"));
    await mkdir(join(dir, "workspace"));
    await writeFile(join(dir, "baseline/café.txt"), "before\n");
    await writeFile(join(dir, "workspace/café.txt"), "after\n");
    await writeFile(join(dir, 'workspace/café "quoted"\\x.txt'), "added\n");

    const diff = gitNoIndex(dir, ["--binary", "--no-ext-diff", "--no-textconv"], ["-c", "core.quotePath=true"]);
    assert.match(diff, /"a\/baseline\/caf\\303\\251\.txt"/);
    const raw = gitNoIndex(dir, ["--raw", "-z"]);
    assert.deepEqual(parseRawDiffZ(raw).sort(), ['café "quoted"\\x.txt', "café.txt"]);
    const numstat = await gitApplyNumstatZ(dir, diff);
    assert.deepEqual(parseApplyNumstatZ(numstat).sort(), ['café "quoted"\\x.txt', "café.txt"]);

    const encodedTraversal = [
      'diff --git "a/baseline/\\056\\056/secret.txt" "b/workspace/\\056\\056/secret.txt"',
      '--- "a/baseline/\\056\\056/secret.txt"',
      '+++ "b/workspace/\\056\\056/secret.txt"',
      "@@ -1 +1 @@",
      "-a",
      "+b",
      "",
    ].join("\n");
    const traversalNumstat = await gitApplyNumstatZ(dir, encodedTraversal);
    assert.throws(() => parseApplyNumstatZ(traversalNumstat), /invalid relative path/);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }

  assert.throws(() => parseRawDiffZ(":100644 100644 000 000 M\0outside/secret.txt\0"), /outside the isolated workspace prefix/);
  assert.throws(() => validateSafeRelativePath("../secret.txt"), /invalid relative path/);
  assert.throws(() => validateSafeRelativePath(".git/config"), /invalid relative path/);
  assert.throws(() => validateSafeRelativePath("a\nb.txt"), /unsupported or unsafe/);
});

test("artifactManifest enforces the 500000 UTF-8 byte limit on multi-byte patches", () => {
  const diff = [
    "diff --git a/workspace/cjk.txt b/workspace/cjk.txt",
    "new file mode 100644",
    "--- /dev/null",
    "+++ b/workspace/cjk.txt",
    "@@ -0,0 +1 @@",
    "+" + "中".repeat(180000),
    "",
  ].join("\n");
  assert.ok(diff.length < 500000);
  assert.ok(Buffer.byteLength(diff, "utf8") > 500000);
  const manifest = artifactManifest("run-1", "test/repo", "1".repeat(40), ["cjk.txt"], diff);
  assert.equal(manifest.status, "omitted");
  assert.equal(manifest.bytes, Buffer.byteLength(diff, "utf8"));
  assert.equal(manifest.digest, undefined);
  assert.deepEqual(manifest.files, ["cjk.txt"]);
});

test("Git porcelain preserves >300 files and handles ' b/' inside directory names", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-patch-delim-"));
  try {
    await mkdir(join(dir, "baseline", "foo b"), { recursive: true });
    await mkdir(join(dir, "workspace", "foo b"), { recursive: true });
    await mkdir(join(dir, "baseline", "foo b", "workspace"), { recursive: true });
    await mkdir(join(dir, "workspace", "foo b", "workspace"), { recursive: true });
    await writeFile(join(dir, "baseline/foo b/bar.txt"), "before\n");
    await writeFile(join(dir, "workspace/foo b/bar.txt"), "after\n");
    await writeFile(join(dir, "baseline/foo b/workspace/baz.txt"), "one\n");
    await writeFile(join(dir, "workspace/foo b/workspace/baz.txt"), "two\n");

    const diff = gitNoIndex(dir, ["--binary", "--no-ext-diff", "--no-textconv"]);
    const raw = gitNoIndex(dir, ["--raw", "-z"]);
    assert.deepEqual(parseRawDiffZ(raw).sort(), ["foo b/bar.txt", "foo b/workspace/baz.txt"]);
    const numstat = await gitApplyNumstatZ(dir, diff);
    assert.deepEqual(parseApplyNumstatZ(numstat).sort(), ["foo b/bar.txt", "foo b/workspace/baz.txt"]);

    const manyPatch = Array.from({ length: 305 }, (_, i) => [
      `diff --git a/baseline/f${i}.txt b/workspace/f${i}.txt`,
      "old mode 100644",
      "new mode 100755",
    ].join("\n")).join("\n") + "\n";
    assert.ok(Buffer.byteLength(manyPatch, "utf8") < 500000);
    const manyFiles = parseApplyNumstatZ(await gitApplyNumstatZ(dir, manyPatch));
    assert.equal(manyFiles.length, 305);
    assert.equal(manyFiles[304], "f304.txt");
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("applyVerifiedPatch handles ignore-rule removal with pre-existing ignored files and rejects rename mismatch", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-apply-verify-"));
  try {
    const repo = join(dir, "repo");
    const applyRoot = join(dir, "apply-root");
    await mkdir(repo);
    await mkdir(applyRoot);
    const git = (args, options = {}) =>
      execFileSync("git", args, {
        encoding: "utf8",
        maxBuffer: 650000,
        ...options,
        env: {
          ...process.env,
          GIT_CONFIG_NOSYSTEM: "1",
          GIT_CONFIG_GLOBAL: "/dev/null",
          ...options.env,
        },
      });
    git(["init", "-q", repo]);
    await writeFile(join(repo, ".gitignore"), "cache/\nvendor/\n");
    await writeFile(join(repo, "tracked.txt"), "one\n");
    git(["-C", repo, "add", ".gitignore", "tracked.txt"]);
    git(["-C", repo, "-c", "user.email=test@example.test", "-c", "user.name=Test", "commit", "-qm", "init"]);

    // Pre-existing ignored files including a >700KB ignored tree that would overflow maxBuffer if scanned.
    await mkdir(join(repo, "cache"));
    await writeFile(join(repo, "cache/data"), "pre-existing\n");
    await mkdir(join(repo, "vendor"));
    for (let i = 0; i < 16000; i++) {
      await writeFile(join(repo, "vendor", `ignored-file-with-long-name-${String(i).padStart(5, "0")}.txt`), "");
    }

    const patchFile = join(applyRoot, "remove-ignore.patch");
    await writeFile(
      patchFile,
      [
        "diff --git a/baseline/.gitignore b/workspace/.gitignore",
        "--- a/baseline/.gitignore",
        "+++ b/workspace/.gitignore",
        "@@ -1,2 +0,0 @@",
        "-cache/",
        "-vendor/",
        "",
      ].join("\n"),
    );

    const realIndexBefore = await readFile(join(repo, ".git", "index"));
    const objectsBefore = git(["-C", repo, "count-objects", "-v"]);
    const appliedFiles = await applyVerifiedPatch({
      repository: repo,
      patchFile,
      root: applyRoot,
      artifactFiles: [".gitignore"],
      git,
    });
    assert.deepEqual(appliedFiles, [".gitignore"]);
    assert.equal(await readFile(join(repo, ".gitignore"), "utf8"), "");
    assert.equal(await readFile(join(repo, "cache/data"), "utf8"), "pre-existing\n");
    assert.equal(Buffer.compare(realIndexBefore, await readFile(join(repo, ".git", "index"))), 0);
    assert.equal(objectsBefore, git(["-C", repo, "count-objects", "-v"]));

    // Rename patches omit the deleted source path in --numstat and must be rejected before modifying repo.
    const renamePatch = join(applyRoot, "rename.patch");
    await writeFile(
      renamePatch,
      [
        "diff --git a/baseline/tracked.txt b/workspace/renamed.txt",
        "similarity index 100%",
        "rename from baseline/tracked.txt",
        "rename to workspace/renamed.txt",
        "",
      ].join("\n"),
    );
    await assert.rejects(
      () => applyVerifiedPatch({ repository: repo, patchFile: renamePatch, root: applyRoot, git }),
      /did not match the approved patch files/,
    );
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("applyVerifiedPatch verifies mode-only changes when core.filemode=false", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-apply-filemode-"));
  try {
    const repo = join(dir, "repo");
    const applyRoot = join(dir, "apply-root");
    await mkdir(repo);
    await mkdir(applyRoot);
    const git = (args, options = {}) =>
      execFileSync("git", args, {
        encoding: "utf8",
        maxBuffer: 650000,
        ...options,
        env: {
          ...process.env,
          GIT_CONFIG_NOSYSTEM: "1",
          GIT_CONFIG_GLOBAL: "/dev/null",
          ...options.env,
        },
      });
    git(["init", "-q", repo]);
    await writeFile(join(repo, "script.sh"), "#!/bin/sh\n");
    await writeFile(join(repo, "other.sh"), "#!/bin/sh\n");
    await chmod(join(repo, "script.sh"), 0o644);
    await chmod(join(repo, "other.sh"), 0o644);
    git(["-C", repo, "add", "script.sh", "other.sh"]);
    git(["-C", repo, "-c", "user.email=test@example.test", "-c", "user.name=Test", "commit", "-qm", "init"]);
    git(["-C", repo, "config", "core.filemode", "false"]);
    // Simulate pre-existing mode drift on an unrelated file that is ignored under core.filemode=false.
    await chmod(join(repo, "other.sh"), 0o755);
    assert.equal(git(["-C", repo, "status", "--porcelain"]).trim(), "");

    const patchFile = join(applyRoot, "mode-only.patch");
    await writeFile(
      patchFile,
      [
        "diff --git a/baseline/script.sh b/workspace/script.sh",
        "old mode 100644",
        "new mode 100755",
        "",
      ].join("\n"),
    );

    const appliedFiles = await applyVerifiedPatch({
      repository: repo,
      patchFile,
      root: applyRoot,
      artifactFiles: ["script.sh"],
      git,
    });
    assert.deepEqual(appliedFiles, ["script.sh"]);
    assert.equal((await stat(join(repo, "script.sh"))).mode & 0o777, 0o755);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("applyVerifiedPatch preserves whitespace under apply.whitespace=fix and extracts root paths from subdirectories", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-apply-ws-subdir-"));
  const previousCwd = process.cwd();
  try {
    const repo = join(dir, "repo");
    const subdir = join(repo, "runner");
    const applyRoot = join(dir, "apply-root");
    await mkdir(subdir, { recursive: true });
    await mkdir(applyRoot);
    const git = (args, options = {}) =>
      execFileSync("git", args, {
        encoding: "utf8",
        maxBuffer: 650000,
        ...options,
        env: {
          ...process.env,
          GIT_CONFIG_NOSYSTEM: "1",
          GIT_CONFIG_GLOBAL: "/dev/null",
          ...options.env,
        },
      });
    git(["init", "-q", repo]);
    await writeFile(join(repo, "data.txt"), "before\n");
    await writeFile(join(subdir, "host.mjs"), "console.log('ok');\n");
    git(["-C", repo, "add", "data.txt", "runner/host.mjs"]);
    git(["-C", repo, "-c", "user.email=test@example.test", "-c", "user.name=Test", "commit", "-qm", "init"]);
    git(["-C", repo, "config", "apply.whitespace", "fix"]);

    const patchFile = join(applyRoot, "trailing-space.patch");
    await writeFile(
      patchFile,
      [
        "diff --git a/baseline/data.txt b/workspace/data.txt",
        "--- a/baseline/data.txt",
        "+++ b/workspace/data.txt",
        "@@ -1 +1 @@",
        "-before",
        "+after   ",
        "",
      ].join("\n"),
    );

    process.chdir(subdir);
    const appliedFiles = await applyVerifiedPatch({
      repository: repo,
      patchFile,
      root: applyRoot,
      artifactFiles: ["data.txt"],
      git,
    });
    assert.deepEqual(appliedFiles, ["data.txt"]);
    assert.equal(await readFile(join(repo, "data.txt"), "utf8"), "after   \n");
  } finally {
    process.chdir(previousCwd);
    await rm(dir, { recursive: true, force: true });
  }
});
