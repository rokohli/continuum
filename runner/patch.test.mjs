import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { chmod, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { artifactManifest, validatePatchPaths } from "./patch.mjs";

function gitNoIndexDiff(root) {
  try {
    return execFileSync(
      "git",
      ["-C", root, "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--", "baseline", "workspace"],
      { encoding: "utf8" },
    );
  } catch (err) {
    if (err.status === 1) return err.stdout;
    throw err;
  }
}

test("validatePatchPaths ignores --- and +++ hunk lines and includes binary and mode-only files", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-patch-test-"));
  try {
    await mkdir(join(dir, "baseline"));
    await mkdir(join(dir, "workspace"));
    await writeFile(join(dir, "baseline/query.sql"), "-- old comment\nSELECT 1;\n");
    await writeFile(join(dir, "workspace/query.sql"), "++ added line\nSELECT 1;\n");
    await writeFile(join(dir, "workspace/image.bin"), Buffer.from([0, 1, 2, 3]));
    await writeFile(join(dir, "baseline/script.sh"), "#!/bin/sh\necho hi\n");
    await writeFile(join(dir, "workspace/script.sh"), "#!/bin/sh\necho hi\n");
    await chmod(join(dir, "baseline/script.sh"), 0o644);
    await chmod(join(dir, "workspace/script.sh"), 0o755);

    const diff = gitNoIndexDiff(dir);
    assert.match(diff, /\n--- old comment\n/);
    assert.match(diff, /\n\+\+\+ added line\n/);
    assert.deepEqual(validatePatchPaths(diff).sort(), ["image.bin", "query.sql", "script.sh"]);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("validatePatchPaths supports mode-only and binary-only patches and rejects escaping headers", () => {
  const modeOnly = [
    "diff --git a/baseline/run.sh b/workspace/run.sh",
    "old mode 100644",
    "new mode 100755",
    "",
  ].join("\n");
  assert.deepEqual(validatePatchPaths(modeOnly), ["run.sh"]);

  const escapingHeader = [
    "diff --git a/baseline/app.go b/workspace/app.go",
    "--- a/etc/passwd",
    "+++ b/workspace/app.go",
    "@@ -1 +1 @@",
    "-old",
    "+new",
    "",
  ].join("\n");
  assert.throws(() => validatePatchPaths(escapingHeader), /outside the isolated workspace prefix/);
});

test("validatePatchPaths decodes Git-quoted non-ASCII paths and rejects encoded traversal", async () => {
  const dir = await mkdtemp(join(tmpdir(), "continuum-patch-quoted-"));
  try {
    await mkdir(join(dir, "baseline"));
    await mkdir(join(dir, "workspace"));
    await writeFile(join(dir, "baseline/café.txt"), "before\n");
    await writeFile(join(dir, "workspace/café.txt"), "after\n");
    await writeFile(join(dir, "workspace/café \"quoted\"\\x.txt"), "added\n");

    const diff = (() => {
      try {
        return execFileSync(
          "git",
          ["-C", dir, "-c", "core.quotePath=true", "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--", "baseline", "workspace"],
          { encoding: "utf8" },
        );
      } catch (err) {
        if (err.status === 1) return err.stdout;
        throw err;
      }
    })();
    assert.match(diff, /"a\/baseline\/caf\\303\\251\.txt"/);
    assert.deepEqual(validatePatchPaths(diff).sort(), ['café "quoted"\\x.txt', "café.txt"]);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }

  const encodedTraversal = [
    'diff --git "a/baseline/\\056\\056/secret.txt" "b/workspace/\\056\\056/secret.txt"',
    '--- "a/baseline/\\056\\056/secret.txt"',
    '+++ "b/workspace/\\056\\056/secret.txt"',
    "@@ -1 +1 @@",
    "-a",
    "+b",
    "",
  ].join("\n");
  assert.throws(() => validatePatchPaths(encodedTraversal), /invalid relative path/);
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

test("validatePatchPaths preserves more than 300 files and handles ' b/' inside directory names", async () => {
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

    const diff = (() => {
      try {
        return execFileSync(
          "git",
          ["-C", dir, "-c", "core.quotePath=true", "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--", "baseline", "workspace"],
          { encoding: "utf8" },
        );
      } catch (err) {
        if (err.status === 1) return err.stdout;
        throw err;
      }
    })();
    assert.deepEqual(validatePatchPaths(diff).sort(), ["foo b/bar.txt", "foo b/workspace/baz.txt"]);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }

  const manyPatch = Array.from({ length: 305 }, (_, i) => [
    `diff --git a/baseline/f${i}.txt b/workspace/f${i}.txt`,
    "old mode 100644",
    "new mode 100755",
  ].join("\n")).join("\n") + "\n";
  assert.ok(Buffer.byteLength(manyPatch, "utf8") < 500000);
  const files = validatePatchPaths(manyPatch);
  assert.equal(files.length, 305);
  assert.equal(files[304], "f304.txt");
});
