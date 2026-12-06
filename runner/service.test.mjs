import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { addRunnerRepo, formatRunnerEnv, launchAgentPlist, loadRunnerEnv, parseRunnerEnv, removeRunnerRepo, resolveAllowlist, runnerEnvPath } from "./service.mjs";

test("parseRunnerEnv and formatRunnerEnv round-trip runner secrets safely", () => {
  const raw = formatRunnerEnv({
    CODING_LOCAL_REPOS: '{"org/repo":"/Users/dev/repo"}',
    OPENAI_API_KEY: "sk-test-123",
    CONTINUUM_CODEX_MODEL: "gpt-5.4",
  });
  const parsed = parseRunnerEnv(raw);
  assert.equal(parsed.CODING_LOCAL_REPOS, '{"org/repo":"/Users/dev/repo"}');
  assert.equal(parsed.OPENAI_API_KEY, "sk-test-123");
  assert.equal(parsed.CONTINUUM_CODEX_MODEL, "gpt-5.4");
});

test("loadRunnerEnv respects existing environment variables", () => {
  const dir = mkdtempSync(join(tmpdir(), "continuum-runner-env-"));
  try {
    const file = join(dir, "runner.env");
    writeFileSync(file, 'OPENAI_API_KEY="from-file"\nANTHROPIC_API_KEY="file-claude"\n');
    const env = { OPENAI_API_KEY: "from-shell" };
    loadRunnerEnv(env, file);
    assert.equal(env.OPENAI_API_KEY, "from-shell");
    assert.equal(env.ANTHROPIC_API_KEY, "file-claude");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("launchAgentPlist escapes paths and configures KeepAlive background execution", () => {
  const xml = launchAgentPlist({
    nodePath: "/usr/local/bin/node",
    scriptPath: "/Users/dev/continuum/runner/host.mjs",
    workingDir: "/Users/dev/continuum",
    logDir: "/Users/dev/.continuum/logs",
    pathEnv: "/usr/local/bin:/opt/homebrew/bin",
    homeDir: "/Users/dev",
  });
  assert.match(xml, /<key>KeepAlive<\/key>\s*<true\/>/);
  assert.match(xml, /<key>RunAtLoad<\/key>\s*<true\/>/);
  assert.match(xml, /<key>HOME<\/key>\s*<string>\/Users\/dev<\/string>/);
  assert.match(xml, /\/Users\/dev\/continuum\/runner\/host\.mjs/);
  assert.doesNotMatch(xml, /OPENAI_API_KEY/);
});

test("resolveAllowlist prefers CODING_LOCAL_REPOS and handles empty .env gracefully", () => {
  assert.deepEqual(
    resolveAllowlist({ CODING_LOCAL_REPOS: '{"org/app":"/tmp/app"}' }),
    { "org/app": "/tmp/app" },
  );
  const emptyDir = mkdtempSync(join(tmpdir(), "continuum-allowlist-"));
  try {
    assert.deepEqual(resolveAllowlist({}, emptyDir), {});
  } finally {
    rmSync(emptyDir, { recursive: true, force: true });
  }
});

test("addRunnerRepo and removeRunnerRepo update runner.env safely", () => {
  const home = mkdtempSync(join(tmpdir(), "continuum-repo-home-"));
  const repo = mkdtempSync(join(tmpdir(), "continuum-repo-git-"));
  try {
    spawnSync("git", ["init"], { cwd: repo, check: true });
    spawnSync("git", ["config", "user.email", "test@example.test"], { cwd: repo });
    spawnSync("git", ["config", "user.name", "Test"], { cwd: repo });
    writeFileSync(join(repo, "README.md"), "hello\n");
    spawnSync("git", ["add", "README.md"], { cwd: repo });
    spawnSync("git", ["commit", "-m", "init"], { cwd: repo });
    spawnSync("git", ["remote", "add", "origin", "https://github.com/acme/demo-app.git"], { cwd: repo });

    const added = addRunnerRepo(repo, undefined, home);
    assert.equal(added.repository, "acme/demo-app");
    const saved = parseRunnerEnv(readFileSync(runnerEnvPath(home), "utf8"));
    assert.deepEqual(JSON.parse(saved.CODING_LOCAL_REPOS), { "acme/demo-app": added.path });

    removeRunnerRepo("acme/demo-app", home);
    const after = parseRunnerEnv(readFileSync(runnerEnvPath(home), "utf8"));
    assert.deepEqual(JSON.parse(after.CODING_LOCAL_REPOS), {});
  } finally {
    rmSync(home, { recursive: true, force: true });
    rmSync(repo, { recursive: true, force: true });
  }
});
