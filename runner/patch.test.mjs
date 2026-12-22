import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { chmod, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { validatePatchPaths } from "./patch.mjs";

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
