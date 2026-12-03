import assert from "node:assert/strict";
import { access, mkdir, mkdtemp, readFile, rm, symlink } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { checkAntigravityWorkspace, runAntigravity } from "./antigravity.mjs";

const request = () => ({
  intent: "review",
  instructions: "Review the fixture architecture",
  model: "gemini-fixture",
  deadline: new Date(Date.now() + 60_000).toISOString(),
});

test("uses a clean, read-only configuration and records only reported usage", async () => {
  const events = [];
  let home;
  const report = await runAntigravity(request(), (...event) => events.push(event), async (binary, args, options) => {
    home = options.env.HOME;
    assert.equal(binary, "/usr/local/bin/agy");
    assert.deepEqual(args.slice(0, 6), ["--mode=default", "--model", "gemini-fixture", "--output-format", "json", "--disable-slash-commands"]);
    assert.deepEqual(args.slice(-2), ["-p", request().instructions]);
    assert.equal(options.cwd, "/work");
    assert.ok(options.timeout > 0 && options.timeout <= 60_000);
    assert.equal(options.maxBuffer, 512_000);
    assert.deepEqual(options.env, {
      HOME: home, PATH: "/usr/local/bin:/usr/bin:/bin", GEMINI_API_KEY: "continuum-proxy",
      GOOGLE_GEMINI_BASE_URL: "http://gateway:9000/gemini",
    });
    const settings = JSON.parse(await readFile(join(home, ".gemini/antigravity-cli/settings.json"), "utf8"));
    assert.equal(settings.modelProvider, "gemini");
    assert.equal(settings.toolPermission, "request-review");
    assert.deepEqual(settings.permissions.allow, ["read_file(/work)"]);
    assert.ok(settings.permissions.deny.includes("command(*)"));
    assert.ok(settings.permissions.deny.includes("write_file(*)"));
    assert.ok(settings.permissions.deny.includes("mcp(*)"));
    return { stdout: JSON.stringify({
      status: "SUCCESS", response: "Read-only fixture summary", conversation_id: "fixture-session",
      usage: { input_tokens: 31, output_tokens: 4, cache_read_tokens: -1, unknown: 1000 },
    }) };
  });
  assert.equal(report.summary, "Read-only fixture summary");
  assert.equal(report.session, "fixture-session");
  assert.deepEqual(report.commands, []);
  assert.deepEqual(events, [["usage", { input_tokens: 31, output_tokens: 4 }]]);
  await assert.rejects(access(home), { code: "ENOENT" });
});

test("refuses potentially executable workspace customizations, including symlinks", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "test-antigravity-workspace-"));
  try {
    await checkAntigravityWorkspace(workspace);
    const customizations = join(workspace, ".agents");
    await mkdir(customizations);
    await assert.rejects(checkAntigravityWorkspace(workspace), /without \.agents customizations/);
    await rm(customizations, { recursive: true });
    await symlink("missing-target", customizations);
    await assert.rejects(checkAntigravityWorkspace(workspace), /without \.agents customizations/);
  } finally {
    await rm(workspace, { recursive: true });
  }
});

test("failure stays a failure while bounded structured usage and cleanup survive", async () => {
  let home;
  const usage = [];
  const operation = runAntigravity(request(), (...event) => usage.push(event), async (_binary, _args, options) => {
    home = options.env.HOME;
    throw Object.assign(new Error("untrusted CLI diagnostics"), { stdout: JSON.stringify({
      status: "SUCCESS", response: "An exit failure cannot yield an observed report", usage: { output_tokens: 6 },
    }) });
  });
  await assert.rejects(operation, /^Error: Antigravity did not complete the reviewed task$/);
  assert.deepEqual(usage, [["usage", { output_tokens: 6 }]]);
  await assert.rejects(access(home), { code: "ENOENT" });
  await assert.rejects(runAntigravity(request(), assert.fail, async () => ({
    stdout: JSON.stringify({ status: "WAITING", response: "incomplete" }),
  })), /did not complete/);
  await assert.rejects(runAntigravity(request(), assert.fail, async () => ({ stdout: "malformed output" })), /valid report/);
});

test("stops before invoking the binary for writes, expired deadlines, or an invalid model", async () => {
  await assert.rejects(runAntigravity({ ...request(), intent: "coding" }, assert.fail, assert.fail), /read-only tasks/);
  await assert.rejects(runAntigravity({ ...request(), deadline: new Date(0).toISOString() }, assert.fail, assert.fail), /deadline/);
  await assert.rejects(runAntigravity({ ...request(), model: "../fixture" }, assert.fail, assert.fail), /pinned/);
});
