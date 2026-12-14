import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { PassThrough } from "node:stream";
import { test } from "node:test";
import { cliCommandArgs, readDefaultCliModel, runLocalCli, sanitizedCliEnv } from "./cli.mjs";

function fakeChild(lines, exitCode = 0) {
  const proc = new EventEmitter();
  proc.stdin = new PassThrough();
  proc.stdout = new PassThrough();
  proc.stderr = new PassThrough();
  proc.killedWith = null;
  proc.kill = (sig) => {
    proc.killedWith = sig;
    proc.stdout.end();
    proc.emit("close", 143);
  };
  let written = "";
  proc.stdin.on("data", (chunk) => {
    written += chunk.toString();
  });
  proc.stdin.on("finish", () => {
    proc.receivedPrompt = written;
    if (lines) {
      for (const line of lines) proc.stdout.write(line + "\n");
      proc.stdout.end();
      proc.emit("close", exitCode);
    }
  });
  return proc;
}

test("cliCommandArgs enforces read-only vs coding sandbox modes without API key overrides", () => {
  const codexRead = cliCommandArgs("codex", { workspace: "/tmp/ws", intent: "review", model: "cli-default" });
  assert.deepEqual(codexRead, ["exec", "--json", "--skip-git-repo-check", "-C", "/tmp/ws", "-s", "read-only", "-"]);

  const codexWrite = cliCommandArgs("codex", { workspace: "/tmp/ws", intent: "coding", model: "gpt-5.4" });
  assert.deepEqual(codexWrite, ["exec", "--json", "--skip-git-repo-check", "-C", "/tmp/ws", "-s", "workspace-write", "-m", "gpt-5.4", "-"]);

  const claudeRead = cliCommandArgs("claude", { workspace: "/tmp/ws", intent: "triage", model: "cli-default" });
  assert.ok(claudeRead.includes("--verbose"));
  assert.ok(claudeRead.includes("stream-json"));
  assert.ok(claudeRead.includes("Read,Glob,Grep"));
  assert.ok(!claudeRead.includes("Bash"));
  assert.ok(!claudeRead.includes("--model"));
  assert.ok(claudeRead.includes("--strict-mcp-config"));
  assert.equal(claudeRead[claudeRead.indexOf("--setting-sources") + 1], "user");
});

test("sanitizedCliEnv strips unrelated provider keys and host secrets", () => {
  const dirty = {
    PATH: "/usr/bin:/bin",
    HOME: "/tmp/home",
    OPENAI_API_KEY: "sk-openai-secret",
    ANTHROPIC_API_KEY: "sk-anthropic-secret",
    XAI_API_KEY: "xai-secret",
    GEMINI_API_KEY: "gemini-secret",
    POSTGRES_PASSWORD: "pg-secret",
    DATABASE_URL: "postgres://user:pass@localhost/db",
    CODING_LOCAL_REPOS: '{"a/b":"/tmp"}',
  };
  const codexEnv = sanitizedCliEnv("codex", dirty);
  assert.equal(codexEnv.OPENAI_API_KEY, "sk-openai-secret");
  assert.equal(codexEnv.ANTHROPIC_API_KEY, undefined);
  assert.equal(codexEnv.XAI_API_KEY, undefined);
  assert.equal(codexEnv.GEMINI_API_KEY, undefined);
  assert.equal(codexEnv.POSTGRES_PASSWORD, undefined);
  assert.equal(codexEnv.DATABASE_URL, undefined);
  assert.equal(codexEnv.CODING_LOCAL_REPOS, undefined);
  assert.equal(codexEnv.GIT_TERMINAL_PROMPT, "0");

  const claudeEnv = sanitizedCliEnv("claude", dirty);
  assert.equal(claudeEnv.ANTHROPIC_API_KEY, "sk-anthropic-secret");
  assert.equal(claudeEnv.OPENAI_API_KEY, undefined);
  assert.equal(claudeEnv.XAI_API_KEY, undefined);
});

test("readDefaultCliModel reads local Codex and Claude configs or falls back to cli-default", () => {
  const home = mkdtempSync(join(tmpdir(), "continuum-cli-home-"));
  try {
    mkdirSync(join(home, ".codex"));
    mkdirSync(join(home, ".claude"));
    writeFileSync(join(home, ".codex", "config.toml"), 'model = "gpt-5.4"\n');
    writeFileSync(join(home, ".claude", "settings.json"), '{"model":"sonnet"}');
    assert.equal(readDefaultCliModel("codex", home), "gpt-5.4");
    assert.equal(readDefaultCliModel("claude", home), "sonnet");
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
});

test("runLocalCli parses Codex JSONL stream and passes handoffs via stdin", async () => {
  const events = [];
  let child;
  const result = await runLocalCli({
    agent: "codex",
    executable: "/opt/homebrew/bin/codex",
    workspace: "/tmp/ws",
    intent: "review",
    model: "cli-default",
    prompt: "Review auth tests",
    projectContext: "Prior handoff [source 1]\nChecked login",
    emit: async (stage, data) => events.push({ stage, data }),
    launch: (_exe, _args) => {
      child = fakeChild([
        JSON.stringify({ type: "thread.started", thread_id: "thread-42" }),
        JSON.stringify({ type: "item.completed", item: { type: "command_execution", command: "go test ./...", exit_code: 0 } }),
        JSON.stringify({ type: "item.completed", item: { type: "agent_message", text: "All auth tests passed." } }),
        JSON.stringify({ type: "turn.completed", usage: { input_tokens: 100, output_tokens: 20 } }),
      ]);
      return child;
    },
  });
  assert.equal(result.cancelled, false);
  assert.equal(result.report.session, "thread-42");
  assert.equal(result.report.summary, "All auth tests passed.");
  assert.deepEqual(result.report.commands, [{ command: "go test ./...", exitCode: 0 }]);
  assert.match(child.receivedPrompt, /Review auth tests/);
  assert.match(child.receivedPrompt, /Checked login/);
  assert.equal(events.some((e) => e.stage === "usage" && e.data.input_tokens === 100), true);
});

test("runLocalCli parses Claude stream-json and supports abort cancellation", async () => {
  const events = [];
  const res = await runLocalCli({
    agent: "claude",
    executable: "/Users/dev/.local/bin/claude",
    workspace: "/tmp/ws",
    intent: "coding",
    model: "cli-default",
    prompt: "Fix retry",
    emit: async (stage, data) => events.push({ stage, data }),
    launch: () =>
      fakeChild([
        JSON.stringify({ type: "system", subtype: "init", session_id: "claude-s1" }),
        JSON.stringify({ type: "assistant", message: { content: [{ type: "tool_use", name: "Bash", input: { command: "npm test" } }] } }),
        JSON.stringify({ type: "result", subtype: "success", is_error: false, result: "Fixed retry logic.", total_cost_usd: 0.05, usage: { input_tokens: 50, output_tokens: 15 } }),
      ]),
  });
  assert.equal(res.report.session, "claude-s1");
  assert.equal(res.report.summary, "Fixed retry logic.");
  assert.deepEqual(res.report.commands, [{ command: "npm test" }]);
  assert.equal(events.some((e) => e.stage === "usage" && e.data.usd === 0.05), true);

  const ac = new AbortController();
  let proc;
  const pending = runLocalCli({
    agent: "codex",
    executable: "/opt/homebrew/bin/codex",
    workspace: "/tmp/ws",
    intent: "review",
    model: "cli-default",
    prompt: "Long check",
    emit: async () => {},
    signal: ac.signal,
    launch: () => {
      proc = fakeChild(null);
      return proc;
    },
  });
  await new Promise((r) => setTimeout(r, 10));
  ac.abort();
  const aborted = await pending;
  assert.equal(aborted.cancelled, true);
  assert.equal(proc.killedWith, "SIGTERM");
});
